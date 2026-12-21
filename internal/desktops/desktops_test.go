package desktops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/model"
)

const (
	pin         = "4821"
	adminSecret = "desk-admin-7f3a"
)

func obj(ns, name string, content map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: content}
	u.SetNamespace(ns)
	u.SetName(name)
	return u
}

// desktop is a running VdiInstance with a pairing under way and Sunshine's
// credentials named, as DeskuBe leaves one.
func desktop(ns, name string, status map[string]any) *unstructured.Unstructured {
	st := map[string]any{
		"phase": "Ready", "address": "10.0.0.5:47989", "sessionState": "busy",
		"adminSecret": adminSecret,
		"lastActive":  "2026-11-28T10:00:00Z",
		"pairing":     map[string]any{"pin": pin, "phase": "Pending"},
		"conditions":  []any{map[string]any{"type": "Ready", "status": "True", "reason": "Aggregate", "lastTransitionTime": "2026-11-28T09:00:00Z"}},
	}
	for k, v := range status {
		st[k] = v
	}
	return obj(ns, name, map[string]any{
		"spec": map[string]any{
			"className": "workstation", "owner": "alice", "running": true,
			"pairing": map[string]any{"pin": pin, "clientName": "moonlight"},
		},
		"status": st,
	})
}

func controlled(u *unstructured.Unstructured, apiVersion, kind, name string, controller bool) *unstructured.Unstructured {
	u.SetOwnerReferences(append(u.GetOwnerReferences(), metav1.OwnerReference{
		APIVersion: apiVersion, Kind: kind, Name: name, UID: types.UID("uid-" + name), Controller: &controller,
	}))
	return u
}

func pool(ns, name string, status map[string]any) *unstructured.Unstructured {
	content := map[string]any{"spec": map[string]any{"className": "workstation", "seats": int64(4), "warm": int64(1), "assignment": "Personal"}}
	if status != nil {
		content["status"] = status
	}
	return obj(ns, name, content)
}

func claim(ns, name string, spec, status map[string]any) *unstructured.Unstructured {
	return obj(ns, name, map[string]any{"spec": spec, "status": status})
}

func newSnapshot(t *testing.T) (*Snapshot, *eventbus.Bus) {
	t.Helper()
	bus := eventbus.New()
	s := New(nil, bus, func() bool { return true })
	s.started.Store(true)
	return s, bus
}

func mustAdd(t *testing.T, s cache.Store, o any) {
	t.Helper()
	if err := s.Add(o); err != nil {
		t.Fatal(err)
	}
}

// everything is a view that reads every kind in namespaces, and the classes.
func everything(namespaces ...string) map[Kind]bool {
	out := map[Kind]bool{{Resource: GVRClass.Resource}: true}
	for _, ns := range namespaces {
		for _, gvr := range Namespaced {
			out[Kind{ns, gvr.Resource}] = true
		}
	}
	return out
}

func TestThePINAndTheAdminSecretAreNeverHeld(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	held := fmt.Sprintf("%+v", s.instances.Rows)
	body, err := json.Marshal(s.Overview(everything("team-a"), nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{pin, adminSecret, "2026-11-28T10:00:00Z"} {
		if strings.Contains(held, leak) {
			t.Errorf("the projection holds %q: %s", leak, held)
		}
		if strings.Contains(string(body), leak) {
			t.Errorf("the overview carries %q: %s", leak, body)
		}
	}
	got := s.Overview(everything("team-a"), nil).Desktops
	if len(got) != 1 || got[0].Address != "10.0.0.5:47989" || got[0].Session != "busy" || !got[0].Running {
		t.Fatalf("desktops = %+v", got)
	}
}

// DeskuBe rewrites lastActive about every 30s while a session runs.
func TestASessionsHeartbeatPublishesNothing(t *testing.T) {
	s, bus := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	before, gen := bus.Version(eventbus.DesktopsChanged), s.Gen(Kind{"team-a", GVRInstance.Resource})
	beat := desktop("team-a", "alice", map[string]any{"lastActive": "2026-11-28T10:00:30Z"})
	beat.SetResourceVersion("2")
	if err := s.instances.Update(beat); err != nil {
		t.Fatal(err)
	}
	if bus.Version(eventbus.DesktopsChanged) != before || s.Gen(Kind{"team-a", GVRInstance.Resource}) != gen {
		t.Fatal("a heartbeat published")
	}
	if err := s.instances.Update(desktop("team-a", "alice", map[string]any{"sessionState": "free"})); err != nil {
		t.Fatal(err)
	}
	if bus.Version(eventbus.DesktopsChanged) == before {
		t.Fatal("a session ending did not publish")
	}
}

func TestMissingCountsReadAsZero(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.pools, pool("team-a", "fresh", nil))
	mustAdd(t, s.pools, pool("team-a", "busy", map[string]any{
		"held": int64(2), "warm": int64(1), "free": int64(1), "inSession": int64(1),
		"conditions": []any{map[string]any{"type": "Ready", "status": "True", "reason": "ClassFound"}},
	}))
	got := s.Overview(everything("team-a"), nil).Pools
	if len(got) != 2 || got[0].Name != "busy" || got[1].Name != "fresh" {
		t.Fatalf("pools = %+v", got)
	}
	busy, fresh := got[0], got[1]
	if busy.Counts.Held != 2 || busy.Counts.Warm != 1 || busy.Counts.Free != 1 || busy.Counts.InSession != 1 || busy.Counts.Waiting != 0 {
		t.Fatalf("counts = %+v", busy.Counts)
	}
	if len(busy.Conditions) != 1 || busy.Conditions[0].Reason != "ClassFound" {
		t.Fatalf("conditions = %+v", busy.Conditions)
	}
	if busy.KeepWarm != 1 || busy.Seats != 4 {
		t.Fatalf("pool = %+v", busy)
	}
	body, err := json.Marshal(fresh.Counts)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"held":0,"inSession":0,"ready":0,"stopped":0,"warm":0,"free":0,"waiting":0}`; string(body) != want {
		t.Fatalf("counts = %s, want %s", body, want)
	}
}

// A desktop is a pool's when the pool controls it, as DeskuBe's own policy
// reads it: an orphaned one keeps the pool's label and is the pool's no more.
func TestAPoolsDesktopsAreThoseItControls(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.pools, pool("team-a", "lab", nil))
	mustAdd(t, s.instances, controlled(desktop("team-a", "lab-alice", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", true))
	orphan := desktop("team-a", "lab-bob", nil)
	orphan.SetLabels(map[string]string{"vdi.desku.be/pool": "lab", "vdi.desku.be/claim": "bob"})
	mustAdd(t, s.instances, orphan)
	mustAdd(t, s.instances, controlled(desktop("team-a", "not-controller", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", false))
	mustAdd(t, s.instances, controlled(desktop("team-a", "other-group", nil), "other.example/v1", "VdiPool", "lab", true))
	mustAdd(t, s.instances, desktop("team-a", "solo", nil))

	got := s.Overview(everything("team-a"), nil)
	if len(got.Pools) != 1 || len(got.Pools[0].Desktops) != 1 || got.Pools[0].Desktops[0].Name != "lab-alice" || got.Pools[0].Desktops[0].Pool != "lab" {
		t.Fatalf("pools = %+v", got.Pools)
	}
	var alone []string
	for _, d := range got.Desktops {
		if d.Pool != "" {
			t.Errorf("%s reads as a pool's", d.Name)
		}
		alone = append(alone, d.Name)
	}
	if want := "lab-bob not-controller other-group solo"; strings.Join(alone, " ") != want {
		t.Fatalf("one by one = %v, want %s", alone, want)
	}
}

// Pooled reads a pool's hold from any label a pool sets, alone, as from an
// owner reference: a desktop its pool let go of keeps the labels and loses
// the controller, and still is no desktop a repo may declare.
func TestPooledReadsAPoolsLabelsAlone(t *testing.T) {
	s, _ := newSnapshot(t)
	for _, label := range []string{"vdi.desku.be/pool", "vdi.desku.be/claim", "vdi.desku.be/claim-uid"} {
		d := desktop("team-a", "orphan-"+strings.TrimPrefix(label, "vdi.desku.be/"), nil)
		d.SetLabels(map[string]string{label: "x"})
		mustAdd(t, s.instances, d)
	}
	mustAdd(t, s.instances, controlled(desktop("team-a", "owned", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", false))
	mustAdd(t, s.instances, controlled(desktop("team-a", "other-group", nil), "other.example/v1", "VdiPool", "lab", true))
	labelled := desktop("team-a", "other-label", nil)
	labelled.SetLabels(map[string]string{"app": "lab"})
	mustAdd(t, s.instances, labelled)
	mustAdd(t, s.instances, desktop("team-a", "solo", nil))

	pooled := map[string]bool{}
	for _, d := range s.Overview(everything("team-a"), nil).Desktops {
		if d.Pool != "" {
			t.Errorf("%s reads as controlled by pool %s", d.Name, d.Pool)
		}
		pooled[d.Name] = d.Pooled
	}
	want := map[string]bool{
		"orphan-pool": true, "orphan-claim": true, "orphan-claim-uid": true, "owned": true,
		"other-group": false, "other-label": false, "solo": false,
	}
	if fmt.Sprint(pooled) != fmt.Sprint(want) {
		t.Fatalf("pooled = %v, want %v", pooled, want)
	}
}

// Where the pool is not shown, its desktops are shown with the others.
func TestAPoolsDesktopNeverHidesWithItsPool(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.pools, pool("team-a", "lab", nil))
	mustAdd(t, s.instances, controlled(desktop("team-a", "lab-alice", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", true))
	got := s.Overview(map[Kind]bool{{"team-a", GVRInstance.Resource}: true}, nil)
	if len(got.Pools) != 0 || len(got.Desktops) != 1 || got.Desktops[0].Pool != "lab" {
		t.Fatalf("overview = %+v", got)
	}
}

func TestClaimsJoinTheirDesktopByName(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.pools, pool("team-a", "lab", nil))
	mustAdd(t, s.instances, controlled(desktop("team-a", "lab-alice", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", true))
	mustAdd(t, s.instances, desktop("team-a", "bench", nil))
	mustAdd(t, s.instances, desktop("team-a", "studio", nil))
	mustAdd(t, s.claims, claim("team-a", "alice", map[string]any{"poolName": "lab", "user": "alice"},
		map[string]any{"phase": "Bound", "desktopName": "lab-alice", "lastUsed": "2026-11-27T08:00:00Z"}))
	mustAdd(t, s.claims, claim("team-a", "carol", map[string]any{"poolName": "lab", "user": "carol"},
		map[string]any{"phase": "Waiting", "position": int64(1)}))
	mustAdd(t, s.claims, claim("team-a", "dave", map[string]any{"desktopName": "bench", "user": "dave", "running": false},
		map[string]any{"phase": "Waiting"}))
	mustAdd(t, s.claims, claim("team-a", "erin", map[string]any{"desktopName": "studio", "user": "erin"},
		map[string]any{"phase": "Bound", "desktopName": "studio"}))

	got := s.Overview(everything("team-a"), nil)
	if len(got.Claims) != 4 {
		t.Fatalf("claims = %+v", got.Claims)
	}
	alice, carol, dave, erin := got.Claims[0], got.Claims[1], got.Claims[2], got.Claims[3]
	if alice.Pool != "lab" || alice.Desktop != "lab-alice" || alice.LastUsed != "2026-11-27T08:00:00Z" || !alice.Running {
		t.Errorf("alice = %+v", alice)
	}
	if carol.Pool != "lab" || carol.Desktop != "" || carol.Position != 1 {
		t.Errorf("carol = %+v", carol)
	}
	if dave.Pool != "" || dave.Desktop != "bench" || dave.Running {
		t.Errorf("dave = %+v", dave)
	}
	if erin.Pool != "" || erin.Desktop != "studio" {
		t.Errorf("erin = %+v", erin)
	}
	if d := got.Pools[0].Desktops[0]; d.Claim != "alice" {
		t.Errorf("the pool's desktop names claim %q", d.Claim)
	}
	claims := map[string]string{}
	for _, d := range got.Desktops {
		claims[d.Name] = d.Claim
	}
	if claims["bench"] != "" || claims["studio"] != "erin" {
		t.Errorf("claims by desktop = %v, want only studio held, by erin", claims)
	}
}

// A desktop's claim is the one holding it: a stranger's claim naming it is
// refused, a waiting one holds nothing yet.
func TestOnlyABoundClaimIsTheDesktops(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "studio", nil))
	mustAdd(t, s.claims, claim("team-a", "mallory", map[string]any{"desktopName": "studio", "user": "mallory"},
		map[string]any{"phase": "Refused", "message": "studio is not yours"}))
	mustAdd(t, s.claims, claim("team-a", "aaron", map[string]any{"desktopName": "studio", "user": "aaron"},
		map[string]any{"phase": "Waiting"}))
	if got := s.Overview(everything("team-a"), nil).Desktops; len(got) != 1 || got[0].Claim != "" {
		t.Fatalf("a claim that holds nothing names the desktop: %+v", got)
	}
	mustAdd(t, s.claims, claim("team-a", "erin", map[string]any{"desktopName": "studio", "user": "erin"},
		map[string]any{"phase": "Bound", "desktopName": "studio"}))
	if got := s.Overview(everything("team-a"), nil).Desktops; got[0].Claim != "erin" {
		t.Fatalf("the desktop names claim %q, want erin", got[0].Claim)
	}
}

func TestClassesNeedTheirOwnRead(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.classes, obj("", "workstation", map[string]any{"spec": map[string]any{"image": "quay.io/deskube/desktop:1"}}))
	if got := s.Overview(map[Kind]bool{{"team-a", GVRPool.Resource}: true}, nil).Classes; len(got) != 0 {
		t.Fatalf("classes without their read = %+v", got)
	}
	got := s.Overview(everything(), nil).Classes
	if len(got) != 1 || got[0].Image != "quay.io/deskube/desktop:1" {
		t.Fatalf("classes = %+v", got)
	}
}

func TestANamespacesLevelMovesWithItsOwnObjectsOnly(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	mustAdd(t, s.instances, desktop("team-b", "bob", nil))
	mustAdd(t, s.pools, pool("team-a", "lab", nil))
	a, aPools := s.Gen(Kind{"team-a", GVRInstance.Resource}), s.Gen(Kind{"team-a", GVRPool.Resource})

	if err := s.instances.Update(desktop("team-b", "bob", map[string]any{"phase": "Stopping"})); err != nil {
		t.Fatal(err)
	}
	if s.Gen(Kind{"team-a", GVRInstance.Resource}) != a {
		t.Fatal("another namespace's desktop moved this one's level")
	}
	if err := s.instances.Update(desktop("team-a", "alice", map[string]any{"phase": "Stopping"})); err != nil {
		t.Fatal(err)
	}
	if s.Gen(Kind{"team-a", GVRInstance.Resource}) == a {
		t.Fatal("a desktop's move left its level")
	}
	if s.Gen(Kind{"team-a", GVRPool.Resource}) != aPools {
		t.Fatal("a desktop's move moved its namespace's pools")
	}
}

func TestUnlistedKindsAreSaidByNamespaceAndKind(t *testing.T) {
	s, _ := newSnapshot(t)
	got := s.Overview(map[Kind]bool{{"team-a", GVRInstance.Resource}: true, {"team-b", GVRPool.Resource}: true},
		[]Kind{{"team-b", GVRInstance.Resource}, {"team-a", GVRClaim.Resource}, {"team-a", GVRPool.Resource}})
	body, err := json.Marshal(got.Unlisted)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"namespace":"team-a","resource":"vdiclaims"},{"namespace":"team-a","resource":"vdipools"},{"namespace":"team-b","resource":"vdiinstances"}]`; string(body) != want {
		t.Fatalf("unlisted = %s, want %s", body, want)
	}
	if got := s.Overview(everything("team-a"), nil).Unlisted; got == nil {
		t.Fatal("unlisted answered null, want an empty list")
	}
}

// A caller who may list no kind is told what a cluster without DeskuBe says,
// even of a pull not synced and stale.
func TestACallerReadingNoKindIsToldNothing(t *testing.T) {
	s, _ := newSnapshot(t)
	off := New(nil, nil, func() bool { return false }).Overview(everything("team-a"), nil)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	s.healthy[0].Store(false)
	if got := s.Overview(everything("team-a"), nil); got.Synced || len(got.Stale) == 0 || len(got.Desktops) != 1 {
		t.Fatalf("a reader reads %+v", got)
	}
	got, err := json.Marshal(s.Overview(map[Kind]bool{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(off)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("a caller reading no kind reads %s, a cluster without DeskuBe %s", got, want)
	}
}

type fakeSource struct {
	serves func(schema.GroupVersionResource) (bool, error)
	mu     sync.Mutex
	starts map[string]int
	ended  map[string]int
	lists  map[string][]unstructured.Unstructured
}

func newSource(serves func(schema.GroupVersionResource) (bool, error)) *fakeSource {
	return &fakeSource{serves: serves, starts: map[string]int{}, ended: map[string]int{}, lists: map[string][]unstructured.Unstructured{}}
}

func (f *fakeSource) ServesAPIResource(gvr schema.GroupVersionResource) (bool, error) {
	return f.serves(gvr)
}

func (f *fakeSource) Can(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}

func (f *fakeSource) DynamicListWatch(gvr schema.GroupVersionResource) *cache.ListWatch {
	return &cache.ListWatch{
		ListWithContextFunc: func(context.Context, metav1.ListOptions) (runtime.Object, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return &unstructured.UnstructuredList{Object: map[string]any{"apiVersion": "v1", "kind": "List"}, Items: f.lists[gvr.Resource]}, nil
		},
		WatchFuncWithContext: func(ctx context.Context, _ metav1.ListOptions) (watch.Interface, error) {
			f.mu.Lock()
			f.starts[gvr.Resource]++
			f.mu.Unlock()
			w := watch.NewFake()
			go func() {
				<-ctx.Done()
				f.mu.Lock()
				f.ended[gvr.Resource]++
				f.mu.Unlock()
				w.Stop()
			}()
			return w, nil
		},
	}
}

func (f *fakeSource) watching(n int) func() bool {
	return func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.starts) == n
	}
}

func (f *fakeSource) stopped(n int) func() bool {
	return func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.ended) == n
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func fastPace(t *testing.T) {
	saved := pace
	pace = time.Millisecond
	t.Cleanup(func() { pace = saved })
}

func TestTheModuleGoingOffStopsTheWatchesAndForgets(t *testing.T) {
	fastPace(t)
	src := newSource(func(schema.GroupVersionResource) (bool, error) { return true, nil })
	src.lists[GVRInstance.Resource] = []unstructured.Unstructured{*desktop("team-a", "alice", nil)}
	var on atomic.Bool
	on.Store(true)
	s := New(src, eventbus.New(), on.Load)
	s.Run(t.Context())
	eventually(t, "every watch started", src.watching(5))
	eventually(t, "synced", func() bool { return s.Overview(everything("team-a"), nil).Synced })
	if len(s.Overview(everything("team-a"), nil).Desktops) != 1 {
		t.Fatal("the desktop never landed")
	}

	on.Store(false)
	eventually(t, "every watch ended", src.stopped(5))
	eventually(t, "not started", func() bool { return !s.Started() })
	got := s.Overview(everything("team-a"), nil)
	if got.Synced || len(got.Desktops) != 0 {
		t.Fatalf("a stopped module still reads %+v", got)
	}
}

// A DeskuBe release without claims must not hold the pull back.
func TestSyncedWaitsForTheServedKindsOnly(t *testing.T) {
	fastPace(t)
	src := newSource(func(gvr schema.GroupVersionResource) (bool, error) { return gvr != GVRClaim, nil })
	s := New(src, eventbus.New(), func() bool { return true })
	s.Run(t.Context())
	eventually(t, "the served kinds watched", src.watching(4))
	eventually(t, "synced", func() bool { return s.Overview(everything("team-a"), nil).Synced })
	if got := s.Overview(everything("team-a"), nil); got.Stale != nil {
		t.Fatalf("an absent kind reads as stale: %q", got.Stale)
	}
}

// A failed discovery read is unknown, not absent: the pull stays unsynced
// until the kind answers.
func TestADiscoveryErrorKeepsThePullUnsynced(t *testing.T) {
	fastPace(t)
	var down atomic.Bool
	down.Store(true)
	src := newSource(func(gvr schema.GroupVersionResource) (bool, error) {
		if gvr != GVRClaim {
			return true, nil
		}
		if down.Load() {
			return false, errors.New("discovery unavailable")
		}
		return false, nil
	})
	bus := eventbus.New()
	s := New(src, bus, func() bool { return true })
	s.Run(t.Context())
	eventually(t, "the served kinds watched", src.watching(4))
	eventually(t, "the served kinds listed", func() bool {
		return s.classes.Synced() && s.pools.Synced() && s.instances.Synced()
	})
	if s.Overview(everything("team-a"), nil).Synced {
		t.Fatal("a kind discovery could not read reads as absent")
	}

	down.Store(false)
	before := bus.Version(eventbus.DesktopsChanged)
	claims := slices.IndexFunc(s.kinds(), func(k watched) bool { return k.gvr == GVRClaim })
	// The probe the next discovery tick makes.
	s.probe(claims)(GVRClaim)
	if !s.Overview(everything("team-a"), nil).Synced {
		t.Fatal("a kind discovery says is absent still holds the pull back")
	}
	if bus.Version(eventbus.DesktopsChanged) == before {
		t.Fatal("the answer published nothing")
	}
}

// A write a stopped module's reflector lands after clear is no row of a
// module that is off.
func TestAStoppedModuleShowsNothing(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	s.clear()
	mustAdd(t, s.instances, desktop("team-a", "bob", nil))
	got := s.Overview(everything("team-a"), []Kind{{"team-a", GVRPool.Resource}})
	if got.Synced || len(got.Desktops) != 0 || len(got.Unlisted) != 0 {
		t.Fatalf("a stopped module reads %+v", got)
	}
}

// A caller who lists elsewhere is told what it may not list here, though it
// reads nothing here.
func TestACallerListingElsewhereIsToldItsRightsHere(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	got := s.Overview(map[Kind]bool{}, []Kind{{"team-a", GVRPool.Resource}, {"team-a", GVRInstance.Resource}})
	if len(got.Unlisted) != 2 || len(got.Desktops) != 0 {
		t.Fatalf("overview = %+v", got)
	}
}

func TestAPoolsSpecIsRead(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.pools, obj("team-a", "lab", map[string]any{"spec": map[string]any{
		"className": "workstation", "seats": int64(4), "assignment": "Shared",
		"subjects": []any{
			map[string]any{"kind": "Group", "name": "students", "apiGroup": "rbac.authorization.k8s.io"},
			map[string]any{"kind": "User", "name": "alice"},
		},
		"idleTimeout":  "30m",
		"releaseAfter": "0s",
	}}))
	mustAdd(t, s.pools, pool("team-a", "plain", nil))
	got := s.Overview(everything("team-a"), nil).Pools
	if len(got) != 2 {
		t.Fatalf("pools = %+v", got)
	}
	lab, plain := got[0], got[1]
	body, err := json.Marshal(struct {
		Assignment   model.DesktopAssignment `json:"assignment"`
		Subjects     any                     `json:"subjects"`
		IdleTimeout  string                  `json:"idleTimeout"`
		ReleaseAfter string                  `json:"releaseAfter"`
	}{lab.Assignment, lab.Subjects, lab.IdleTimeout, lab.ReleaseAfter})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"assignment":"Shared","subjects":[{"kind":"Group","name":"students"},{"kind":"User","name":"alice"}],"idleTimeout":"30m0s","releaseAfter":"0s"}`
	if string(body) != want {
		t.Fatalf("lab = %s, want %s", body, want)
	}
	if plain.Subjects != nil || plain.IdleTimeout != "" || plain.ReleaseAfter != "" || plain.Assignment != "Personal" {
		t.Fatalf("an unset spec reads %+v", plain)
	}
}

// An act addresses one desktop and its holder as Overview pairs them: the
// first-named Bound claim, never one waiting.
func TestOneDesktopComesWithItsHolder(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, controlled(desktop("team-a", "lab-1", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", true))
	mustAdd(t, s.claims, claim("team-a", "zed", map[string]any{"poolName": "lab", "user": "zed"},
		map[string]any{"phase": "Bound", "desktopName": "lab-1"}))
	mustAdd(t, s.claims, claim("team-a", "alice", map[string]any{"poolName": "lab", "user": "alice"},
		map[string]any{"phase": "Bound", "desktopName": "lab-1"}))
	mustAdd(t, s.claims, claim("team-a", "aaron", map[string]any{"poolName": "lab", "user": "aaron"},
		map[string]any{"phase": "Waiting"}))
	mustAdd(t, s.claims, claim("team-b", "bob", map[string]any{"poolName": "lab", "user": "bob"},
		map[string]any{"phase": "Bound", "desktopName": "lab-1"}))
	d, holder, ok := s.Desktop("team-a", "lab-1")
	if !ok || d.Pool != "lab" || d.Claim != "alice" || holder.User != "alice" || holder.Pool != "lab" {
		t.Fatalf("desktop = %+v held by %+v (%v)", d, holder, ok)
	}
	if over := s.Overview(everything("team-a"), nil); len(over.Desktops) != 1 || over.Desktops[0].Claim != d.Claim {
		t.Fatalf("Overview pairs %+v, Desktop %q", over.Desktops, d.Claim)
	}
	if _, _, ok := s.Desktop("team-b", "lab-1"); ok {
		t.Fatal("a desktop of another namespace was found")
	}
	s.started.Store(false)
	if _, _, ok := s.Desktop("team-a", "lab-1"); ok {
		t.Fatal("a stopped module found a desktop")
	}
}

// What tells a claim from a later one under its name rides along: the
// claim's UID, and the one its desktop is held for, never sent.
func TestAClaimAndItsDesktopCarryTheClaimsUID(t *testing.T) {
	s, _ := newSnapshot(t)
	d := controlled(desktop("team-a", "lab-1", nil), "vdi.desku.be/v1alpha1", "VdiPool", "lab", true)
	d.SetLabels(map[string]string{"vdi.desku.be/claim-uid": "uid-alice"})
	mustAdd(t, s.instances, d)
	c := claim("team-a", "alice", map[string]any{"poolName": "lab", "user": "alice"},
		map[string]any{"phase": "Bound", "desktopName": "lab-1"})
	c.SetUID("uid-alice")
	mustAdd(t, s.claims, c)
	got, holder, ok := s.Desktop("team-a", "lab-1")
	if !ok || got.ClaimUID != "uid-alice" || holder.UID != "uid-alice" {
		t.Fatalf("desktop = %+v held by %+v", got, holder)
	}
	b, err := json.Marshal(s.Overview(everything("team-a"), nil))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "uid-alice") != 1 || !strings.Contains(string(b), `"uid":"uid-alice"`) {
		t.Fatalf("the pull shows %s, want the claim's UID once, on the claim", b)
	}
	// Read alone, the desktop names no claim.
	if alone, ok := s.Instance("team-a", "lab-1"); !ok || alone.Claim != "" || alone.Pool != "lab" {
		t.Fatalf("instance = %+v (%v)", alone, ok)
	}
	if _, ok := s.Instance("team-b", "lab-1"); ok {
		t.Fatal("a desktop of another namespace was found")
	}
}

// A desktop waiting for its class is told apart from one not ready for
// another reason.
func TestAMissingClassIsToldApart(t *testing.T) {
	missing := model.Desktop{Conditions: []model.DesktopCondition{{Type: "Ready", Status: "False", Reason: "ClassNotFound"}}}
	other := model.Desktop{Conditions: []model.DesktopCondition{{Type: "Ready", Status: "False", Reason: "PodNotReady"}}}
	if !ClassMissing(missing) || ClassMissing(other) || ClassMissing(model.Desktop{}) {
		t.Fatal("ClassMissing reads another condition as a missing class")
	}
}

// An act trusts what it reads of a kind only while that kind is synced and
// watched; a kind it does not read holds it back never.
func TestAnActsReadIsFreshOnlyWhileItsKindsAreWatched(t *testing.T) {
	s, _ := newSnapshot(t)
	if s.Fresh(GVRInstance) {
		t.Fatal("fresh before any list landed")
	}
	for _, tb := range []cache.Store{s.instances, s.claims} {
		if err := tb.Replace(nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Fresh(GVRInstance, GVRClaim) {
		t.Fatal("not fresh once both kinds synced")
	}
	s.healthy[3].Store(false)
	if s.Fresh(GVRInstance, GVRClaim) {
		t.Fatal("fresh while the claims watch is down")
	}
	if !s.Fresh(GVRInstance) {
		t.Fatal("the claims watch holds back what reads the desktops alone")
	}
	s.healthy[3].Store(true)
	s.healthy[2].Store(false)
	if s.Fresh(GVRInstance) || s.Fresh(GVRInstance, GVRClaim) {
		t.Fatal("fresh while the desktops watch is down")
	}
}

// Each kind whose watch is down is named, of those the caller reads alone.
func TestStaleNamesEachKindDown(t *testing.T) {
	s, _ := newSnapshot(t)
	s.healthy[1].Store(false)
	s.healthy[3].Store(false)
	if got := s.Overview(everything("team-a"), nil).Stale; !slices.Equal(got, []string{"vdipools", "vdiclaims"}) {
		t.Fatalf("stale = %q, want the pools and the claims", got)
	}
	desktopsOnly := map[Kind]bool{{"team-a", GVRInstance.Resource}: true}
	if got := s.Overview(desktopsOnly, nil).Stale; got != nil {
		t.Fatalf("a desktops reader is told %q", got)
	}
}

// A restart asked for shows until DeskuBe rolled that very value out; one
// DeskuBe never rolls out, longer than 64 bytes, shows none.
func TestARestartShowsUntilRolledOut(t *testing.T) {
	for _, c := range []struct {
		name          string
		asked, rolled string
		want          bool
	}{
		{"none asked", "", "", false},
		{"asked", "2026-11-28T10:00:00Z", "", true},
		{"rolled out", "2026-11-28T10:00:00Z", "2026-11-28T10:00:00Z", false},
		{"asked again", "2026-11-28T11:00:00Z", "2026-11-28T10:00:00Z", true},
		{"too long to roll out", strings.Repeat("x", 65), "", false},
		{"as long as rolls out", strings.Repeat("x", 64), "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newSnapshot(t)
			d := desktop("team-a", "alice", map[string]any{"restart": c.rolled})
			d.SetUID("uid-alice-desk")
			if c.asked != "" {
				d.SetAnnotations(map[string]string{RestartAnnotation: c.asked})
			}
			mustAdd(t, s.instances, d)
			got, _, _ := s.Desktop("team-a", "alice")
			if got.Restarting != c.want || got.UID != "uid-alice-desk" {
				t.Fatalf("desktop = %+v, want restarting %v", got, c.want)
			}
		})
	}
}

func TestOnlyAPhaseShowingAPodRestarts(t *testing.T) {
	for phase, want := range map[string]bool{
		"Ready": true, "Starting": true,
		"Provisioning": false, "Stopping": false, "Stopped": false, "Failed": false, "": false,
	} {
		if HasPod(phase) != want {
			t.Errorf("HasPod(%q) = %v", phase, !want)
		}
	}
}

// DeskuBe's stop of a desktop made one by one, on top of what git declares,
// reaches the pull, and so does its end; its time alone, never another field.
func TestAnIdleStopIsRead(t *testing.T) {
	s, bus := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "alice", nil))
	before := bus.Version(eventbus.DesktopsChanged)
	if err := s.instances.Update(desktop("team-a", "alice", map[string]any{"idleStopped": "2026-11-28T11:00:00Z", "phase": "Stopped"})); err != nil {
		t.Fatal(err)
	}
	if bus.Version(eventbus.DesktopsChanged) == before {
		t.Fatal("an idle stop did not publish")
	}
	got := s.Overview(everything("team-a"), nil).Desktops
	if len(got) != 1 || got[0].IdleStopped != "2026-11-28T11:00:00Z" || !got[0].Running {
		t.Fatalf("desktops = %+v, want the stop beside what git declares", got)
	}
	if err := s.instances.Update(desktop("team-a", "alice", nil)); err != nil {
		t.Fatal(err)
	}
	if got := s.Overview(everything("team-a"), nil).Desktops; got[0].IdleStopped != "" {
		t.Fatalf("an ended stop still shows: %+v", got[0])
	}
}

// A desktop made one by one is held by its owner's claim on it alone, as
// DeskuBe binds it; a pool's by a claim of its pool.
func TestHoldsIsHowDeskuBeBinds(t *testing.T) {
	solo := model.Desktop{Namespace: "team-a", Name: "solo", Owner: "alice"}
	pooled := model.Desktop{Namespace: "team-a", Name: "lab-1", Owner: "bob", Pool: "lab", Pooled: true}
	kept := model.Desktop{Namespace: "team-a", Name: "kept", Owner: "carl", Pooled: true}
	bound := func(user, pool, desktop string) model.DesktopClaim {
		return model.DesktopClaim{Namespace: "team-a", Name: user, User: user, Pool: pool, Desktop: desktop, Phase: "Bound"}
	}
	for _, c := range []struct {
		name  string
		d     model.Desktop
		claim model.DesktopClaim
		want  bool
	}{
		{"the owner's claim on it", solo, bound("alice", "", "solo"), true},
		{"another's claim on it", solo, bound("bob", "", "solo"), false},
		{"a pool's claim naming it", solo, bound("alice", "lab", "solo"), false},
		{"the owner's claim on another", solo, bound("alice", "", "other"), false},
		{"in another namespace", solo, model.DesktopClaim{Namespace: "team-b", Name: "alice", User: "alice", Desktop: "solo", Phase: "Bound"}, false},
		{"waiting", solo, model.DesktopClaim{Namespace: "team-a", Name: "alice", User: "alice", Desktop: "solo", Phase: "Waiting"}, false},
		{"no owner to claim it", model.Desktop{Namespace: "team-a", Name: "solo"}, bound("", "", "solo"), false},
		{"a claim of its pool", pooled, bound("bob", "lab", "lab-1"), true},
		{"a claim of another pool", pooled, bound("bob", "eng", "lab-1"), false},
		{"one its pool let go of", kept, bound("carl", "", "kept"), false},
	} {
		if got := Holds(c.d, c.claim); got != c.want {
			t.Errorf("%s: Holds = %v, want %v", c.name, got, c.want)
		}
	}
}

// A desktop's links are where a browser opens it, as DeskuBe writes them,
// sorted and each once, as the console keys them; one no browser opens as a
// web page is dropped, never rendered as a link.
func TestInstanceLinksAreWebURLsAlone(t *testing.T) {
	s, _ := newSnapshot(t)
	mustAdd(t, s.instances, desktop("team-a", "brave", map[string]any{"links": []any{
		"https://deskube.apps.example/desktops/team-a/brave",
		"javascript:alert(1)",
		"http://door.lan/desktops/team-a/brave",
		"/desktops/team-a/brave",
		"https://deskube.apps.example/desktops/team-a/brave",
	}}))
	got := s.Overview(everything("team-a"), nil).Desktops
	want := []string{"http://door.lan/desktops/team-a/brave", "https://deskube.apps.example/desktops/team-a/brave"}
	if len(got) != 1 || !slices.Equal(got[0].Links, want) {
		t.Fatalf("desktops = %+v, want links %v", got, want)
	}
}

// What a dashboard reads of a desktop, its class and its claims: the
// session's start and stream, the GPU its pod requests, and what it asks of
// a node; lastActive once no session runs.
func TestADashboardsStatusIsRead(t *testing.T) {
	s, _ := newSnapshot(t)
	d := desktop("team-a", "brave", map[string]any{
		"sessionSince": "2026-11-28T09:50:00Z",
		"stream":       map[string]any{"encoder": "h264_nvenc", "gpu": true, "bitrate": int64(7000000), "width": int64(1920), "height": int64(1080), "fps": int64(60)},
		"gpu":          map[string]any{"nvidia.com/gpu": "1"},
		"unmetNeeds":   []any{"nestedSandboxes"},
	})
	spec := d.Object["spec"].(map[string]any)
	spec["idleTimeout"] = "1h"
	spec["resources"] = map[string]any{"requests": map[string]any{"cpu": "500m", "memory": "8Gi"}, "limits": map[string]any{"cpu": "4"}}
	mustAdd(t, s.instances, d)
	mustAdd(t, s.classes, obj("", "gpu", map[string]any{"spec": map[string]any{
		"image": "quay.io/desk:1", "idleTimeout": "30m",
		"resources": map[string]any{"limits": map[string]any{"cpu": "2", "memory": "4Gi", "nvidia.com/gpu": "1", "kubernetes.io/other": "1"}},
	}}))
	mustAdd(t, s.claims, obj("team-a", "carol", map[string]any{
		"metadata": map[string]any{"name": "carol", "namespace": "team-a", "creationTimestamp": "2026-11-28T08:00:00Z"},
		"spec":     map[string]any{"poolName": "lab", "user": "carol"},
		"status":   map[string]any{"phase": "Waiting", "position": int64(1), "releaseAt": "2026-12-01T00:00:00Z", "reason": "QuotaExceeded"},
	}))
	o := s.Overview(everything("team-a"), nil)
	got := o.Desktops[0]
	want := model.DesktopStream{Encoder: "h264_nvenc", GPU: true, Bitrate: 7000000, Width: 1920, Height: 1080, FPS: 60}
	if got.SessionSince != "2026-11-28T09:50:00Z" || got.Stream == nil || *got.Stream != want || got.GPU["nvidia.com/gpu"] != 1 ||
		!slices.Equal(got.UnmetNeeds, []string{"nestedSandboxes"}) || got.IdleTimeout != "1h0m0s" || got.LastActive != "" {
		t.Fatalf("desktop = %+v", got)
	}
	if got.Size == nil || got.Size.CPU != 0.5 || got.Size.Memory != 8<<30 || got.Size.GPU != nil {
		t.Fatalf("size = %+v, want each request, else its limit", got.Size)
	}
	c := o.Classes[0]
	if c.IdleTimeout != "30m0s" || c.Size == nil || c.Size.CPU != 2 || c.Size.Memory != 4<<30 || len(c.Size.GPU) != 1 || c.Size.GPU["nvidia.com/gpu"] != 1 {
		t.Fatalf("class = %+v %+v", c, c.Size)
	}
	if cl := o.Claims[0]; cl.Created != "2026-11-28T08:00:00Z" || cl.ReleaseAt != "2026-12-01T00:00:00Z" || cl.Position != 1 || cl.Reason != "QuotaExceeded" {
		t.Fatalf("claim = %+v", cl)
	}
	if err := s.instances.Update(desktop("team-a", "brave", map[string]any{"sessionState": "free"})); err != nil {
		t.Fatal(err)
	}
	if got := s.Overview(everything("team-a"), nil).Desktops[0]; got.LastActive != "2026-11-28T10:00:00Z" || got.Stream != nil {
		t.Fatalf("a free desktop = %+v, want its last session and no stream", got)
	}
}

// A desktop no session used since it got Ready says so: DeskuBe dates its
// lastActive to that, which is no use of it. A session's lastActive, or one
// before the latest Ready, is a use.
func TestNoSessionYetIsALastActiveStillAtReady(t *testing.T) {
	ready := func(at string) []any {
		return []any{map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": at}}
	}
	for _, c := range []struct {
		name   string
		status map[string]any
		want   bool
	}{
		{"dated to its Ready", map[string]any{"sessionState": "free", "lastActive": "2026-11-30T16:16:46Z", "conditions": ready("2026-11-30T16:16:46Z")}, true},
		{"a second after its Ready", map[string]any{"sessionState": "free", "lastActive": "2026-11-30T16:16:47Z", "conditions": ready("2026-11-30T16:16:46Z")}, true},
		{"kept warm, no lastActive", map[string]any{"sessionState": "free", "lastActive": nil, "conditions": ready("2026-11-30T16:17:11Z")}, true},
		{"a session since", map[string]any{"sessionState": "free", "lastActive": "2026-11-30T16:40:00Z", "conditions": ready("2026-11-30T16:16:46Z")}, false},
		{"a use before its latest Ready", map[string]any{"sessionState": "free", "lastActive": "2026-11-30T14:40:44Z", "conditions": ready("2026-11-30T14:41:52Z")}, false},
		{"in session", map[string]any{"sessionState": "busy", "lastActive": "2026-11-30T16:16:46Z", "conditions": ready("2026-11-30T16:16:46Z")}, false},
		{"not Ready", map[string]any{"sessionState": "free", "lastActive": nil, "conditions": []any{map[string]any{"type": "Ready", "status": "False"}}}, false},
		{"a time it cannot read", map[string]any{"sessionState": "free", "lastActive": "yesterday", "conditions": ready("2026-11-30T16:16:46Z")}, false},
	} {
		s, _ := newSnapshot(t)
		mustAdd(t, s.instances, desktop("team-a", "qa-desk2", c.status))
		got := s.Overview(everything("team-a"), nil).Desktops[0]
		if got.NoSessionYet != c.want {
			t.Errorf("%s: NoSessionYet = %v, want %v", c.name, got.NoSessionYet, c.want)
		}
		if len(got.Conditions) != 1 || got.Conditions[0].Type != "Ready" {
			t.Errorf("%s: conditions = %+v", c.name, got.Conditions)
		}
	}
}

// The class names, and what a desktop runs with of its class, are told only
// once their kind has synced: nil and unknown before. A desktop's own
// placement reads as canonical JSON, so DeskuBe's equal ones compare equal.
func TestClassReadsWaitForTheirKind(t *testing.T) {
	s, _ := newSnapshot(t)
	if s.ClassNames() != nil {
		t.Fatal("class names told before the classes synced")
	}
	if _, _, _, _, known := s.LiveClass(GVRInstance, "team-a", "alice"); known {
		t.Fatal("a desktop's class told before the desktops synced")
	}
	for _, tb := range []cache.Store{s.classes, s.instances} {
		if err := tb.Replace(nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	mustAdd(t, s.classes, obj("", "workstation", map[string]any{"spec": map[string]any{"image": "quay.io/deskube/desktop:1"}}))
	if got := s.ClassNames(); !slices.Equal(got, []string{"workstation"}) {
		t.Fatalf("class names = %v", got)
	}
	d := desktop("team-a", "alice", nil)
	spec := d.Object["spec"].(map[string]any)
	spec["nestedSandboxes"] = true
	spec["placement"] = map[string]any{"priorityClassName": "low", "nodeSelector": map[string]any{"gpu": "yes"}}
	mustAdd(t, s.instances, d)
	class, sandboxes, placement, runs, known := s.LiveClass(GVRInstance, "team-a", "alice")
	if !known || !runs || class != spec["className"] || !sandboxes || placement != `{"nodeSelector":{"gpu":"yes"},"priorityClassName":"low"}` {
		t.Errorf("alice runs %q %v %q (runs %v, known %v)", class, sandboxes, placement, runs, known)
	}
	if _, _, _, runs, known := s.LiveClass(GVRInstance, "team-a", "ghost"); runs || !known {
		t.Errorf("a desktop that does not run: runs %v, known %v", runs, known)
	}
}

// A quota and the scheduler count the whole pod: DeskuBe's own containers and
// the runtime's overhead beside the class's size.
func TestAClassSaysWhatItsWholePodAsks(t *testing.T) {
	s, bus := newSnapshot(t)
	class := func(name string, spec map[string]any) *unstructured.Unstructured {
		spec["image"] = "desk:1"
		return obj("", name, map[string]any{"spec": spec})
	}
	sized := map[string]any{"requests": map[string]any{"cpu": "2", "memory": "8Gi"}, "limits": map[string]any{"nvidia.com/gpu": "1"}}
	mustAdd(t, s.classes, class("plain", map[string]any{"resources": sized}))
	mustAdd(t, s.classes, class("vm", map[string]any{"resources": sized, "placement": map[string]any{"runtimeClassName": "kata"}}))
	mustAdd(t, s.classes, class("native", map[string]any{"expose": map[string]any{"browser": false}}))
	pods := func() map[string]model.DesktopSize {
		out := map[string]model.DesktopSize{}
		for _, c := range s.Overview(everything(), nil).Classes {
			out[c.Name] = c.Pod
		}
		return out
	}
	const mi = int64(1) << 20
	gpu := map[string]int64{"nvidia.com/gpu": 1}
	check := func(name string, got, want model.DesktopSize) {
		t.Helper()
		if math.Abs(got.CPU-want.CPU) > 1e-9 || got.Memory != want.Memory || !maps.Equal(got.GPU, want.GPU) {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	got := pods()
	check("plain", got["plain"], model.DesktopSize{CPU: 2.055, Memory: 8240 * mi, GPU: gpu})
	check("native", got["native"], model.DesktopSize{CPU: 0.005, Memory: 16 * mi})
	check("vm, its runtime unread", got["vm"], got["plain"])

	at := Kind{Resource: GVRClass.Resource}
	gen, before := s.Gen(at), bus.Version(eventbus.DesktopsChanged)
	kata := obj("", "kata", map[string]any{"handler": "kata", "overhead": map[string]any{"podFixed": map[string]any{"cpu": "250m", "memory": "320Mi"}}})
	kata.SetLabels(map[string]string{isolationLabel: "VM"})
	mustAdd(t, s.runtimes, kata)
	got = pods()
	check("vm", got["vm"], model.DesktopSize{CPU: 2.305, Memory: (8192 + 160 + 320) * mi, GPU: gpu})
	check("plain beside it", got["plain"], model.DesktopSize{CPU: 2.055, Memory: 8240 * mi, GPU: gpu})
	if s.Gen(at) == gen || bus.Version(eventbus.DesktopsChanged) == before {
		t.Error("a RuntimeClass moving told no reader of the classes")
	}
}
