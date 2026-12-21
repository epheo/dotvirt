// Package desktops is the read side of DeskuBe: an SA-held snapshot of its
// classes, pools, desktops and claims, so a caller's pull filters in memory
// and no request reaches the cluster.
//
// Two reads leave here. Overview: each namespaced kind where the caller may
// list it, the classes for a caller who may list them cluster-wide, and the
// kinds it may not list beside those, from its own rights alone; Declarable
// names those of its objects a repo may declare. Desktop and Instance: one
// desktop and the claim holding it, or the desktop alone, which an act
// addresses, trusted only while Fresh.
package desktops

import (
	"cmp"
	"context"
	"encoding/json"
	"log"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"

	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/reflect"
)

// Group is DeskuBe's API group.
const Group = "vdi.desku.be"

const version = "v1alpha1"

// claimUIDLabel names, on a pool's desktop, the claim it is held for. A claim
// name is free once its claim is deleted: the UID is what tells a new claim
// under that name from the old one.
const claimUIDLabel = Group + "/claim-uid"

// RestartAnnotation asks DeskuBe to restart a desktop, a new value per
// request. DeskuBe never removes it, and writes the last value it rolled out
// to status.restart.
const RestartAnnotation = Group + "/restart"

// maxRestartBytes is the longest request DeskuBe rolls out: it copies the
// value into the Deployment, its ReplicaSets and the pod, and only logs a
// longer one.
const maxRestartBytes = 64

// The kinds the snapshot watches. Instance is the one whose presence turns the
// module on.
var (
	GVRClass    = schema.GroupVersionResource{Group: Group, Version: version, Resource: "vdiclasses"}
	GVRPool     = schema.GroupVersionResource{Group: Group, Version: version, Resource: "vdipools"}
	GVRInstance = schema.GroupVersionResource{Group: Group, Version: version, Resource: "vdiinstances"}
	GVRClaim    = schema.GroupVersionResource{Group: Group, Version: version, Resource: "vdiclaims"}
)

// gvrRuntime is Kubernetes' own. It only sizes a class's pods, so nothing
// waits for it: a pull without it counts no overhead.
var gvrRuntime = schema.GroupVersionResource{Group: "node.k8s.io", Version: "v1", Resource: "runtimeclasses"}

// Source is the cluster as the snapshot reads it; *cluster.Client in production.
type Source interface {
	ServesAPIResource(schema.GroupVersionResource) (bool, error)
	DynamicListWatch(schema.GroupVersionResource) *cache.ListWatch
	Can(ctx context.Context, verb, group, resource, namespace string) (bool, error)
}

// pace is how often an idle snapshot rereads the module flag: an in-memory read
// on a cluster without DeskuBe, one review of the SA's rights where an operator
// release has not granted them yet.
var pace = 10 * time.Second

// Kind is one kind in one namespace. The classes are at "".
type Kind struct{ Namespace, Resource string }

// Namespaced are the kinds read per namespace; the classes are cluster-scoped.
var Namespaced = []schema.GroupVersionResource{GVRPool, GVRInstance, GVRClaim}

// watched is one watched kind and its projection.
type watched struct {
	gvr   schema.GroupVersionResource
	table interface {
		cache.Store
		Synced() bool
		Clear()
	}
}

// Snapshot holds the projections. Build with New, start with Run; reads are
// safe for concurrent callers.
type Snapshot struct {
	src    Source
	bus    *eventbus.Bus
	served func() bool

	mu        sync.RWMutex
	classes   *reflect.Table[model.DesktopClass]
	pools     *reflect.Table[model.DesktopPool]
	instances *reflect.Table[model.Desktop]
	claims    *reflect.Table[model.DesktopClaim]
	runtimes  *reflect.Table[runtimeClass]
	// gens counts each kind's moves per namespace, so a caller's watermark
	// moves with what it may list only.
	gens map[Kind]uint64
	// flips counts, per kind, what a pull reading it shows besides rows:
	// whether it is synced, its watch's health, and the module stopping.
	flips [4]uint64

	started atomic.Bool
	// healthy, absent and flips follow the order of kinds. absent is set only
	// on discovery's definite no: a failed read leaves a kind unknown.
	healthy [4]atomic.Bool
	absent  [4]atomic.Bool

	runtimesHealthy atomic.Bool
}

// kinds are the watched kinds, in the order of healthy and absent.
func (s *Snapshot) kinds() []watched {
	return []watched{{GVRClass, s.classes}, {GVRPool, s.pools}, {GVRInstance, s.instances}, {GVRClaim, s.claims}}
}

// New builds the snapshot. served is the module flag, which already reads
// discovery, so a cluster without DeskuBe pays no API call here.
func New(src Source, bus *eventbus.Bus, served func() bool) *Snapshot {
	s := &Snapshot{src: src, bus: bus, served: served, gens: map[Kind]uint64{}}
	s.classes = newTable(s, GVRClass.Resource, decodeClass, nil)
	s.pools = newTable(s, GVRPool.Resource, decodePool, reflect.NamespacedKey)
	s.instances = newTable(s, GVRInstance.Resource, decodeInstance, reflect.NamespacedKey)
	s.claims = newTable(s, GVRClaim.Resource, decodeClaim, reflect.NamespacedKey)
	// Counted as the classes' moves: it shows in their rows alone.
	s.runtimes = newTable(s, GVRClass.Resource, decodeRuntime, nil)
	for i := range s.healthy {
		s.healthy[i].Store(true)
	}
	return s
}

func newTable[V any](s *Snapshot, resource string, decode func(*unstructured.Unstructured) (V, bool), key func(*unstructured.Unstructured) string) *reflect.Table[V] {
	return &reflect.Table[V]{Lock: &s.mu, Decode: decode, Key: key, Publish: s.publish,
		Touch: func(k string, _, _ *V) {
			at := Kind{Resource: resource}
			if key != nil {
				at.Namespace, _, _ = strings.Cut(k, "/")
			}
			s.gens[at]++
		}}
}

// Run keeps one reflector per kind running while the module is on, and returns
// at once. Off stops them, so an uninstalled DeskuBe leaves no watch retrying.
func (s *Snapshot) Run(ctx context.Context) {
	reflect.RunWhile(ctx, pace, func() bool { return s.ready(ctx) }, s.served, s.start, s.clear)
}

// start watches each kind once discovery serves it, so a DeskuBe release
// missing one leaves no failing watch. One served later is watched from then
// on.
func (s *Snapshot) start(ctx context.Context) {
	s.started.Store(true)
	s.publish()
	for i, k := range s.kinds() {
		reflect.RunWhenServed(ctx, s.probe(i), k.gvr, s.src.DynamicListWatch(k.gvr), k.table, &s.healthy[i], s.flipped(i))
	}
	reflect.RunWhenServed(ctx, s.readsRuntimes(ctx), gvrRuntime, s.src.DynamicListWatch(gvrRuntime), s.runtimes, &s.runtimesHealthy, func() {})
}

// readsRuntimes is whether the SA may list them: an operator release before
// the grant leaves no failing watch.
func (s *Snapshot) readsRuntimes(ctx context.Context) func(schema.GroupVersionResource) bool {
	return func(gvr schema.GroupVersionResource) bool {
		ok, err := s.src.Can(ctx, "list", gvr.Group, gvr.Resource, "")
		if err != nil {
			log.Printf("desktops: review list %s: %v", gvr.Resource, err)
		}
		return ok && err == nil
	}
}

// probe is discovery's answer for kind i. Only a definite no lets Synced stop
// waiting for the kind, and that answer moving publishes, as no list follows
// it.
func (s *Snapshot) probe(i int) func(schema.GroupVersionResource) bool {
	return func(gvr schema.GroupVersionResource) bool {
		served, err := s.src.ServesAPIResource(gvr)
		if err != nil {
			log.Printf("desktops: discover %s: %v", gvr.Resource, err)
			return false
		}
		if s.absent[i].Swap(!served) != !served {
			s.flipped(i)()
		}
		return served
	}
}

// clear forgets what a stopped module's watches left.
func (s *Snapshot) clear() {
	s.started.Store(false)
	for i, k := range s.kinds() {
		k.table.Clear()
		s.absent[i].Store(false)
		s.healthy[i].Store(true)
	}
	s.runtimes.Clear()
	s.mu.Lock()
	for i := range s.flips {
		s.flips[i]++
	}
	s.mu.Unlock()
	s.publish()
}

func (s *Snapshot) ready(ctx context.Context) bool {
	if !s.served() {
		return false
	}
	for _, k := range s.kinds() {
		ok, err := s.src.Can(ctx, "list", k.gvr.Group, k.gvr.Resource, "")
		if err != nil {
			log.Printf("desktops: review list %s: %v", k.gvr.Resource, err)
			return false
		}
		if !ok {
			return false
		}
	}
	return true
}

// Started reports whether the reflectors run: until then every read is empty
// and a frame needs no watermark.
func (s *Snapshot) Started() bool { return s.started.Load() }

func (s *Snapshot) publish() {
	if s.bus != nil {
		s.bus.Publish(eventbus.DesktopsChanged)
	}
}

// flipped moves the watermark of each caller reading kind i: its pull says
// whether the kind is synced and whether it is stale.
func (s *Snapshot) flipped(i int) func() {
	return func() {
		s.mu.Lock()
		s.flips[i]++
		s.mu.Unlock()
		s.publish()
	}
}

// reads is which of kinds readable names.
func (s *Snapshot) reads(readable map[Kind]bool) (out [4]bool) {
	resources := map[string]bool{}
	for k := range readable {
		resources[k.Resource] = true
	}
	for i, k := range s.kinds() {
		out[i] = resources[k.gvr.Resource]
	}
	return out
}

// status is what the kinds in read say, and no other: whether they are
// synced, which are stale, and their level. A caller is never told of a kind
// it may not list. Runs under mu.
func (s *Snapshot) status(read [4]bool) (synced bool, stale []string, level uint64) {
	synced = s.started.Load()
	for i, k := range s.kinds() {
		if !read[i] {
			continue
		}
		if !s.absent[i].Load() && !k.table.Synced() {
			synced = false
		}
		if !s.healthy[i].Load() {
			stale = append(stale, k.gvr.Resource)
		}
		level += s.flips[i]
	}
	level <<= 1
	if synced {
		level |= 1
	}
	return synced, stale, level
}

// Base is the level of what a pull reading readable shows besides rows:
// whether its kinds are synced, and whether one is stale.
func (s *Snapshot) Base(readable map[Kind]bool) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, _, level := s.status(s.reads(readable))
	return level
}

// Gen is the level of one kind in one namespace.
func (s *Snapshot) Gen(k Kind) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gens[k]
}

// none is the answer of a cluster without DeskuBe.
func none() model.Desktops {
	return model.Desktops{
		Classes:  []model.DesktopClass{},
		Pools:    []model.DesktopPool{},
		Desktops: []model.Desktop{},
		Claims:   []model.DesktopClaim{},
		Unlisted: []model.DesktopKind{},
		InGit:    []model.DesktopInGit{},
	}
}

// Overview is what readable shows: each kind in the namespaces it names, and
// the classes when it holds them at "". A pool-made desktop sits under its
// pool where the pool is shown, else with the others. unlisted are the
// caller's own rights, said so that a pool's count beside no desktop does not
// read as none. A caller with neither, who may list no kind, gets what a
// cluster without DeskuBe answers, as does every caller while the module is
// off: not even whether the pull is synced.
func (s *Snapshot) Overview(readable map[Kind]bool, unlisted []Kind) model.Desktops {
	out := none()
	if len(readable) == 0 && len(unlisted) == 0 || !s.started.Load() {
		return out
	}
	for _, k := range unlisted {
		out.Unlisted = append(out.Unlisted, model.DesktopKind{Namespace: k.Namespace, Resource: k.Resource})
	}
	slices.SortFunc(out.Unlisted, func(a, b model.DesktopKind) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Resource, b.Resource))
	})
	s.mu.RLock()
	defer s.mu.RUnlock()
	out.Synced, out.Stale, _ = s.status(s.reads(readable))
	if readable[Kind{Resource: GVRClass.Resource}] {
		for _, c := range s.classes.Rows {
			c.Pod = podSize(c, s.runtimes.Rows[c.Runtime])
			out.Classes = append(out.Classes, c)
		}
	}
	claimed := map[string]model.DesktopClaim{}
	for _, c := range s.claims.Rows {
		if !readable[Kind{c.Namespace, GVRClaim.Resource}] {
			continue
		}
		out.Claims = append(out.Claims, c)
		if !holds(c) {
			continue
		}
		key := c.Namespace + "/" + c.Desktop
		if held, ok := claimed[key]; !ok || c.Name < held.Name {
			claimed[key] = c
		}
	}
	pools := map[string]int{}
	for key, p := range s.pools.Rows {
		if !readable[Kind{p.Namespace, GVRPool.Resource}] {
			continue
		}
		pools[key] = len(out.Pools)
		p.Desktops = []model.Desktop{}
		out.Pools = append(out.Pools, p)
	}
	for key, d := range s.instances.Rows {
		if !readable[Kind{d.Namespace, GVRInstance.Resource}] {
			continue
		}
		d.Claim = claimed[key].Name
		if i, ok := pools[d.Namespace+"/"+d.Pool]; ok {
			out.Pools[i].Desktops = append(out.Pools[i].Desktops, d)
			continue
		}
		out.Desktops = append(out.Desktops, d)
	}
	slices.SortFunc(out.Classes, func(a, b model.DesktopClass) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Pools, func(a, b model.DesktopPool) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	for _, p := range out.Pools {
		slices.SortFunc(p.Desktops, byDesktop)
	}
	slices.SortFunc(out.Desktops, byDesktop)
	slices.SortFunc(out.Claims, func(a, b model.DesktopClaim) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	return out
}

// Declarable is each object Overview(readable) shows that a repo may declare:
// the classes, the pools, and the desktops no pool holds.
func (s *Snapshot) Declarable(readable map[Kind]bool) []model.ObjectRef {
	if !s.started.Load() {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []model.ObjectRef
	if readable[Kind{Resource: GVRClass.Resource}] {
		for _, c := range s.classes.Rows {
			out = append(out, model.ObjectRef{Kind: model.KindVdiClass.Kind, Name: c.Name})
		}
	}
	for _, p := range s.pools.Rows {
		if readable[Kind{p.Namespace, GVRPool.Resource}] {
			out = append(out, model.ObjectRef{Kind: model.KindVdiPool.Kind, Namespace: p.Namespace, Name: p.Name})
		}
	}
	for _, d := range s.instances.Rows {
		if readable[Kind{d.Namespace, GVRInstance.Resource}] && !d.Pooled {
			out = append(out, model.ObjectRef{Kind: model.KindVdiInstance.Kind, Namespace: d.Namespace, Name: d.Name})
		}
	}
	return out
}

// holds reports whether c holds the desktop it names. A claim naming a desktop
// it does not hold is no claim of the desktop's: a stranger's is refused.
func holds(c model.DesktopClaim) bool { return c.Desktop != "" && c.Phase == "Bound" }

// Holds reports whether claim c holds desktop d as DeskuBe binds a claim: one
// of its pool, or on a desktop made one by one its owner's, the one claim
// DeskuBe binds there. A pool's desktop also names the claim it is held for
// by UID, which an act checks against the claim it names.
func Holds(d model.Desktop, c model.DesktopClaim) bool {
	switch {
	case !holds(c) || c.Namespace != d.Namespace || c.Desktop != d.Name:
		return false
	case d.Pool != "":
		return c.Pool == d.Pool
	}
	return !d.Pooled && c.Pool == "" && d.Owner != "" && c.User == d.Owner
}

// Fresh reports whether each of kinds is watched, synced and healthy: what an
// act reads of them is the cluster's latest.
func (s *Snapshot) Fresh(kinds ...schema.GroupVersionResource) bool {
	if !s.started.Load() {
		return false
	}
	for i, k := range s.kinds() {
		if slices.Contains(kinds, k.gvr) && (!s.healthy[i].Load() || !k.table.Synced()) {
			return false
		}
	}
	return true
}

// Instance is the desktop namespace/name alone, never paired with a claim:
// for an act a caller who may not list the claims there makes.
func (s *Snapshot) Instance(namespace, name string) (model.Desktop, bool) {
	if !s.started.Load() {
		return model.Desktop{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.instances.Rows[namespace+"/"+name]
	return d, ok
}

// LiveOwner is the owner of desktop namespace/name as it runs, "" for none
// or no such desktop; known is false while the desktops may be behind.
func (s *Snapshot) LiveOwner(namespace, name string) (owner string, known bool) {
	if !s.Fresh(GVRInstance) {
		return "", false
	}
	d, _ := s.Instance(namespace, name)
	return d.Owner, true
}

// LiveClass is what DeskuBe's class policy weighs a write of the pool or the
// desktop of kind namespace/name against, as it runs: its className, and a
// desktop's own nestedSandboxes and placement (canonical JSON, "" unset).
// runs is false for none; known is false while the kind may be behind.
func (s *Snapshot) LiveClass(kind schema.GroupVersionResource, namespace, name string) (class string, sandboxes bool, placement string, runs, known bool) {
	if !s.Fresh(kind) {
		return "", false, "", false, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch kind {
	case GVRPool:
		p, ok := s.pools.Rows[namespace+"/"+name]
		return p.Class, false, "", ok, true
	case GVRInstance:
		d, ok := s.instances.Rows[namespace+"/"+name]
		return d.Class, d.Sandboxes, d.Placement, ok, true
	}
	return "", false, "", false, false
}

// canonical is raw as JSON with sorted keys, "" for none: two placements
// compare equal as DeskuBe compares them, whatever wrote them.
func canonical(raw json.RawMessage) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil || v == nil {
		return ""
	}
	out, _ := json.Marshal(v)
	return string(out)
}

// LiveSubjects are the subjects of pool namespace/name as it runs, none for
// no such pool; known is false while the pools may be behind.
func (s *Snapshot) LiveSubjects(namespace, name string) (subjects []model.DesktopSubject, known bool) {
	if !s.Fresh(GVRPool) {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pools.Rows[namespace+"/"+name].Subjects, true
}

// Runs reports whether the cluster holds the class, pool or desktop of gvr
// named namespace/name ("" for a class), as far as a fresh snapshot knows.
func (s *Snapshot) Runs(gvr schema.GroupVersionResource, namespace, name string) bool {
	if !s.Fresh(gvr) {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch gvr {
	case GVRClass:
		_, ok := s.classes.Rows[name]
		return ok
	case GVRPool:
		_, ok := s.pools.Rows[namespace+"/"+name]
		return ok
	case GVRInstance:
		_, ok := s.instances.Rows[namespace+"/"+name]
		return ok
	}
	return false
}

// Pool is the pool namespace/name as a fresh snapshot holds it; ok=false
// when it does not run, or the pools may be behind.
func (s *Snapshot) Pool(namespace, name string) (model.DesktopPool, bool) {
	if !s.Fresh(GVRPool) {
		return model.DesktopPool{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.pools.Rows[namespace+"/"+name]
	return p, ok
}

// PoolDesktops names the desktops pool namespace/name made, as Overview reads
// its rows; ok=false when no such pool is held.
func (s *Snapshot) PoolDesktops(namespace, name string) (desks []string, ok bool) {
	if !s.started.Load() {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok = s.pools.Rows[namespace+"/"+name]; !ok {
		return nil, false
	}
	for _, d := range s.instances.Rows {
		if d.Namespace == namespace && d.Pool == name {
			desks = append(desks, d.Name)
		}
	}
	slices.Sort(desks)
	return desks, true
}

// ClassNames are the classes, sorted; nil while their watch may be behind.
func (s *Snapshot) ClassNames() []string {
	if !s.Fresh(GVRClass) {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Sorted(maps.Keys(s.classes.Rows))
}

// NamingClass is every desktop and every pool naming class, sorted, as a
// fresh snapshot holds them; known=false while either may be behind.
func (s *Snapshot) NamingClass(class string) (desks []model.Desktop, pools []model.DesktopPool, known bool) {
	if !s.Fresh(GVRInstance, GVRPool) {
		return nil, nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.instances.Rows {
		if d.Class == class {
			desks = append(desks, d)
		}
	}
	for _, p := range s.pools.Rows {
		if p.Class == class {
			pools = append(pools, p)
		}
	}
	slices.SortFunc(desks, byDesktop)
	slices.SortFunc(pools, func(a, b model.DesktopPool) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	return desks, pools, true
}

// NotRunning is those of refs, pools and desktops by kind, the snapshot
// holds no row of, as Overview reads its rows: the last known while a watch
// is down.
func (s *Snapshot) NotRunning(refs []model.ObjectRef) []model.ObjectRef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []model.ObjectRef
	for _, r := range refs {
		var held bool
		switch r.Kind {
		case model.KindVdiPool.Kind:
			_, held = s.pools.Rows[r.Namespace+"/"+r.Name]
		case model.KindVdiInstance.Kind:
			_, held = s.instances.Rows[r.Namespace+"/"+r.Name]
		}
		if !held {
			out = append(out, r)
		}
	}
	return out
}

// HasPod reports whether a desktop's phase shows its pod: Ready, or Starting
// on a node. Any other has no session a restart would end: a Stopping or
// Stopped one stays stopped, a Provisioning one has no pod yet, a Failed one
// may have none.
func HasPod(phase string) bool { return phase == "Ready" || phase == "Starting" }

// ClassMissing reports whether DeskuBe holds d back for want of its class. It
// rolls out no restart then: one asked would wait for the class, and end
// whatever session runs when it comes.
func ClassMissing(d model.Desktop) bool {
	return slices.ContainsFunc(d.Conditions, func(c model.DesktopCondition) bool {
		return c.Type == "Ready" && c.Status == "False" && c.Reason == "ClassNotFound"
	})
}

// Desktop is the desktop namespace/name and the claim holding it, as Overview
// pairs them, for a caller who may list both kinds there.
func (s *Snapshot) Desktop(namespace, name string) (d model.Desktop, holder model.DesktopClaim, ok bool) {
	if !s.started.Load() {
		return d, holder, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok = s.instances.Rows[namespace+"/"+name]
	if !ok {
		return d, holder, false
	}
	for _, c := range s.claims.Rows {
		if c.Namespace == namespace && c.Desktop == name && holds(c) && (holder.Name == "" || c.Name < holder.Name) {
			holder = c
		}
	}
	d.Claim = holder.Name
	return d, holder, true
}

func byDesktop(a, b model.Desktop) int {
	return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
}

func decode[T any](u *unstructured.Unstructured) T {
	var doc T
	// The apiserver validated the object: a field that fails to convert is
	// near impossible, and those converted before it still show the row.
	_ = runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &doc)
	return doc
}

type classDoc struct {
	Spec struct {
		Image       string                      `json:"image"`
		IdleTimeout *metav1.Duration            `json:"idleTimeout"`
		Resources   corev1.ResourceRequirements `json:"resources"`
		Expose      struct {
			Browser *bool `json:"browser"`
		} `json:"expose"`
		Placement struct {
			RuntimeClassName string `json:"runtimeClassName"`
		} `json:"placement"`
	} `json:"spec"`
}

func decodeClass(u *unstructured.Unstructured) (model.DesktopClass, bool) {
	doc := decode[classDoc](u)
	return model.DesktopClass{
		Name:        u.GetName(),
		Image:       doc.Spec.Image,
		IdleTimeout: duration(doc.Spec.IdleTimeout),
		Size:        sizeOf(doc.Spec.Resources),
		Runtime:     doc.Spec.Placement.RuntimeClassName,
		Browser:     doc.Spec.Expose.Browser == nil || *doc.Spec.Expose.Browser,
	}, true
}

// isolationLabel, VM on a RuntimeClass, tells DeskuBe it starts a VM per pod.
const isolationLabel = Group + "/isolation"

// runtimeClass is what a RuntimeClass adds to each pod it runs.
type runtimeClass struct {
	overhead model.DesktopSize
	vm       bool
}

func decodeRuntime(u *unstructured.Unstructured) (runtimeClass, bool) {
	doc := decode[struct {
		Overhead struct {
			PodFixed corev1.ResourceList `json:"podFixed"`
		} `json:"overhead"`
	}](u)
	return runtimeClass{
		overhead: model.DesktopSize{
			CPU:    float64(doc.Overhead.PodFixed.Cpu().MilliValue()) / 1000,
			Memory: doc.Overhead.PodFixed.Memory().Value(),
		},
		vm: u.GetLabels()[isolationLabel] == "VM",
	}, true
}

// What DeskuBe's own containers request, as its manager sets them: the relay
// in every pod, the web bridge where doors play the desktop. In a VM each
// requests its memory limit.
const (
	relayMilliCPU, relayMemory, relayVMMemory    = 5, 16 << 20, 32 << 20
	bridgeMilliCPU, bridgeMemory, bridgeVMMemory = 50, 32 << 20, 128 << 20
)

// podSize is what the whole pod of a desktop of c asks on runtime rt.
func podSize(c model.DesktopClass, rt runtimeClass) model.DesktopSize {
	var out model.DesktopSize
	if c.Size != nil {
		out = *c.Size
	}
	milli, memory := relayMilliCPU, int64(relayMemory)
	if rt.vm {
		memory = relayVMMemory
	}
	if c.Browser {
		milli += bridgeMilliCPU
		if rt.vm {
			memory += bridgeVMMemory
		} else {
			memory += bridgeMemory
		}
	}
	out.CPU += float64(milli)/1000 + rt.overhead.CPU
	out.Memory += memory + rt.overhead.Memory
	return out
}

// sizeOf is what resources ask of a node, each its request else its limit,
// as the scheduler weighs a pod; nil when they ask nothing.
func sizeOf(res corev1.ResourceRequirements) *model.DesktopSize {
	pick := func(name corev1.ResourceName) (resource.Quantity, bool) {
		if q, ok := res.Requests[name]; ok {
			return q, true
		}
		q, ok := res.Limits[name]
		return q, ok
	}
	var s model.DesktopSize
	if q, ok := pick(corev1.ResourceCPU); ok {
		s.CPU = float64(q.MilliValue()) / 1000
	}
	if q, ok := pick(corev1.ResourceMemory); ok {
		s.Memory = q.Value()
	}
	s.GPU = extended(res.Limits, res.Requests)
	if s.CPU == 0 && s.Memory == 0 && s.GPU == nil {
		return nil
	}
	return &s
}

// extended is the device plugins' resources of lists, a later list winning
// a name, as DeskuBe tells them: a name with a domain outside kubernetes.io.
func extended(lists ...corev1.ResourceList) map[string]int64 {
	var out map[string]int64
	for _, list := range lists {
		for name, q := range list {
			n := string(name)
			if !strings.Contains(n, "/") || strings.Contains(n, corev1.ResourceDefaultNamespacePrefix) ||
				strings.HasPrefix(n, corev1.DefaultResourceRequestsPrefix) {
				continue
			}
			if out == nil {
				out = map[string]int64{}
			}
			out[n] = q.Value()
		}
	}
	return out
}

// poolDoc reads each count DeskuBe leaves out as 0.
type poolDoc struct {
	Spec struct {
		ClassName  string                  `json:"className"`
		Seats      int32                   `json:"seats"`
		Warm       int32                   `json:"warm"`
		Assignment model.DesktopAssignment `json:"assignment"`
		Closed     bool                    `json:"closed"`
		Subjects   []struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"subjects"`
		IdleTimeout  *metav1.Duration `json:"idleTimeout"`
		ReleaseAfter *metav1.Duration `json:"releaseAfter"`
	} `json:"spec"`
	Status struct {
		model.DesktopPoolCounts `json:",inline"`
		Conditions              []model.DesktopCondition `json:"conditions"`
	} `json:"status"`
}

func decodePool(u *unstructured.Unstructured) (model.DesktopPool, bool) {
	doc := decode[poolDoc](u)
	p := model.DesktopPool{
		Namespace:    u.GetNamespace(),
		Name:         u.GetName(),
		Class:        doc.Spec.ClassName,
		Seats:        doc.Spec.Seats,
		KeepWarm:     doc.Spec.Warm,
		Assignment:   doc.Spec.Assignment,
		Closed:       doc.Spec.Closed,
		IdleTimeout:  duration(doc.Spec.IdleTimeout),
		ReleaseAfter: duration(doc.Spec.ReleaseAfter),
		Counts:       doc.Status.DesktopPoolCounts,
		Conditions:   doc.Status.Conditions,
	}
	for _, sub := range doc.Spec.Subjects {
		p.Subjects = append(p.Subjects, model.DesktopSubject{Kind: sub.Kind, Name: sub.Name})
	}
	return p, true
}

// duration writes a set duration as Go prints it, so one written as 30m and
// one written as 1800s read the same. Unset is empty: 0s is a setting.
func duration(d *metav1.Duration) string {
	if d == nil {
		return ""
	}
	return d.Duration.String()
}

// instanceDoc names the fields the console shows. Not spec.pairing nor
// status.pairing: both carry a live pairing PIN. Not status.adminSecret.
type instanceDoc struct {
	Spec struct {
		ClassName   string                      `json:"className"`
		Image       string                      `json:"image"`
		Owner       string                      `json:"owner"`
		Running     *bool                       `json:"running"`
		IdleTimeout *metav1.Duration            `json:"idleTimeout"`
		Resources   corev1.ResourceRequirements `json:"resources"`
		Sandboxes   bool                        `json:"nestedSandboxes"`
		Placement   json.RawMessage             `json:"placement"`
	} `json:"spec"`
	Status struct {
		Phase        string               `json:"phase"`
		Address      string               `json:"address"`
		SessionState string               `json:"sessionState"`
		SessionSince string               `json:"sessionSince"`
		Stream       *model.DesktopStream `json:"stream"`
		GPU          corev1.ResourceList  `json:"gpu"`
		LastActive   string               `json:"lastActive"`
		Restart      string               `json:"restart"`
		IdleStopped  string               `json:"idleStopped"`
		UnmetNeeds   []string             `json:"unmetNeeds"`
		Conditions   []instanceCondition  `json:"conditions"`
		Links        []string             `json:"links"`
	} `json:"status"`
}

// instanceCondition is a condition and when its status last moved, which
// the console reads of Ready alone.
type instanceCondition struct {
	model.DesktopCondition `json:",inline"`
	LastTransitionTime     string `json:"lastTransitionTime"`
}

// sessionBusy is DeskuBe's sessionState while a client streams.
const sessionBusy = "busy"

func decodeInstance(u *unstructured.Unstructured) (model.Desktop, bool) {
	doc := decode[instanceDoc](u)
	asked := u.GetAnnotations()[RestartAnnotation]
	d := model.Desktop{
		Namespace:    u.GetNamespace(),
		Name:         u.GetName(),
		UID:          string(u.GetUID()),
		Class:        doc.Spec.ClassName,
		Image:        doc.Spec.Image,
		Owner:        doc.Spec.Owner,
		Running:      doc.Spec.Running == nil || *doc.Spec.Running,
		Phase:        doc.Status.Phase,
		Address:      doc.Status.Address,
		Session:      doc.Status.SessionState,
		Restarting:   asked != "" && asked != doc.Status.Restart && len(asked) <= maxRestartBytes,
		IdleStopped:  doc.Status.IdleStopped,
		IdleTimeout:  duration(doc.Spec.IdleTimeout),
		Size:         sizeOf(doc.Spec.Resources),
		GPU:          extended(doc.Status.GPU),
		SessionSince: doc.Status.SessionSince,
		Stream:       doc.Status.Stream,
		UnmetNeeds:   doc.Status.UnmetNeeds,
		Pool:         madeBy(u),
		Pooled:       PoolHeld(u),
		ClaimUID:     u.GetLabels()[claimUIDLabel],
		Links:        webLinks(doc.Status.Links),
		Sandboxes:    doc.Spec.Sandboxes,
		Placement:    canonical(doc.Spec.Placement),
	}
	var ready string
	for _, c := range doc.Status.Conditions {
		d.Conditions = append(d.Conditions, c.DesktopCondition)
		if c.Type == "Ready" && c.Status == "True" {
			ready = c.LastTransitionTime
		}
	}
	// DeskuBe rewrites lastActive about every 30s while a session runs:
	// read then, each rewrite would move every reader's frame.
	if d.Session != sessionBusy {
		d.LastActive = doc.Status.LastActive
		d.NoSessionYet = ready != "" && unusedSince(d.LastActive, ready)
	}
	return d, true
}

// unusedSince reports whether lastActive is unset or still dates the
// desktop getting Ready at ready: DeskuBe sets it in the pass that marks it
// Ready, at most a second later, unless a pool keeps it warm, and only a
// session moves it on.
func unusedSince(lastActive, ready string) bool {
	if lastActive == "" {
		return true
	}
	a, errA := time.Parse(time.RFC3339, lastActive)
	r, errR := time.Parse(time.RFC3339, ready)
	gap := a.Sub(r)
	return errA == nil && errR == nil && gap >= 0 && gap <= time.Second
}

// webLinks is those of links that are absolute http or https URLs, sorted,
// each once: the console renders each as an href, where one of another
// scheme (javascript:) would run in the console's origin, and keys its views
// by URL.
func webLinks(links []string) []string {
	var out []string
	for _, l := range links {
		if u, err := url.Parse(l); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			out = append(out, l)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// PoolLabels are what a pool reads its own desktops, and who holds each, by.
var PoolLabels = []string{Group + "/pool", Group + "/claim", claimUIDLabel}

// PoolReference reports whether r names a VdiPool of any version of the group.
func PoolReference(r metav1.OwnerReference) bool {
	return r.Kind == "VdiPool" && strings.HasPrefix(r.APIVersion, Group+"/")
}

// PoolHeld reports whether a pool holds desktop o, or did: a VdiPool owner
// reference, or a label a pool reads, which an orphaned desktop keeps.
// DeskuBe's vdiinstance-pool-fields policy lets only the pool's manager set
// either, so no repo could apply such a desktop.
func PoolHeld(o metav1.Object) bool {
	if slices.ContainsFunc(o.GetOwnerReferences(), PoolReference) {
		return true
	}
	return slices.ContainsFunc(PoolLabels, func(k string) bool {
		_, ok := o.GetLabels()[k]
		return ok
	})
}

// madeBy is the pool controlling a desktop, as DeskuBe's own admission policy
// tells one: not the pool label, which an orphaned desktop keeps.
func madeBy(u *unstructured.Unstructured) string {
	for _, o := range u.GetOwnerReferences() {
		if o.Kind == "VdiPool" && strings.HasPrefix(o.APIVersion, Group+"/") && o.Controller != nil && *o.Controller {
			return o.Name
		}
	}
	return ""
}

// claimDoc reads a claim on a pool, or on one desktop by name. Its lastUsed
// moves when the claim gets its desktop, starts or stops, never on a session's
// heartbeat.
type claimDoc struct {
	Spec struct {
		PoolName    string `json:"poolName"`
		DesktopName string `json:"desktopName"`
		User        string `json:"user"`
		Running     *bool  `json:"running"`
	} `json:"spec"`
	Status struct {
		Phase       string `json:"phase"`
		DesktopName string `json:"desktopName"`
		Position    int32  `json:"position"`
		Message     string `json:"message"`
		Reason      string `json:"reason"`
		LastUsed    string `json:"lastUsed"`
		ReleaseAt   string `json:"releaseAt"`
	} `json:"status"`
}

func decodeClaim(u *unstructured.Unstructured) (model.DesktopClaim, bool) {
	doc := decode[claimDoc](u)
	return model.DesktopClaim{
		Namespace: u.GetNamespace(),
		Name:      u.GetName(),
		UID:       string(u.GetUID()),
		User:      doc.Spec.User,
		Pool:      doc.Spec.PoolName,
		Desktop:   cmp.Or(doc.Status.DesktopName, doc.Spec.DesktopName),
		Running:   doc.Spec.Running == nil || *doc.Spec.Running,
		Phase:     doc.Status.Phase,
		Position:  doc.Status.Position,
		Message:   doc.Status.Message,
		Reason:    doc.Status.Reason,
		LastUsed:  doc.Status.LastUsed,
		Created:   timestamp(u.GetCreationTimestamp()),
		ReleaseAt: doc.Status.ReleaseAt,
	}, true
}

// timestamp is t as the apiserver writes one, empty when unset.
func timestamp(t metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
