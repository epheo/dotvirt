package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/epheo/dotvirt/internal/argo"
	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/forge"
)

// The platform tier rides the frame as its Application's rollup: absent while
// Argo is off or pre-sync, the app's own state when it exists, and a standing
// error when nothing applies the platform repo.
func TestPlatformRollup(t *testing.T) {
	const repo = "https://forge.example/dotvirt/platform.git"
	key := forge.NormalizeRepoURL(repo)
	if got := platformRollup(nil, repo); got != nil {
		t.Fatalf("argo off or pre-sync must yield nil, got %+v", got)
	}
	degraded := model.ProjectSync{Health: "Degraded", Unhealthy: []model.ObjectHealth{{Kind: "NodeNetworkConfigurationPolicy", Name: "dc-vlan-bridge", Health: "Degraded"}}}
	got := platformRollup(map[string]model.ProjectSync{key: degraded}, repo)
	if got == nil || got.Health != "Degraded" || len(got.Unhealthy) != 1 || got.Unhealthy[0].Name != "dc-vlan-bridge" {
		t.Fatalf("want the app's own rollup with its unhealthy objects, got %+v", got)
	}
	missing := platformRollup(map[string]model.ProjectSync{}, repo)
	if missing == nil || missing.Operation != "Error" || !strings.Contains(missing.SyncError, "dotvirt-platform Application is missing") {
		t.Fatalf("an absent Application must read as a standing error, got %+v", missing)
	}
}

// A caller without platform authority gets the rows about objects in its own
// namespaces and no verdict: that moves with other tenants' changes.
func TestTenantPlatformViewCarriesNoVerdict(t *testing.T) {
	np := func(ns, name string) model.ObjectHealth {
		return model.ObjectHealth{Group: model.KindNetpol.Group, Kind: model.KindNetpol.Kind, Namespace: ns, Name: name, Health: "Degraded"}
	}
	full := &model.ProjectSync{
		Sync: model.SyncOutOfSync, Health: "Degraded", Operation: "Failed", Revision: "abc1234",
		SyncError: `namespaces "team-b" is forbidden`,
		Unhealthy: []model.ObjectHealth{
			np("team-a-dev", "listed"),
			np("team-b", "theirs"),
			{Kind: "Namespace", Name: "team-a-dev", Health: "Missing"},
			{Kind: "Namespace", Name: "team-b", Health: "Missing"},
			{Kind: "NodeNetworkConfigurationPolicy", Name: "dc-vlan-bridge", Health: "Degraded"},
		},
	}
	fc := newFakeCluster(t)
	fc.serveKinds(model.KindNetpol)
	s := fc.server(&planeDraft{}, Config{BaseBranch: "main"})
	lists := func(a *authzv1.ResourceAttributes) bool { return a.Verb == verbList && a.Namespace == "team-a-dev" }
	visible := map[string]bool{"team-a-dev": true}

	if s.tenantPlatformView(context.Background(), viewAsking(s, "t", visible, lists), nil) != nil {
		t.Fatal("no rollup stays no rollup")
	}
	got := s.tenantPlatformView(context.Background(), viewAsking(s, "t", visible, lists), full)
	if got.Sync != "" || got.Health != "" || got.Operation != "" || got.SyncError != "" || got.Revision != "" {
		t.Errorf("a verdict reached a tenant: %+v", got)
	}
	if len(got.Unhealthy) != 2 || got.Unhealthy[0] != full.Unhealthy[0] || got.Unhealthy[1] != full.Unhealthy[2] {
		t.Errorf("unhealthy = %+v, want what it lists and its own Namespace", got.Unhealthy)
	}
	if len(full.Unhealthy) != 5 {
		t.Error("the shared rollup was mutated")
	}
	none := func(*authzv1.ResourceAttributes) bool { return false }
	if got := s.tenantPlatformView(context.Background(), viewAsking(s, "t2", map[string]bool{"elsewhere": true}, none), full); got != nil {
		t.Errorf("nothing of theirs still sent %+v", got)
	}

	// Who gains: listing a kind in a namespace it may not get shows its rows
	// there, as kubectl get -n would.
	alsoTeamB := func(a *authzv1.ResourceAttributes) bool {
		return a.Verb == verbList && (a.Namespace == "team-a-dev" || a.Namespace == "team-b")
	}
	got = s.tenantPlatformView(context.Background(), viewAsking(s, "t3", visible, alsoTeamB), full)
	if len(got.Unhealthy) != 3 || got.Unhealthy[1] != full.Unhealthy[1] {
		t.Errorf("unhealthy = %+v, want team-b's NetworkPolicy among them", got.Unhealthy)
	}
}

// viewAsking is a view of visible whose list reviews tok answers by allow.
func viewAsking(s *Server, tok string, visible map[string]bool, allow func(*authzv1.ResourceAttributes) bool) callerView {
	return callerView{names: visible, s: s, ctx: context.Background(), id: auth.Identity{Token: tok, Username: "u"}, c: newAsking(allow).c}
}

// Through the frame: the platform rollup names a cluster-scoped object only
// to a caller who may list every kind the platform repo declares. Listing
// namespaces cluster-wide alone, in a repo holding cluster rules, reads the
// verdict and the generic line.
func TestPlatformRollupNamesWhatTheCallerMayList(t *testing.T) {
	fc := newFakeCluster(t)
	const reader, lagging, platform = "reader-token", "lagging-token", "platform-token"
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		switch token {
		case reader, lagging:
			return a.Resource == "namespaces" && a.Verb == verbList
		case platform:
			return a.Verb == verbList && a.Namespace == "" && a.Resource != "virtualmachines" // no project: the frame reads no repo
		}
		return false
	}
	app := map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
		"metadata": map[string]any{"name": "dotvirt-platform", "namespace": "openshift-gitops", "resourceVersion": "1"},
		"spec":     map[string]any{"source": map[string]any{"repoURL": platformRepo}},
		"status": map[string]any{
			"sync":   map[string]any{"status": "OutOfSync"},
			"health": map[string]any{"status": "Degraded"},
			"operationState": map[string]any{"phase": "Failed",
				"message": `one or more objects failed to apply: AdminNetworkPolicy "acme-lockdown" is invalid`},
			"resources": []any{map[string]any{
				"group": "policy.networking.k8s.io", "kind": "AdminNetworkPolicy", "name": "acme-lockdown",
				"health": map[string]any{"status": "Degraded", "message": `AdminNetworkPolicy "acme-lockdown" degraded`},
			}},
		},
	}
	fc.on(http.MethodGet, "/apis/argoproj.io/v1alpha1/applications", unstructuredList("argoproj.io/v1alpha1", "Application", app))
	fc.serveKinds(model.KindNS, model.KindANP)
	declares := []schema.GroupKind{{Kind: model.KindNS.Kind}, {Group: model.KindANP.Group, Kind: model.KindANP.Kind}}
	d := &planeDraft{kinds: declares}
	s := fc.server(d, Config{PlatformRepo: platformRepo})
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	kc := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: t\n  cluster: {server: %s, insecure-skip-tls-verify: true}\ncontexts:\n- name: t\n  context: {cluster: t, user: t}\ncurrent-context: t\nusers:\n- name: t\n  user: {token: sa-token}\n", fc.srv.URL)
	if err := os.WriteFile(kubeconfig, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	ac, err := argo.NewSAClient(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	snap := argo.NewSnapshot(ac, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	snap.Run(ctx)
	for deadline := time.Now().Add(10 * time.Second); len(snap.ProjectDrift()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the platform Application never synced")
		}
	}
	s.drift = snap

	frame := func(token string) string {
		t.Helper()
		rec := do(s, token, http.MethodGet, "/api/inventory", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s frame = %d %s", token, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := frame(reader); strings.Contains(body, "acme-lockdown") || strings.Contains(body, platformErrorForTenants) || strings.Contains(body, `"platform"`) {
		t.Errorf("a caller who is no platform reader got its rollup: %s", body)
	}
	if body := frame(platform); !strings.Contains(body, "acme-lockdown") {
		t.Errorf("a caller listing every platform kind must read the rollup: %s", body)
	}

	// Git's declared kinds and Argo's live tree part (a mirror behind the
	// merge): a reader of a repo declaring namespaces alone still never reads
	// the cluster rule Argo reports.
	d.kinds = declares[:1]
	if cl := decodeBody[model.Capabilities](t, do(s, lagging, http.MethodGet, "/api/capabilities", "")).Cluster; cl == nil || !cl.PlatformRead {
		t.Fatalf("a namespace lister of a namespaces-only repo must read the platform tier: %+v", cl)
	}
	if body := frame(lagging); strings.Contains(body, "acme-lockdown") || !strings.Contains(body, platformErrorForTenants) {
		t.Errorf("a platform reader without list on cluster rules reads one: %s", body)
	}
	if body := frame(platform); !strings.Contains(body, "acme-lockdown") {
		t.Errorf("a caller listing cluster rules must still read the row: %s", body)
	}
}

// A project's head times every merge into it: it goes only to who sees all
// of the project, never to a caller whose task feed shows their own alone.
func TestInventorySendsTheHeadToWholeViewersAlone(t *testing.T) {
	path := seedPlatformRepo(t, map[string]string{"team-a-dev/README.md": "x"})
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = "file://" + path
	fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "team-a-prod", Labels: fc.namespaces[0].Labels, Annotations: fc.namespaces[0].Annotations,
	}})
	fc.readsVMs = tenantReadsTeamA
	s := fc.server(nil, Config{BaseBranch: "main"})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.repos = git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour)
	head := func(token string) string {
		t.Helper()
		inv, err := s.InventoryForIdentity(context.Background(), auth.Identity{Token: token, Username: token})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(inv.Projects, func(p model.Project) bool { return p.Name == "team-a" })
		if i < 0 {
			t.Fatalf("team-a missing: %+v", inv.Projects)
		}
		return inv.Projects[i].Head
	}
	out, err := exec.Command("git", "--git-dir", path, "rev-parse", "main").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := head(adminToken), strings.TrimSpace(string(out)); got != want {
		t.Errorf("whole viewer's head = %q, want %q", got, want)
	}
	if got := head(tenantToken); got != "" {
		t.Errorf("a viewer of team-a-dev alone got head %q", got)
	}
}

// The frame hands each project's repo out as its page under the forge's web
// base, while repo stays the clone URL git and Argo use.
func TestInventoryLinksTheRepoUnderTheWebBase(t *testing.T) {
	// A URL with no host is this forge's: its last two path segments name it.
	path := seedPlatformRepo(t, map[string]string{"team-a-dev/README.md": "x"})
	repo := "file://" + path
	want := "https://web/" + filepath.Base(filepath.Dir(path)) + "/" + strings.TrimSuffix(filepath.Base(path), ".git")
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = repo
	fc.readsVMs = tenantReadsTeamA
	s := fc.server(nil, Config{BaseBranch: "main"})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.repos = git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour)
	s.forge = forge.NewFactory("https://forge", forge.StaticToken("t"), false, "").WithWebURL("https://web")
	inv, err := s.InventoryForIdentity(context.Background(), auth.Identity{Token: tenantToken, Username: "u"})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(inv.Projects, func(p model.Project) bool { return p.Name == "team-a" })
	if i < 0 {
		t.Fatalf("team-a missing: %+v", inv.Projects)
	}
	if p := inv.Projects[i]; p.RepoPage != want || p.Repo != repo {
		t.Errorf("repo %q, page %q: want the clone URL and its page under the web base", p.Repo, p.RepoPage)
	}
}

// A project refused across namespaces tells a caller who may list namespaces
// cluster-wide why, platform repo or not, and anyone else one generic line,
// even about a namespace they see: on the frame, and on the projects every
// route resolves. All see it refused.
func TestARefusalsCauseIsToldToNamespaceListersAlone(t *testing.T) {
	for _, repo := range []string{platformRepo, ""} {
		refusalsByCaller(t, repo)
	}
}

func refusalsByCaller(t *testing.T, platform string) {
	t.Helper()
	const lister = "lister-token"
	fc := newFakeCluster(t)
	ns := func(name, proj, repo, path string) corev1.Namespace {
		n := corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name,
			Labels: map[string]string{"dotvirt.io/project": proj}, Annotations: map[string]string{"dotvirt.io/repo": repo}}}
		if path != "" {
			n.Annotations["dotvirt.io/path"] = path
		}
		return n
	}
	const repoTeamC = "https://forge/team-c.git"
	fc.namespaces = append(fc.namespaces,
		ns("team-b-ns", "team-b", repoTeamA, ""),
		ns("team-c-dev", "team-c", repoTeamC, "x"),
		ns("team-c-prod", "team-c", repoTeamC, "y"))
	fc.readsVMs = func(token, ns string) bool {
		return token == tenantToken && (ns == "team-a-dev" || ns == "team-c-dev") || token == lister && ns == "team-a-dev"
	}
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		return token == adminToken || token == lister && a.Verb == verbList && a.Resource == "namespaces" && a.Namespace == ""
	}
	s := fc.server(nil, Config{BaseBranch: "main", PlatformRepo: platform})

	const shared = "this repo is also another project's: give each project its own repo"
	const paths = "conflicting dotvirt.io/path annotations across the project's namespaces"
	want := map[string]map[string]string{
		tenantToken: {"team-a": project.NeedsPlatformAdmin, "team-c": project.NeedsPlatformAdmin},
		adminToken:  {"team-a": shared, "team-b": shared, "team-c": paths, "orphans": "no repo configured (set the dotvirt.io/repo annotation)"},
		// Sees team-a-dev alone, and reads team-b-ns's annotations anyway.
		lister: {"team-a": shared},
	}
	for token, w := range want {
		who := fmt.Sprintf("%s, platform repo %q", token, platform)
		inv, err := s.InventoryForIdentity(t.Context(), auth.Identity{Token: token, Username: token})
		if err != nil {
			t.Fatal(err)
		}
		frame := map[string]string{}
		for _, p := range inv.Projects {
			if p.Repo != "" {
				t.Errorf("%s: %s kept its repo %s", who, p.Name, p.Repo)
			}
			frame[p.Name] = p.Error
		}
		if !maps.Equal(frame, w) {
			t.Errorf("%s: frame errors = %v, want %v", who, frame, w)
		}

		id, c, err := s.userCluster(asUser(httptest.NewRequest(http.MethodGet, "/", nil), token))
		if err != nil {
			t.Fatal(err)
		}
		projs, err := s.projectsFor(t.Context(), id, c)
		if err != nil {
			t.Fatal(err)
		}
		routes := map[string]string{}
		for _, p := range projs {
			if p.Repo != "" {
				t.Errorf("%s: %s resolved with repo %s", who, p.Name, p.Repo)
			}
			routes[p.Name] = p.Error
		}
		if !maps.Equal(routes, w) {
			t.Errorf("%s: route errors = %v, want %v", who, routes, w)
		}
	}
}
