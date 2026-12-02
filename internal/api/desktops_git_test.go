package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/epheo/dotvirt/internal/argo"
	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/stream"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

const applications = "/apis/argoproj.io/v1alpha1/applications"

// deskRes is one desktop object an Application reports: its live sync and
// health, and the apply error its last sync left.
type deskRes struct{ kind, ns, name, sync, health, message string }

// deskApp is the Application reporting res, at resourceVersion rv.
func deskApp(rv string, res ...deskRes) map[string]any {
	live, results := []any{}, []any{}
	for _, r := range res {
		live = append(live, map[string]any{"group": desktops.Group, "kind": r.kind, "namespace": r.ns, "name": r.name,
			"status": r.sync, "health": map[string]any{"status": r.health}})
		if r.message != "" {
			results = append(results, map[string]any{"group": desktops.Group, "kind": r.kind, "namespace": r.ns, "name": r.name,
				"status": "SyncFailed", "message": r.message})
		}
	}
	return map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
		"metadata": map[string]any{"name": "dotvirt-desktops", "namespace": "openshift-gitops", "resourceVersion": rv},
		"spec":     map[string]any{"source": map[string]any{"repoURL": "https://forge/team-a.git"}},
		"status": map[string]any{"resources": live,
			"operationState": map[string]any{"phase": "Failed", "syncResult": map[string]any{"resources": results}}},
	}
}

// What Argo CD reports at first: team-a-dev's pool synced, its desktop refused
// with a reason, team-b-dev's pool missing, the class refused, and a pool's
// desktop it applies anyway.
var deskDrift = []deskRes{
	{"VdiPool", "team-a-dev", "lab", "Synced", "Healthy", ""},
	{"VdiInstance", "team-a-dev", "solo", "OutOfSync", "Degraded", "owner bob may not be set by the sync account"},
	{"VdiInstance", "team-a-dev", "lab-1", "Synced", "Healthy", ""},
	{"VdiPool", "team-b-dev", "lab", "OutOfSync", "Missing", ""},
	{"VdiClass", "", "workstation", "OutOfSync", "Healthy", "image quay.io/deskube/desktop:1 not allowed"},
}

// deskDeclared is what git declares: the pools, team-a-dev's solo, the
// class, and lab-1 by a file DeskuBe would refuse to apply.
func deskDeclared() map[model.ObjectRef]string {
	return map[model.ObjectRef]string{
		{Kind: "VdiPool", Namespace: "team-a-dev", Name: "lab"}:       "team-a-dev/desktop-pools/lab.yaml",
		{Kind: "VdiPool", Namespace: "team-b-dev", Name: "lab"}:       "team-b-dev/desktop-pools/lab.yaml",
		{Kind: "VdiInstance", Namespace: "team-a-dev", Name: "solo"}:  "team-a-dev/desktops/solo.yaml",
		{Kind: "VdiInstance", Namespace: "team-a-dev", Name: "lab-1"}: "team-a-dev/desktops/lab-1.yaml",
		{Kind: "VdiInstance", Namespace: "team-a-dev", Name: "kept"}:  "team-a-dev/desktops/kept.yaml",
		{Kind: "VdiClass", Name: "workstation"}:                       "desktop-classes/workstation.yaml",
	}
}

// deskGitServer serves team-a-dev's and team-b-dev's desktops, lab's own two
// among them, over git declaring d.declared and Argo CD reporting
// deskDrift. The tenant lists every kind in team-a-dev and the classes, and
// may create none. send reports another state of the Application.
func deskGitServer(t *testing.T) (s *Server, d *planeDraft, src *desktopsSource, send func(map[string]any)) {
	t.Helper()
	fc := newFakeCluster(t)
	fc.readsVMs = tenantSeesTeams
	fc.ssar = andClasses(listsKinds(allKinds, "team-a-dev"))
	d = &planeDraft{declared: deskDeclared()}
	src = &desktopsSource{held: true}
	s = desktopsServerWith(t, fc, src, d, Config{PlatformRepo: "https://forge/platform.git"})
	fc.on(http.MethodGet, applications, unstructuredList("argoproj.io/v1alpha1", "Application", deskApp("1", deskDrift...)))
	send = fc.watch(applications)
	s.drift = syncedSnapshot(t, fc)
	return s, d, src, send
}

// A pool's or a desktop's file and drift go to whoever reads it, a class's
// file to who may create classes and its apply error to them alone; a pool's
// desktops carry neither, whatever git or Argo CD say of them.
func TestDesktopsPullTellsGitWithinTheCallersRights(t *testing.T) {
	s, _, src, _ := deskGitServer(t)
	// A desktop its pool let go of: no controller, one label a pool sets.
	kept := deskInstance("team-a-dev", "kept", "Ready")
	kept.SetLabels(map[string]string{"vdi.desku.be/pool": "lab"})
	src.write(t, s, watch.Added, kept)

	body := desktopsBody(t, s, tenantToken, "/api/desktops")
	for _, leak := range []string{"team-b-dev/desktop-pools", "Missing", "not allowed", "desktop-classes/", "lab-1.yaml", "kept.yaml", "sync account"} {
		if strings.Contains(body, leak) {
			t.Errorf("the tenant's pull carries %q: %s", leak, body)
		}
	}
	var got model.Desktops
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Pools) != 1 {
		t.Fatalf("pools = %+v", got.Pools)
	}
	if p := got.Pools[0]; p.SourceFile != "team-a-dev/desktop-pools/lab.yaml" || p.Sync != model.SyncSynced || p.Health != "Healthy" {
		t.Errorf("lab = %+v, want its file and Synced", p)
	}
	for _, d := range got.Pools[0].Desktops {
		if !d.Pooled || d.SourceFile != "" || d.Sync != "" {
			t.Errorf("pool desktop %s = %+v, want pooled with no file or drift", d.Name, d)
		}
	}
	byName := map[string]model.Desktop{}
	for _, d := range got.Desktops {
		byName[d.Name] = d
	}
	// A reader who may neither list rolebindings nor write desktops here is
	// not told why Argo CD refused it: that can say desktops are off.
	if solo := byName["solo"]; solo.Pooled || solo.SourceFile != "team-a-dev/desktops/solo.yaml" || solo.Sync != model.SyncOutOfSync ||
		solo.SyncError != desktopErrorForReaders {
		t.Errorf("solo = %+v, want its file and that its apply failed", solo)
	}
	if k := byName["kept"]; !k.Pooled || k.Pool != "" || k.SourceFile != "" {
		t.Errorf("kept = %+v, want pooled by its label alone, with no file", k)
	}
	if len(got.Classes) != 1 {
		t.Fatalf("classes = %+v", got.Classes)
	}
	if c := got.Classes[0]; c.SourceFile != "" || c.Sync != model.SyncOutOfSync || c.SyncError != classErrorForReaders {
		t.Errorf("a class reader who may not create classes reads %+v", c)
	}

	all := getDesktops(t, s, adminToken, "/api/desktops")
	if c := all.Classes[0]; c.SourceFile != "desktop-classes/workstation.yaml" || c.SyncError != "image quay.io/deskube/desktop:1 not allowed" {
		t.Errorf("a class author reads %+v", c)
	}
	for _, p := range all.Pools {
		if p.Namespace == "team-b-dev" && (p.SourceFile != "team-b-dev/desktop-pools/lab.yaml" || p.Health != "Missing") {
			t.Errorf("team-b-dev's lab as admin = %+v", p)
		}
	}
	for _, d := range all.Desktops {
		if d.Namespace == "team-a-dev" && d.Name == "solo" && d.SyncError != "owner bob may not be set by the sync account" {
			t.Errorf("solo as admin = %+v, want its own apply error", d)
		}
	}
}

// A pool or a desktop git declares and the cluster does not run is a row of
// its own: its file, and Argo CD's sync and health for it, stalled where
// Argo CD gave up on the revision declaring it, to whoever may list its kind
// there; nothing of it to anyone else. Its apply error, which says whether
// desktops are on, goes to who may list the namespace's rolebindings or
// write pools or desktops there; a view-only reader is told only that it
// failed.
func TestDeclaredDesktopsThatDoNotRun(t *testing.T) {
	const pools, bindings, writer = "pools", "bindings", "writer"
	fc := newFakeCluster(t)
	fc.readsVMs = func(token, ns string) bool {
		return token != adminToken && slices.Contains(teams, ns)
	}
	lists := listsKinds(allKinds, "team-a-dev")
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		inA := a.Namespace == "team-a-dev"
		switch token {
		case pools:
			return a.Verb == verbList && a.Group == desktops.Group && a.Resource == "vdipools" && inA
		case bindings:
			return lists(tenantToken, a) || a.Verb == verbList && a.Resource == "rolebindings" && inA
		case writer:
			return lists(tenantToken, a) || a.Verb == verbUpdate && a.Resource == "vdiinstances" && inA
		}
		return lists(token, a)
	}
	d := &planeDraft{declared: deskDeclared()}
	d.declared[model.ObjectRef{Kind: "VdiInstance", Namespace: "team-a-dev", Name: "de"}] = "team-a-dev/desktops/de.yaml"
	d.declared[model.ObjectRef{Kind: "VdiPool", Namespace: "team-a-dev", Name: "design"}] = "team-a-dev/desktop-pools/design.yaml"
	d.declared[model.ObjectRef{Kind: "VdiInstance", Namespace: "team-b-dev", Name: "de"}] = "team-b-dev/desktops/de.yaml"
	s := desktopsServerWith(t, fc, &desktopsSource{held: true}, d, Config{PlatformRepo: "https://forge/platform.git"})
	const forbidden = `vdiinstances.vdi.desku.be is forbidden: User "system:serviceaccount:openshift-gitops:dotvirt-p-team-a" cannot create resource "vdiinstances"`
	app := deskApp("1", append(slices.Clone(deskDrift),
		deskRes{"VdiInstance", "team-a-dev", "de", "OutOfSync", "Missing", forbidden},
		deskRes{"VdiInstance", "team-b-dev", "de", "OutOfSync", "Missing", forbidden})...)
	// Argo CD's last sync failed on the revision it compares: it gave up.
	status := app["status"].(map[string]any)
	status["sync"] = map[string]any{"revision": "c1"}
	status["operationState"].(map[string]any)["syncResult"].(map[string]any)["revision"] = "c1"
	fc.on(http.MethodGet, applications, unstructuredList("argoproj.io/v1alpha1", "Application", app))
	_ = fc.watch(applications)
	s.drift = syncedSnapshot(t, fc)

	want := []model.DesktopInGit{
		{Resource: "vdiinstances", Namespace: "team-a-dev", Name: "de", SourceFile: "team-a-dev/desktops/de.yaml",
			Sync: model.SyncOutOfSync, Health: "Missing", SyncError: forbidden, SyncStalled: true},
		{Resource: "vdiinstances", Namespace: "team-a-dev", Name: "kept", SourceFile: "team-a-dev/desktops/kept.yaml"},
		{Resource: "vdipools", Namespace: "team-a-dev", Name: "design", SourceFile: "team-a-dev/desktop-pools/design.yaml"},
	}
	for _, token := range []string{bindings, writer} {
		if got := getDesktops(t, s, token, "/api/desktops"); !slices.Equal(got.InGit, want) {
			t.Errorf("%s's rows in git, not running = %+v, want %+v", token, got.InGit, want)
		}
	}

	viewer := slices.Clone(want)
	viewer[0].SyncError = desktopErrorForReaders
	if got := getDesktops(t, s, tenantToken, "/api/desktops"); !slices.Equal(got.InGit, viewer) {
		t.Errorf("a view-only reader's rows = %+v, want %+v", got.InGit, viewer)
	}
	for _, leak := range []string{"forbidden", "serviceaccount", "openshift-gitops"} {
		if body := desktopsBody(t, s, tenantToken, "/api/desktops"); strings.Contains(body, leak) {
			t.Errorf("a view-only reader's pull carries %q", leak)
		}
	}

	body := desktopsBody(t, s, pools, "/api/desktops")
	for _, leak := range []string{"forbidden", "de.yaml", "kept", "team-b-dev/"} {
		if strings.Contains(body, leak) {
			t.Errorf("a pool reader's pull carries %q: %s", leak, body)
		}
	}
	if got := getDesktops(t, s, pools, "/api/desktops"); !slices.Equal(got.InGit, want[2:]) {
		t.Errorf("a pool reader's rows = %+v, want the pool alone", got.InGit)
	}
}

// The project's rollup tells a desktop's apply error, and the whole sync's
// that can carry it, as the desktops pull does: to who may list the
// namespace's rolebindings; a view-only reader who sees every row reads only
// that each failed, on the pull and on the stream alike.
func TestInventoryTellsADesktopsApplyErrorWithinTheCallersRights(t *testing.T) {
	const bindings = "bindings"
	repo := "file://" + seedPlatformRepo(t, map[string]string{"team-a-dev/README.md": "x"})
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = repo
	fc.readsVMs = func(token, ns string) bool { return token != adminToken && ns == "team-a-dev" }
	lists := listsKinds(allKinds, "team-a-dev")
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		if token == bindings {
			return lists(tenantToken, a) || a.Verb == verbList && a.Resource == "rolebindings" && a.Namespace == "team-a-dev"
		}
		return lists(token, a)
	}
	s := desktopsServerWith(t, fc, &desktopsSource{held: true}, &planeDraft{}, Config{BaseBranch: "main", PlatformRepo: "https://forge/platform.git"})
	s.repos = git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	const forbidden = `vdiinstances.vdi.desku.be is forbidden: User "system:serviceaccount:openshift-gitops:dotvirt-p-team-a" cannot create resource "vdiinstances"`
	app := deskApp("1", deskRes{"VdiInstance", "team-a-dev", "de", "OutOfSync", "Missing", forbidden})
	app["spec"] = map[string]any{"source": map[string]any{"repoURL": repo}}
	app["status"].(map[string]any)["operationState"].(map[string]any)["message"] = "one or more objects failed to apply, reason: " + forbidden
	fc.on(http.MethodGet, applications, unstructuredList("argoproj.io/v1alpha1", "Application", app))
	_ = fc.watch(applications)
	s.drift = syncedSnapshot(t, fc)

	wake, _ := s.bus.Subscribe(eventbus.LiveChanged, eventbus.GitChanged)
	hub := stream.NewHub(s.InventoryForIdentity, func(string, time.Time) bool { return true }, wake,
		stream.RepoLevels(s.bus, eventbus.GitChanged, eventbus.LiveChanged), "")
	go hub.Run(t.Context())
	s.UseStream(hub)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Handler().ServeHTTP(w, asUser(r, r.Header.Get("X-As")))
	}))
	t.Cleanup(srv.Close)
	frame := func(token string) string {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/inventory/stream", http.Header{"X-As": {token}})
		if err != nil {
			t.Fatalf("stream upgrade: %v", err)
		}
		defer func() { _ = ws.Close() }()
		_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
		_, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("first frame: %v", err)
		}
		return string(data)
	}
	rollup := func(what, body string) model.ProjectSync {
		t.Helper()
		var inv model.Inventory
		if err := json.Unmarshal([]byte(body), &inv); err != nil {
			t.Fatal(err)
		}
		for _, p := range inv.Projects {
			if p.Name == "team-a" && p.GitOps != nil {
				return *p.GitOps
			}
		}
		t.Fatalf("%s carries no rollup of team-a: %s", what, body)
		return model.ProjectSync{}
	}

	for _, token := range []string{tenantToken, bindings} {
		rec := do(s, token, http.MethodGet, "/api/inventory", "")
		wantStatus(t, rec, http.StatusOK)
		for what, body := range map[string]string{"pull": rec.Body.String(), "frame": frame(token)} {
			got := rollup(what, body)
			if len(got.Unhealthy) != 1 {
				t.Fatalf("%s's %s rows = %+v", token, what, got.Unhealthy)
			}
			row := got.Unhealthy[0]
			if token == bindings {
				if row.Message != forbidden || !strings.Contains(got.SyncError, forbidden) {
					t.Errorf("%s's %s = %q, %+v, want Argo CD's own errors", token, what, got.SyncError, row)
				}
				continue
			}
			if row.Message != desktopErrorForReaders || got.SyncError != projectErrorForPartialViewers {
				t.Errorf("a view-only reader's %s = %q, %+v, want that it failed", what, got.SyncError, row)
			}
			for _, leak := range []string{"forbidden", "serviceaccount", "openshift-gitops"} {
				if strings.Contains(body, leak) {
					t.Errorf("a view-only reader's %s carries %q", what, leak)
				}
			}
		}
	}
}

// A partial viewer's version moves with what its pull shows of git and of
// Argo CD: a merge or a drift where it reads, never one where it does not.
func TestDesktopsVersionMovesOnAMergeAndOnDrift(t *testing.T) {
	s, d, _, send := deskGitServer(t)
	version := desktopsVersion(t, s, tenantToken, teams...)
	moved := func(what string, want bool) {
		t.Helper()
		got := desktopsVersion(t, s, tenantToken, teams...)
		if (got != version) != want {
			t.Errorf("%s: version %d then %d, want moved=%v", what, version, got, want)
		}
		version = got
	}
	drift := func(scope string, res ...deskRes) {
		t.Helper()
		gen := s.drift.ObjectDriftGen(scope)
		send(deskApp("2", res...))
		for deadline := time.Now().Add(5 * time.Second); s.drift.ObjectDriftGen(scope) == gen; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("drift in %s never moved", scope)
			}
		}
	}

	d.declared[model.ObjectRef{Kind: "VdiPool", Namespace: "team-b-dev", Name: "lab"}] = "team-b-dev/pools.yaml"
	moved("a merge in a namespace the tenant lists nothing in", false)
	d.declared[model.ObjectRef{Kind: "VdiPool", Namespace: "team-a-dev", Name: "lab"}] = "team-a-dev/pools.yaml"
	moved("a merge moving its pool's file", true)
	delete(d.declared, model.ObjectRef{Kind: "VdiInstance", Namespace: "team-a-dev", Name: "solo"})
	moved("a merge removing its desktop's file", true)
	d.declared[model.ObjectRef{Kind: "VdiInstance", Namespace: "team-a-dev", Name: "lab-2"}] = "team-a-dev/desktops/lab-2.yaml"
	moved("a file declaring a pool's desktop", false)
	d.declared[model.ObjectRef{Kind: "VdiPool", Namespace: "team-a-dev", Name: "design"}] = "team-a-dev/desktop-pools/design.yaml"
	moved("a merge declaring a pool that does not run", true)
	d.declared[model.ObjectRef{Kind: "VdiPool", Namespace: "team-b-dev", Name: "design"}] = "team-b-dev/desktop-pools/design.yaml"
	moved("one where the tenant lists nothing", false)

	next := slices.Clone(deskDrift)
	next[3].health = "Healthy"
	drift("team-b-dev", next...)
	moved("drift where the tenant lists nothing", false)
	next[0].sync = "OutOfSync"
	drift("team-a-dev", next...)
	moved("its pool's drift", true)
	next[4].message = "image quay.io/deskube/desktop:2 not allowed"
	drift(argo.ClusterScope(desktops.Group, "VdiClass"), next...)
	moved("the class's drift", true)
}

// The object routes read a pool, a desktop and a class back as their
// manifest and form, their history and each change in it, under the
// readKinds and history rules, and adopt each; a pool's desktop is never
// adopted.
func TestDesktopObjectRoutes(t *testing.T) {
	repo, c, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"},
		map[string]string{
			"team-a-dev/desktop-pools/lab.yaml": poolManifest("lab", 2),
			"team-a-dev/desktops/solo.yaml":     instanceManifest("solo"),
		},
		map[string]string{"team-a-dev/desktop-pools/lab.yaml": poolManifest("lab", 4)},
	)
	platform, pc, _ := seedCommits(t, map[string]string{"side.yaml": "x: 1\n"},
		map[string]string{"desktop-classes/workstation.yaml": classManifest("workstation", 1)},
		map[string]string{"desktop-classes/workstation.yaml": classManifest("workstation", 2)},
	)

	// tenant may do anything to pools and desktops in team-a-dev, and no
	// more; owner may do anything there, as a project admin with desktops on;
	// poolsOnly lists its pools alone; blind may author both and list neither.
	const poolsOnly, blind, owner = "pools-only", "blind", "owner"
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = repo
	fc.readsVMs = func(token, ns string) bool { return token != adminToken && ns == "team-a-dev" }
	fc.sar = syncWritesPools("openshift-gitops", "team-a-dev")
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		if token == adminToken {
			return true
		}
		desk := a.Group == desktops.Group && a.Namespace == "team-a-dev" && (a.Resource == "vdipools" || a.Resource == "vdiinstances")
		if a.Resource == "vdiclasses" && a.Verb == "use" && a.Namespace == "team-a-dev" && token != poolsOnly {
			return true
		}
		switch token {
		case owner:
			return a.Namespace == "team-a-dev"
		case tenantToken:
			return desk
		case poolsOnly:
			return desk && a.Resource == "vdipools" && a.Verb == verbList
		case blind:
			return desk && (a.Verb == verbCreate || a.Verb == verbUpdate)
		}
		return false
	}
	fc.dryRuns = fc.ssar
	fc.serveKinds(model.KindVdiPool, model.KindVdiInstance, model.KindVdiClass)
	live := func(kind, ns, name string, spec map[string]any) map[string]any {
		meta := map[string]any{"name": name}
		if ns != "" {
			meta["namespace"] = ns
		}
		return map[string]any{"apiVersion": "vdi.desku.be/v1alpha1", "kind": kind, "metadata": meta, "spec": spec}
	}
	pooled := live("VdiInstance", "team-a-dev", "lab-1", map[string]any{"className": "workstation"})
	pooled["metadata"].(map[string]any)["labels"] = map[string]any{"vdi.desku.be/pool": "lab"}
	vdi := "/apis/vdi.desku.be/v1alpha1"
	fc.on(http.MethodGet, vdi+"/namespaces/team-a-dev/vdipools", unstructuredList("vdi.desku.be/v1alpha1", "VdiPool",
		live("VdiPool", "team-a-dev", "design", map[string]any{"className": "workstation", "seats": int64(1)})))
	fc.on(http.MethodGet, vdi+"/namespaces/team-a-dev/vdiinstances", unstructuredList("vdi.desku.be/v1alpha1", "VdiInstance",
		live("VdiInstance", "team-a-dev", "carol", map[string]any{"className": "workstation", "owner": "carol"}), pooled))
	fc.on(http.MethodGet, vdi+"/vdiclasses", unstructuredList("vdi.desku.be/v1alpha1", "VdiClass",
		live("VdiClass", "", "cad", map[string]any{"image": "quay.io/deskube/cad:1"})))

	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	kinds := tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}
	co := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed").WithSyncNamespace("openshift-gitops").WithTenantKinds(kinds).WithPlatformRepo(platform)
	s := desktopsServerWith(t, fc, &desktopsSource{held: true}, co, Config{BaseBranch: "main", PlatformRepo: platform, TenantKinds: kinds})
	co.UseAuthorizer(s)

	pool := func(name string) string { return "/api/objects/desktoppool/team-a-dev/" + name }
	desk := func(name string) string { return "/api/objects/desktop/team-a-dev/" + name }
	class := func(name string) string { return "/api/objects/desktopclass/cluster/" + name }
	spec := func(token, path string) model.ObjectSpec {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		return decodeBody[model.ObjectSpec](t, rec)
	}
	history := func(token, path string) []model.Commit {
		t.Helper()
		rec := do(s, token, http.MethodGet, path+"/history", "")
		wantStatus(t, rec, http.StatusOK)
		return decodeBody[[]model.Commit](t, rec)
	}

	// The manifest alone: no form reads any of them.
	for _, r := range []struct {
		token, path, file, manifest, spec string
	}{
		{poolsOnly, pool("lab"), "team-a-dev/desktop-pools/lab.yaml", poolManifest("lab", 4),
			`{"namespace":"team-a-dev","name":"lab","class":"workstation","seats":4}`},
		{tenantToken, desk("solo"), "team-a-dev/desktops/solo.yaml", instanceManifest("solo"),
			`{"namespace":"team-a-dev","name":"solo","owner":"alice","class":"workstation","running":true}`},
		{adminToken, class("workstation"), "desktop-classes/workstation.yaml", classManifest("workstation", 2),
			`{"name":"workstation","image":"quay.io/deskube/desktop:2"}`},
	} {
		if got := spec(r.token, r.path); got.Manifest != r.manifest || got.SourceFile != r.file || string(got.Spec) != r.spec || got.Reason != "" || got.BaseBlob == "" {
			t.Errorf("%s as %s = %+v, want its manifest, file and form", r.path, r.token, got)
		}
	}

	// Its history under the history rules: subjects to a reader of the whole
	// repo, each change of its own document to whoever reads the history.
	if h := history(tenantToken, pool("lab")); len(h) != 2 || h[0].Withheld || h[0].Hash != c[1] {
		t.Errorf("lab's history for a reader of the whole repo = %+v", h)
	}
	if h := history(poolsOnly, pool("lab")); len(h) != 2 || !h[0].Withheld || h[0].Title != "" {
		t.Errorf("lab's history for a reader of its pools alone = %+v, want subjects withheld", h)
	}
	if h := history(adminToken, class("workstation")); len(h) != 2 || h[0].Hash != pc[1] {
		t.Errorf("workstation's history = %+v", h)
	}
	rec := do(s, poolsOnly, http.MethodGet, pool("lab")+"/history/"+c[1], "")
	wantStatus(t, rec, http.StatusOK)
	if ch := decodeBody[model.ObjectChange](t, rec); ch.Item == nil || !strings.Contains(ch.Item.BaseYAML, "seats: 2") || !strings.Contains(ch.Item.YAML, "seats: 4") ||
		strings.Contains(ch.Item.YAML, "solo") {
		t.Errorf("lab's change = %+v, want its own seats 2 then 4", ch)
	}

	// A kind the caller may not list is refused, whatever exists; one of
	// another kind under its name answers as an undeclared name does.
	for _, path := range []string{desk("solo"), desk("solo") + "/history", desk("solo") + "/history/" + c[0]} {
		wantStatus(t, do(s, poolsOnly, http.MethodGet, path, ""), http.StatusForbidden)
	}
	wantStatus(t, do(s, tenantToken, http.MethodGet, class("workstation"), ""), http.StatusForbidden)
	for _, sub := range []string{"", "/history", "/history/" + c[0]} {
		solo := do(s, tenantToken, http.MethodGet, pool("solo")+sub, "")
		ghost := do(s, tenantToken, http.MethodGet, pool("ghost")+sub, "")
		if solo.Code != ghost.Code || solo.Body.String() != strings.ReplaceAll(ghost.Body.String(), "ghost", "solo") {
			t.Errorf("%q: a desktop asked as a pool = %d %q, an undeclared name = %d %q", sub, solo.Code, solo.Body.String(), ghost.Code, ghost.Body.String())
		}
	}

	// Adopted where the capture finds it, desktops being on there; a pool's
	// desktop never, said only to its readers.
	adopt := func(token, path string, status int) model.DraftView {
		t.Helper()
		rec := do(s, token, http.MethodPost, path+"/adopt", "")
		wantStatus(t, rec, status)
		if status != http.StatusOK {
			return model.DraftView{}
		}
		return decodeBody[model.DraftView](t, rec)
	}
	staged := func(v model.DraftView, resource, name string) bool {
		return slices.ContainsFunc(v.Items, func(it model.DraftItem) bool {
			return it.Resource == resource && it.Name == name && it.Kind == "create"
		})
	}
	if v := adopt(tenantToken, pool("design"), http.StatusOK); !staged(v, "desktoppool", "design") || v.Warning != "" {
		t.Errorf("design adopted = %+v", v)
	}
	// carol's owner is a grant git never held: DeskuBe asks its writer for
	// what its manager then grants her, the right to bind among them.
	rec = do(s, tenantToken, http.MethodPost, desk("carol")+"/adopt", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "you may not create rolebindings in team-a-dev") {
		t.Errorf("carol adopted by a caller who may not bind = %d %q", rec.Code, rec.Body.String())
	}
	if v := adopt(owner, desk("carol"), http.StatusOK); !staged(v, "desktop", "carol") || v.Warning != "" {
		t.Errorf("carol adopted = %+v", v)
	}
	if v := adopt(adminToken, class("cad"), http.StatusOK); !staged(v, "desktopclass", "cad") {
		t.Errorf("cad adopted = %+v", v)
	}
	rec = do(s, tenantToken, http.MethodPost, desk("lab-1")+"/adopt", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "is a pool's desktop") {
		t.Errorf("lab-1 adopted by a reader = %d %q", rec.Code, rec.Body.String())
	}
	rec = do(s, blind, http.MethodPost, desk("lab-1")+"/adopt", "")
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "pool") {
		t.Errorf("lab-1 adopted by a caller who may not list desktops = %d %q", rec.Code, rec.Body.String())
	}
	wantStatus(t, do(s, poolsOnly, http.MethodPost, pool("design")+"/adopt", ""), http.StatusForbidden)

	// The manifest editor and restore stage through the same routes.
	lab := spec(adminToken, pool("lab"))
	raw, _ := json.Marshal(model.UpdateManifestRequest{YAML: poolManifest("lab", 6), BaseBlob: lab.BaseBlob})
	wantStatus(t, do(s, adminToken, http.MethodPut, pool("lab"), string(raw)), http.StatusOK)
	// What DeskuBe would refuse at sync is refused as it is staged.
	raw, _ = json.Marshal(model.UpdateManifestRequest{YAML: strings.ReplaceAll(instanceManifest("solo"), "owner: alice", "owner: bob")})
	rec = do(s, tenantToken, http.MethodPut, desk("solo"), string(raw))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "spec.owner is set once") {
		t.Errorf("solo handed to bob = %d %q", rec.Code, rec.Body.String())
	}
	rec = do(s, tenantToken, http.MethodPost, pool("lab")+"/restore", `{"hash":"`+c[0]+`"}`)
	wantStatus(t, rec, http.StatusOK)
	if v := decodeBody[model.DraftView](t, rec); !slices.ContainsFunc(v.Items, func(it model.DraftItem) bool { return it.Resource == "desktoppool" && it.Name == "lab" }) {
		t.Errorf("lab restored = %+v", v)
	}
}

func poolManifest(name string, seats int) string {
	return "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: " + name + "\n  namespace: team-a-dev\nspec:\n  className: workstation\n  seats: " +
		strconv.Itoa(seats) + "\n"
}

func instanceManifest(name string) string {
	return "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: " + name + "\n  namespace: team-a-dev\nspec:\n  className: workstation\n  owner: alice\n"
}

func classManifest(name string, version int) string {
	return "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiClass\nmetadata:\n  name: " + name + "\nspec:\n  image: quay.io/deskube/desktop:" + strconv.Itoa(version) + "\n"
}

// Adopting or editing a pool or a desktop is offered where the caller may
// author it and a tenant repo may declare it; where only the second is
// missing, the caller is told it waits. Deleting one is offered wherever
// the caller may delete it. A class is the platform repo's.
func TestDesktopCapsFollowTheTenantKindRule(t *testing.T) {
	kinds := tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}
	for _, c := range []struct {
		name     string
		policy   tenancy.Policy
		token    string
		offered  bool
		deletes  bool
		held     bool
		classes  bool
		platform string
	}{
		{"declarable", kinds, tenantToken, true, true, false, false, "https://forge/platform.git"},
		// A removal waits on neither: the gate weighs one past both.
		{"impersonation off", tenancy.Policy{}, tenantToken, false, true, true, false, "https://forge/platform.git"},
		{"no right", kinds, "nobody", false, false, false, false, "https://forge/platform.git"},
		{"platform admin", kinds, adminToken, true, true, false, true, "https://forge/platform.git"},
		{"no platform repo", kinds, adminToken, true, true, false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fc := newFakeCluster(t)
			fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
			fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
				return token == adminToken || token == tenantToken && a.Group == desktops.Group && a.Namespace == "team-a-dev"
			}
			fc.serveKinds(model.KindVdiPool, model.KindVdiInstance, model.KindVdiClass)
			s := fc.server(nil, Config{TenantKinds: c.policy, PlatformRepo: c.platform})
			ns := decodeBody[model.Capabilities](t, do(s, c.token, http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")).Namespace
			if ns == nil {
				t.Fatal("no namespace answer")
			}
			for _, o := range []model.ObjectCaps{ns.DesktopPool, ns.Desktop} {
				if o.Create != c.offered || o.Update != c.offered || o.Delete != c.deletes {
					t.Errorf("caps %+v, want create and update %v, delete %v", o, c.offered, c.deletes)
				}
			}
			if ns.DesktopsHeld != c.held {
				t.Errorf("held = %v, want %v", ns.DesktopsHeld, c.held)
			}
			cl := decodeBody[model.Capabilities](t, do(s, c.token, http.MethodGet, "/api/capabilities", "")).Cluster
			if cl.DesktopClass.Create != c.classes || cl.DesktopClass.Update != c.classes || cl.DesktopClass.Delete != c.classes {
				t.Errorf("class caps %+v, want %v", cl.DesktopClass, c.classes)
			}
		})
	}
}

// Where the platform repo cannot say whether desktops are on, no pool or
// desktop is offered, and whoever could author one is told it could not be
// read, never that they may not; the cause stays in the log.
func TestDesktopCapsSayThePlatformRepoCouldNotBeRead(t *testing.T) {
	kinds := tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}
	fc := newFakeCluster(t)
	fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		return token == tenantToken && a.Group == desktops.Group && a.Namespace == "team-a-dev"
	}
	fc.serveKinds(model.KindVdiPool, model.KindVdiInstance)
	d := &planeDraft{desktopsErr: errors.New("platform repo unreachable at forge.internal")}
	s := fc.server(d, Config{TenantKinds: kinds, PlatformRepo: "https://forge/platform.git"})
	for token, told := range map[string]bool{tenantToken: true, "nobody": false} {
		rec := do(s, token, http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")
		ns := decodeBody[model.Capabilities](t, rec).Namespace
		if ns.DesktopPool.Create || ns.Desktop.Create || ns.DesktopsOff || ns.DesktopsUnknown != told {
			t.Errorf("%s: caps %+v, want nothing offered, unknown told=%v", token, ns, told)
		}
		if strings.Contains(rec.Body.String(), "forge.internal") {
			t.Errorf("%s: the cause reached the caller: %s", token, rec.Body.String())
		}
	}
}

// A desktop's first owner and a pool's changed subjects are grants DeskuBe's
// admission asks their writer for: Argo CD would apply them as the project's
// sync account, which holds every such right, so each write path asks the
// caller instead and names what it lacks.
func TestDesktopGrantsAskTheCallerWhatDeskuBeAsks(t *testing.T) {
	withSubjects := strings.Replace(poolManifest("lab", 2), "  seats: 2\n", "  seats: 2\n  subjects:\n  - kind: Group\n    name: engineers\n", 1)
	owned := strings.Replace(instanceManifest("fresh"), "owner: alice", "owner: bob", 1)
	unowned := strings.Replace(instanceManifest("fresh"), "  owner: alice\n", "", 1)
	repo, c, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"},
		map[string]string{"team-a-dev/desktop-pools/lab.yaml": withSubjects, "team-a-dev/desktops/fresh.yaml": owned},
		map[string]string{"team-a-dev/desktop-pools/lab.yaml": poolManifest("lab", 2), "team-a-dev/desktops/fresh.yaml": unowned},
	)
	// tenant may do anything to pools and desktops in team-a-dev and bind
	// nothing; owner may do anything there.
	const owner = "owner"
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = repo
	fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		return a.Namespace == "team-a-dev" && (token == owner ||
			token == tenantToken && a.Group == desktops.Group && (a.Resource == "vdipools" || a.Resource == "vdiinstances"))
	}
	fc.dryRuns = fc.ssar
	fc.serveKinds(model.KindVdiPool, model.KindVdiInstance)
	vdi := "/apis/vdi.desku.be/v1alpha1/namespaces/team-a-dev/"
	running := func(kind, name string, spec map[string]any) map[string]any {
		return map[string]any{"apiVersion": "vdi.desku.be/v1alpha1", "kind": kind, "metadata": map[string]any{"name": name, "namespace": "team-a-dev"}, "spec": spec}
	}
	// What runs holds both grants already: DeskuBe would weigh no write of
	// them against what runs, and git's version is what a re-create grants.
	fc.on(http.MethodGet, vdi+"vdiinstances", unstructuredList("vdi.desku.be/v1alpha1", "VdiInstance",
		running("VdiInstance", "fresh", map[string]any{"className": "workstation", "owner": "bob"})))
	fc.on(http.MethodGet, vdi+"vdipools", unstructuredList("vdi.desku.be/v1alpha1", "VdiPool",
		running("VdiPool", "lab", map[string]any{"className": "workstation", "seats": int64(2), "subjects": []any{map[string]any{"kind": "Group", "name": "engineers"}}})))

	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	kinds := tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}
	fc.sar = syncWritesPools("openshift-gitops", "team-a-dev")
	co := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed").WithSyncNamespace("openshift-gitops").WithTenantKinds(kinds)
	s := fc.server(co, Config{BaseBranch: "main", TenantKinds: kinds})
	co.UseAuthorizer(s)

	put := func(yaml string) string {
		raw, _ := json.Marshal(model.UpdateManifestRequest{YAML: yaml})
		return string(raw)
	}
	restore := `{"hash":"` + c[0] + `"}`
	for _, w := range []struct {
		name, method, path, body, lacks string
	}{
		{"a first owner, edited", http.MethodPut, "/api/objects/desktop/team-a-dev/fresh", put(owned),
			"you may not create rolebindings in team-a-dev, or get secrets fresh-sunshine-admin in team-a-dev, or create vdipairings in team-a-dev"},
		{"a first owner, restored", http.MethodPost, "/api/objects/desktop/team-a-dev/fresh/restore", restore, "you may not create rolebindings in team-a-dev"},
		{"a first owner, adopted", http.MethodPost, "/api/objects/desktop/team-a-dev/fresh/adopt", "", "you may not create rolebindings in team-a-dev"},
		{"subjects, edited", http.MethodPut, "/api/objects/desktoppool/team-a-dev/lab", put(withSubjects),
			"you may not create rolebindings in team-a-dev, or create vdiclaims in team-a-dev"},
		{"subjects, restored", http.MethodPost, "/api/objects/desktoppool/team-a-dev/lab/restore", restore, "you may not create rolebindings in team-a-dev"},
		{"subjects, adopted", http.MethodPost, "/api/objects/desktoppool/team-a-dev/lab/adopt", "", "you may not create rolebindings in team-a-dev"},
	} {
		t.Run(w.name, func(t *testing.T) {
			rec := do(s, tenantToken, w.method, w.path, w.body)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), w.lacks) {
				t.Errorf("a caller who may not bind: %d %q, want 403 naming %q", rec.Code, rec.Body.String(), w.lacks)
			}
			wantStatus(t, do(s, owner, w.method, w.path, w.body), http.StatusOK)
		})
	}
}
