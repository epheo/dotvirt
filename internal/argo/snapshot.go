package argo

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"slices"
	"sort"
	"sync/atomic"

	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"

	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/reflect"
	"github.com/epheo/dotvirt/pkg/forge"
)

// Snapshot is the SA-maintained, watch-fed in-memory view of every ArgoCD
// Application - the drift plane's equivalent of clusterstate.State. A single
// reflector keeps the store current and a deriver goroutine keeps the drift view
// current behind it; reads are lock-free (an atomic view load, or a store scan),
// never a cluster LIST, so drift is never staler than the watch delivers.
type Snapshot struct {
	sa      *Client
	apps    cache.Indexer
	synced  reflect.Ready
	healthy atomic.Bool // false while the Applications watch errors (ArgoCD unreachable)
	bus     *eventbus.Bus

	// dirty holds one pending store move. A derive scans every Application, and
	// Argo writes each one per reconcile, so every move that lands while a derive
	// runs is covered by the single derive after it.
	dirty chan struct{}
	// view is the latest derivation, shared by every identity's frame.
	view atomic.Pointer[driftView]
	// writeNS is the only namespace whose Applications the SA may patch
	// (WithWriteNamespace); "" leaves the refusal to RBAC.
	writeNS string
}

// driftView is one derivation of the Application store: the per-object map, its
// per-VM slice, and the per-project rollup, all from the same sorted scan.
// Immutable once stored; readers share its maps.
type driftView struct {
	resources map[resKey]Drift
	vms       map[string]Drift
	projects  map[string]model.ProjectSync
	// revisions is each project rollup's full applied revision, by repo.
	revisions map[string]string
	// holds keys each held generated app's EmptyHold by its project: the
	// generator and every frame ask per project.
	holds map[string]EmptyHold
	// syncedAt is, per project, the last revision its generated app was seen
	// Synced at and the source it read then. Carried from view to view, lost
	// on restart: Argo records no history entry for a change that left live
	// as it was (an adoption), so its own history can lag behind it.
	syncedAt map[string]syncedRev
	// objGens counts content changes to the non-VM entries, per scope (see
	// resKey.scope): VM drift rides the frame itself, and objGens feeds each
	// caller's catalog watermark, which must not move (and refetch the catalog)
	// on a VM badge change or on another tenant's object.
	objGens map[string]uint64
}

// NewSnapshot builds the Application snapshot over the SA argo client. bus may be
// nil (signalling disabled, e.g. in tests).
func NewSnapshot(sa *Client, bus *eventbus.Bus) *Snapshot {
	return &Snapshot{sa: sa, apps: reflect.NewIndexer(), bus: bus, dirty: make(chan struct{}, 1)}
}

// WithWriteNamespace names the ArgoCD namespace, the only one where the
// operator grants the SA patch on Applications: Resync refuses an Application
// elsewhere with a reason instead of a 403, and RefreshForRepo skips it. Set
// once, before Run.
func (s *Snapshot) WithWriteNamespace(ns string) *Snapshot {
	s.writeNS = ns
	return s
}

// writable reports whether the SA may patch Applications in namespace.
func (s *Snapshot) writable(namespace string) bool {
	return s.writeNS == "" || namespace == s.writeNS
}

// Run starts the Applications reflector and the deriver; both stop when ctx is
// cancelled, and the reflector owns its own relist/backoff. Returns immediately -
// call WaitForSync to block until the initial LIST has populated the snapshot.
func (s *Snapshot) Run(ctx context.Context) {
	go s.deriveLoop(ctx)
	reflect.Run(ctx, reflect.TrackHealth(s.sa.applicationsListWatch(), &s.healthy, s.publish), s.store())
}

// store is the reflector's sink: every mutation that can move drift marks the
// view dirty. derive marks synced, not the store, so a synced snapshot always has
// a view to read.
func (s *Snapshot) store() cache.Store {
	return appStore{Indexer: reflect.NewStore(s.apps, func() {}, nil), dirty: s.markDirty}
}

// appStore marks the view dirty on every write except one that moved only what
// Argo stamps on each reconcile, which no derive reads.
type appStore struct {
	cache.Indexer
	dirty func()
}

func (c appStore) Add(obj any) error {
	if err := c.Indexer.Add(obj); err != nil {
		return err
	}
	c.dirty()
	return nil
}

func (c appStore) Update(obj any) error {
	old, had, _ := c.Get(obj)
	if err := c.Indexer.Update(obj); err != nil {
		return err
	}
	if had && reconcileOnly(old, obj) {
		return nil
	}
	c.dirty()
	return nil
}

func (c appStore) Delete(obj any) error {
	if err := c.Indexer.Delete(obj); err != nil {
		return err
	}
	c.dirty()
	return nil
}

func (c appStore) Replace(list []any, rv string) error {
	if err := c.Indexer.Replace(list, rv); err != nil {
		return err
	}
	c.dirty()
	return nil
}

// reconcileOnly reports whether two versions of an Application differ only in
// per-reconcile noise. The noise is named, never the fields derive reads, so a
// field nobody listed counts as a change and costs one extra derive at worst.
// generation is noise too: without a status subresource it moves on every status
// write, and a spec change still shows in spec itself.
func reconcileOnly(old, cur any) bool {
	a, ok := old.(*unstructured.Unstructured)
	b, ok2 := cur.(*unstructured.Unstructured)
	if !ok || !ok2 {
		return false
	}
	return equality.Semantic.DeepEqual(withoutNoise(a.Object), withoutNoise(b.Object))
}

// withoutNoise drops the per-reconcile stamps from shallow copies of the maps on
// their path only; the rest is shared with the stored object, read, never written.
func withoutNoise(obj map[string]any) map[string]any {
	out := maps.Clone(obj)
	if md, ok := out["metadata"].(map[string]any); ok {
		md = maps.Clone(md)
		delete(md, "resourceVersion")
		delete(md, "generation")
		delete(md, "managedFields")
		out["metadata"] = md
	}
	if st, ok := out["status"].(map[string]any); ok {
		st = maps.Clone(st)
		delete(st, "reconciledAt")
		delete(st, "observedAt")
		out["status"] = st
	}
	return out
}

// markDirty runs after the store write, so the derive that consumes it lists
// that write.
func (s *Snapshot) markDirty() {
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

func (s *Snapshot) deriveLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.dirty:
			s.derive()
		}
	}
}

// derive rebuilds the view from the store and publishes DriftChanged only when
// its content moved: Argo rewrites every Application on each reconcile
// (status.reconciledAt), and publishing those rebuilt every connected frame to
// find identical bytes. The scan is sorted so two apps claiming one repo or one
// resource resolve the same way every time and never flap. Runs on the deriver
// goroutine only, so prev cannot move underneath it.
func (s *Snapshot) derive() {
	objs := reflect.List(s.apps)
	sort.Slice(objs, func(i, j int) bool { return appKey(objs[i]) < appKey(objs[j]) })
	prev := s.view.Load()
	var seen map[string]syncedRev
	if prev != nil {
		seen = prev.syncedAt
	}
	syncedAt := syncedFromApps(objs, s.writeNS, seen)
	projects, revisions := appSyncAndRevisions(objs)
	next := &driftView{resources: resourceDriftFromApps(objs), projects: projects, revisions: revisions, holds: holdsFromApps(objs, s.writeNS, syncedAt), syncedAt: syncedAt}
	var prevRes map[resKey]Drift
	var gens map[string]uint64
	if prev != nil {
		if maps.Equal(prev.resources, next.resources) && equality.Semantic.DeepEqual(prev.projects, next.projects) &&
			maps.Equal(prev.revisions, next.revisions) && maps.Equal(prev.holds, next.holds) && maps.Equal(prev.syncedAt, next.syncedAt) {
			return
		}
		prevRes, gens = prev.resources, prev.objGens
	}
	next.objGens = objectGens(gens, prevRes, next.resources)
	next.vms = vmView(next.resources)
	s.view.Store(next)
	s.synced.Mark()
	s.publish()
}

// current is the drift view, nil until the initial LIST has landed: the reflector
// always relists before it applies any other event, so the first derive includes
// that LIST.
func (s *Snapshot) current() *driftView { return s.view.Load() }

func (s *Snapshot) publish() { s.bus.Publish(eventbus.DriftChanged) }

// Healthy reports whether the Applications watch is currently established
// (reflect.TrackHealth). Drift keeps serving its last-good store while
// unhealthy; the inventory surfaces a "may be stale" warning so a permanent
// outage isn't silent.
func (s *Snapshot) Healthy() bool { return s.healthy.Load() }

// WaitForSync blocks until the initial Applications LIST has landed or ctx is done.
func (s *Snapshot) WaitForSync(ctx context.Context) error { return s.synced.Wait(ctx) }

// Drift returns per-VM drift keyed "namespace/name". It returns nil UNTIL the
// initial LIST has landed: inventory treats a non-nil (even empty) Drift map as
// "Argo is configured, so a VM absent from it is NotTracked" - returning an empty
// map pre-sync would flash every VM to NotTracked. nil instead leaves Sync unset
// (the benign not-yet-known state), the same as when Argo is disabled. Always
// non-nil once synced. Shared and read-only.
func (s *Snapshot) Drift() map[string]Drift {
	if v := s.current(); v != nil {
		return v.vms
	}
	return nil
}

// ProjectDrift returns each project's overall Application sync/health keyed by
// canonical repoURL - the rollup covering every object kind the repo declares, not
// just VMs. Same nil-before-sync contract as Drift, so the inventory build can
// distinguish "Argo disabled/not-yet-synced" (nil) from "tracked" (non-nil, a repo
// absent from it simply has no managing Application). Shared and read-only.
func (s *Snapshot) ProjectDrift() map[string]model.ProjectSync {
	if v := s.current(); v != nil {
		return v.projects
	}
	return nil
}

// AppliedRevision is the full revision the Application sourcing repo (canonical
// URL) last synced, "" before the initial LIST or when none sources it. For
// the server's own answers only: a caller is never sent it whole.
func (s *Snapshot) AppliedRevision(repo string) string {
	if v := s.current(); v != nil {
		return v.revisions[repo]
	}
	return ""
}

// ForeignApps: live apps except those sourcing ownRepo, under every tracking-id
// identity (name, ns_name, ns/name). Only a FOREIGN app is a claim; the own app
// survives a lost repo while git declares nothing, and counting it blocked the
// recovery capture (git is the authority for the own tier). A deleted app's
// annotation is residue, not a claim. nil before the initial LIST so callers
// refuse rather than misread.
func (s *Snapshot) ForeignApps(ownRepo string) map[string]bool {
	if !s.synced.Done() {
		return nil
	}
	own := forge.NormalizeRepoURL(ownRepo)
	out := map[string]bool{}
	for _, u := range reflect.List(s.apps) {
		if own != "" && slices.Contains(appRepos(u.Object), own) {
			continue
		}
		out[u.GetName()] = true
		out[u.GetNamespace()+"_"+u.GetName()] = true
		out[u.GetNamespace()+"/"+u.GetName()] = true
	}
	return out
}

// PrunePending: what Argo itself would prune for the apps sourcing repo
// (status.resources[].requiresPruning), cluster-scoped objects included. Argo's
// comparison is the one authority on what a sync deletes; re-deriving from git
// could drift from it. Every app on the repo, whatever folder it reads: a merge
// moves the revision each of them syncs. Never narrowed to what a caller sees:
// what they may be told is the caller's to filter, and a narrowed answer reads
// as a safe merge. settled are projects whose generated app's prunes are on
// their way whatever merges next (EmptyHold): that app alone is left out, so
// no other app on the repo hides its own. known is false before the initial
// LIST, when nothing can be said.
func (s *Snapshot) PrunePending(repo string, settled ...string) (refs []model.ObjectRef, known bool) {
	own := forge.NormalizeRepoURL(repo)
	if !s.synced.Done() {
		return nil, false
	}
	if own == "" {
		return nil, true
	}
	var out []model.ObjectRef
	for _, u := range reflect.List(s.apps) {
		if !slices.Contains(appRepos(u.Object), own) || s.generatedFor(u, settled) {
			continue
		}
		for _, raw := range nestedSlice(u.Object, "status", "resources") {
			res, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if prune, _ := res["requiresPruning"].(bool); !prune {
				continue
			}
			ref := model.ObjectRef{
				Kind:      asString(res, "kind"),
				Namespace: asString(res, "namespace"),
				Name:      asString(res, "name"),
			}
			if ref.Kind == "" || ref.Name == "" {
				continue
			}
			out = append(out, ref)
		}
	}
	// Sorted: the derived warning string must not flap on store-scan order.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	return out, true
}

// EmptyHold is a project's generated Application that ArgoCD will not
// auto-sync because every object it tracks would be pruned while
// automated.allowEmpty is off: the revision it holds at and the last one it
// applied, the source that hold was compared from (normalized repo, folder:
// status.sync.comparedTo, written with the revision and the resources, never
// the spec, which a re-point rewrites before Argo compares again), whether
// the last apply read that same source, and whether allowEmpty is on already (the
// generator's lift, being applied). Applied is the last revision dotvirt saw
// the app Synced at from the same source, where git declared exactly what
// runs; else the last entry of Argo's history.
type EmptyHold struct {
	Compared, Applied string
	Repo, Path        string
	SameSource        bool
	Lifted            bool
}

// EmptyHold reads that refusal for project's generated app (generatedProject):
// only that app's allowEmpty the generator sets, so
// no other app on the repo, the static platform app included, ever lends it a
// hold. ok is false when it holds nothing, before the initial LIST, and for an
// app that never applied a revision.
func (s *Snapshot) EmptyHold(project string) (EmptyHold, bool) {
	v := s.current()
	if v == nil {
		return EmptyHold{}, false
	}
	h, ok := v.holds[project]
	return h, ok
}

// generatedFor reports whether app is the generated app of one of projects.
func (s *Snapshot) generatedFor(app *unstructured.Unstructured, projects []string) bool {
	p := generatedProject(app, s.writeNS)
	return p != "" && slices.Contains(projects, p)
}

// generatedProject is the project whose ApplicationSet app this is, as the
// template names and labels it ("dotvirt-<project>", projectAppLabel) in the
// ArgoCD namespace; "" for any other app, a copy carrying the label included.
func generatedProject(app *unstructured.Unstructured, argoNS string) string {
	p := app.GetLabels()[projectAppLabel]
	if p == "" || app.GetName() != "dotvirt-"+p || argoNS != "" && app.GetNamespace() != argoNS {
		return ""
	}
	return p
}

// Reads reports whether the app reads folder dir of repo.
func (h EmptyHold) Reads(repo, dir string) bool {
	return h.Repo == forge.NormalizeRepoURL(repo) && h.Path == cleanDir(dir)
}

func holdsFromApps(objs []*unstructured.Unstructured, argoNS string, syncedAt map[string]syncedRev) map[string]EmptyHold {
	out := map[string]EmptyHold{}
	for _, app := range objs {
		project := generatedProject(app, argoNS)
		if project == "" {
			continue
		}
		if h, ok := emptyHold(app.Object, syncedAt[project]); ok {
			out[project] = h
		}
	}
	return out
}

// comparedSource is the repo (normalized) and folder of the app's last
// comparison; ok is false while Argo has recorded none.
func comparedSource(app map[string]any) (repo, path string, ok bool) {
	src, ok, _ := unstructured.NestedMap(app, "status", "sync", "comparedTo", "source")
	if !ok {
		return "", "", false
	}
	repo = forge.NormalizeRepoURL(asString(src, "repoURL"))
	return repo, cleanDir(asString(src, "path")), repo != ""
}

// syncedRev is a revision a generated app was seen Synced at, and the
// normalized repo and folder that comparison read.
type syncedRev struct{ revision, repo, path string }

// syncedFromApps is seen moved on by objs: a generated app Synced now records
// its revision and source; one not Synced keeps what was seen; a project whose
// app is gone drops out.
func syncedFromApps(objs []*unstructured.Unstructured, argoNS string, seen map[string]syncedRev) map[string]syncedRev {
	out := map[string]syncedRev{}
	for _, app := range objs {
		project := generatedProject(app, argoNS)
		if project == "" {
			continue
		}
		rev := nestedString(app.Object, "status", "sync", "revision")
		repo, path, compared := comparedSource(app.Object)
		if nestedString(app.Object, "status", "sync", "status") == string(model.SyncSynced) && rev != "" && compared {
			out[project] = syncedRev{revision: rev, repo: repo, path: path}
		} else if r, ok := seen[project]; ok {
			out[project] = r
		}
	}
	return out
}

// emptyHold is the predicate Argo's auto-sync checks before it skips:
// OutOfSync under automated prune, every tracked object requiring pruning. It
// does not read allowEmpty, so a hold being let through still reads as one
// until the sync lands and the generator keeps letting it through.
func emptyHold(app map[string]any, seen syncedRev) (EmptyHold, bool) {
	prune, _, _ := unstructured.NestedBool(app, "spec", "syncPolicy", "automated", "prune")
	if !prune || nestedString(app, "status", "sync", "status") != string(model.SyncOutOfSync) {
		return EmptyHold{}, false
	}
	resources := nestedSlice(app, "status", "resources")
	if len(resources) == 0 {
		return EmptyHold{}, false
	}
	for _, raw := range resources {
		if res, ok := raw.(map[string]any); !ok || res["requiresPruning"] != true {
			return EmptyHold{}, false
		}
	}
	lifted, _, _ := unstructured.NestedBool(app, "spec", "syncPolicy", "automated", "allowEmpty")
	repo, path, _ := comparedSource(app)
	h := EmptyHold{
		Lifted:   lifted,
		Compared: nestedString(app, "status", "sync", "revision"),
		Repo:     repo,
		Path:     path,
	}
	if seen.revision != "" && seen.repo == h.Repo && seen.path == h.Path {
		h.Applied, h.SameSource = seen.revision, true
	} else if history := nestedSlice(app, "status", "history"); len(history) > 0 {
		if last, ok := history[len(history)-1].(map[string]any); ok {
			h.Applied = asString(last, "revision")
			src, _ := last["source"].(map[string]any)
			h.SameSource = src != nil && forge.NormalizeRepoURL(asString(src, "repoURL")) == h.Repo && cleanDir(asString(src, "path")) == h.Path
		}
	}
	return h, h.Compared != "" && h.Applied != ""
}

// ResourceDrift returns one Argo-managed object's sync/health by identity; ok=false if
// no Application manages it or the snapshot hasn't synced. General across kinds - the
// per-object surface VMs and networks (and any future rendered object) share. group/kind
// are the ArgoCD resource's own (e.g. "k8s.ovn.org","UserDefinedNetwork"); namespace is
// "" for cluster-scoped kinds.
func (s *Snapshot) ResourceDrift(group, kind, namespace, name string) (Drift, bool) {
	v := s.current()
	if v == nil {
		return Drift{}, false
	}
	d, ok := v.resources[resKey{group, kind, namespace, name}]
	return d, ok
}

// ObjectDriftGen returns the generation of the non-VM drift content in one
// scope: a namespace, or one cluster-scoped kind's ClusterScope (see
// resKey.scope). A monotonic counter that moves only when a non-VM
// object's sync/health/error in that scope actually changed, not on every
// Application object churn.
func (s *Snapshot) ObjectDriftGen(scope string) uint64 {
	if v := s.current(); v != nil {
		return v.objGens[scope]
	}
	return 0
}

// appKey is an Application's stable sort key for the deterministic rebuild scan.
func appKey(u *unstructured.Unstructured) string {
	return u.GetNamespace() + "/" + u.GetName()
}

// objectGens advances the generation of every scope whose non-VM drift differs
// between two builds, and shares gens when none does. VM entries are excluded
// because their changes already repaint the frame (per-VM badges), so only
// other kinds should advance a catalog watermark.
func objectGens(gens map[string]uint64, prev, next map[resKey]Drift) map[string]uint64 {
	moved := map[string]bool{}
	for k, d := range next {
		if pd, ok := prev[k]; !k.isVM() && (!ok || pd != d) {
			moved[k.scope()] = true
		}
	}
	for k := range prev {
		if _, ok := next[k]; !k.isVM() && !ok {
			moved[k.scope()] = true
		}
	}
	if len(moved) == 0 {
		return gens
	}
	out := maps.Clone(gens)
	if out == nil {
		out = make(map[string]uint64, len(moved))
	}
	for sc := range moved {
		out[sc]++
	}
	return out
}

// AppRef locates the Application managing a VM: enough to read its sync revision and
// to address it for a patch.
type AppRef struct {
	Namespace      string
	Name           string
	TargetRevision string
	// Operating: an operation is requested or still running. A merge rewrites
	// a requested operation's fields; a running one resumes from
	// status.operationState and drops ours at completion. The phase check
	// covers an operation cleared by hand while the phase still reads Running
	// (the usual stuck-sync workaround): a patch then would make the
	// controller resume that stale operation.
	Operating bool
}

// projectAppLabel marks the Applications dotvirt's ApplicationSet generates,
// one per tenant project: the only ones a user's resync may drive. An
// Application an administrator wired by hand stays theirs to sync.
const projectAppLabel = "dotvirt.io/project"

// managingApp returns project's dotvirt Application whose status.resources[]
// includes the object obj, read from the in-memory store (no cluster call).
// ok=false if the snapshot hasn't synced or no such Application manages it -
// the caller (Resync) then falls back to a live lookup.
func (s *Snapshot) managingApp(project string, obj resKey) (AppRef, bool) {
	if !s.synced.Done() {
		return AppRef{}, false
	}
	return pickManaging(reflect.List(s.apps), project, obj, s.writable)
}

// pickManaging is the dotvirt Application among apps managing the object obj,
// one in a writable namespace first: a hand-labelled copy elsewhere must not
// make Resync refuse depending on list order.
func pickManaging(apps []*unstructured.Unstructured, project string, obj resKey, writable func(string) bool) (AppRef, bool) {
	var other *unstructured.Unstructured
	for _, app := range apps {
		if !resyncable(app, project, obj) {
			continue
		}
		if writable(app.GetNamespace()) {
			return appRefOf(app), true
		}
		if other == nil {
			other = app
		}
	}
	if other == nil {
		return AppRef{}, false
	}
	return appRefOf(other), true
}

// Resync triggers an ArgoCD sync of the given object alone - a VM, a pool or a
// desktop made one by one - from project's dotvirt Application managing it,
// so it is reconciled back to git. It finds the managing Application from the
// in-memory snapshot (falling back to a live LIST when the snapshot hasn't
// synced, so a resync right after startup doesn't spuriously 404), then
// requests a sync via the Application's operation field - the k8s API dotvirt
// already has, no separate Argo API token. (Distinct from RefreshForRepo: this
// is the user's explicit per-object "sync now", which must work even when
// auto-sync is off, or has given up on a revision.) The operation names the
// object as its only resource: the caller's right covers that object, never
// the rest of the Application. username is the caller, recorded as the
// operation's initiator so Argo's history names the person, not dotvirt's SA.
func (s *Snapshot) Resync(ctx context.Context, username, project string, kind model.Kind, namespace, name string) (model.ResyncResult, error) {
	obj := resKey{kind.Group, kind.Kind, namespace, name}
	ref, ok := s.managingApp(project, obj)
	if !ok {
		ref, ok = s.sa.findmanagingAppLive(ctx, project, obj, s.writable)
		if !ok {
			return model.ResyncResult{}, fmt.Errorf("%w: no ArgoCD Application of project %s manages %s/%s", model.ErrNotFound, project, namespace, name)
		}
	}
	if !s.writable(ref.Namespace) {
		return model.ResyncResult{}, fmt.Errorf("%w: Application %s/%s manages %s, but dotvirt may request syncs only in the ArgoCD namespace %s",
			model.ErrUnavailable, ref.Namespace, ref.Name, name, s.writeNS)
	}
	// Read from the snapshot, so an operation starting after it is not seen.
	// That window is accepted rather than closed with a resourceVersion
	// precondition, which would add a field to the patch. dotvirt's guard
	// does not pin the patch's shape; an admin policy that does must admit
	// each kind's, the VdiPool and VdiInstance ones beside the VM's.
	if ref.Operating {
		return model.ResyncResult{}, fmt.Errorf("%w: a sync of %s is already requested or running; try again when it finishes",
			model.ErrConflict, ref.Name)
	}
	revision := ref.TargetRevision
	if revision == "" {
		revision = "HEAD"
	}
	patch, err := resyncPatch(username, revision, obj)
	if err != nil {
		return model.ResyncResult{}, err
	}
	if _, err := s.sa.patchApp(ctx, ref.Namespace, ref.Name, patch); err != nil {
		// The patch runs as dotvirt: its apiserver status is never the caller's
		// verdict, and a 401 passed through would end their session.
		log.Printf("argo: trigger sync of %s/%s: %v", ref.Namespace, ref.Name, err)
		return model.ResyncResult{}, fmt.Errorf("%w: could not trigger the sync of %s", model.ErrUnavailable, ref.Name)
	}
	return model.ResyncResult{Application: ref.Name, Revision: revision}, nil
}

// resyncPatch is the Application operation requesting a sync of the object
// obj alone, to revision. It is marshalled, not formatted: username is
// caller-controlled text.
func resyncPatch(username, revision string, obj resKey) ([]byte, error) {
	type kv struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	type resource struct {
		Group     string `json:"group"`
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	}
	var op struct {
		Operation struct {
			InitiatedBy struct {
				Username string `json:"username"`
			} `json:"initiatedBy"`
			Sync struct {
				Revision  string     `json:"revision"`
				Resources []resource `json:"resources"`
			} `json:"sync"`
			Info []kv `json:"info"`
		} `json:"operation"`
	}
	op.Operation.InitiatedBy.Username = username
	op.Operation.Sync.Revision = revision
	op.Operation.Sync.Resources = []resource{{Group: obj.group, Kind: obj.kind, Namespace: obj.namespace, Name: obj.name}}
	op.Operation.Info = []kv{{"reason", "dotvirt re-sync from git"}}
	return json.Marshal(op)
}

// RefreshForRepo asks ArgoCD to re-pull git and re-sync every Application in the
// write namespace sourcing any of repoURLs - the deterministic "pick up on push"
// path, driven by the forge webhook dotvirt already receives and HMAC-verifies.
// Applications elsewhere are skipped: the SA may not patch them, and Argo's own
// webhook and poll still refresh them. It matches spec.source.repoURL
// (and any spec.sources[]) against the pushed URLs by canonical form, then sets the
// argocd.argoproj.io/refresh=hard annotation: a hard refresh re-pulls git, and with
// auto-sync (every dotvirt-generated app) the resulting OutOfSync syncs itself.
// Best-effort: errors are logged, never returned - ArgoCD's own webhook + poll
// remain as backstops. No-op until the snapshot has synced.
func (s *Snapshot) RefreshForRepo(ctx context.Context, repoURLs ...string) {
	if !s.synced.Done() {
		return
	}
	want := make(map[string]bool, len(repoURLs))
	for _, u := range repoURLs {
		if n := forge.NormalizeRepoURL(u); n != "" {
			want[n] = true
		}
	}
	if len(want) == 0 {
		return
	}
	for _, app := range reflect.List(s.apps) {
		if !s.writable(app.GetNamespace()) || !appSourcesAny(app.Object, want) {
			continue
		}
		patch := []byte(`{"metadata":{"annotations":{"argocd.argoproj.io/refresh":"hard"}}}`)
		if _, err := s.sa.patchApp(ctx, app.GetNamespace(), app.GetName(), patch); err != nil {
			log.Printf("argo: refresh %s/%s: %v", app.GetNamespace(), app.GetName(), err)
		}
	}
}

// patchApp merge-patches the named Application - the single write the drift plane
// makes (operation for Resync, refresh annotation for RefreshForRepo).
func (c *Client) patchApp(ctx context.Context, namespace, name string, patch []byte) (*unstructured.Unstructured, error) {
	return c.dyn.Resource(applicationsGVR).Namespace(namespace).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
}

// findmanagingAppLive is managingApp's cluster fallback: a one-shot LIST used only
// when the snapshot hasn't synced yet, so an early resync still resolves its app.
func (c *Client) findmanagingAppLive(ctx context.Context, project string, obj resKey, writable func(string) bool) (AppRef, bool) {
	apps, err := c.dyn.Resource(applicationsGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return AppRef{}, false
	}
	items := make([]*unstructured.Unstructured, len(apps.Items))
	for i := range apps.Items {
		items[i] = &apps.Items[i]
	}
	return pickManaging(items, project, obj, writable)
}

// resyncable reports whether app is project's dotvirt Application managing
// obj: the caller's right was weighed against project's git, so no other
// project's Application may sync it.
func resyncable(app *unstructured.Unstructured, project string, obj resKey) bool {
	return project != "" && app.GetLabels()[projectAppLabel] == project && appManages(app.Object, obj)
}

// appRefOf reads the AppRef (name/namespace/sync revision/operation in flight) from an Application.
func appRefOf(app *unstructured.Unstructured) AppRef {
	rev, _, _ := unstructured.NestedString(app.Object, "spec", "source", "targetRevision")
	return AppRef{Namespace: app.GetNamespace(), Name: app.GetName(), TargetRevision: rev, Operating: operating(app)}
}

// operating reports an operation requested on app (spec-level operation set)
// or still in progress (status.operationState Running or Terminating).
func operating(app *unstructured.Unstructured) bool {
	if op, ok := app.Object["operation"]; ok && op != nil {
		return true
	}
	phase, _, _ := unstructured.NestedString(app.Object, "status", "operationState", "phase")
	return phase == "Running" || phase == "Terminating"
}

// appManages reports whether app's status.resources[] includes obj: Argo
// lists there what git declares, applied or not.
func appManages(app map[string]any, obj resKey) bool {
	for _, raw := range nestedSlice(app, "status", "resources") {
		if res, ok := raw.(map[string]any); ok && keyOf(res) == obj {
			return true
		}
	}
	return false
}

// appSourcesAny reports whether the app sources any repo in want (canonical URLs).
func appSourcesAny(app map[string]any, want map[string]bool) bool {
	for _, r := range appRepos(app) {
		if want[r] {
			return true
		}
	}
	return false
}
