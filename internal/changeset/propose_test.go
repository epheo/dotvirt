package changeset

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/forge"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// proposeFixture wires a Coordinator over a seeded bare repo and a forge Factory
// pointed at an httptest server scripted by routes. The bare repo path doubles as
// proj.Repo: forge.For parses its last two segments as owner/repo, while the API
// calls hit srv regardless of host - so routes match on the path suffix.
type proposeFixture struct {
	c       *Coordinator
	repos   *git.RepoSet
	proj    project.ProjectInfo
	id      auth.Identity
	forgeAt string

	mu   sync.Mutex
	sent []sentRequest // every forge call, in order
}

type sentRequest struct{ method, path, body string }

// sentTo is the bodies of every method call to a path ending in suffix, in order.
func (f *proposeFixture) sentTo(method, suffix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.sent {
		if r.method == method && strings.HasSuffix(r.path, suffix) {
			out = append(out, r.body)
		}
	}
	return out
}

// platform is the platform tier over the fixture's repo: the project a
// tenant's namespaces and grants are committed to.
func (f *proposeFixture) platform() project.ProjectInfo {
	return project.ProjectInfo{Name: project.PlatformName, Repo: f.proj.Repo}
}

// target is a project whose repo lives on the fixture's own forge, which is what the
// coordinator requires before it will trust a probe of that repo.
func (f *proposeFixture) target(name string) project.ProjectInfo {
	return project.ProjectInfo{
		Name:       name,
		Repo:       f.forgeAt + "/dotvirt/" + name + ".git",
		Namespaces: []string{name},
	}
}

// route returns the response for a (method, path-suffix) pair, or 0 to fall through.
type route func(method, path string) (status int, body string, matched bool)

func newProposeFixture(t *testing.T, routes ...route) *proposeFixture {
	t.Helper()
	f := &proposeFixture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.sent = append(f.sent, sentRequest{r.Method, r.URL.Path, string(body)})
		f.mu.Unlock()
		// Every scripted list is one page long.
		if page, _ := strconv.Atoi(r.URL.Query().Get("page")); page > 1 {
			_, _ = w.Write([]byte("[]"))
			return
		}
		for _, rt := range routes {
			if status, body, ok := rt(r.Method, r.URL.Path); ok {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
				return
			}
		}
		// The forge's base/head pair lookup knows no PR unless a route says so.
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/pulls/main/") {
			http.NotFound(w, r)
			return
		}
		t.Errorf("unhandled forge call: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unhandled", http.StatusNotImplemented)
	}))
	t.Cleanup(srv.Close)

	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatalf("draft.Open: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	repos := git.NewRepoSet(ctx, "", "", nil, true, nil, time.Hour)
	// Browsers open the forge at another base than the API's: every link
	// handed out must start there.
	ff := forge.NewFactory(srv.URL, forge.StaticToken("tok"), false, "").WithWebURL("http://forge")
	f.c = New(store, repos, ff, nil, nil, nil, "main", "dotvirt/proposed")
	f.c.UseAuthorizer(allowAll{})
	f.repos = repos
	f.proj = project.ProjectInfo{Name: "p", Repo: seedBare(t)}
	f.id = auth.Identity{Username: "alice"}
	f.forgeAt = srv.URL
	return f
}

// An existing repo must not block New Project: refusing would burn the name for
// a retried run (the repo is created before the draft). But reuse must SAY so;
// only the warning tells a former install's leftover from a harmless retry.
func TestCreateProjectReusesExistingRepoWithWarning(t *testing.T) {
	f := newProposeFixture(t, when("GET", "team-a", http.StatusOK, "{}"))
	view, err := f.c.StageCreateProject(f.id, f.platform(), json.RawMessage(`{"name":"team-a","namespace":"team-a"}`), nil, nil)
	if err != nil {
		t.Fatalf("a pre-existing repo must be reused, not refused: %v", err)
	}
	if !strings.Contains(view.Warning, "existing repo") {
		t.Fatalf("reuse must warn about the existing repo's contents, got %q", view.Warning)
	}
}

// A freshly created repo carries no leftover contents, so no reuse warning.
func TestCreateProjectFreshRepoNoWarning(t *testing.T) {
	f := newProposeFixture(t,
		when("GET", "team-a", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				return http.StatusCreated, "{}", true
			}
			return 0, "", false
		})
	view, err := f.c.StageCreateProject(f.id, f.platform(), json.RawMessage(`{"name":"team-a","namespace":"team-a"}`), nil, nil)
	if err != nil {
		t.Fatalf("StageCreateProject: %v", err)
	}
	if view.Warning != "" {
		t.Fatalf("fresh repo must not warn, got %q", view.Warning)
	}
}

// A repo annotation that still resolves means the project is already managed.
func TestAdoptProjectRefusesResolvingRepo(t *testing.T) {
	f := newProposeFixture(t, when("GET", "team-a", http.StatusOK, "{}"))
	_, err := f.c.AdoptProject(f.id, f.platform(), f.target("team-a"), nil, nil)
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("want model.ErrConflict when the repo still resolves, got %v", err)
	}
}

// An annotation the forge no longer resolves is the reported dead end: refusing it left
// the project unreachable through every path. The probe 404s, so adoption proceeds and
// re-creates the repo.
func TestAdoptProjectRecreatesLostRepo(t *testing.T) {
	f := newProposeFixture(t, org, uncloned,
		when("GET", "team-a", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			// The fixture's owner comes from the seeded bare-repo path, so match the shape.
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				return http.StatusCreated, "{}", true
			}
			return 0, "", false
		})
	if _, err := f.c.AdoptProject(f.id, f.platform(), f.target("team-a"), nil, nil); err != nil {
		t.Fatalf("a lost repo must be re-created, not refused: %v", err)
	}
}

// A lost repo is re-created under its own name and owner, whatever the project
// is called: deriving either would move the project to another repo.
func TestAdoptProjectRecreatesTheRepoTheProjectNames(t *testing.T) {
	var at, body string
	f := newProposeFixture(t, org, uncloned, when("GET", "shop-manifests", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") {
				at = path
				return http.StatusCreated, "{}", true
			}
			return 0, "", false
		})
	target := f.target("team-a")
	target.Repo = f.forgeAt + "/acme/shop-manifests.git"
	if _, err := f.c.AdoptProject(f.id, f.platform(), target, nil, nil); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	for _, r := range f.sent {
		if r.method == "POST" && r.path == at {
			body = r.body
		}
	}
	if at != "/api/v1/orgs/acme/repos" || !strings.Contains(body, `"shop-manifests"`) {
		t.Errorf("created at %s: %s, want acme/shop-manifests", at, body)
	}
	entries, err := f.c.store.List(f.id.Username, project.PlatformName)
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Manifest, "acme/shop-manifests.git") {
		t.Errorf("staged %+v (%v), want the namespace kept on its own repo", entries, err)
	}
}

// A caller the gate refuses hears nothing of the forge, dry run included.
func TestAdoptProjectAsksTheForgeAfterTheGate(t *testing.T) {
	f := newProposeFixture(t, when("GET", "team-a", http.StatusOK, "{}"))
	f.c.UseAuthorizer(&rbac{deny: verbOn("create", "namespaces")})
	if _, err := f.c.PreviewAdoptProject(f.id, f.platform(), f.target("team-a"), nil, nil); !errors.Is(err, model.ErrForbidden) {
		t.Errorf("dry run: %v, want ErrForbidden", err)
	}
	if _, err := f.c.AdoptProject(f.id, f.platform(), f.target("team-a"), nil, nil); !errors.Is(err, model.ErrForbidden) {
		t.Errorf("adopt: %v, want ErrForbidden", err)
	}
	if len(f.sent) != 0 {
		t.Errorf("the forge was asked: %+v", f.sent)
	}
}

// Attaching a repoless project to a repo already there deploys what it holds.
func TestAdoptProjectWarnsOnReuse(t *testing.T) {
	f := newProposeFixture(t, when("GET", "team-a", http.StatusOK, "{}"))
	target := project.ProjectInfo{Name: "team-a", Namespaces: []string{"team-a"}}
	view, err := f.c.AdoptProject(f.id, f.platform(), target, nil, nil)
	if err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	if !strings.Contains(view.Warning, "existing repo") {
		t.Errorf("warning = %q, want the reuse said", view.Warning)
	}
}

// The dry run names what AdoptProject would do and both repos, and neither
// writes to the forge nor stages.
func TestPreviewAdoptProject(t *testing.T) {
	for _, tc := range []struct {
		name, repo string
		status     int
		want       model.RepoPlan
		err        error
	}{
		{"lost", "FORGE/dotvirt/team-a.git", http.StatusNotFound,
			model.RepoPlan{Action: model.RepoCreate, Repo: "http://forge/dotvirt/team-a", From: "FORGE/dotvirt/team-a.git"}, nil},
		{"moved", "https://old.example/acme/team-a.git", http.StatusOK,
			model.RepoPlan{Action: model.RepoRehome, Repo: "http://forge/acme/team-a", From: "https://old.example/acme/team-a.git"}, nil},
		{"still served", "FORGE/dotvirt/team-a.git", http.StatusOK, model.RepoPlan{}, model.ErrConflict},
		{"another forge's", "https://old.example/acme/team-a.git", http.StatusNotFound, model.RepoPlan{}, model.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProposeFixture(t, org, when("GET", "team-a", tc.status, "{}"))
			at := func(s string) string { return strings.Replace(s, "FORGE", f.forgeAt, 1) }
			target := project.ProjectInfo{Name: "team-a", Namespaces: []string{"team-a"}, Repo: at(tc.repo)}
			got, err := f.c.PreviewAdoptProject(f.id, f.platform(), target, nil, nil)
			tc.want.From = at(tc.want.From)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Errorf("plan = %+v, %v; want %+v, %v", got, err, tc.want, tc.err)
			}
			if entries, _ := f.c.store.List(f.id.Username, project.PlatformName); len(entries) != 0 {
				t.Errorf("a dry run staged %+v", entries)
			}
		})
	}
	t.Run("lost, its organization too", func(t *testing.T) {
		f := newProposeFixture(t, when("GET", "team-a", http.StatusNotFound, ""), func(m, path string) (int, string, bool) {
			return http.StatusNotFound, "", m == "GET" && path == "/api/v1/orgs/dotvirt"
		})
		if got, err := f.c.PreviewAdoptProject(f.id, f.platform(), f.target("team-a"), nil, nil); !errors.Is(err, model.ErrConflict) {
			t.Errorf("plan = %+v, %v; want the missing organization refused before a create fails on it", got, err)
		}
	})
	t.Run("repoless, one already there", func(t *testing.T) {
		f := newProposeFixture(t, when("GET", "team-a", http.StatusOK, "{}"))
		got, err := f.c.PreviewAdoptProject(f.id, f.platform(), project.ProjectInfo{Name: "team-a", Namespaces: []string{"team-a"}}, nil, nil)
		if err != nil || got.Action != model.RepoReuse || got.From != "" {
			t.Errorf("plan = %+v, %v; want a reuse", got, err)
		}
	})
}

// The namespace capture gates the claim, so it runs before the forge write: a
// refused namespace leaves no repo behind.
func TestAdoptProjectRefusalCreatesNoRepo(t *testing.T) {
	created := false
	f := newProposeFixture(t, org,
		when("GET", "team-a", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				created = true
				return http.StatusCreated, "{}", true
			}
			return 0, "", false
		})
	refuse := func(string) (*netgen.LiveNamespace, error) { return nil, model.ErrForbidden }
	if _, err := f.c.AdoptProject(f.id, f.proj, f.target("team-a"), nil, refuse); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("err = %v, want the capture's refusal", err)
	}
	if created {
		t.Fatal("a refused adoption created the project repo")
	}
}

// Whether the project exists is asked only once the gate passed, so a caller
// without the rights never learns it, and a refusal creates no repo.
func TestCreateProjectAsksExistenceAfterTheGate(t *testing.T) {
	created := false
	f := newProposeFixture(t,
		when("GET", "team-a", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				created = true
				return http.StatusCreated, "{}", true
			}
			return 0, "", false
		})
	exists := func(string) bool { return true }
	spec := json.RawMessage(`{"name":"team-a","namespace":"team-a"}`)
	f.c.UseAuthorizer(&rbac{deny: verbOn("create", "namespaces")})
	if _, err := f.c.StageCreateProject(f.id, f.platform(), spec, nil, exists); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("a caller the gate refuses: %v, want ErrForbidden", err)
	}
	f.c.UseAuthorizer(allowAll{})
	if _, err := f.c.StageCreateProject(f.id, f.platform(), spec, nil, exists); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("an existing project: %v, want ErrConflict", err)
	}
	if created {
		t.Fatal("a refused create made the project repo")
	}
}

// A lost repo's clone failure, cached by inventory builds before adoption,
// must not outlive dotvirt re-creating it: the seed and the first propose
// open it right away.
func TestAdoptProjectRetriesRecreatedRepoAtOnce(t *testing.T) {
	var repoURL string
	f := newProposeFixture(t, org,
		when("GET", "team-a", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				gitRun(t, filepath.Dir(repoURL), "clone", "-q", "--bare", seedBare(t), repoURL)
				return http.StatusCreated, "{}", true
			}
			// The new repo's starter-library offer.
			if m == "POST" && strings.HasSuffix(path, "/team-a/pulls") {
				return http.StatusCreated, `{"number":1}`, true
			}
			return 0, "", false
		})
	repoURL = filepath.Join(filepath.Dir(f.proj.Repo), "team-a.git")
	target := f.target("team-a")
	target.Repo = repoURL
	if _, _, err := f.repos.Get(repoURL, ""); err == nil {
		t.Fatal("the lost repo must fail to open before adoption")
	}

	if _, err := f.c.AdoptProject(f.id, f.platform(), target, nil, nil); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	if _, _, err := f.repos.Get(repoURL, ""); err != nil {
		t.Fatalf("re-created repo still served the cached failure: %v", err)
	}
}

// For keeps only the owner/repo, so a project on ANOTHER forge is probed by path here;
// when the probe misses, the real repo lives elsewhere and must not be re-homed to a
// fresh empty one.
func TestAdoptProjectRefusesRepoOnAnotherForge(t *testing.T) {
	f := newProposeFixture(t, when("GET", "team-a", http.StatusNotFound, ""))
	target := project.ProjectInfo{Name: "team-a", Namespaces: []string{"team-a"},
		Repo: "https://github.example/acme/team-a.git"}
	_, err := f.c.AdoptProject(f.id, f.platform(), target, nil, nil)
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("want model.ErrConflict for a repo this forge does not serve, got %v", err)
	}
}

// Foreign host, same owner/repo on this forge: the stranded aftermath of a host
// change. Re-home stages the host-free manifests; the PR is the migration.
func TestAdoptProjectRehomesForeignHostRepo(t *testing.T) {
	f := newProposeFixture(t, when("GET", "team-a", http.StatusOK, "{}"))
	target := project.ProjectInfo{Name: "team-a", Namespaces: []string{"team-a"},
		Repo: "https://old-forge.example/acme/team-a.git"}
	if _, err := f.c.AdoptProject(f.id, f.platform(), target, nil, nil); err != nil {
		t.Fatalf("a same-owner repo on this forge must re-home, not refuse: %v", err)
	}
	entries, err := f.c.store.List(f.id.Username, project.PlatformName)
	if err != nil {
		t.Fatalf("store.List: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want the namespace manifest staged, got %d entries", len(entries))
	}
	m := entries[0].Manifest
	if !strings.Contains(m, "acme/team-a.git") || strings.Contains(m, "old-forge.example") {
		t.Fatalf("staged ref must be host-free (owner/repo.git), got:\n%s", m)
	}
}

// uncloned answers the clone the starter-library offer makes of a repo the
// fixture only pretends to create.
func uncloned(m, path string) (int, string, bool) {
	return http.StatusNotFound, "", m == "GET" && strings.HasSuffix(path, "/info/refs")
}

// org answers that the forge holds every owner organization.
func org(m, path string) (int, string, bool) {
	return http.StatusOK, "{}", m == "GET" && strings.HasPrefix(path, "/api/v1/orgs/")
}

func when(method, suffix string, status int, body string) route {
	return func(m, path string) (int, string, bool) {
		if m == method && strings.HasPrefix(path, "/api/v1/repos/") && strings.HasSuffix(strings.TrimRight(path, "/"), suffix) {
			return status, body, true
		}
		return 0, "", false
	}
}

func (f *proposeFixture) stageAndPropose(t *testing.T) model.ProposeResult {
	t.Helper()
	req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{SetLabels: map[string]string{"env": "prod"}}}
	if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
		t.Fatalf("StageEdit: %v", err)
	}
	out, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{Title: "edit web"})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	return out
}

func (f *proposeFixture) draftCount(t *testing.T) int {
	t.Helper()
	entries, err := f.c.store.List(f.id.Username, f.proj.Name)
	if err != nil {
		t.Fatalf("store.List: %v", err)
	}
	return len(entries)
}

// webPR reports whether url is pull request n's page under the fixture's web
// base, whatever the forge's html_url says.
func webPR(url string, n int) bool {
	return strings.HasPrefix(url, "http://forge/") && strings.HasSuffix(url, "/pulls/"+strconv.Itoa(n))
}

// A fresh propose with no existing PR creates one; its URL is returned and the
// draft is cleared.
func TestProposeCreatesPR(t *testing.T) {
	f := newProposeFixture(t,
		when("GET", "/pulls", http.StatusOK, "[]"),
		when("POST", "/pulls", http.StatusCreated, `{"number":1,"state":"open","html_url":"http://forge/pulls/1"}`),
	)
	out := f.stageAndPropose(t)
	if !webPR(out.PRURL, 1) || out.Existing {
		t.Fatalf("got %+v, want fresh PR URL", out)
	}
	if n := f.draftCount(t); n != 0 {
		t.Fatalf("draft not cleared: %d entries", n)
	}
}

// The review's yes is enforced here, not only in the UI: a propose that does
// not acknowledge everything the merge would delete is refused before the
// forge hears of it, and passes once it does.
func TestProposeRefusesAnUnacknowledgedPrune(t *testing.T) {
	f := newProposeFixture(t,
		when("GET", "/pulls", http.StatusOK, "[]"),
		when("POST", "/pulls", http.StatusCreated, `{"number":1,"state":"open","html_url":"http://forge/pulls/1"}`),
	)
	f.proj.Namespaces = []string{"alpha"}
	f.c.UseAuthorizer(tellsIn{ns: []string{"alpha"}})
	shown := model.ObjectRef{Kind: "VirtualMachine", Namespace: "alpha", Name: "stray"}
	f.c.prune = fakePrune{shown, {Kind: "VirtualMachine", Namespace: "beta", Name: "hidden"}}
	req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{SetLabels: map[string]string{"env": "prod"}}}
	if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
		t.Fatalf("StageEdit: %v", err)
	}
	for _, ack := range []model.ProposeRequest{
		{Title: "edit web"},
		{Title: "edit web", PruneSet: model.PruneSet{Prune: []model.ObjectRef{shown}}},
		{Title: "edit web", PruneSet: model.PruneSet{PruneHidden: 1}},
	} {
		if _, err := f.c.Propose(f.id, f.proj, ack); !errors.Is(err, model.ErrConflict) {
			t.Fatalf("ack %+v: err = %v, want ErrConflict", ack, err)
		}
	}
	f.mu.Lock()
	sent := len(f.sent)
	f.mu.Unlock()
	if sent != 0 {
		t.Fatalf("a refused propose reached the forge: %d calls", sent)
	}
	out, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{Title: "edit web", PruneSet: model.PruneSet{Prune: []model.ObjectRef{shown}, PruneHidden: 1}})
	if err != nil || !webPR(out.PRURL, 1) {
		t.Fatalf("acknowledged propose: %+v, %v; want the PR", out, err)
	}
}

// Until Argo's view has loaded, what a merge deletes is unknown: propose
// waits for it rather than reading the silence as a safe merge.
func TestProposeWaitsForArgosView(t *testing.T) {
	f := newProposeFixture(t)
	f.c.prune = unloaded{}
	req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{SetLabels: map[string]string{"env": "prod"}}}
	if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
		t.Fatalf("StageEdit: %v", err)
	}
	if _, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{Title: "edit web"}); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) != 0 {
		t.Fatalf("a propose without Argo's view reached the forge: %d calls", len(f.sent))
	}
}

// A closed-not-merged PR on the reused branch is reopened, and its URL returned.
func TestProposeReopensClosedPR(t *testing.T) {
	f := newProposeFixture(t,
		when("POST", "/pulls", http.StatusConflict, "pull request already exists"),
		// GET /pulls?... -> the branch's closed PR. Head ref must match the
		// per-(user,project) branch the coordinator builds.
		whenList("GET", "/pulls", http.StatusOK, "closed", false),
		when("PATCH", "/pulls/4", http.StatusOK, `{"number":4,"state":"open","html_url":"http://forge/pulls/4"}`),
	)
	out := f.stageAndPropose(t)
	if !webPR(out.PRURL, 4) || !out.Existing {
		t.Fatalf("got %+v, want reopened existing PR #4", out)
	}
	// The branch was rebuilt from the draft alone, so the reopened PR must say
	// so rather than keep the text of what was turned down.
	if p := f.sentTo("PATCH", "/pulls/4"); len(p) != 1 || !strings.Contains(p[0], `"title":"edit web"`) || !strings.Contains(p[0], `"state":"open"`) {
		t.Fatalf("want one reopen carrying the new title, got %q", p)
	}
	if n := f.draftCount(t); n != 0 {
		t.Fatalf("draft not cleared: %d entries", n)
	}
}

// Where users open their own PRs dotvirt writes none: a propose pushes the
// branch and links its compare page, even past a closed PR it would reopen.
// The PR the user opens on that head is adopted and takes the changes off the
// draft; a later propose extends it without editing it.
func TestUsersOpenTheirPRs(t *testing.T) {
	head := proposedBranchFor("alice", "p")
	list := `[{"number":4,"state":"closed","html_url":"http://forge/pulls/4","base":{"ref":"main"},"head":{"ref":"` + head + `"}}]`
	var opened string
	f := newProposeFixture(t, func(m, path string) (int, string, bool) {
		switch {
		case m == "GET" && strings.HasSuffix(path, "/pulls"):
			return http.StatusOK, list, true
		case m == "GET" && strings.HasSuffix(path, "/pulls/7") && opened != "":
			return http.StatusOK, opened, true
		}
		return 0, "", false
	})
	f.c.WithUsersOpeningPRs(true)

	out := f.stageAndPropose(t)
	if out.PRNumber != 0 || out.CompareURL == "" {
		t.Fatalf("got %+v, want the pushed branch's compare URL", out)
	}
	if n := f.draftCount(t); n != 1 {
		t.Fatalf("the draft stays until a PR carries it, got %d entries", n)
	}
	if view, err := f.c.Get(f.id, f.proj); err != nil || view.CompareURL != out.CompareURL {
		t.Fatalf("the draft view must keep the compare URL: %v %q", err, view.CompareURL)
	}

	rec, _, err := f.c.store.Proposal("alice", "p")
	if err != nil || rec.Head == "" {
		t.Fatalf("record: %v %+v", err, rec)
	}
	if err := f.c.SettlePushed(f.proj.Repo, head, 7, "another-head", false); err != nil || f.draftCount(t) != 1 {
		t.Fatalf("a PR on another head adopts nothing: %v, %d entries", err, f.draftCount(t))
	}
	if err := f.c.SettlePushed(f.proj.Repo, head, 7, rec.Head, false); err != nil {
		t.Fatalf("SettlePushed: %v", err)
	}
	if n := f.draftCount(t); n != 0 {
		t.Fatalf("the adopted PR carries the draft, got %d entries", n)
	}
	if rec, _, _ = f.c.store.Proposal("alice", "p"); rec.PR != 7 {
		t.Fatalf("record PR = %d, want 7", rec.PR)
	}

	opened = `{"number":7,"state":"open","html_url":"http://forge/pulls/7","base":{"ref":"main"},"head":{"ref":"` + head + `","sha":"` + rec.Head + `"}}`
	list = "[" + opened + "]"
	req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{SetLabels: map[string]string{"tier": "web"}}}
	if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
		t.Fatalf("StageEdit: %v", err)
	}
	again, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{})
	if err != nil || again.PRNumber != 7 || !again.Existing {
		t.Fatalf("a later propose extends the user's PR: %v %+v", err, again)
	}
	if w := append(f.sentTo("POST", "/pulls"), f.sentTo("PATCH", "")...); len(w) != 0 {
		t.Fatalf("dotvirt wrote to a pull request: %q", w)
	}
}

// The user's PR may merge before dotvirt sees it open: its merge settles the
// draft and drops the record. A merged PR of the reused branch's earlier
// cycle carries another head and settles nothing.
func TestAUsersPRMergedBeforeAdoptionSettlesTheDraft(t *testing.T) {
	f := newProposeFixture(t, when("GET", "/pulls", http.StatusOK, "[]"))
	f.c.WithUsersOpeningPRs(true)
	f.stageAndPropose(t)
	branch := proposedBranchFor("alice", "p")
	rec, _, err := f.c.store.Proposal("alice", "p")
	if err != nil || rec.Head == "" {
		t.Fatalf("record: %v %+v", err, rec)
	}

	if err := f.c.SettlePushed(f.proj.Repo, branch, 3, "earlier-cycle", true); err != nil || f.draftCount(t) != 1 {
		t.Fatalf("an earlier cycle's merge settled the draft: %v, %d entries", err, f.draftCount(t))
	}
	if err := f.c.SettlePushed(f.proj.Repo, branch, 9, rec.Head, true); err != nil {
		t.Fatalf("SettlePushed: %v", err)
	}
	if n := f.draftCount(t); n != 0 {
		t.Fatalf("the merged PR carried the draft, %d entries left", n)
	}
	if _, ok, _ := f.c.store.Proposal("alice", "p"); ok {
		t.Error("the merged PR's record must go")
	}
	if view, _ := f.c.Get(f.id, f.proj); view.CompareURL != "" {
		t.Errorf("a merged branch keeps its compare link: %q", view.CompareURL)
	}
}

// A merged PR is not reopened; the user gets a compare URL and keeps the draft.
func TestProposeMergedFallsBackToCompare(t *testing.T) {
	f := newProposeFixture(t,
		when("POST", "/pulls", http.StatusConflict, "pull request already exists"),
		whenList("GET", "/pulls", http.StatusOK, "closed", true),
	)
	out := f.stageAndPropose(t)
	if out.PRURL != "" {
		t.Fatalf("got PRURL %q, want none for merged PR", out.PRURL)
	}
	if out.CompareURL == "" {
		t.Fatalf("want compare URL fallback, got %+v", out)
	}
	if n := f.draftCount(t); n != 1 {
		t.Fatalf("draft should be kept on fallback: %d entries", n)
	}
}

// A genuine CreatePR failure with no findable PR falls back to compare URL and
// keeps the draft for retry.
func TestProposeRealFailureFallsBackToCompare(t *testing.T) {
	f := newProposeFixture(t,
		when("POST", "/pulls", http.StatusInternalServerError, "boom"),
		when("GET", "/pulls", http.StatusOK, "[]"),
	)
	out := f.stageAndPropose(t)
	if out.PRURL != "" || out.CompareURL == "" {
		t.Fatalf("got %+v, want compare-URL fallback", out)
	}
	if n := f.draftCount(t); n != 1 {
		t.Fatalf("draft should be kept on failure: %d entries", n)
	}
}

// whenList answers a GET /pulls listing with a single PR whose head ref matches
// the coordinator's per-(user,project) branch, in the given state/merged combo.
func whenList(method, suffix string, status int, state string, merged bool) route {
	return func(m, path string) (int, string, bool) {
		if m != method || !strings.HasSuffix(strings.TrimRight(path, "/"), suffix) {
			return 0, "", false
		}
		head := proposedBranchFor("alice", "p")
		body := `[{"number":4,"state":"` + state + `","merged":` + boolStr(merged) +
			`,"html_url":"http://forge/pulls/4","base":{"ref":"main"},"head":{"ref":"` + head + `"}}]`
		return status, body, true
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// proposedBranchFor mirrors Coordinator.proposedBranch for the default prefix, so
// the test's stub PR head matches what Propose actually pushes.
func proposedBranchFor(user, proj string) string {
	c := &Reader{proposed: "dotvirt/proposed"}
	return c.proposedBranch(user, proj)
}

// A draft whose whole intent is already true in git (here: a delete staged
// against a stale mirror, with git losing the file before the propose) must
// SELF-HEAL: propose answers a classified error naming what happened, clears
// the draft, and opens no PR - not the masked internal error that wedged the
// user until they guessed to unstage the item.
func TestProposeSelfHealsSatisfiedDraft(t *testing.T) {
	f := newProposeFixture(t, when("GET", "/pulls", http.StatusOK, "[]")) // any other forge call fails the test

	if _, err := f.c.StageDelete(f.id, f.proj, "", "alpha", "web"); err != nil {
		t.Fatalf("StageDelete: %v", err)
	}
	// The deletion lands in git out-of-band before the propose.
	work := t.TempDir()
	gitRun(t, work, "clone", "-q", f.proj.Repo, ".")
	gitRun(t, work, "rm", "-q", "web.yaml")
	gitRun(t, work, "commit", "-qm", "external delete")
	gitRun(t, work, "push", "-q", "origin", "main")

	_, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{Title: "drop web"})
	if !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("want classified ErrInvalid, got %v", err)
	}
	if !strings.Contains(err.Error(), "already matches git") {
		t.Fatalf("error must say what happened, got %q", err)
	}
	if n := f.draftCount(t); n != 0 {
		t.Fatalf("draft must self-heal to empty, still has %d entries", n)
	}
}

// publish is the one way a fresh branch gets its PR: an open one is reused, a
// closed-unmerged one reopened before the push (Forgejo syncs a PR's head
// only while it is open), and one is created only when the branch has none -
// or its last PR merged, when a create the forge refuses falls back to the
// compare URL.
func TestPublish(t *testing.T) {
	head := proposedBranchFor("alice", "p")
	listed := func(state string, merged bool) forge.PR {
		pr := forge.PR{Number: 4, State: state, Merged: merged}
		pr.Head.Ref = head
		return pr
	}
	var pushedAtReopen atomic.Bool
	var f *proposeFixture
	cases := []struct {
		name         string
		routes       []route
		prior        forge.PR
		found        bool
		wantNumber   int
		wantExisting bool
		wantOK       bool
	}{
		{"open PR is reused", nil, listed("open", false), true, 4, true, true},
		{"closed PR is reopened before the push", []route{
			func(m, path string) (int, string, bool) {
				if m != "PATCH" || !strings.HasSuffix(path, "/pulls/4") {
					return 0, "", false
				}
				out, _ := exec.Command("git", "-C", f.proj.Repo, "branch", "--list", head).Output()
				pushedAtReopen.Store(len(out) > 0)
				return http.StatusOK, `{"number":4,"state":"open","html_url":"http://forge/pulls/4"}`, true
			},
		}, listed("closed", false), true, 4, true, true},
		{"no PR is created", []route{
			when("POST", "/pulls", http.StatusCreated, `{"number":1,"state":"open","html_url":"http://forge/pulls/1"}`),
		}, forge.PR{}, false, 1, false, true},
		{"merged PR leaves the compare URL", []route{
			when("POST", "/pulls", http.StatusConflict, "pull request already exists"),
		}, listed("closed", true), true, 0, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f = newProposeFixture(t, c.routes...)
			_, write, err := f.c.write(f.proj)
			if err != nil {
				t.Fatal(err)
			}
			items := []git.ChangesetItem{{Path: "new.yaml", NewContent: []byte("kind: ConfigMap\n")}}
			h := hand{write: write, fc: f.c.forgeFor(f.proj.Repo)}
			out, _, ok, err := f.c.publish(h, head, "m", "t", "b", items, c.prior, c.found, nil)
			if err != nil {
				t.Fatalf("publish: %v", err)
			}
			if ok != c.wantOK || out.PRNumber != c.wantNumber || out.Existing != c.wantExisting {
				t.Fatalf("got ok=%v %+v, want ok=%v #%d existing=%v", ok, out, c.wantOK, c.wantNumber, c.wantExisting)
			}
			if !ok && out.CompareURL == "" {
				t.Fatal("a missing PR must leave the compare URL")
			}
		})
	}
	if pushedAtReopen.Load() {
		t.Fatal("the reopen must land before the push")
	}
}

// Review state must track a PR whose head stands still: an approval lands and
// CI finishes without a push, and the next refresh shows both. Once the PR is
// settled (head, activity and a finished CI all unchanged) a refresh reads the
// list alone.
// The merge poll names a merged PR by its branch even once the branch is
// deleted: Forgejo then reports the PR's own ref, and the branch only in the
// label.
func TestRecentlyMergedKeepsADeletedBranch(t *testing.T) {
	head := proposedBranchFor("alice", "p")
	at := time.Now().UTC().Format(time.RFC3339)
	f := newProposeFixture(t,
		when("GET", "/pulls", http.StatusOK, `[{"number":9,"state":"closed","merged":true,"merged_at":"`+at+
			`","merge_commit_sha":"c0ffee09","html_url":"http://forge/pulls/9","title":"edit web","user":{"login":"dotvirt-bot"},`+
			`"base":{"ref":"main"},"head":{"ref":"refs/pull/9/head","label":"`+head+`"}}]`))
	ms, err := f.c.RecentlyMerged(f.proj, time.Now().Add(-time.Hour))
	if err != nil || len(ms) != 1 {
		t.Fatalf("RecentlyMerged: %v %+v", err, ms)
	}
	if ms[0].Branch != head || ms[0].By != "alice" || ms[0].Commit != "c0ffee09" {
		t.Fatalf("merge = %+v, want branch %s by alice, merged with c0ffee09", ms[0], head)
	}
}

// A fork may name its branch after anyone's proposal branch: its PR is the
// poster's, in the open lane and the merge feed alike.
func TestAForkPRIsItsPosters(t *testing.T) {
	head := proposedBranchFor("alice", "p")
	at := time.Now().UTC().Format(time.RFC3339)
	pr := func(state string, merged bool) string {
		return `[{"number":9,"state":"` + state + `","merged":` + boolStr(merged) + `,"merged_at":"` + at +
			`","html_url":"http://forge/pulls/9","title":"x","user":{"login":"mallory"},` +
			`"base":{"ref":"main","repo_id":1},"head":{"ref":"` + head + `","sha":"aaa","repo_id":2}}]`
	}
	open := newProposeFixture(t, when("GET", "/pulls", http.StatusOK, pr("open", false)),
		when("GET", "/branch_protections", http.StatusOK, `[]`),
		when("GET", "/reviews", http.StatusOK, `[]`),
		when("GET", "/status", http.StatusOK, `{"state":"success","total_count":1}`))
	rows, err := open.c.OpenProposals(open.proj)
	if err != nil || len(rows) != 1 {
		t.Fatalf("OpenProposals: %v %+v", err, rows)
	}
	if r := rows[0]; r.By != "mallory" || r.Branch != "" || r.Head != "" || r.Revert {
		t.Errorf("fork row = %+v, want mallory's with no branch", r)
	}
	merged := newProposeFixture(t, when("GET", "/pulls", http.StatusOK, pr("closed", true)))
	ms, err := merged.c.RecentlyMerged(merged.proj, time.Now().Add(-time.Hour))
	if err != nil || len(ms) != 1 {
		t.Fatalf("RecentlyMerged: %v %+v", err, ms)
	}
	if ms[0].By != "mallory" || ms[0].Branch != "" {
		t.Errorf("fork merge = %+v, want mallory's with no branch", ms[0])
	}
}

func TestOpenProposalsRefreshesUnchangedHead(t *testing.T) {
	head := proposedBranchFor("alice", "p")
	var reviews, status, updated string
	var reads int
	f := newProposeFixture(t,
		func(m, path string) (int, string, bool) {
			if m != "GET" {
				return 0, "", false
			}
			switch {
			case strings.HasSuffix(path, "/pulls"):
				return http.StatusOK, `[{"number":4,"state":"open","html_url":"http://forge/pulls/4","title":"edit web","updated_at":"` + updated +
					`","base":{"ref":"main"},"head":{"ref":"` + head + `","sha":"aaa"}}]`, true
			case strings.HasSuffix(path, "/branch_protections"):
				return http.StatusOK, `[]`, true
			case strings.Contains(path, "/reviews"):
				reads++
				return http.StatusOK, reviews, true
			case strings.Contains(path, "/status"):
				reads++
				return http.StatusOK, status, true
			}
			return 0, "", false
		})

	refresh := func() model.Proposal {
		t.Helper()
		prs, err := f.c.OpenProposals(f.proj)
		if err != nil || len(prs) != 1 {
			t.Fatalf("OpenProposals: %v (%d rows)", err, len(prs))
		}
		return prs[0]
	}

	reviews, status, updated = `[]`, `{"state":"pending","total_count":1}`, "2026-01-01T00:00:00Z"
	if p := refresh(); p.Approvals != 0 || p.Checks != "pending" {
		t.Fatalf("first refresh = approvals %d checks %q", p.Approvals, p.Checks)
	}
	reviews, status, updated = `[{"state":"APPROVED","user":{"login":"bob"}}]`, `{"state":"success","total_count":1}`, "2026-01-01T00:01:00Z"
	if p := refresh(); p.Approvals != 1 || p.Checks != "success" {
		t.Fatalf("an approval and a finished CI on the same head must show: approvals %d checks %q", p.Approvals, p.Checks)
	}
	before := reads
	if p := refresh(); p.Approvals != 1 || p.Checks != "success" {
		t.Fatalf("settled state must persist: approvals %d checks %q", p.Approvals, p.Checks)
	}
	if reads != before {
		t.Fatalf("a settled PR must not be re-read, got %d extra forge calls", reads-before)
	}
}

// An adopted namespace keeps what it already carries: Argo applies an omitted
// label as its removal, and OVN refuses removing the primary-network label.
func TestCreateProjectKeepsExistingNamespaceMetadata(t *testing.T) {
	f := newProposeFixture(t,
		when("GET", "tenant-a", http.StatusNotFound, ""),
		func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				return http.StatusCreated, "{}", true
			}
			return 0, "", false
		})
	live := func(string) (*netgen.LiveNamespace, error) {
		return &netgen.LiveNamespace{Labels: map[string]string{"tenant": "a", "k8s.ovn.org/primary-user-defined-network": ""}}, nil
	}
	view, err := f.c.StageCreateProject(f.id, f.platform(), json.RawMessage(`{"name":"tenant-a","namespace":"tenant-a"}`), live, nil)
	if err != nil {
		t.Fatalf("StageCreateProject: %v", err)
	}
	if len(view.Items) != 1 {
		t.Fatalf("want the namespace alone staged, got %d items", len(view.Items))
	}
	y := view.Items[0].YAML
	for _, want := range []string{"tenant: a", `k8s.ovn.org/primary-user-defined-network: ""`, "dotvirt.io/project: tenant-a"} {
		if !strings.Contains(y, want) {
			t.Errorf("staged namespace must carry %q:\n%s", want, y)
		}
	}
}

// A VM Network on a namespace that already exists is refused before the repo is
// created: OVN allows the primary-network label only at creation, and a refusal
// must not burn the name. The fixture fails on any forge call.
func TestCreateProjectRefusesVMNetworkOnExistingNamespace(t *testing.T) {
	f := newProposeFixture(t)
	live := func(string) (*netgen.LiveNamespace, error) { return &netgen.LiveNamespace{}, nil }
	_, err := f.c.StageCreateProject(f.id, f.platform(),
		json.RawMessage(`{"name":"tenant-a","namespace":"tenant-a","vmNetwork":{"name":"vm-net","subnet":"10.40.0.0/24"}}`), live, nil)
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
}

// Where the install publishes, a project starting on the cluster's own
// network gets its publish namespace beside its first one, labeled for it and
// never into it. One with a VM Network gets none, one the cluster holds for
// it already stays, and a namespace by that name held otherwise, a user's own
// project among them, is refused before the repo exists.
func TestCreateProjectStagesItsPublishNamespace(t *testing.T) {
	createRepo := func(m, path string) (int, string, bool) {
		if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
			return http.StatusCreated, "{}", true
		}
		return 0, "", false
	}
	stage := func(spec string, live LiveNamespaces) (map[string]string, error) {
		f := newProposeFixture(t, when("GET", "tenant-a", http.StatusNotFound, ""), createRepo)
		f.c.WithPublishing(pubSettings)
		view, err := f.c.StageCreateProject(f.id, f.platform(), json.RawMessage(spec), live, nil)
		return stagedYAML(t, view), err
	}
	items, err := stage(`{"name":"tenant-a"}`, nil)
	if err != nil {
		t.Fatalf("StageCreateProject: %v", err)
	}
	pub, ok := items["tenant-a-publish"]
	if !ok || !strings.Contains(pub, tenancy.PublishLabel+": tenant-a") || strings.Contains(pub, "dotvirt.io/project") {
		t.Errorf("staged %v; publish namespace:\n%s", slices.Sorted(maps.Keys(items)), pub)
	}
	items, err = stage(`{"name":"tenant-a","vmNetwork":{"name":"vm-net","subnet":"10.40.0.0/24"}}`, nil)
	if _, ok := items["tenant-a-publish"]; err != nil || ok {
		t.Errorf("VM Network: %v, staged %v; want no publish namespace", err, slices.Sorted(maps.Keys(items)))
	}
	held := func(labels map[string]string, annotations ...string) LiveNamespaces {
		return func(name string) (*netgen.LiveNamespace, error) {
			if name == "tenant-a-publish" {
				ln := &netgen.LiveNamespace{Labels: labels, Annotations: map[string]string{}}
				for _, a := range annotations {
					ln.Annotations[a] = "mallory"
				}
				return ln, nil
			}
			return nil, nil
		}
	}
	items, err = stage(`{"name":"tenant-a"}`, held(map[string]string{tenancy.PublishLabel: "tenant-a"}))
	if _, ok := items["tenant-a-publish"]; err != nil || ok {
		t.Errorf("held already: %v, staged %v; want it left as it is", err, slices.Sorted(maps.Keys(items)))
	}
	for _, live := range []LiveNamespaces{
		held(map[string]string{"team": "x"}),
		held(map[string]string{tenancy.PublishLabel: "tenant-a"}, tenancy.RequesterAnnotation),
	} {
		f := newProposeFixture(t)
		f.c.WithPublishing(pubSettings)
		if _, err := f.c.StageCreateProject(f.id, f.platform(), json.RawMessage(`{"name":"tenant-a"}`), live, nil); !errors.Is(err, model.ErrConflict) {
			t.Errorf("held otherwise, or a user's own project: %v, want ErrConflict", err)
		}
	}
}

// A project's VM Network spans its namespaces: New Project stages the
// network, its first namespace on it, and its publish namespace on it too, so
// the Gateway reaches the project's Services. A project network on an
// existing namespace is refused before the repo exists.
func TestCreateProjectWithItsVMNetwork(t *testing.T) {
	f := newProposeFixture(t, when("GET", "tenant-a", http.StatusNotFound, ""), func(m, path string) (int, string, bool) {
		if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
			return http.StatusCreated, "{}", true
		}
		return 0, "", false
	})
	f.c.WithPublishing(pubSettings)
	view, err := f.c.StageCreateProject(f.id, f.platform(), json.RawMessage(`{"name":"tenant-a","projectNetwork":{"name":"tenant-a-net","subnet":"10.40.0.0/16"}}`), nil, nil)
	if err != nil {
		t.Fatalf("StageCreateProject: %v", err)
	}
	items := stagedYAML(t, view)
	for name, wants := range map[string][]string{
		"tenant-a":         {tenancy.NetworkLabel + ": tenant-a", "k8s.ovn.org/primary-user-defined-network", "dotvirt.io/project: tenant-a"},
		"tenant-a-net":     {"kind: ClusterUserDefinedNetwork", tenancy.NetworkLabel + ": tenant-a", "role: Primary"},
		"tenant-a-publish": {tenancy.PublishLabel + ": tenant-a", tenancy.NetworkLabel + ": tenant-a", "k8s.ovn.org/primary-user-defined-network"},
	} {
		for _, want := range wants {
			if !strings.Contains(items[name], want) {
				t.Errorf("%s lacks %q:\n%s", name, want, items[name])
			}
		}
	}
	if strings.Contains(items["tenant-a"], "kind: UserDefinedNetwork") {
		t.Errorf("the first namespace got a network of its own:\n%s", items["tenant-a"])
	}
	g := newProposeFixture(t)
	live := func(string) (*netgen.LiveNamespace, error) { return &netgen.LiveNamespace{}, nil }
	if _, err := g.c.StageCreateProject(g.id, g.platform(), json.RawMessage(`{"name":"tenant-a","projectNetwork":{"name":"n","subnet":"10.40.0.0/16"}}`), live, nil); !errors.Is(err, model.ErrConflict) {
		t.Errorf("a project network on an existing namespace: %v, want ErrConflict", err)
	}
}

// The preview lists what staging would, restart flags included, and stages
// nothing; the staged edit then rides the view so an editor can extend it.
func TestPreviewEditStagesNothing(t *testing.T) {
	f := newProposeFixture(t)
	cpu := 64
	changes, err := f.c.PreviewEdit(f.id, f.proj, "alpha", "web", model.VMEdit{CPUCores: &cpu, SetLabels: map[string]string{"env": "prod"}})
	if err != nil {
		t.Fatalf("PreviewEdit: %v", err)
	}
	restart := map[string]bool{}
	for _, c := range changes {
		restart[c.Field] = c.Restart
	}
	if !restart["CPU"] || restart["Label env"] {
		t.Fatalf("want CPU to restart and the label not to, got %+v", changes)
	}
	if n := f.draftCount(t); n != 0 {
		t.Fatalf("preview staged %d entries", n)
	}
	if _, err := f.c.PreviewEdit(f.id, f.proj, "alpha", "ghost", model.VMEdit{CPUCores: &cpu}); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("a VM git does not declare: want ErrNotFound, got %v", err)
	}

	off := string(model.PowerOff)
	req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{Power: &off}}
	if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
		t.Fatalf("StageEdit: %v", err)
	}
	view, err := f.c.Get(f.id, f.proj)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(view.Items) != 1 || view.Items[0].Edit == nil || view.Items[0].Edit.Power == nil || *view.Items[0].Edit.Power != off {
		t.Fatalf("the staged edit must ride the view, got %+v", view.Items)
	}
}

// Staging goes on while a propose pushes: what lands meanwhile, new or a
// restage of a committed entry, is not in the PR and must stay staged.
func TestProposeKeepsWhatWasStagedDuringThePush(t *testing.T) {
	var during func()
	f := newProposeFixture(t,
		when("GET", "/pulls", http.StatusOK, "[]"),
		func(m, path string) (int, string, bool) {
			if m != "POST" || !strings.HasSuffix(path, "/pulls") {
				return 0, "", false
			}
			during()
			return http.StatusCreated, `{"number":1,"state":"open","html_url":"http://forge/pulls/1"}`, true
		})
	off := string(model.PowerOff)
	during = func() {
		if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{Power: &off}}); err != nil {
			t.Errorf("StageEdit during the push: %v", err)
		}
		if err := f.c.store.Stage(f.id.Username, f.proj.Name, draft.Entry{Kind: draft.KindDelete, Namespace: "alpha", Name: "db", SourceFile: "db.yaml"}); err != nil {
			t.Errorf("stage during the push: %v", err)
		}
	}
	f.stageAndPropose(t)
	entries, err := f.c.store.List(f.id.Username, f.proj.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name != "db" || entries[1].Edit == nil || entries[1].Edit.Power == nil {
		t.Fatalf("want the restaged web and the new db kept, got %+v", entries)
	}
}

// A forge that cannot say whether the branch has an open PR stops the
// propose before the push: guessing "none" would rebuild an open PR's branch.
func TestProposeWithoutAForgeAnswerPushesNothing(t *testing.T) {
	f := newProposeFixture(t, when("GET", "/pulls", http.StatusBadGateway, "down"))
	req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{SetLabels: map[string]string{"env": "prod"}}}
	if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
		t.Fatal(err)
	}
	if _, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{}); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
	if out, _ := exec.Command("git", "-C", f.proj.Repo, "branch", "--list", "dotvirt/*").Output(); len(out) != 0 {
		t.Fatalf("nothing may be pushed, got %q", out)
	}
	if n := f.draftCount(t); n != 1 {
		t.Fatalf("the draft must stay, got %d entries", n)
	}
}

// The lookup before a propose reads the forge as dotvirt: its 404 names the
// project's repo by the project, never by URL, and its 401 or 403 says
// dotvirt was refused, which proposing again does not fix.
func TestProposeForgeFailureNamesOnlyItsClass(t *testing.T) {
	for _, tc := range []struct {
		status int
		kind   error
		says   string
	}{
		{http.StatusNotFound, model.ErrNotFound, "the forge has no repo for project p; nothing was pushed and the draft is kept"},
		{http.StatusForbidden, model.ErrUnavailable, "repo for project p: the forge refused the console (403)"},
		{http.StatusServiceUnavailable, model.ErrUnavailable, "repo for project p: the forge failed (503); try again in a moment"},
	} {
		f := newProposeFixture(t, when("GET", "/pulls", tc.status, leakyForgeBody))
		req := model.EditRequest{SourceFile: "web.yaml", VMEdit: model.VMEdit{SetLabels: map[string]string{"env": "prod"}}}
		if _, err := f.c.StageEdit(f.id, f.proj, "alpha", "web", req); err != nil {
			t.Fatal(err)
		}
		_, err := f.c.Propose(f.id, f.proj, model.ProposeRequest{})
		if !errors.Is(err, tc.kind) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("forge %d: err = %v, want %v saying %q", tc.status, err, tc.kind, tc.says)
		}
		wantNoForgeInternals(t, err, f.forgeAt)
		if strings.Contains(err.Error(), f.proj.Repo) {
			t.Errorf("forge %d: err %q names the repo URL", tc.status, err)
		}
	}
}

// Adopting a project probes its repo on the forge, and creating one makes
// it: either failure reads as its class, never as the forge's answer, and
// never as the caller's own 403.
func TestTenantRepoForgeFailureNamesOnlyItsClass(t *testing.T) {
	createAnswers := func(status int) route {
		return func(m, path string) (int, string, bool) {
			if m == "POST" && strings.HasPrefix(path, "/api/v1/orgs/") && strings.HasSuffix(path, "/repos") {
				return status, leakyForgeBody, true
			}
			return 0, "", false
		}
	}
	spec := json.RawMessage(`{"name":"team-a","namespace":"team-a"}`)
	for _, tc := range []struct {
		name string
		run  func(f *proposeFixture) error
		kind error
		says string
		rts  []route
	}{
		{"adopt, probe fails", func(f *proposeFixture) error {
			_, err := f.c.AdoptProject(f.id, f.platform(), f.target("team-a"), nil, nil)
			return err
		}, model.ErrUnavailable, "repo for project team-a: the forge failed (500)",
			[]route{when("GET", "team-a", http.StatusInternalServerError, leakyForgeBody)}},
		{"create, token refused", func(f *proposeFixture) error {
			_, err := f.c.StageCreateProject(f.id, f.platform(), spec, nil, nil)
			return err
		}, model.ErrUnavailable, "organization for project repos: the forge refused the console (403)",
			[]route{when("GET", "team-a", http.StatusNotFound, ""), createAnswers(http.StatusForbidden)}},
		{"create, no organization", func(f *proposeFixture) error {
			_, err := f.c.StageCreateProject(f.id, f.platform(), spec, nil, nil)
			return err
		}, model.ErrNotFound, "the forge has no organization for project repos",
			[]route{when("GET", "team-a", http.StatusNotFound, ""), createAnswers(http.StatusNotFound)}},
	} {
		f := newProposeFixture(t, tc.rts...)
		err := tc.run(f)
		if !errors.Is(err, tc.kind) || errors.Is(err, model.ErrForbidden) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: err = %v, want %v saying %q", tc.name, err, tc.kind, tc.says)
		}
		wantNoForgeInternals(t, err, f.forgeAt)
	}
}

func revParse(t *testing.T, repo, rev string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "rev-parse", rev).Output()
	if err != nil {
		t.Fatalf("rev-parse %s: %v", rev, err)
	}
	return strings.TrimSpace(string(out))
}

// A repo without CI reports no status at all. Once the PR has been quiet past
// the CI grace, that is settled too: a refresh reads the list alone. A PR
// touched moments ago is still re-read, as CI may not have reported yet.
func TestOpenProposalsSettlesWithoutCI(t *testing.T) {
	head := proposedBranchFor("alice", "p")
	var reads atomic.Int32
	var updated atomic.Value
	f := newProposeFixture(t,
		func(m, path string) (int, string, bool) {
			if m != "GET" {
				return 0, "", false
			}
			switch {
			case strings.HasSuffix(path, "/pulls"):
				return http.StatusOK, `[{"number":4,"state":"open","html_url":"http://forge/pulls/4","updated_at":"` + updated.Load().(string) +
					`","base":{"ref":"main"},"head":{"ref":"` + head + `","sha":"aaa"}}]`, true
			case strings.HasSuffix(path, "/branch_protections"):
				return http.StatusOK, `[]`, true
			case strings.Contains(path, "/reviews"):
				reads.Add(1)
				return http.StatusOK, `[]`, true
			case strings.Contains(path, "/status"):
				reads.Add(1)
				return http.StatusOK, `{"state":"","total_count":0}`, true
			}
			return 0, "", false
		})
	refresh := func() {
		t.Helper()
		if _, err := f.c.OpenProposals(f.proj); err != nil {
			t.Fatal(err)
		}
	}
	updated.Store(time.Now().UTC().Format(time.RFC3339))
	refresh()
	before := reads.Load()
	refresh()
	if reads.Load() == before {
		t.Fatal("a PR touched moments ago must be re-read: its CI may not have reported yet")
	}
	updated.Store("2026-01-01T00:00:00Z")
	refresh()
	before = reads.Load()
	refresh()
	if n := reads.Load() - before; n != 0 {
		t.Fatalf("a quiet PR with no CI must settle, got %d extra forge calls", n)
	}
}
