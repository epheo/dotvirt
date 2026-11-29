package api

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
)

// seedMergedRepo is a bare repo whose main holds base, then a forge merge of
// alice's branch writing change, titled title. Returns its file URL and the
// merge hash.
func seedMergedRepo(t *testing.T, base, change map[string]string, title string) (url, merge string) {
	t.Helper()
	dir := t.TempDir()
	bare, work := filepath.Join(dir, "repo.git"), filepath.Join(dir, "work")
	run := func(author string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if args[0] == "init" {
			cmd.Dir = dir
		}
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME="+author, "GIT_AUTHOR_EMAIL="+author+"@x", "GIT_COMMITTER_NAME=forge", "GIT_COMMITTER_EMAIL=forge@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(files map[string]string) {
		for path, content := range files {
			full := filepath.Join(work, filepath.FromSlash(path))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	run("admin", "init", "-q", "--bare", "-b", "main", bare)
	run("admin", "init", "-q", "-b", "main", work)
	write(base)
	run("admin", "add", "-A")
	run("admin", "commit", "-qm", "seed")
	run("admin", "checkout", "-qb", "feature")
	write(change)
	run("alice", "add", "-A")
	run("alice", "commit", "-qm", "wip")
	run("admin", "checkout", "-q", "main")
	run("admin", "merge", "-q", "--no-ff", "-m", "Merge pull request '"+title+"' (#7) from dotvirt/proposed/alice/p-1a2b into main", "feature")
	run("admin", "remote", "add", "origin", bare)
	run("admin", "push", "-q", "origin", "main")
	return "file://" + bare, run("admin", "rev-parse", "HEAD")
}

func vmManifest(ns, name string, cores int) string {
	return "apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: " + name + "\n  namespace: " + ns +
		"\nspec:\n  runStrategy: Always\n  template:\n    spec:\n      domain:\n        cpu:\n          cores: " + string(rune('0'+cores)) + "\n"
}

func netpolManifest(ns, name, app string) string {
	return "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: " + name + "\n  namespace: " + ns +
		"\nspec:\n  podSelector:\n    matchLabels:\n      app: " + app + "\n"
}

// A merge's subject speaks for every file it changed. An object's or a
// namespace's history shows it, and the PR it names, only to a caller who
// reads the whole repo: anyone else gets each commit's hash, author and date.
func TestNarrowHistoryWithholdsTheMergeSubject(t *testing.T) {
	const title = "add db-prod rule, resize web"
	tenantRepo, tenantMerge := seedMergedRepo(t, map[string]string{
		"team-a-dev/web.yaml":       vmManifest("team-a-dev", "web", 2),
		"team-a-dev/allow-web.yaml": netpolManifest("team-a-dev", "allow-web", "web"),
		"team-a-prod/db.yaml":       vmManifest("team-a-prod", "db", 2),
	}, map[string]string{
		"team-a-dev/web.yaml":       vmManifest("team-a-dev", "web", 4),
		"team-a-dev/allow-web.yaml": netpolManifest("team-a-dev", "allow-web", "web-v2"),
		"team-a-prod/db-prod.yaml":  netpolManifest("team-a-prod", "db-prod", "db"),
	}, title)
	const platformTitle = "uplink br-ext for team-secret"
	platformRepo, platformMerge := seedMergedRepo(t, map[string]string{"README.md": "seed\n"}, map[string]string{
		"uplinks/br-ext.yaml":      "apiVersion: nmstate.io/v1\nkind: NodeNetworkConfigurationPolicy\nmetadata:\n  name: br-ext\nspec:\n  desiredState: {}\n",
		"tenancy/team-secret.yaml": "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: team-secret\n",
	}, platformTitle)

	fc := newFakeCluster(t)
	fc.namespaces = nil
	for _, ns := range []string{"team-a-dev", "team-a-prod"} {
		fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: ns, Labels: map[string]string{"dotvirt.io/project": "team-a"}, Annotations: map[string]string{"dotvirt.io/repo": tenantRepo},
		}})
	}
	// tenant sees team-a-dev alone; kindless sees both namespaces but lists no
	// NetworkPolicy in team-a-prod; uplinker may create and list uplinks.
	fc.readsVMs = tenantReadsTeamA
	both := func(ns string) bool { return ns == "team-a-dev" || ns == "team-a-prod" }
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		switch token {
		case "kindless":
			return a.Verb == verbGet && a.Resource == "namespaces" && both(a.Namespace) ||
				a.Verb == verbList && a.Resource == "virtualmachines" && both(a.Namespace) ||
				a.Verb == verbList && a.Resource == "networkpolicies" && a.Namespace == "team-a-dev"
		case "uplinker":
			return (a.Verb == verbCreate || a.Verb == verbList) && a.Resource == model.KindNNCP.Plural && a.Namespace == ""
		}
		return token == adminToken
	}
	fc.serveKinds(model.KindNetpol, model.KindNNCP)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	c := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed")
	s := fc.server(c, Config{PlatformRepo: platformRepo, BaseBranch: "main"})

	read := func(token, path string) (string, []model.Commit) {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		var commits []model.Commit
		if err := json.Unmarshal(rec.Body.Bytes(), &commits); err != nil || len(commits) == 0 {
			t.Fatalf("%s as %s: %v %s", path, token, err, rec.Body.String())
		}
		return rec.Body.String(), commits
	}
	full := func(token, path, merge, want string) {
		t.Helper()
		_, commits := read(token, path)
		if m := commits[0]; m.Hash != merge || m.Title != want || m.PRNumber != 7 || m.Withheld {
			t.Errorf("%s as %s: %+v, want the merge whole", path, token, m)
		}
	}
	withheld := func(token, path, merge string, leaks ...string) {
		t.Helper()
		body, commits := read(token, path)
		for _, leak := range append(leaks, "prNumber", "Merge pull request") {
			if strings.Contains(body, leak) {
				t.Errorf("%s as %s carries %q: %s", path, token, leak, body)
			}
		}
		for _, c := range commits {
			if !c.Withheld || c.Title != "" || c.Message != "" || c.PRURL != "" || c.Hash == "" || c.When == "" {
				t.Errorf("%s as %s: %+v, want hash, author and date alone", path, token, c)
			}
		}
		if m := commits[0]; m.Hash != merge || m.Author != "alice" {
			t.Errorf("%s as %s: %+v, want the merge by alice", path, token, m)
		}
	}

	tenant := []string{
		"/api/vms/team-a-dev/web/history",
		"/api/objects/networkpolicy/team-a-dev/allow-web/history",
		"/api/projects/team-a/history?namespace=team-a-dev",
	}
	for _, path := range tenant {
		full(adminToken, path, tenantMerge, title)
		withheld(tenantToken, path, tenantMerge, "db-prod", "resize")
	}
	withheld("kindless", "/api/vms/team-a-dev/web/history", tenantMerge, "db-prod", "resize")
	full(adminToken, "/api/projects/team-a/history", tenantMerge, title)

	uplink := "/api/objects/uplink/cluster/br-ext/history"
	full(adminToken, uplink, platformMerge, platformTitle)
	withheld("uplinker", uplink, platformMerge, "team-secret")
}
