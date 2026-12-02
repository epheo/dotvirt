package api

import (
	"encoding/json"
	"net/http"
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

// A file may declare objects of several namespaces. Whoever reads one of them
// alone reads its own document from every route that returns it, never the
// rest of the file; a reader of the whole repo reads the file.
func TestReadsOfOneObjectReturnItsOwnDocument(t *testing.T) {
	pair := vmManifest("team-a-dev", "web", 2) + "---\n" + vmManifest("team-a-prod", "db", 8)
	glued := vmManifest("team-a-dev", "api", 3) + "--- # glued\n" + vmManifest("team-a-prod", "cache", 9)
	headed := "# team-a-prod/db-prod opens 5432\n---\n" + netpolManifest("team-a-dev", "allow-web", "web")
	rules := netpolManifest("team-a-dev", "allow-db", "db") + "---\n" + netpolManifest("team-a-prod", "db-prod", "db")
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/pair.yaml":      pair,
		"team-a-dev/glued.yaml":     glued,
		"team-a-dev/allow-web.yaml": headed,
		"team-a-dev/rules.yaml":     rules,
	})

	fc := newFakeCluster(t)
	fc.namespaces = nil
	for _, ns := range []string{"team-a-dev", "team-a-prod"} {
		fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: ns, Labels: map[string]string{"dotvirt.io/project": "team-a"}, Annotations: map[string]string{"dotvirt.io/repo": repo},
		}})
	}
	// tenant sees and may change team-a-dev alone.
	fc.readsVMs = tenantReadsTeamA
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		return token == adminToken || token == tenantToken && a.Namespace == "team-a-dev"
	}
	fc.serveKinds(model.KindVM, model.KindNetpol)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	c := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed")
	s := fc.server(c, Config{BaseBranch: "main"})

	read := func(token, path string, status int, leaks ...string) string {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, status)
		for _, leak := range leaks {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("%s as %s carries %q: %s", path, token, leak, rec.Body.String())
			}
		}
		return rec.Body.String()
	}
	sibling := []string{"team-a-prod", "name: db", "cores: 8", "cache", "db-prod", "opens 5432"}

	// Download manifest: the VM's own document, or the whole file.
	if got := read(tenantToken, "/api/vms/team-a-dev/web/manifest", http.StatusOK, sibling...); got != vmManifest("team-a-dev", "web", 2) {
		t.Errorf("web's manifest as tenant = %q, want its own document", got)
	}
	if got := read(adminToken, "/api/vms/team-a-dev/web/manifest", http.StatusOK); got != pair {
		t.Errorf("web's manifest as admin = %q, want the file", got)
	}
	// A document no separator sets apart is refused to the reader of it
	// alone, by its own name only.
	read(tenantToken, "/api/vms/team-a-dev/api/manifest", http.StatusForbidden, sibling...)
	if got := read(adminToken, "/api/vms/team-a-dev/api/manifest", http.StatusOK); got != glued {
		t.Errorf("api's manifest as admin = %q, want the file", got)
	}

	// The edit's read-back: the object's own document, or the whole file.
	spec := func(token, path string) model.ObjectSpec {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		return decodeBody[model.ObjectSpec](t, rec)
	}
	own := spec(tenantToken, "/api/objects/networkpolicy/team-a-dev/allow-web")
	if own.Manifest != netpolManifest("team-a-dev", "allow-web", "web") || own.SourceFile != "team-a-dev/allow-web.yaml" || own.BaseBlob != git.BlobID([]byte(own.Manifest)) {
		t.Errorf("allow-web's spec as tenant = %+v, want its own document, its path and that document's version", own)
	}
	if whole := spec(adminToken, "/api/objects/networkpolicy/team-a-dev/allow-web"); whole.Manifest != headed || whole.BaseBlob != git.BlobID([]byte(headed)) {
		t.Errorf("allow-web's spec as admin = %+v, want the file and its version", whole)
	}

	// A file declaring another object is no form's or editor's to rewrite,
	// whoever asks, and its refusal names that object to no one.
	for _, token := range []string{tenantToken, adminToken} {
		read(token, "/api/objects/networkpolicy/team-a-dev/allow-db", http.StatusConflict, sibling...)
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			body := ""
			if method == http.MethodPut {
				raw, _ := json.Marshal(model.UpdateManifestRequest{YAML: netpolManifest("team-a-dev", "allow-db", "db-v2")})
				body = string(raw)
			}
			rec := do(s, token, method, "/api/objects/networkpolicy/team-a-dev/allow-db", body)
			wantStatus(t, rec, http.StatusConflict)
			for _, leak := range sibling {
				if strings.Contains(rec.Body.String(), leak) {
					t.Errorf("%s allow-db as %s carries %q: %s", method, token, leak, rec.Body.String())
				}
			}
		}
	}
}
