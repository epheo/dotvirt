package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/inventory"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/internal/tasks"
	"github.com/epheo/dotvirt/pkg/forge"
)

// InventoryForIdentity builds the multi-tenant inventory visible to id: resolve
// the user's projects, gather their live + drift view under the user's token, and
// assemble. Exported so the WebSocket hub (per subscriber) reuses the exact same
// path as GET /api/inventory.
func (s *Server) InventoryForIdentity(ctx context.Context, id auth.Identity) (model.Inventory, error) {
	if s.clusterF == nil {
		// The WS hub calls this directly (bypassing userCluster's guard); fail closed
		// rather than nil-deref the factory and crash the hub goroutine.
		return model.Inventory{}, fmt.Errorf("cluster not configured")
	}
	// A stream outlives the request that authenticated it, and its cached
	// reviews can outlive a revoked token by minutes: re-check it on the
	// authenticator's cache, shared with the session's REST calls, so a dead
	// token ends its stream at the next frame past that cache's TTL. A failed
	// re-check withholds the frame without ending the session. A signed-out or
	// expired session fails it too, and a rejection closes the token's consoles.
	if s.auth != nil {
		cur, err := s.auth.Revalidate(ctx, id)
		if errors.Is(err, auth.ErrRejected) {
			s.bus.Publish(eventbus.SessionEnded)
			if errors.Is(err, auth.ErrSessionEnded) {
				return model.Inventory{}, err // this session's end, not its token's
			}
			return model.Inventory{}, errSessionRejected
		} else if err != nil {
			return model.Inventory{}, unavailable(err)
		}
		// An OIDC session's token is renewed under it: build with the current one.
		id = cur
	}
	userCluster, err := s.clusterF.For(id.Token)
	if err != nil {
		return model.Inventory{}, err
	}
	v, err := s.viewFor(ctx, id, userCluster)
	if err != nil {
		return model.Inventory{}, err
	}
	visible := v.names
	all := s.state.Namespaces()
	projects := s.explained(ctx, id, userCluster, s.resolver.Resolve(all, visible))
	narrow := s.narrowRepos(ctx, v, projects)

	// Live state + topology come from the SA-owned snapshot: the hot path reads
	// in-memory state, never the cluster, however many subscribers a broadcast
	// fans out to. enrich() applies live/drift only to VMs already in the user's
	// resolved projects, so the shared snapshot leaks nothing across tenants.
	in := inventory.Inputs{
		Projects:  projects,
		Branch:    s.cfg.BaseBranch,
		Repos:     s.repos,
		Live:      s.state.Live(),
		Visible:   visible,
		Owners:    s.resolver.Owners(all),
		Kinds:     s.tenantKindRule(),
		ListsVMs:  func(ns string) bool { return v.lists(ssarVM, ns) },
		ListsVMIs: func(ns string) bool { return v.lists(ssarVMI, ns) },
		ScopeSync: func(p project.ProjectInfo, ps model.ProjectSync) *model.ProjectSync {
			return s.projectSyncView(ctx, v, p, ps, narrow[p.Name])
		},
		RepoPage: s.forge.RepoPage,
		Whole:    func(p project.ProjectInfo) bool { return !narrow[p.Name] },
	}
	// Drift comes from the SA-owned Application snapshot (lock-free, watch-fed).
	// Three states the inventory must NOT conflate: Argo off (s.drift nil: no
	// warning, Sync left unset); Argo configured but the reflector has not
	// completed its initial LIST (Drift() nil: warn, still leave Sync unset rather
	// than flashing every VM to NotTracked); and synced (the always-non-nil drift
	// map). Drift() is read once, so no window opens between the readiness check
	// and the read.
	var warnings []string
	if s.drift != nil {
		if d := s.drift.Drift(); d != nil {
			in.Drift = d
			// Same snapshot, same readiness gate: the per-project rollup covers every
			// object kind the repo declares (networks, policies, tenancy), not just VMs.
			in.ProjectDrift = s.drift.ProjectDrift()
			in.ForeignApps = s.drift.ForeignApps
			// Synced, but the watch is erroring: the drift shown is the last-good store.
			// Warn so a permanent ArgoCD outage doesn't masquerade as fresh sync state.
			if !s.drift.Healthy() {
				warnings = append(warnings, "sync status may be stale - ArgoCD is unreachable")
			}
		} else {
			warnings = append(warnings, "sync status is temporarily unavailable")
		}
	}
	// Same staleness contract as drift: the network catalog keeps serving its
	// last-good stores while a watch errors - warn so that isn't silent.
	if s.netstate != nil && !s.netstate.Healthy() {
		warnings = append(warnings, "the network catalog may be stale - a networking watch is failing")
	}
	if !s.state.Healthy() {
		warnings = append(warnings, "the cluster snapshot may be stale - a cluster watch is failing")
	}
	inv := inventory.Build(in)
	inv.Warnings = warnings
	var nss []string
	for _, p := range inv.Projects {
		for _, pn := range p.Namespaces {
			nss = append(nss, pn.Namespace)
		}
	}
	vms, author := s.authorNamespaces(ctx, id, userCluster, nss)
	for i := range inv.Projects {
		for j := range inv.Projects[i].Namespaces {
			pn := &inv.Projects[i].Namespaces[j]
			if ok, known := author[pn.Namespace]; known {
				pn.CanAuthor = &ok
			}
			if ok, known := vms[pn.Namespace]; known {
				pn.CanAuthorVMs = &ok
			}
		}
	}
	// The platform tier has no project row; its Application rollup rides the frame
	// on its own so the issues plane names what it failed to apply or keeps
	// unhealthy. Only platform readers (canReadPlatform) see its verdict, detail,
	// open proposals and merges: the verdict moves with other tenants' changes.
	// Anyone else gets the rows about objects Kubernetes shows them, and their
	// own draft's proposal and merges.
	var platformAuthor bool
	var platformErr error
	if s.cfg.PlatformRepo != "" {
		rollup := platformRollup(in.ProjectDrift, s.cfg.PlatformRepo)
		if s.platformBusy() || rollup != nil {
			platformAuthor, platformErr = s.canReadPlatform(ctx, id, userCluster)
		}
		if platformAuthor {
			inv.Platform = s.readerPlatformView(ctx, v, rollup)
		} else {
			inv.Platform = s.tenantPlatformView(ctx, v, rollup)
		}
	}
	// Propose existing tenants (namespaces with VMs, no project label) to callers
	// who could make one a project: updating namespaces cluster-wide answers
	// for each one the create-project route claims, and for its Namespace
	// object, which the coordinator's dry run finds running. Rides the frame,
	// so the list drains as adoptions merge.
	if s.cfg.PlatformRepo != "" {
		if s.capable(ctx, id, userCluster, claimAction("")) && s.capable(ctx, id, userCluster, ask(verbList, ssarVM, "")) &&
			s.capable(ctx, id, userCluster, ask(verbList, ssarNamespace, "")) {
			inv.Adoptable = inventory.Adoptable(in.Live, s.state.Namespaces())
		}
	}
	// The platform tier is config-only (never a labeled namespace), so it's absent
	// from `projects` - seed it for platform authors so its open PR shows on a cold
	// load, not just right after a propose tracks it.
	propProjects := projects
	if platformAuthor {
		propProjects = append(propProjects, s.platformProject())
	}
	inv.Proposals = s.proposalsFor(id, propProjects, platformErr != nil, narrow)
	// Watermarks for the out-of-band pulls, scoped to what this caller's pulls
	// read (watermark.go): a merged network and its badge, or a recorded op,
	// show live without another tenant's act ever moving this frame. The
	// verdicts that shape the pulls (netGrants) shape the watermarks too.
	grants := s.netGrants(ctx, id, userCluster, platformAuthor)
	inv.NetworksVersion = s.networksWatermark(v, grants)
	inv.TasksVersion = s.tasksWatermark(s.taskScope(id, projects, v, platformAuthor, grants.nodes, narrow))
	inv.ReplicationVersion = s.replicationWatermark(ctx, id, userCluster, v)
	inv.RoutesVersion = s.routesWatermark(ctx, id, userCluster, visible)
	inv.DesktopsVersion = s.desktopsWatermark(v, projects)
	inv.DesktopsOnVersion = s.desktopsOnWatermark(ctx, id, userCluster, projects)
	return inv, nil
}

// platformRollup is the platform Application's rollup out of ProjectDrift(). nil
// while Argo is off or pre-sync: off means there is no platform sync to judge,
// pre-sync already carries its own warning. An absent Application is itself the
// problem - nothing applies the platform repo - and reads as a standing error.
func platformRollup(drift map[string]model.ProjectSync, platformRepo string) *model.ProjectSync {
	if drift == nil {
		return nil
	}
	if ps, ok := drift[forge.NormalizeRepoURL(platformRepo)]; ok {
		return &ps
	}
	return &model.ProjectSync{
		Health:    "Missing",
		Operation: "Error",
		SyncError: "no ArgoCD Application sources the platform repo - the dotvirt-platform Application is missing, so tenancy changes cannot apply",
	}
}

// platformBusy reports whether the platform tier holds something a frame
// shows only to its authors beyond its rollup: open proposals (the refresher
// watches the platform repo whenever anyone looks) or merges in the task feed.
func (s *Server) platformBusy() bool {
	rows, ok := s.proposals.Get(platformProjectName)
	if ok && len(rows) > 0 {
		return true
	}
	if !ok {
		s.nudgeProposals("")
	}
	if s.tasks == nil {
		return false
	}
	repo, busy := forge.NormalizeRepoURL(s.cfg.PlatformRepo), false
	s.tasks.Visit(func(tasks.Op) {}, func(m tasks.Merge) { busy = busy || m.RepoURL == repo })
	return busy
}

// tenantPlatformView is the platform rollup for a caller without platform
// read: only the rows about objects Kubernetes shows them, their own Namespace
// objects included. No verdict or apply error: those move with, and can name,
// other tenants.
func (s *Server) tenantPlatformView(ctx context.Context, v callerView, ps *model.ProjectSync) *model.ProjectSync {
	if ps == nil {
		return nil
	}
	rows := s.shownRows(ctx, v, ps.Unhealthy)
	if len(rows) == 0 {
		return nil
	}
	return &model.ProjectSync{Unhealthy: rows}
}

const platformErrorForTenants = "the platform repo failed to apply; a platform administrator can see why"

// readerPlatformView is the platform rollup for a platform reader. Platform
// read weighs the kinds git declares, and Argo's live tree can hold others for
// a while (a mirror behind a merge, a stuck prune, a List Argo unwraps), so
// each row is shown as any other (shownRows). The apply error can name a
// dropped row, so it turns generic once one is dropped.
func (s *Server) readerPlatformView(ctx context.Context, v callerView, ps *model.ProjectSync) *model.ProjectSync {
	if ps == nil {
		return nil
	}
	out := *ps
	out.Unhealthy = s.shownRows(ctx, v, ps.Unhealthy)
	if len(out.Unhealthy) < len(ps.Unhealthy) && out.SyncError != "" {
		out.SyncError = platformErrorForTenants
	}
	return &out
}

const projectErrorForPartialViewers = "this project's repo failed to apply; someone who can read all of it can see why"

// projectSyncView is a tenant project's rollup for one caller: the rows it is
// shown (shownRows), a pool's or a desktop's message as the desktops pull
// tells it (desktopRows). The apply error can name what it may not, so it
// turns generic once a row is dropped or its message replaced, or the caller
// does not read the whole repo (narrow), who gets no applied revision either.
func (s *Server) projectSyncView(ctx context.Context, v callerView, p project.ProjectInfo, ps model.ProjectSync, narrow bool) *model.ProjectSync {
	out := ps
	out.Unhealthy = s.shownRows(ctx, v, ps.Unhealthy)
	// shownRows copies the rows: desktopRows rewrites them, and the
	// snapshot's are shared by every caller.
	replaced := s.desktopRows(ctx, v, out.Unhealthy)
	out.Hold = s.EmptyHold(p)
	if out.SyncError != "" && (len(out.Unhealthy) < len(ps.Unhealthy) || replaced || narrow) {
		out.SyncError = projectErrorForPartialViewers
	}
	// The revision moves with every merge Argo applies; a narrow caller's
	// task feed shows them their own alone.
	if narrow {
		out.Revision = ""
	}
	return &out
}

// desktopRows replaces, in rows the caller is shown, the message of each pool
// or desktop where it is not told whether desktops are on: Argo CD's refusal
// of the project's account says it. replaced reports whether any was.
func (s *Server) desktopRows(ctx context.Context, v callerView, rows []model.ObjectHealth) (replaced bool) {
	told := map[string]bool{}
	for i := range rows {
		o := &rows[i]
		if o.Group != desktops.Group || o.Message == "" {
			continue
		}
		if _, ok := told[o.Namespace]; !ok {
			told[o.Namespace] = o.Namespace != "" && s.tellsDesktopsOff(ctx, v.id, v.c, o.Namespace)
		}
		if !told[o.Namespace] {
			o.Message, replaced = desktopErrorForReaders, true
		}
	}
	return replaced
}

// shownRows is what of a rollup's rows the caller would read in Kubernetes:
// an object of a kind it may list where the object lives, cluster-wide for a
// cluster-scoped one, and a Namespace object it may also get by name.
// Discovery places each kind; one it cannot place is not shown. Asked only
// when a row exists, each answer cached.
func (s *Server) shownRows(ctx context.Context, v callerView, rows []model.ObjectHealth) []model.ObjectHealth {
	if len(rows) == 0 {
		return nil
	}
	var kinds []schema.GroupKind
	for _, o := range rows {
		if k := (schema.GroupKind{Group: o.Group, Kind: o.Kind}); !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	x, _ := s.servedKinds(ctx, kinds)
	var out []model.ObjectHealth
	for _, o := range rows {
		if o.Group == "" && o.Kind == model.KindNS.Kind && v.names[o.Name] {
			out = append(out, o)
			continue
		}
		ref, served, err := x.ref(schema.GroupKind{Group: o.Group, Kind: o.Kind})
		if err == nil && served && v.lists(ref, o.Namespace) {
			out = append(out, o)
		}
	}
	return out
}

func (s *Server) handleInventory(w http.ResponseWriter, r *http.Request) {
	id, _, err := s.userCluster(r)
	if err != nil {
		fail(w, unavailable(err))
		return
	}
	inv, err := s.InventoryForIdentity(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, inv)
}

// handleOptions lists the wizard/editor choices (instancetypes, preferences, OS
// images, storage classes): read once with dotvirt's SA and cached, then
// narrowed per caller by optionsFor.
func (s *Server) handleOptions(w http.ResponseWriter, r *http.Request) {
	id, c, all, ok := saCached(s, w, r, s.options, (*cluster.Client).ListOptions)
	if !ok {
		return
	}
	v, err := s.viewFor(r.Context(), id, c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, optionsFor(v, all, s.clonesFrom(r.Context(), id, c, v, all.OSImages)))
}

// clonesFrom is, for each namespace holding an OS image the caller may list,
// whether they may clone from it: a VM booting that image clones it, which
// CDI and the staging gate allow only with datavolumes/source there. A
// project namespace is asked too: its viewers may not clone, and the options
// do not know the VM's namespace. One review per namespace.
func (s *Server) clonesFrom(ctx context.Context, id auth.Identity, c *cluster.Client, v callerView, imgs []model.OSImage) map[string]bool {
	var nss []string
	for _, img := range imgs {
		if !slices.Contains(nss, img.Namespace) && v.lists(ssarDataSources, img.Namespace) {
			nss = append(nss, img.Namespace)
		}
	}
	acts := make([]action, len(nss))
	for i, ns := range nss {
		acts[i] = action{{Verb: verbCreate, Group: model.KindDV.Group, Resource: model.KindDV.Plural, Subresource: "source", Namespace: ns}}
	}
	out := make(map[string]bool, len(nss))
	for i, ok := range s.capableAll(ctx, id, c, acts) {
		out[nss[i]] = ok
	}
	return out
}

// optionsFor narrows the shared catalog to what the caller may list: each
// cluster-scoped kind cluster-wide, an OS image where it lives, outside the
// view too (a shared golden-image namespace grants that to every
// authenticated user), and there only where they may also clone from it
// (clones, by namespace). The cached catalog is never mutated - fresh,
// non-nil slices so they serialize as [].
func optionsFor(v callerView, all model.Options, clones map[string]bool) model.Options {
	out := model.Options{
		Instancetypes:  listed(v, ssarInstancetypes, all.Instancetypes),
		Preferences:    listed(v, ssarPreferences, all.Preferences),
		OSImages:       make([]model.OSImage, 0, len(all.OSImages)),
		StorageClasses: listed(v, ssarStorageClasses, all.StorageClasses),
	}
	for _, img := range all.OSImages {
		if v.lists(ssarDataSources, img.Namespace) && clones[img.Namespace] {
			out.OSImages = append(out.OSImages, img)
		}
	}
	return out
}

// listed is rows of a cluster-scoped kind as the caller may list them: all of
// them, or none.
func listed[T any](v callerView, ref ssarRef, rows []T) []T {
	if len(rows) == 0 || !v.lists(ref, "") {
		return []T{}
	}
	return rows
}
