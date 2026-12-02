package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
)

// teamAServer serves teamA over repo, with the coordinator weighing every
// write under the caller's own token; push lets a propose reach repo.
func teamAServer(t *testing.T, repo string, push bool) (*Server, *draft.Store) {
	t.Helper()
	fc := teamA(t, repo)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, push, nil, time.Hour)
	c := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed")
	s := fc.server(c, Config{BaseBranch: "main"})
	c.UseAuthorizer(s)
	return s, store
}

// pushFiles commits files to repo's main, as a merge made elsewhere would.
func pushFiles(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=carol", "GIT_AUTHOR_EMAIL=carol@x", "GIT_COMMITTER_NAME=forge", "GIT_COMMITTER_EMAIL=forge@x")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run("clone", "-q", "-b", "main", repo, work)
	for path, content := range files {
		if err := os.WriteFile(filepath.Join(work, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("-C", work, "commit", "-qam", "elsewhere")
	run("-C", work, "push", "-q", "origin", "main")
}

// vault is an object of a kind the console does not manage, in team-a-prod:
// any refusal read off its file names it.
const vault = "apiVersion: secrets.example.com/v1\nkind: Vault\nmetadata:\n  name: prod-keys\n  namespace: team-a-prod\n"

// A VM's settings edit applies to its own document, so it stages in a file
// other objects share; whatever refuses it there is read off the whole file
// and may name or quote them. Only a reader of the whole repo is told why,
// on the edit, its preview and the propose that commits it.
func TestSettingsEditRefusalsNameTheFilesOtherObjectsToTheWholeRepoReaderAlone(t *testing.T) {
	unparsed := "apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: db\n  namespace: team-a-prod\n  labels: prod-keys\n"
	misplaced := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: prod-keys\n"
	cache := vmManifest("team-a-dev", "cache", 2) + "---\n" + vmManifest("team-a-prod", "db", 8)
	job := vmManifest("team-a-dev", "job", 2) + "---\n"
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/web.yaml":   vmManifest("team-a-dev", "web", 2) + "---\n" + vault,
		"team-a-dev/api.yaml":   vmManifest("team-a-dev", "api", 2) + "---\n" + unparsed,
		"team-a-dev/ops.yaml":   vmManifest("team-a-dev", "ops", 2) + "---\n" + misplaced,
		"team-a-dev/cache.yaml": cache,
		"team-a-dev/job.yaml":   job + vmManifest("team-a-prod", "db", 8),
	})
	s, _ := teamAServer(t, repo, false)
	leaks := []string{"prod-keys", "Vault", "Namespace", "team-a-prod", "secrets.example.com"}

	refused := func(token, path, body string, status int, file string) {
		t.Helper()
		rec := do(s, token, http.MethodPost, path, body)
		wantStatus(t, rec, status)
		got := rec.Body.String()
		if token == adminToken {
			if !strings.Contains(got, "prod-keys") {
				t.Errorf("%s as admin = %q, want the cause", path, got)
			}
			return
		}
		for _, leak := range leaks {
			if strings.Contains(got, leak) {
				t.Errorf("%s as tenant = %q, carries %q", path, got, leak)
			}
		}
		if !strings.Contains(got, file) || !strings.Contains(got, "whole repo") {
			t.Errorf("%s as tenant = %q, want the file and who can see why", path, got)
		}
	}
	const cores = `{"cpuCores":4}`
	for _, token := range []string{tenantToken, adminToken} {
		// Argo CD reads the file otherwise than the console.
		refused(token, "/api/vms/team-a-dev/web/edit", cores, http.StatusConflict, "team-a-dev/web.yaml")
		// The file does not parse.
		refused(token, "/api/vms/team-a-dev/api/edit/preview", cores, http.StatusConflict, "team-a-dev/api.yaml")
		refused(token, "/api/vms/team-a-dev/api/edit", cores, http.StatusConflict, "team-a-dev/api.yaml")
		// The file declares what a tenant repo may not.
		refused(token, "/api/vms/team-a-dev/ops/edit", cores, http.StatusBadRequest, "team-a-dev/ops.yaml")
	}

	// Staged on a sound file, then refused at propose once a merge elsewhere
	// left Argo CD reading it otherwise, or left it not parsing.
	for _, broken := range []struct{ vm, file, content string }{
		{"cache", "team-a-dev/cache.yaml", cache + "---\n" + vault},
		{"job", "team-a-dev/job.yaml", job + unparsed},
	} {
		wantStatus(t, do(s, tenantToken, http.MethodPost, "/api/vms/team-a-dev/"+broken.vm+"/edit", cores), http.StatusOK)
		pushFiles(t, repo, map[string]string{broken.file: broken.content})
		for _, token := range []string{tenantToken, adminToken} {
			refused(token, "/api/draft/propose?project=team-a", `{"title":"t"}`, http.StatusConflict, broken.file)
		}
		wantStatus(t, do(s, tenantToken, http.MethodDelete, "/api/draft/team-a-dev/"+broken.vm, ""), http.StatusNoContent)
	}
}

// A whole-file edit's diff shows a reader of the object alone its own
// document on the base side, never the text beside it in the file; the edit
// stays pinned to the file, so propose weighs what it replaces.
func TestWholeFileEditBaseIsWhatTheEditorRead(t *testing.T) {
	own := netpolManifest("team-a-dev", "allow-web", "web")
	headed := "# team-a-prod/db-prod opens 5432\n---\n" + own
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/allow-web.yaml": headed,
	})
	s, store := teamAServer(t, repo, false)
	const path = "/api/objects/networkpolicy/team-a-dev/allow-web"
	edited := netpolManifest("team-a-dev", "allow-web", "web-v2")

	for _, tc := range []struct{ token, base string }{{tenantToken, own}, {adminToken, headed}} {
		rec := do(s, tc.token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		body, _ := json.Marshal(model.UpdateManifestRequest{YAML: edited, BaseBlob: decodeBody[model.ObjectSpec](t, rec).BaseBlob})
		rec = do(s, tc.token, http.MethodPut, path, string(body))
		wantStatus(t, rec, http.StatusOK)
		staged := decodeBody[model.DraftView](t, rec)
		rec = do(s, tc.token, http.MethodGet, "/api/drafts", "")
		wantStatus(t, rec, http.StatusOK)
		drafts := decodeBody[model.DraftsView](t, rec)
		if len(drafts.Drafts) != 1 {
			t.Fatalf("drafts as %s = %+v, want team-a's", tc.token, drafts)
		}
		for what, v := range map[string]model.DraftView{"staged": staged, "drafts": drafts.Drafts[0].Draft} {
			if len(v.Items) != 1 || v.Items[0].YAML != edited || v.Items[0].BaseYAML != tc.base {
				t.Errorf("%s as %s = %+v, want the edit over %q", what, tc.token, v.Items, tc.base)
			}
		}
		entries, err := store.List("u", "team-a")
		if err != nil || len(entries) != 1 || entries[0].BaseBlob != git.BlobID([]byte(headed)) {
			t.Errorf("staged as %s = %+v (%v), want it pinned to the file", tc.token, entries, err)
		}
	}
}

// A reader of an object alone edits its own document, and their edit replaces
// that document alone: the pull request carries every other byte of the file
// as it was, text they never read included.
func TestWholeFileEditOfAReaderOfTheObjectAloneKeepsTheTextBesideIt(t *testing.T) {
	header := "# team-a-prod/db-prod opens 5432\n---\n"
	own := netpolManifest("team-a-dev", "allow-web", "web")
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/allow-web.yaml": header + own,
	})
	s, _ := teamAServer(t, repo, true)
	const path = "/api/objects/networkpolicy/team-a-dev/allow-web"
	rec := do(s, tenantToken, http.MethodGet, path, "")
	wantStatus(t, rec, http.StatusOK)
	loaded := decodeBody[model.ObjectSpec](t, rec).BaseBlob
	put := func(yaml string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(model.UpdateManifestRequest{YAML: yaml, BaseBlob: loaded})
		return do(s, tenantToken, http.MethodPut, path, string(body))
	}

	if rec := put(own); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "already matches") {
		t.Errorf("their document unchanged = %d %s, want it refused as a no-op", rec.Code, rec.Body.String())
	}
	edited := netpolManifest("team-a-dev", "allow-web", "web-v2")
	rec = put(edited)
	wantStatus(t, rec, http.StatusOK)
	if v := decodeBody[model.DraftView](t, rec); len(v.Items) != 1 || v.Items[0].YAML != edited || v.Items[0].BaseYAML != own {
		t.Errorf("staged = %+v, want their edit over their document", v.Items)
	}
	wantStatus(t, do(s, tenantToken, http.MethodPost, "/api/draft/propose?project=team-a", `{"title":"t"}`), http.StatusOK)

	bare := strings.TrimPrefix(repo, "file://")
	branch, err := exec.Command("git", "--git-dir", bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/dotvirt/proposed/u/").Output()
	if err != nil || strings.Count(string(branch), "\n") != 1 {
		t.Fatalf("proposed branches = %q (%v), want one", branch, err)
	}
	committed, err := exec.Command("git", "--git-dir", bare, "show", strings.TrimSpace(string(branch))+":team-a-dev/allow-web.yaml").Output()
	if err != nil || string(committed) != header+edited {
		t.Errorf("committed file = %q (%v), want %q", committed, err, header+edited)
	}
}

// A restore brings back a past version. A reader of the object alone
// restores its own document of it into the file as it is now, and sees that
// document alone on either side: never what else the past or present file
// holds. A version whose own document they cannot set apart is refused by
// their object's name alone.
func TestRestoreToAReaderOfTheObjectAloneIsItsOwnDocument(t *testing.T) {
	past := "# team-a-prod/db holds the vault-keys\n---\n" + vmManifest("team-a-dev", "web", 2) + "---\n" + vmManifest("team-a-prod", "db", 8)
	foreign := "# team-a-prod opens 5432\n---\n" + vmManifest("team-a-dev", "web", 3)
	current := "# web's runbook, kept by team-a-prod\n---\n" + vmManifest("team-a-dev", "web", 4)
	glued := vmManifest("team-a-dev", "api", 2) + "--- # glued\n" + vmManifest("team-a-prod", "cache", 9)
	repo, c, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"},
		map[string]string{
			"team-a-dev/web.yaml":   past,
			"team-a-dev/api.yaml":   glued,
			"team-a-dev/pair.yaml":  vmManifest("team-a-dev", "job", 2),
			"team-a-dev/moved.yaml": vmManifest("team-a-prod", "batch", 5),
		},
		map[string]string{"team-a-dev/web.yaml": foreign},
		map[string]string{
			"team-a-dev/web.yaml":   current,
			"team-a-dev/api.yaml":   vmManifest("team-a-dev", "api", 3),
			"team-a-dev/pair.yaml":  vmManifest("team-a-dev", "job", 3) + "---\n" + vmManifest("team-a-prod", "batch", 1),
			"team-a-dev/moved.yaml": vmManifest("team-a-dev", "rename", 1),
		},
	)
	s, store := teamAServer(t, repo, false)
	// Each is text only a hidden document holds: a bare number could be in
	// any commit hash the view names.
	leaks := []string{"team-a-prod", "vault-keys", "opens 5432", "runbook", "name: db", "cores: 8", "cache", "batch"}
	restore := func(token, vm, hash string) (int, string) {
		t.Helper()
		rec := do(s, token, http.MethodPost, "/api/vms/team-a-dev/"+vm+"/restore", `{"hash":"`+hash+`"}`)
		return rec.Code, rec.Body.String()
	}

	for i, hash := range []string{c[0], c[1]} {
		code, body := restore(tenantToken, "web", hash)
		if code != http.StatusOK {
			t.Fatalf("restore of version %d as tenant = %d %s", i, code, body)
		}
		for _, leak := range leaks {
			if strings.Contains(body, leak) {
				t.Errorf("restore of version %d as tenant carries %q: %s", i, leak, body)
			}
		}
		var v model.DraftView
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		want := vmManifest("team-a-dev", "web", 2+i)
		if len(v.Items) != 1 || v.Items[0].YAML != want || v.Items[0].BaseYAML != vmManifest("team-a-dev", "web", 4) {
			t.Errorf("restore of version %d as tenant = %+v, want web's own document over its own", i, v.Items)
		}
		// The file keeps the text beside web as it is now.
		entries, err := store.List("u", "team-a")
		if err != nil || len(entries) != 1 || entries[0].Manifest != strings.Replace(current, vmManifest("team-a-dev", "web", 4), want, 1) ||
			entries[0].BaseBlob != git.BlobID([]byte(current)) {
			t.Errorf("staged restore of version %d as tenant = %+v (%v), want web's document in the file as it is, pinned to it", i, entries, err)
		}
	}

	// A reader of the whole repo restores the file as it was, and sees it.
	if code, body := restore(adminToken, "web", c[1]); code != http.StatusOK || !strings.Contains(body, "5432") || !strings.Contains(body, "runbook") {
		t.Errorf("restore as admin = %d %s, want the file over the file", code, body)
	}

	// No separator sets api apart in that version; rename's file held only
	// another object then; job's file declares another object now.
	for _, r := range []struct {
		vm, hash string
		status   int
		file     string
	}{
		{"api", c[0], http.StatusForbidden, "team-a-dev/api.yaml"},
		{"rename", c[0], http.StatusNotFound, "team-a-dev/moved.yaml"},
		{"job", c[0], http.StatusConflict, "team-a-dev/pair.yaml"},
	} {
		code, body := restore(tenantToken, r.vm, r.hash)
		if code != r.status || !strings.Contains(body, r.file) || !strings.Contains(body, "team-a-dev/"+r.vm) {
			t.Errorf("restore of %s as tenant = %d %s, want %d naming its file and itself", r.vm, code, body, r.status)
		}
		for _, leak := range leaks {
			if strings.Contains(body, leak) {
				t.Errorf("restore of %s as tenant carries %q: %s", r.vm, leak, body)
			}
		}
	}
}
