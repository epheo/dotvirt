package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// teamA is a fake cluster whose team-a project spans team-a-dev and
// team-a-prod, both on repo; tenant sees team-a-dev alone and may do there
// anything but list ConfigMaps.
func teamA(t *testing.T, repo string) *fakeCluster {
	t.Helper()
	fc := newFakeCluster(t)
	fc.namespaces = nil
	for _, ns := range []string{"team-a-dev", "team-a-prod"} {
		fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: ns, Labels: map[string]string{"dotvirt.io/project": "team-a"}, Annotations: map[string]string{"dotvirt.io/repo": repo},
		}})
	}
	fc.readsVMs = tenantReadsTeamA
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		return token == adminToken || token == tenantToken && a.Namespace == "team-a-dev" && a.Resource != "configmaps"
	}
	fc.serveKinds(model.KindVM, model.KindNetpol)
	return fc
}

// A history narrower than its repo lists, to whoever reads one object alone
// or one namespace, only the commits that changed what they read: no row,
// not even its author and date, for one that changed only another object of
// the same file or directory. A reader of the whole repo gets every row.
func TestNarrowHistoryListsOnlyWhatChangedTheReadersOwn(t *testing.T) {
	pair := func(web, db int) string {
		return vmManifest("team-a-dev", "web", web) + "---\n" + vmManifest("team-a-prod", "db", db)
	}
	rules := func(web, db string) string {
		return netpolManifest("team-a-dev", "allow-web", web) + "---\n" + netpolManifest("team-a-prod", "db-prod", db)
	}
	settings := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: team-a-dev\ndata:\n  k: v\n"
	repo, c, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"},
		map[string]string{
			"team-a-dev/pair.yaml":  pair(2, 2),
			"team-a-dev/rules.yaml": rules("web", "db"),
			"team-a-dev/api.yaml":   vmManifest("team-a-dev", "api", 1),
		},
		// The siblings in team-a-prod alone.
		map[string]string{"team-a-dev/pair.yaml": pair(2, 4), "team-a-dev/rules.yaml": rules("web", "db-v2")},
		// The tenant's objects alone.
		map[string]string{"team-a-dev/pair.yaml": pair(3, 4), "team-a-dev/rules.yaml": rules("web-v2", "db-v2")},
		// Both, and api moved to another file as it was.
		map[string]string{
			"team-a-dev/pair.yaml":  pair(5, 6),
			"team-a-dev/rules.yaml": rules("web-v3", "db-v3"),
			"team-a-dev/api.yaml":   "",
			"team-a-dev/apps.yaml":  vmManifest("team-a-dev", "api", 1),
		},
		// A kind team-a-dev no longer declares, which tenant may not list.
		map[string]string{"team-a-dev/settings.yaml": settings},
		map[string]string{"team-a-dev/settings.yaml": ""},
	)
	fc := teamA(t, repo)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	s := fc.server(changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed"), Config{BaseBranch: "main"})

	rows := func(token, path string) []string {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		var commits []model.Commit
		if err := json.Unmarshal(rec.Body.Bytes(), &commits); err != nil {
			t.Fatalf("%s as %s: %v", path, token, err)
		}
		var hashes []string
		for _, c := range commits {
			hashes = append(hashes, c.Hash)
		}
		return hashes
	}
	for _, h := range []struct {
		path          string
		tenant, admin []string
	}{
		{"/api/vms/team-a-dev/web/history", []string{c[3], c[2], c[0]}, []string{c[3], c[2], c[1], c[0]}},
		{"/api/objects/networkpolicy/team-a-dev/allow-web/history", []string{c[3], c[2], c[0]}, []string{c[3], c[2], c[1], c[0]}},
		{"/api/vms/team-a-dev/api/history", []string{c[3]}, []string{c[3]}},
		{"/api/projects/team-a/history?namespace=team-a-dev", []string{c[3], c[2], c[0]}, []string{c[5], c[4], c[3], c[2], c[1], c[0]}},
	} {
		if got := rows(tenantToken, h.path); !slices.Equal(got, h.tenant) {
			t.Errorf("%s as tenant = %v, want %v", h.path, got, h.tenant)
		}
		if got := rows(adminToken, h.path); !slices.Equal(got, h.admin) {
			t.Errorf("%s as admin = %v, want %v", h.path, got, h.admin)
		}
		if strings.Contains(h.path, "?") {
			continue
		}
		// Each row the tenant gets opens a change of their own object.
		for _, hash := range h.tenant {
			rec := do(s, tenantToken, http.MethodGet, h.path+"/"+hash, "")
			wantStatus(t, rec, http.StatusOK)
			if ch := decodeBody[model.ObjectChange](t, rec); ch.Item == nil && ch.From == "" {
				t.Errorf("%s/%s as tenant = %s, a row with nothing to open", h.path, hash, rec.Body.String())
			}
		}
	}
}

// The stale-edit check's version is of what the editor read: a reader of
// the object alone gets its own document's, never one that moves with, or
// confirms, the text beside it, and stages the edit with it as a reader of
// the whole repo does with the file's. A file declaring others opens no
// editor, so it gives no version.
func TestEditVersionIsOfWhatTheEditorRead(t *testing.T) {
	own := netpolManifest("team-a-dev", "allow-web", "web")
	headed := "# team-a-prod/db-prod opens 5432\n---\n" + own
	plain := netpolManifest("team-a-dev", "allow-db", "db")
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/allow-web.yaml": headed,
		"team-a-dev/allow-db.yaml":  plain,
		"team-a-dev/rules.yaml":     netpolManifest("team-a-dev", "allow-api", "api") + "---\n" + netpolManifest("team-a-prod", "db-prod", "db"),
	})
	fc := teamA(t, repo)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	c := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed")
	s := fc.server(c, Config{BaseBranch: "main"})
	c.UseAuthorizer(s)

	path := func(name string) string { return "/api/objects/networkpolicy/team-a-dev/" + name }
	version := func(token, name string) string {
		t.Helper()
		rec := do(s, token, http.MethodGet, path(name), "")
		wantStatus(t, rec, http.StatusOK)
		return decodeBody[model.ObjectSpec](t, rec).BaseBlob
	}
	for _, v := range []struct{ token, name, want string }{
		{tenantToken, "allow-web", git.BlobID([]byte(own))},
		{adminToken, "allow-web", git.BlobID([]byte(headed))},
		{tenantToken, "allow-db", git.BlobID([]byte(plain))},
		{adminToken, "allow-db", git.BlobID([]byte(plain))},
	} {
		if got := version(v.token, v.name); got != v.want {
			t.Errorf("%s's version as %s = %q, want %q", v.name, v.token, got, v.want)
		}
	}
	for _, token := range []string{tenantToken, adminToken} {
		rec := do(s, token, http.MethodGet, path("allow-api"), "")
		wantStatus(t, rec, http.StatusConflict)
		if strings.Contains(rec.Body.String(), "baseBlob") {
			t.Errorf("allow-api as %s carries a version: %s", token, rec.Body.String())
		}
	}

	stage := func(token, name, loaded string) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(model.UpdateManifestRequest{YAML: netpolManifest("team-a-dev", name, "edited"), BaseBlob: loaded})
		return do(s, token, http.MethodPut, path(name), string(body))
	}
	for _, e := range []struct{ token, name string }{{tenantToken, "allow-web"}, {adminToken, "allow-web"}, {tenantToken, "allow-db"}} {
		if rec := stage(e.token, e.name, version(e.token, e.name)); rec.Code != http.StatusOK {
			t.Errorf("%s as %s on the version read = %d %s, want staged", e.name, e.token, rec.Code, rec.Body.String())
		}
	}
	rec := stage(tenantToken, "allow-web", git.BlobID([]byte(netpolManifest("team-a-dev", "allow-web", "older"))))
	wantStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "since the editor loaded it") {
		t.Errorf("an edit made on another version = %s, want it refused as stale", rec.Body.String())
	}
}

// Whether Argo CD reads a VM's file as the console does is read off the
// whole file, so why it does not may quote any object of it: only a reader
// of the whole repo is told why a resync is refused.
func TestResyncRefusalNamesTheFilesOtherObjectsToTheWholeRepoReaderAlone(t *testing.T) {
	file := vmManifest("team-a-dev", "web", 2) + "---\napiVersion: secrets.example.com/v1\nkind: Vault\nmetadata:\n  name: prod-keys\n  namespace: team-a-prod\n"
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{"team-a-dev/web.yaml": file})
	fc := teamA(t, repo)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	s := fc.server(changeset.New(store, repos, nil, resyncOK{}, liveOff{}, nil, "main", "dotvirt/proposed"), Config{BaseBranch: "main"})

	refused := func(token string) string {
		t.Helper()
		rec := do(s, token, http.MethodPost, "/api/vms/team-a-dev/web/resync", "")
		wantStatus(t, rec, http.StatusConflict)
		return rec.Body.String()
	}
	if got := refused(adminToken); !strings.Contains(got, "prod-keys") {
		t.Errorf("resync as admin = %q, want the cause", got)
	}
	got := refused(tenantToken)
	for _, leak := range []string{"prod-keys", "Vault", "team-a-prod", "secrets.example.com"} {
		if strings.Contains(got, leak) {
			t.Errorf("resync as tenant = %q, carries %q", got, leak)
		}
	}
	if !strings.Contains(got, "team-a-dev/web.yaml") || !strings.Contains(got, "whole repo") {
		t.Errorf("resync as tenant = %q, want the file and who can see why", got)
	}
}
