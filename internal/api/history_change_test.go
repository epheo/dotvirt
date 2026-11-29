package api

import (
	"net/http"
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

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
)

// seedCommits is a bare repo whose main holds each of steps as one commit, a
// file's empty content removing it, and side's one commit on a branch of its
// own off the last. Returns its file URL, each step's hash and side's.
func seedCommits(t *testing.T, side map[string]string, steps ...map[string]string) (url string, hashes []string, sideHash string) {
	t.Helper()
	dir := t.TempDir()
	bare, work := filepath.Join(dir, "repo.git"), filepath.Join(dir, "work")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if args[0] == "init" {
			cmd.Dir = dir
		}
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=alice", "GIT_AUTHOR_EMAIL=alice@x", "GIT_COMMITTER_NAME=forge", "GIT_COMMITTER_EMAIL=forge@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(files map[string]string, msg string) string {
		for path, content := range files {
			full := filepath.Join(work, filepath.FromSlash(path))
			if content == "" {
				if err := os.Remove(full); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		run("add", "-A")
		run("commit", "-qm", msg)
		return run("rev-parse", "HEAD")
	}
	run("init", "-q", "--bare", "-b", "main", bare)
	run("init", "-q", "-b", "main", work)
	for i, files := range steps {
		hashes = append(hashes, commit(files, "step "+string(rune('0'+i))+": resize web, open db-prod"))
	}
	run("checkout", "-qb", "dotvirt/proposed/bob/team-a-1a2b")
	sideHash = commit(side, "bob's unmerged change")
	run("remote", "add", "origin", bare)
	run("push", "-q", "origin", "main", "dotvirt/proposed/bob/team-a-1a2b")
	return "file://" + bare, hashes, sideHash
}

func nadManifest(name string, vlan int) string {
	return "apiVersion: k8s.cni.cncf.io/v1\nkind: NetworkAttachmentDefinition\nmetadata:\n  name: " + name +
		"\n  namespace: team-a-dev\nspec:\n  config: '{\"vlan\": " + string(rune('0'+vlan)) + "}'\n"
}

func udnManifest(name string, octet int) string {
	return "apiVersion: k8s.ovn.org/v1\nkind: UserDefinedNetwork\nmetadata:\n  name: " + name +
		"\n  namespace: team-a-dev\nspec:\n  topology: Layer2\n  layer2:\n    role: Secondary\n    subnets: [10." + string(rune('0'+octet)) + ".0.0/24]\n"
}

// An object's history opens each change of that object alone: its own
// document before and after, cut from whatever files the commit touched, to
// whoever reads its history, never another document of the same file.
func TestObjectChangeIsTheObjectsOwnDocument(t *testing.T) {
	pair := func(web, db int) string {
		return vmManifest("team-a-dev", "web", web) + "---\n" + vmManifest("team-a-prod", "db", db)
	}
	repo, c, side := seedCommits(t, map[string]string{"team-a-dev/pair.yaml": pair(9, 6)},
		map[string]string{
			"team-a-dev/pair.yaml":      pair(2, 2),
			"team-a-dev/allow-web.yaml": netpolManifest("team-a-dev", "allow-web", "web"),
			"team-a-dev/cache.yaml":     vmManifest("team-a-dev", "cache", 2),
			"team-a-dev/lan.yaml":       nadManifest("lan", 1),
			"team-a-dev/twin-nad.yaml":  nadManifest("twin", 1),
			"team-a-dev/twin-udn.yaml":  udnManifest("twin", 1),
		},
		// The commit under test: a two-document file, two namespaces, and
		// other files beside it.
		map[string]string{
			"team-a-dev/pair.yaml":      pair(4, 8),
			"team-a-dev/allow-web.yaml": netpolManifest("team-a-dev", "allow-web", "web-v2"),
			"team-a-dev/api.yaml":       vmManifest("team-a-dev", "api", 1),
			"team-a-dev/cache.yaml":     "",
			"team-a-dev/lan.yaml":       nadManifest("lan", 2),
			"team-a-dev/twin-nad.yaml":  nadManifest("twin", 2),
			"team-a-dev/twin-udn.yaml":  udnManifest("twin", 2),
		},
		map[string]string{
			"team-a-dev/pair.yaml":  pair(4, 6),
			"team-a-dev/cache.yaml": vmManifest("team-a-dev", "cache", 3),
			"team-a-dev/api.yaml":   "",
			"team-a-dev/apps.yaml":  vmManifest("team-a-dev", "api", 1),
		},
	)

	fc := newFakeCluster(t)
	fc.namespaces = nil
	for _, ns := range []string{"team-a-dev", "team-a-prod"} {
		fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: ns, Labels: map[string]string{"dotvirt.io/project": "team-a"}, Annotations: map[string]string{"dotvirt.io/repo": repo},
		}})
	}
	// tenant reads team-a-dev alone; kindless lists its VMs but no
	// NetworkPolicy; udnonly and nadonly list its VMs and one network kind.
	fc.readsVMs = tenantReadsTeamA
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		lists := func(resources ...string) bool {
			return a.Namespace == "team-a-dev" && (a.Verb == verbGet && a.Resource == "namespaces" || a.Verb == verbList && slices.Contains(resources, a.Resource))
		}
		switch token {
		case "kindless":
			return lists("virtualmachines")
		case "udnonly":
			return lists("virtualmachines", model.KindUDN.Plural)
		case "nadonly":
			return lists("virtualmachines", model.KindNAD.Plural)
		}
		return token == adminToken
	}
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	s := fc.server(changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed"), Config{BaseBranch: "main"})

	vm := func(ns, name, hash string) string { return "/api/vms/" + ns + "/" + name + "/history/" + hash }
	change := func(token, path string, leaks ...string) model.ObjectChange {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		for _, leak := range append(leaks, "resize web", "step ") {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("%s as %s carries %q: %s", path, token, leak, rec.Body.String())
			}
		}
		return decodeBody[model.ObjectChange](t, rec)
	}
	item := func(path string, got model.ObjectChange, kind string) model.DraftItem {
		t.Helper()
		if got.Item == nil || got.Item.Kind != kind || got.From != "" || got.To != "" {
			t.Fatalf("%s = %+v, want a %s in place", path, got, kind)
		}
		return *got.Item
	}

	// Edited, beside a sibling in another namespace that changed too.
	path := vm("team-a-dev", "web", c[1])
	web := item(path, change(tenantToken, path, "team-a-prod", "name: db", "web-v2", "name: api", "cores: 8"), "edit")
	if !strings.Contains(web.BaseYAML, "cores: 2") || !strings.Contains(web.YAML, "cores: 4") || !strings.Contains(web.YAML, "name: web") ||
		len(web.Changes) != 1 || web.Changes[0].Field != "CPU" {
		t.Errorf("web at the commit = %+v, want its own 2 then 4 cores", web)
	}
	path = vm("team-a-prod", "db", c[1])
	db := item(path, change(adminToken, path, "name: web", "cores: 4"), "edit")
	if !strings.Contains(db.BaseYAML, "cores: 2") || !strings.Contains(db.YAML, "cores: 8") {
		t.Errorf("db at the commit = %+v, want its own 2 then 8 cores", db)
	}

	// Added, and removed (re-added since, so its history reaches the commit).
	path = vm("team-a-dev", "api", c[1])
	if api := item(path, change(tenantToken, path, "team-a-prod"), "create"); api.BaseYAML != "" || !strings.Contains(api.YAML, "name: api") {
		t.Errorf("api at the commit = %+v, want it created", api)
	}
	path = vm("team-a-dev", "cache", c[1])
	if cache := item(path, change(tenantToken, path, "team-a-prod", "cores: 3"), "delete"); !strings.Contains(cache.YAML, "name: cache") {
		t.Errorf("cache at the commit = %+v, want it removed", cache)
	}

	// Unchanged while its file changed, and moved between files as it was.
	path = vm("team-a-dev", "web", c[2])
	if got := change(tenantToken, path, "team-a-prod", "name: db"); got.Item != nil || got.From != "" || got.To != "" {
		t.Errorf("%s = %+v, want nothing: only db changed", path, got)
	}
	path = vm("team-a-dev", "api", c[2])
	if got := change(tenantToken, path); got.Item != nil || got.From != "team-a-dev/api.yaml" || got.To != "team-a-dev/apps.yaml" {
		t.Errorf("%s = %+v, want a move and no edit", path, got)
	}

	// Every other declared kind on its own route, under its own kind's list.
	path = "/api/objects/networkpolicy/team-a-dev/allow-web/history/" + c[1]
	if np := item(path, change(tenantToken, path, "team-a-prod", "name: web\n"), "edit"); !strings.Contains(np.YAML, "web-v2") {
		t.Errorf("allow-web at the commit = %+v", np)
	}
	path = "/api/objects/network/team-a-dev/lan/history/" + c[1]
	item(path, change(adminToken, path), "edit")

	// Refused as its history is, the same answer word for word.
	for _, r := range []struct{ token, history string }{
		{tenantToken, "/api/vms/team-a-prod/db/history"},
		{"kindless", "/api/objects/networkpolicy/team-a-dev/allow-web/history"},
	} {
		h := do(s, r.token, http.MethodGet, r.history, "")
		d := do(s, r.token, http.MethodGet, r.history+"/"+c[1], "")
		if h.Code == http.StatusOK || d.Code != h.Code || d.Body.String() != h.Body.String() {
			t.Errorf("%s as %s: change %d %q, history %d %q", r.history, r.token, d.Code, d.Body.String(), h.Code, h.Body.String())
		}
	}
	// A network opens on a list of any of its kinds, and its reads look it up
	// among the kinds the caller lists: one of another kind answers as an
	// undeclared one does, byte for byte, on every read.
	network := func(name string) string { return "/api/objects/network/team-a-dev/" + name }
	for _, sub := range []string{"", "/history", "/history/" + c[1]} {
		nad := do(s, "udnonly", http.MethodGet, network("lan")+sub, "")
		none := do(s, "udnonly", http.MethodGet, network("ghost")+sub, "")
		if nad.Code != none.Code || nad.Body.String() != strings.ReplaceAll(none.Body.String(), "ghost", "lan") {
			t.Errorf("%q: a NAD the caller may not list = %d %q, an undeclared name = %d %q", sub, nad.Code, nad.Body.String(), none.Code, none.Body.String())
		}
	}
	// Where a UDN and a NAD share a name, each reader reads the one they list.
	for token, want := range map[string]string{"udnonly": "UserDefinedNetwork", "nadonly": "NetworkAttachmentDefinition"} {
		path = network("twin") + "/history/" + c[1]
		if twin := item(path, change(token, path), "edit"); !strings.Contains(twin.YAML, "kind: "+want) {
			t.Errorf("%s as %s = %+v, want the %s", path, token, twin, want)
		}
		rec := do(s, token, http.MethodGet, network("twin"), "")
		wantStatus(t, rec, http.StatusOK)
		if spec := decodeBody[model.ObjectSpec](t, rec); !strings.Contains(spec.Manifest, "kind: "+want) {
			t.Errorf("twin's spec as %s = %q, want the %s", token, spec.Manifest, want)
		}
	}

	// Only states main held, by their full hash.
	wantStatus(t, do(s, tenantToken, http.MethodGet, vm("team-a-dev", "web", side), ""), http.StatusNotFound)
	wantStatus(t, do(s, tenantToken, http.MethodGet, vm("team-a-dev", "web", c[1][:8]), ""), http.StatusBadRequest)
}
