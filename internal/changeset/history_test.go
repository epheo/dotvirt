package changeset

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/forge"
)

func sizedVM(name string, cores int) []byte {
	return []byte("apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: " + name +
		"\n  namespace: alpha\nspec:\n  runStrategy: Always\n  template:\n    spec:\n      domain:\n        cpu:\n          cores: " +
		string(rune('0'+cores)) + "\n        memory:\n          guest: 4Gi\n")
}

// seedMerged builds main with alpha/web (2 cores), then merges a PR-style
// branch that resizes web to 4 cores and adds alpha/db, under the subject
// Forgejo writes. Returns the bare repo, the work clone and the merge hash.
func seedMerged(t *testing.T) (bare, work, mergeHash string) {
	t.Helper()
	bare, work = seedWork(t, map[string][]byte{"alpha/web.yaml": sizedVM("web", 2)})
	gitRun(t, work, "checkout", "-qb", "feature")
	writeWorkFile(t, work, "alpha/web.yaml", sizedVM("web", 4))
	writeWorkFile(t, work, "alpha/db.yaml", sizedVM("db", 1))
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-qm", "resize")
	gitRun(t, work, "checkout", "-q", "main")
	gitRun(t, work, "merge", "-q", "--no-ff", "-m",
		"Merge pull request 'Resize web' (#12) from dotvirt/proposed/alice/p-1a2b into main", "feature")
	gitRun(t, work, "push", "-q", "origin", "main")
	return bare, work, gitOut(t, work, "rev-parse", "HEAD")
}

func gitOut(t *testing.T, wd string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = wd
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// A merged PR reviews as the same semantic items a draft renders, named by the
// PR it merged, with the merge commit as the unit.
func TestCommitRendersMergedPR(t *testing.T) {
	bare, _, hash := seedMerged(t)
	c := newTestCoordinator(t, false)
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	commits, err := c.History(proj, 25)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if commits[0].Hash != hash || commits[0].Title != "Resize web" || commits[0].PRNumber != 12 {
		t.Fatalf("merge row should be named by its PR: %+v", commits[0])
	}
	if commits[0].PRURL != "" {
		t.Errorf("no forge configured, so no PR link; got %q", commits[0].PRURL)
	}

	d, err := c.Commit(proj, hash)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if d.Commit.Title != "Resize web" || d.Reverted || d.RevertWarning != "" {
		t.Fatalf("unexpected detail: %+v", d)
	}
	if len(d.Items) != 2 {
		t.Fatalf("want an edit of web and a create of db, got %+v", d.Items)
	}
	db, web := d.Items[0], d.Items[1]
	if db.Kind != "create" || db.Name != "db" || db.Namespace != "alpha" || !strings.Contains(db.YAML, "name: db") {
		t.Errorf("db create: %+v", db)
	}
	if web.Kind != "edit" || web.Name != "web" || len(web.Changes) != 1 ||
		web.Changes[0].Field != "CPU" || web.Changes[0].From != "2 vCPU" || web.Changes[0].To != "4 vCPU" {
		t.Errorf("web edit should be the CPU field diff: %+v", web)
	}
	if !strings.Contains(web.BaseYAML, "cores: 2") || !strings.Contains(web.YAML, "cores: 4") {
		t.Errorf("an edit carries both sides of the manifest: %+v", web)
	}
	if db.BaseYAML != "" {
		t.Errorf("a create has no base side, got %q", db.BaseYAML)
	}
	if _, err := c.Commit(proj, "0123456789abcdef0123456789abcdef01234567"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("unknown hash should be ErrNotFound, got %v", err)
	}
}

// A later commit to a touched file changes what a revert does: the review must
// say so before the click, and once main is back to the pre-commit content a
// revert has nothing left to do.
func TestCommitRevertStateTracksMain(t *testing.T) {
	bare, work, hash := seedMerged(t)
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	writeWorkFile(t, work, "alpha/web.yaml", sizedVM("web", 8))
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-qm", "bump again")
	gitRun(t, work, "push", "-q", "origin", "main")
	// A coordinator opened after each push mirrors it; the poll path is async.
	c := newTestCoordinator(t, false)

	d, err := c.Commit(proj, hash)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if !strings.Contains(d.RevertWarning, "alpha/web.yaml") || d.Reverted {
		t.Fatalf("want a later-change warning naming web.yaml, got %+v", d)
	}

	writeWorkFile(t, work, "alpha/web.yaml", sizedVM("web", 2))
	gitRun(t, work, "rm", "-q", "alpha/db.yaml")
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-qm", "manual undo")
	gitRun(t, work, "push", "-q", "origin", "main")
	c = newTestCoordinator(t, false)

	d, err = c.Commit(proj, hash)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if !d.Reverted || d.RevertWarning != "" {
		t.Fatalf("main carries the pre-merge content, so the change reads as reverted: %+v", d)
	}
	if _, err := c.Revert(auth.Identity{Username: "alice"}, proj, hash, model.PruneSet{}); !errors.Is(err, model.ErrInvalid) {
		t.Errorf("reverting an already-reverted change must be a classified refusal, got %v", err)
	}
}

// Reverting a merge opens a PR that undoes the whole merged PR: web back to its
// pre-merge size, db gone, named after the PR and carrying the semantic diff.
func TestRevertMergeOpensPR(t *testing.T) {
	bare, _, hash := seedMerged(t)
	var got struct {
		Title, Body, Head, Base string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pulls") {
			_, _ = w.Write([]byte("[]")) // no PR on the revert branch yet
			return
		}
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/pulls/main/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/pulls") {
			t.Errorf("unexpected forge call %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotImplemented)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number":13,"state":"open","html_url":"http://forge/pulls/13"}`))
	}))
	t.Cleanup(srv.Close)
	c := newTestCoordinator(t, true)
	c.forge = forge.NewFactory(srv.URL, forge.StaticToken("tok"), false, "")
	proj := project.ProjectInfo{Name: "p", Repo: bare}
	// Its merge prunes like any other: the review's yes is asked for first,
	// before the forge hears of it, and the PR body says what goes.
	// What it restores (web) is its own to speak for; only the rest needs the yes.
	stray := model.ObjectRef{Kind: "VirtualMachine", Namespace: "alpha", Name: "stray"}
	c.prune = fakePrune{stray, {Kind: "VirtualMachine", Namespace: "alpha", Name: "web"}}
	if set, err := c.RevertPrune(auth.Identity{Username: "alice"}, proj, hash); err != nil || !slices.Equal(set.Prune, []model.ObjectRef{stray}) || set.PruneHidden != 0 {
		t.Fatalf("RevertPrune = %+v, %v; want the stray alone", set, err)
	}
	if _, err := c.Revert(auth.Identity{Username: "alice"}, proj, hash, model.PruneSet{}); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("revert with the prune unacknowledged: %v, want ErrConflict", err)
	}

	out, err := c.Revert(auth.Identity{Username: "alice"}, proj, hash, model.PruneSet{Prune: []model.ObjectRef{stray}})
	if err != nil {
		t.Fatalf("Revert: %v", err)
	}
	if out.PRNumber != 13 || out.PRURL == "" {
		t.Fatalf("want an opened PR, got %+v", out)
	}
	if got.Title != `Revert "Resize web" (#12)` || got.Base != "main" || got.Head != out.Branch {
		t.Errorf("PR request: %+v", got)
	}
	for _, want := range []string{"Reverts commit " + hash[:8], "## Changes", "**edit alpha/web**", "CPU: 4 vCPU -> 2 vCPU", "**delete alpha/db**", "VirtualMachine alpha/stray"} {
		if !strings.Contains(got.Body, want) {
			t.Errorf("PR body lacks %q:\n%s", want, got.Body)
		}
	}

	work := t.TempDir()
	gitRun(t, work, "clone", "-q", "-b", out.Branch, bare, ".")
	if content := gitOut(t, work, "show", "HEAD:alpha/web.yaml"); !strings.Contains(content, "cores: 2") {
		t.Errorf("web.yaml should be back to 2 cores on the revert branch:\n%s", content)
	}
	if gitOut(t, work, "ls-files", "alpha/db.yaml") != "" {
		t.Error("db.yaml was added by the merge, so the revert branch must not carry it")
	}
}

// A revert opened before branches carried the identity hash keeps its owner
// and is updated in place: reverting the same commit again must not open a
// duplicate PR beside it.
func TestRevertReusesLegacyBranch(t *testing.T) {
	bare, _, hash := seedMerged(t)
	r := &Reader{proposed: "dotvirt/proposed"}
	legacy := r.legacyRevertPrefix("alice", "p") + hash[:8]
	legacyPR := `{"number":7,"state":"open","html_url":"http://forge/pulls/7","base":{"ref":"main"},"head":{"ref":"` + legacy + `"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Forgejo's base/head pair lookup and the list's head filter, both on
		// the bare branch name.
		if _, pair, ok := strings.Cut(req.URL.Path, "/pulls/main/"); ok && req.Method == "GET" {
			if pair == legacy {
				_, _ = w.Write([]byte(legacyPR))
				return
			}
			http.NotFound(w, req)
			return
		}
		if req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/pulls") {
			if req.URL.Query().Get("head") == legacy {
				_, _ = w.Write([]byte("[" + legacyPR + "]"))
				return
			}
			_, _ = w.Write([]byte("[]"))
			return
		}
		t.Errorf("unexpected forge call %s %s", req.Method, req.URL.Path)
		http.Error(w, "unexpected", http.StatusNotImplemented)
	}))
	t.Cleanup(srv.Close)
	c := newTestCoordinator(t, true)
	c.forge = forge.NewFactory(srv.URL, forge.StaticToken("tok"), false, "")
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	out, err := c.Revert(auth.Identity{Username: "alice"}, proj, hash, model.PruneSet{})
	if err != nil {
		t.Fatalf("Revert: %v", err)
	}
	if out.Branch != legacy || out.PRNumber != 7 || !out.Existing {
		t.Fatalf("result = %+v, want the legacy PR #7 updated in place", out)
	}
	alice := auth.Identity{Username: "alice"}
	if !c.OwnsProposal(alice, proj, legacy) {
		t.Error("alice lost the marker on her legacy revert")
	}
	// A colliding identity's hashed revert branch matches the legacy readable
	// prefix but is not alice's.
	if b := c.revertBranch("alice/", "p", hash); c.OwnsProposal(alice, proj, b) {
		t.Errorf("alice owns %s, another identity's revert", b)
	}
}

// A cluster-scoped object reviews by its bare name: the directory it lives in
// is not a namespace, and the review must not invent one.
func TestCommitItemsClusterScopedName(t *testing.T) {
	ns := []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: legacy-app\n  labels:\n    dotvirt.io/project: legacy-app\n")
	items := commitItems([]git.FileChange{{Path: "namespaces/legacy-app.yaml", After: ns}})
	if len(items) != 1 {
		t.Fatalf("want one item, got %+v", items)
	}
	it := items[0]
	if it.Namespace != "" || it.Name != "legacy-app" || it.Resource != string(draft.ResourceNamespace) || it.Kind != "create" {
		t.Errorf("item = %+v, want a bare-named Namespace create", it)
	}
	if it.Changes[0].To != "legacy-app" {
		t.Errorf("create change should name the object bare, got %+v", it.Changes[0])
	}
	del := commitItems([]git.FileChange{{Path: "namespaces/legacy-app.yaml", Before: ns}})
	if del[0].Kind != "delete" || del[0].Changes[0].From != "legacy-app" {
		t.Errorf("delete should name the object bare, got %+v", del[0])
	}
}

// A commit reviews with the words the draft showed before the merge: the
// table's labels, not the kind name.
func TestCommitItemsUseTableLabels(t *testing.T) {
	udn := []byte("apiVersion: k8s.ovn.org/v1\nkind: UserDefinedNetwork\nmetadata:\n  name: blue\n  namespace: alpha\n")
	grown := append(append([]byte{}, udn...), []byte("spec:\n  topology: Layer2\n")...)
	created := commitItems([]git.FileChange{{Path: "alpha/blue.yaml", After: udn}})
	if len(created) != 1 || created[0].Changes[0].Field != "Create network" {
		t.Errorf("create row = %+v, want the draft's \"Create network\"", created)
	}
	edited := commitItems([]git.FileChange{{Path: "alpha/blue.yaml", Before: udn, After: grown}})
	if len(edited) != 1 || edited[0].Changes[0].Field != "Edit network" {
		t.Errorf("edit row = %+v, want the draft's \"Edit network\"", edited)
	}
}

// The open-PR lane is project-wide: every open PR into the base branch, named
// by its proposer from the branch, reverts flagged, with one branch-rule read.
// Which rows are the caller's is answered without the forge. A row's head is
// the mirror's, which the review renders, whatever the forge reports; the
// forge's rides beside it.
func TestOpenProposalsListsEveryPR(t *testing.T) {
	bare, work, hash := seedMerged(t)
	revertHead := (&Reader{proposed: "dotvirt/proposed"}).revertBranch("alice", "p", hash)
	draftHead := proposedBranchFor("alice", "p")
	gitRun(t, work, "push", "-q", "origin", "main:"+draftHead)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pulls") && q.Get("state") == "open":
			w.Header().Set("X-Total-Count", "4")
			_, _ = w.Write([]byte(`[{"number":4,"state":"open","html_url":"http://forge/pulls/4","title":"edit web","base":{"ref":"main"},"head":{"ref":"` + draftHead + `","sha":"aaa"}},` +
				`{"number":9,"state":"open","html_url":"http://forge/pulls/9","title":"Revert \"Resize web\" (#12)","base":{"ref":"main"},"head":{"ref":"` + revertHead + `","sha":"bbb"}},` +
				`{"number":10,"state":"open","html_url":"http://forge/pulls/10","title":"bob's revert","base":{"ref":"main"},"head":{"ref":"dotvirt/proposed/revert/bob/p-` + hash[:8] + `","sha":"ccc"}},` +
				`{"number":11,"state":"open","html_url":"http://forge/pulls/11","title":"human PR","base":{"ref":"main"},"head":{"ref":"feature","sha":"ddd"},"user":{"login":"carol"}}]`))
		case strings.HasSuffix(r.URL.Path, "/branch_protections"):
			_, _ = w.Write([]byte(`[{"branch_name":"main","required_approvals":1}]`))
		case strings.Contains(r.URL.Path, "/reviews"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"state":"success","total_count":1}`))
		default:
			t.Errorf("unexpected forge call %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected", http.StatusNotImplemented)
		}
	}))
	t.Cleanup(srv.Close)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	repos := git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour)
	c := New(store, repos, forge.NewFactory(srv.URL, forge.StaticToken("tok"), false, ""), nil, nil, nil, "main", "dotvirt/proposed")
	c.UseAuthorizer(allowAll{})

	proj := project.ProjectInfo{Name: "p", Repo: bare}
	if _, _, err := repos.Get(bare, ""); err != nil { // the inventory has opened it
		t.Fatal(err)
	}
	prs, err := c.OpenProposals(proj)
	if err != nil {
		t.Fatalf("OpenProposals: %v", err)
	}
	want := []struct {
		n      int
		by     string
		revert bool
	}{{4, "alice", false}, {9, "alice", true}, {10, "bob", true}, {11, "carol", false}}
	if len(prs) != len(want) {
		t.Fatalf("want every open PR, got %+v", prs)
	}
	for i, w := range want {
		p := prs[i]
		if p.PRNumber != w.n || p.By != w.by || p.Revert != w.revert || p.RequiredApprovals != 1 || p.Checks != "success" {
			t.Errorf("row %d = %+v, want #%d by %s revert=%v with review state", i, p, w.n, w.by, w.revert)
		}
	}
	if want := revParse(t, bare, draftHead); prs[0].Head != want {
		t.Errorf("draft PR head = %q, want the mirror's %q", prs[0].Head, want)
	}
	if prs[3].Head != "" {
		t.Errorf("a branch the mirror lacks has head %q, want none", prs[3].Head)
	}
	if prs[0].ForgeHead != "aaa" || prs[3].ForgeHead != "ddd" {
		t.Errorf("forge heads = %q, %q, want the forge's aaa, ddd", prs[0].ForgeHead, prs[3].ForgeHead)
	}
	alice := auth.Identity{Username: "alice"}
	if !c.OwnsProposal(alice, proj, prs[0].Branch) || !c.OwnsProposal(alice, proj, prs[1].Branch) {
		t.Error("alice owns her draft PR and her revert")
	}
	if c.OwnsProposal(alice, proj, prs[2].Branch) || c.OwnsProposal(alice, proj, prs[3].Branch) {
		t.Error("alice owns neither bob's revert nor a hand-made PR")
	}
}

// The lane is refreshed off the hot path, and one stalled clone would hold
// every project's lane: a mirror not open yet is not opened for its heads.
// The rows go out without them; a later pass fills them.
func TestOpenProposalsNeverOpensTheMirror(t *testing.T) {
	var dialed atomic.Int32
	stop := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dialed.Add(1)
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(stalled.Close)
	t.Cleanup(func() { close(stop) })
	forgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			w.Header().Set("X-Total-Count", "1")
			_, _ = w.Write([]byte(`[{"number":4,"state":"open","html_url":"http://forge/pulls/4","base":{"ref":"main"},"head":{"ref":"feature","sha":"aaa"}}]`))
		case strings.HasSuffix(r.URL.Path, "/branch_protections"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/reviews"):
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`{"state":"success","total_count":1}`))
		}
	}))
	t.Cleanup(forgeSrv.Close)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	repos := git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour)
	c := New(store, repos, forge.NewFactory(forgeSrv.URL, forge.StaticToken("tok"), false, ""), nil, nil, nil, "main", "dotvirt/proposed")
	proj := project.ProjectInfo{Name: "p", Repo: stalled.URL + "/team/p.git"}

	type answer struct {
		rows []model.Proposal
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		rows, err := c.OpenProposals(proj)
		done <- answer{rows, err}
	}()
	select {
	case a := <-done:
		if a.err != nil || len(a.rows) != 1 || a.rows[0].PRNumber != 4 || a.rows[0].Head != "" {
			t.Fatalf("lane = %+v, %v; want PR #4 without a head", a.rows, a.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("OpenProposals waited on the mirror")
	}
	if n := dialed.Load(); n != 0 {
		t.Errorf("the repo was dialed %d times; want no clone", n)
	}
	if _, open := repos.Peek(proj.Repo); open {
		t.Error("OpenProposals opened the mirror")
	}
}

// A PR reviews as the diff from its fork point to its head: a change main took
// after the fork is not the PR's. A head the mirror lacks, or a PR the forge
// lacks, is not found rather than a failure.
func TestProposalRendersBranchDiff(t *testing.T) {
	bare, work, _ := seedMerged(t)
	head := proposedBranchFor("alice", "p")
	gitRun(t, work, "checkout", "-qb", head)
	writeWorkFile(t, work, "alpha/db.yaml", sizedVM("db", 3))
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-qm", "grow db")
	gitRun(t, work, "push", "-q", "origin", head)
	gitRun(t, work, "checkout", "-q", "main")
	writeWorkFile(t, work, "alpha/cache.yaml", sizedVM("cache", 1))
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-qm", "add cache")
	gitRun(t, work, "push", "-q", "origin", "main")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls/5"):
			_, _ = w.Write([]byte(`{"number":5,"state":"open","html_url":"http://forge/pulls/5","title":"grow db","base":{"ref":"main"},"head":{"ref":"` + head + `","sha":"eee"}}`))
		case strings.HasSuffix(r.URL.Path, "/pulls/6"):
			_, _ = w.Write([]byte(`{"number":6,"state":"open","html_url":"http://forge/pulls/6","title":"unfetched","base":{"ref":"main"},"head":{"ref":"dotvirt/proposed/bob/p-ffff","sha":"fff"}}`))
		case strings.HasSuffix(r.URL.Path, "/pulls/8"):
			_, _ = w.Write([]byte(`{"number":8,"state":"open","html_url":"http://forge/pulls/8","title":"fork","base":{"ref":"main","repo_id":1},"head":{"ref":"` + head + `","sha":"ddd","repo_id":2}}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := New(store, git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour), forge.NewFactory(srv.URL, forge.StaticToken("tok"), false, ""), nil, nil, nil, "main", "dotvirt/proposed")
	c.UseAuthorizer(allowAll{})
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	d, err := c.Proposal(proj, 5)
	if err != nil {
		t.Fatalf("Proposal: %v", err)
	}
	if d.Proposal.PRNumber != 5 || d.Proposal.By != "alice" || d.Proposal.Branch != head || d.Proposal.Revert ||
		d.Proposal.Head != revParse(t, bare, head) {
		t.Errorf("proposal row = %+v", d.Proposal)
	}
	if len(d.Items) != 1 || d.Items[0].Name != "db" || d.Items[0].Kind != "edit" ||
		d.Items[0].Changes[0].Field != "CPU" || d.Items[0].Changes[0].From != "1 vCPU" || d.Items[0].Changes[0].To != "3 vCPU" {
		t.Errorf("want only the db resize, got %+v", d.Items)
	}
	if _, err := c.Proposal(proj, 6); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("unmirrored head should be ErrNotFound, got %v", err)
	}
	if _, err := c.Proposal(proj, 7); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("unknown PR should be ErrNotFound, got %v", err)
	}
	// A fork's branch named after alice's must not render alice's branch.
	if _, err := c.Proposal(proj, 8); !errors.Is(err, model.ErrInvalid) {
		t.Errorf("a fork's PR should be refused, got %v", err)
	}
}

// A forge answer is dotvirt's to read: whatever the forge says about a pull
// request, the caller reads the PR and the failure's class, never the
// forge's API path, host, body or token. Its 401 or 403 is dotvirt's
// configuration, not a refusal of the caller.
func TestProposalForgeFailureNamesOnlyItsClass(t *testing.T) {
	bare, _, _ := seedMerged(t)
	var status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, leakyForgeBody, int(status.Load()))
	}))
	t.Cleanup(srv.Close)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := New(store, git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour), forge.NewFactory(srv.URL, forge.StaticToken(forgeToken), false, ""), nil, nil, nil, "main", "dotvirt/proposed")
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	for _, tc := range []struct {
		status int
		kind   error
		says   string
	}{
		{http.StatusNotFound, model.ErrNotFound, "the forge has no pull request #7"},
		{http.StatusUnauthorized, model.ErrUnavailable, "pull request #7: the forge refused the console (401)"},
		{http.StatusForbidden, model.ErrUnavailable, "pull request #7: the forge refused the console (403)"},
		{http.StatusBadGateway, model.ErrUnavailable, "pull request #7: the forge failed (502)"},
	} {
		status.Store(int32(tc.status))
		_, err := c.Proposal(proj, 7)
		if !errors.Is(err, tc.kind) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("forge %d: err = %v, want %v saying %q", tc.status, err, tc.kind, tc.says)
		}
		wantNoForgeInternals(t, err, srv.URL)
	}
	srv.Close()
	_, err = c.Proposal(proj, 7)
	if !errors.Is(err, model.ErrUnavailable) || !strings.Contains(err.Error(), "the forge is unreachable") {
		t.Errorf("forge down: err = %v, want ErrUnavailable saying it is unreachable", err)
	}
	wantNoForgeInternals(t, err, srv.URL)
}

// forgeToken is the token dotvirt sends the fake forge; no caller may read it.
const forgeToken = "forge-token-7f3a"

// leakyForgeBody is a forge error body carrying every internal a caller must
// not read: an API path, a host, the token and an opaque detail.
const leakyForgeBody = `{"message":"repo-internal-detail at /api/v1/repos/dotvirt/p for token ` + forgeToken + `","url":"https://forge.internal.example/api/swagger"}`

// wantNoForgeInternals fails when err carries anything a forge failure may
// only log: the forge's host, an API path, the body's detail or the token.
func wantNoForgeInternals(t *testing.T, err error, forgeURL string) {
	t.Helper()
	if err == nil {
		t.Fatal("want an error")
	}
	for _, leak := range []string{strings.TrimPrefix(forgeURL, "http://"), "/api/v1", "repo-internal-detail", "forge.internal.example", forgeToken} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("err %q carries %q", err, leak)
		}
	}
}

// shallowMirror is a project repo cloned from its remote at depth 1: the
// mirror holds main's head but not the commit before it, so a read past the
// head fails inside the mirror. Returns the repo, its head and that commit.
func shallowMirror(t *testing.T) (repo, head, before string) {
	t.Helper()
	bare, _, head := seedMerged(t)
	repo = filepath.Join(t.TempDir(), "shallow.git")
	gitRun(t, filepath.Dir(repo), "clone", "-q", "--bare", "--depth", "1", "file://"+bare, repo)
	return repo, head, revParse(t, bare, "main~1")
}

// wantGitClass fails unless err is kind saying says, with neither the
// mirror's own wording nor the repo's location.
func wantGitClass(t *testing.T, err, kind error, says, repo string) {
	t.Helper()
	if !errors.Is(err, kind) || !strings.Contains(err.Error(), says) {
		t.Fatalf("err = %v, want %v saying %q", err, kind, says)
	}
	for _, leak := range []string{"object not found", repo} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("err %q carries %q", err, leak)
		}
	}
}

// A commit's review reads the mirror: an unknown commit is not found, named
// as the caller gave it, and a known one the mirror cannot read says so; in
// neither case with the mirror's own error.
func TestCommitReadFailureNamesOnlyTheCommit(t *testing.T) {
	bare, _, _ := seedMerged(t)
	c := newTestCoordinator(t, false)
	_, err := c.Commit(project.ProjectInfo{Name: "p", Repo: bare}, strings.Repeat("ab", 20))
	wantGitClass(t, err, model.ErrNotFound, "no commit abababab in the project repo", bare)

	repo, head, _ := shallowMirror(t)
	_, err = c.Commit(project.ProjectInfo{Name: "s", Repo: repo}, head)
	wantGitClass(t, err, model.ErrUnavailable, "commit "+head[:8]+": the project repo could not be read", repo)
}

// A revert of a commit the mirror cannot diff answers the failure's class,
// not the mirror's error.
func TestRevertReadFailureNamesOnlyTheCommit(t *testing.T) {
	repo, head, _ := shallowMirror(t)
	c := newTestCoordinator(t, false)
	_, err := c.Revert(auth.Identity{Username: "alice"}, project.ProjectInfo{Name: "p", Repo: repo}, head, model.PruneSet{})
	wantGitClass(t, err, model.ErrUnavailable, "commit "+head[:8]+": the project repo could not be read", repo)
}

// A VM's history is its manifest file's, named by the merged PRs; a VM git does
// not hold has none rather than an error.
func TestVMHistoryNamesMergedPR(t *testing.T) {
	bare, _, hash := seedMerged(t)
	c := newTestCoordinator(t, false)
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	web, err := c.ObjectHistory(proj, kindsOf(draft.ResourceVM), "alpha", "web", 10, true)
	if err != nil {
		t.Fatalf("VMHistory: %v", err)
	}
	if len(web) != 2 || web[0].Hash != hash || web[0].Title != "Resize web" || web[0].PRNumber != 12 {
		t.Fatalf("web history = %+v", web)
	}
	db, err := c.ObjectHistory(proj, kindsOf(draft.ResourceVM), "alpha", "db", 10, true)
	if err != nil || len(db) != 1 || db[0].Hash != hash {
		t.Errorf("db history = %v %+v, want the one merge that added it", err, db)
	}
	none, err := c.ObjectHistory(proj, kindsOf(draft.ResourceVM), "alpha", "ghost", 10, true)
	if err != nil || len(none) != 0 {
		t.Errorf("untracked VM: %v %+v", err, none)
	}
}

// The read half stands on its own: history and commit review need neither a
// draft store nor an identity, so a Reader built without either serves them.
func TestReaderServesHistoryWithoutStore(t *testing.T) {
	bare, _, hash := seedMerged(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := NewReader(git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour), nil, nil, "main", "dotvirt/proposed")
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	commits, err := r.History(proj, 10)
	if err != nil || len(commits) == 0 || commits[0].Title != "Resize web" || commits[0].PRNumber != 12 {
		t.Fatalf("History = %+v, %v; want the merge named by its PR", commits, err)
	}
	detail, err := r.Commit(proj, hash)
	if err != nil || len(detail.Items) != 2 {
		t.Fatalf("Commit = %+v, %v; want the two items the merge changed", detail, err)
	}
	if _, err := r.VMDrift(proj, "alpha", "web"); !errors.Is(err, model.ErrUnavailable) {
		t.Errorf("without a live source drift is unavailable, got %v", err)
	}
}

// A caller's own proposal reviews from its lane row, never asking the forge,
// and only while every commit on its branch is dotvirt's for them: the commit
// a propose writes passes, for its proposer alone; a reviewer's push onto the
// branch makes it another's.
func TestOwnProposalOnlyWhileDotvirtWroteIt(t *testing.T) {
	f := newProposeFixture(t,
		when("GET", "/pulls", http.StatusOK, "[]"),
		when("POST", "/pulls", http.StatusCreated, `{"number":1,"state":"open","html_url":"http://forge/pulls/1"}`),
	)
	out := f.stageAndPropose(t)
	if b := f.c.ProposedBranch(f.id, f.proj); b != out.Branch {
		t.Fatalf("ProposedBranch = %q, want the branch the propose pushed, %q", b, out.Branch)
	}
	row := model.Proposal{Project: f.proj.Name, PRNumber: out.PRNumber, PRURL: out.PRURL, Title: "edit web", Branch: out.Branch, By: "alice", Approvals: 2}
	f.mu.Lock()
	asked := len(f.sent)
	f.mu.Unlock()
	// A reader opened after each push mirrors it.
	review := func(id auth.Identity) (model.ProposalDetail, error) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		r := NewReader(git.NewRepoSet(ctx, "", "", nil, false, nil, time.Hour), f.c.forge, nil, "main", "dotvirt/proposed")
		return r.OwnProposal(id, f.proj, row)
	}

	d, err := review(f.id)
	if err != nil {
		t.Fatalf("own proposal: %v", err)
	}
	if len(d.Items) != 1 || d.Items[0].Name != "web" || d.Items[0].Kind != "edit" {
		t.Errorf("items = %+v, want the web edit", d.Items)
	}
	if p := d.Proposal; p.PRNumber != 1 || p.Branch != out.Branch || p.Head != revParse(t, f.proj.Repo, out.Branch) || p.Approvals != 0 {
		t.Errorf("proposal = %+v, want the row's identity at the mirrored head", p)
	}
	if _, err := review(auth.Identity{Username: "bob"}); !errors.Is(err, git.ErrForeignCommit) {
		t.Errorf("another caller on alice's branch: %v, want ErrForeignCommit", err)
	}

	work := t.TempDir()
	gitRun(t, work, "clone", "-q", "-b", out.Branch, f.proj.Repo, ".")
	writeWorkFile(t, work, "other/secret.yaml", []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: other-tenant\n"))
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-qm", "reviewer fixup")
	gitRun(t, work, "push", "-q", "origin", out.Branch)
	d, err = review(f.id)
	if !errors.Is(err, git.ErrForeignCommit) || len(d.Items) != 0 {
		t.Errorf("after a reviewer's push: %v %+v, want ErrForeignCommit and no items", err, d.Items)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) != asked {
		t.Errorf("OwnProposal asked the forge: %+v", f.sent[asked:])
	}
}

// An object's change is cut by its whole identity: a document of another API
// group under the same kind, namespace and name is never it, nor is a chunk
// the separator left holding a second document.
func TestObjectChangeMatchesTheWholeIdentity(t *testing.T) {
	netpol := func(app string) string {
		return "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: allow-web\n  namespace: alpha\nspec:\n  podSelector:\n    matchLabels:\n      app: " + app + "\n"
	}
	calico := func(selector string) string {
		return "apiVersion: crd.projectcalico.org/v1\nkind: NetworkPolicy\nmetadata:\n  name: allow-web\n  namespace: alpha\nspec:\n  selector: " + selector + "\n"
	}
	bare, work := seedWork(t, map[string][]byte{"alpha/rules.yaml": []byte(calico("calico-one") + "---\n" + netpol("web"))})
	commit := func(content string) string {
		writeWorkFile(t, work, "alpha/rules.yaml", []byte(content))
		gitRun(t, work, "commit", "-qam", "edit rules")
		return gitOut(t, work, "rev-parse", "HEAD")
	}
	edited := commit(calico("calico-two") + "---\n" + netpol("web-v2"))
	glued := commit(calico("calico-two") + "---\n" + netpol("web-v3") + "--- # glued\nneighbour: secret\n")
	gitRun(t, work, "push", "-q", "origin", "main")
	c := newTestCoordinator(t, false)
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	at := func(hash string) model.ObjectChange {
		t.Helper()
		got, err := c.ObjectChange(proj, kindsOf(draft.ResourceNetworkPolicy), "alpha", "allow-web", hash)
		if err != nil {
			t.Fatalf("ObjectChange: %v", err)
		}
		raw, _ := json.Marshal(got)
		for _, leak := range []string{"calico", "neighbour"} {
			if strings.Contains(string(raw), leak) {
				t.Errorf("change at %s carries %q: %s", hash[:8], leak, raw)
			}
		}
		return got
	}
	if got := at(edited); got.Item == nil || got.Item.Kind != "edit" || !strings.Contains(got.Item.BaseYAML, "app: web\n") || !strings.Contains(got.Item.YAML, "web-v2") {
		t.Errorf("edited = %+v, want the NetworkPolicy's own edit", got.Item)
	}
	at(glued)
}
