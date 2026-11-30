package changeset

import (
	"fmt"
	"strings"
	"time"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/internal/tasks"
	"github.com/epheo/dotvirt/pkg/forge"
)

// RecentlyMerged lists PRs merged into proj's base branch since 'since' - the
// task feed's merged lane (the poll backstop behind the forge webhook, and the
// reseed after a restart). Attribution comes from the head branch, not the PR
// poster, which may be dotvirt's account or a forge account named otherwise
// (see tasks.MergeAuthor).
func (r *Reader) RecentlyMerged(proj project.ProjectInfo, since time.Time) ([]tasks.Merge, error) {
	if proj.Repo == "" {
		return nil, nil
	}
	fc := r.forge.For(proj.Repo) // nil-safe: nil factory / unparsable repo -> nil client
	if fc == nil {
		return nil, nil
	}
	prs, err := fc.MergedPRs(r.baseBranch, 20)
	if err != nil {
		return nil, err
	}
	repo := forge.NormalizeRepoURL(proj.Repo)
	var out []tasks.Merge
	for _, pr := range prs {
		if pr.MergedAt.Before(since) {
			continue
		}
		out = append(out, tasks.Merge{
			RepoURL: repo,
			Number:  pr.Number,
			URL:     fc.PullURL(pr.Number),
			Title:   pr.Title,
			By:      tasks.MergeAuthor(pr.HeadBranch(), r.proposed, pr.User.Login),
			Branch:  pr.HeadBranch(),
			Head:    pr.Head.Sha,
			Commit:  pr.MergeCommitSha,
			At:      pr.MergedAt,
		})
	}
	return out, nil
}

// proposedBranch derives the per-(user, project) working branch under the
// configured prefix, e.g. dotvirt/proposed/<user>/<project>-<hash>. The readable
// segments are sanitized to valid git refs (refSegment is lossy), so a short hash
// of the RAW (user, project) is appended to guarantee distinct identities never
// share a branch - without it, two usernames that sanitize to the same string
// would force-push over each other's PR. The user segment never takes a
// reserved form (userSegment).
func (r *Reader) proposedBranch(user, project string) string {
	return r.proposed + "/" + userSegment(user) + "/" + refSegment(project) + "-" + shortHash(user, project)
}

// toChangesetItems is the commit of entries, each read as the gate weighed it
// (writeOf). A settings edit is applied to its file as base holds it at
// commit time and its result checked there (keepsDeclared): staging only
// dry-ran it on an earlier version.
func (c *Coordinator) toChangesetItems(proj project.ProjectInfo, entries []draft.Entry) []git.ChangesetItem {
	items := make([]git.ChangesetItem, 0, len(entries))
	for _, e := range entries {
		switch writeOf(e) {
		case wholeFile:
			items = append(items, git.ChangesetItem{Path: e.SourceFile, NewContent: []byte(e.Manifest), BaseBlob: e.BaseBlob})
		case fieldWrite:
			edit := *e.Edit
			items = append(items, git.ChangesetItem{
				Path: e.SourceFile,
				Transform: func(current []byte) ([]byte, error) {
					if err := namedVM(e.SourceFile, current, e.Namespace, e.Name); err != nil {
						return nil, err
					}
					// Refused here as staging refuses it: ApplyEditFor reads
					// the whole file back, and its refusal, which staleEdit
					// keeps, would quote the decoder on any document of it.
					if _, err := vmsIn(e.SourceFile, current); err != nil {
						return nil, err
					}
					out, err := manifest.ApplyEditFor(current, defaultNamespace(e.SourceFile), e.Namespace, e.Name, edit, targetOf(e))
					if err != nil {
						return nil, &staleEdit{entry: e, base: c.baseBranch, err: err}
					}
					return out, keepsDeclared(c.kindRule(), proj, e.SourceFile, current, out)
				},
			})
		case removal:
			items = append(items, git.ChangesetItem{Path: e.SourceFile, Delete: true, BaseBlob: e.BaseBlob})
		}
	}
	return items
}

// reviewed is one open PR's review state at one head. Approvals and checks are
// re-read only when the PR may have moved (see settled), so a refresh whose PRs
// stand still costs one list call instead of two more per PR.
type reviewed struct {
	sha       string
	updatedAt time.Time
	approvals int
	checks    string
}

// settled reports whether pr's cached state can still be trusted: the head is
// the same, nothing touched the PR since (a review bumps updated_at), and CI
// has finished - a status change does not touch the PR, so a pending check
// must be polled until it lands. No status at all settles once the PR has
// been quiet for ciGrace: a repo without CI never reports one.
func (rv reviewed) settled(pr forge.PR) bool {
	if rv.sha != pr.Head.Sha || !rv.updatedAt.Equal(pr.UpdatedAt) {
		return false
	}
	switch rv.checks {
	case "success", "failure", "error":
		return true
	case "":
		return time.Since(pr.UpdatedAt) > ciGrace
	}
	return false
}

// ciGrace is how long after a PR's last activity (a push bumps it) CI that
// exists would have reported its first status.
const ciGrace = 10 * time.Minute

// OpenProposals lists every open PR into proj's base branch - the Changes
// pane's Proposed lane, one read shared by all the project's members: a PR is
// the project's git history in waiting, visible to whoever may read that
// history. Whose it is stays the reader's question (OwnsProposal). Empty (nil
// error) when the project has no repo/forge or nothing is open.
func (r *Reader) OpenProposals(proj project.ProjectInfo) ([]model.Proposal, error) {
	if proj.Repo == "" {
		return nil, nil
	}
	fc := r.forge.For(proj.Repo) // nil-safe: nil factory / unparsable repo -> nil client
	if fc == nil {
		return nil, nil
	}
	open, err := fc.OpenPRs(r.baseBranch)
	if err != nil {
		return nil, err
	}
	key := forge.NormalizeRepoURL(proj.Repo)
	if len(open) == 0 {
		r.setReviewed(key, nil)
		return nil, nil
	}
	// Review state, each read best-effort: an unreadable plane stays zero
	// (unknown), which the UI renders as nothing - never as "no rule" - and is
	// not remembered, so the next refresh reads it again. The branch rule is
	// one read for all of them.
	required := 0
	if req, found, rerr := fc.RequiredApprovals(r.baseBranch); rerr == nil && found {
		required = req
	}
	// The heads come from the mirror the reviews render from, read only when
	// it is open: a clone must not stall the refresher. A head left empty is
	// filled by a later pass (a GitChanged or the backstop).
	read, _ := r.repos.Peek(proj.Repo)
	prev := r.getReviewed(key)
	next := make(map[int]reviewed, len(open))
	out := make([]model.Proposal, 0, len(open))
	for _, pr := range open {
		p := r.proposalRow(proj, pr, read)
		p.RequiredApprovals = required
		rv, ok := prev[pr.Number]
		if !ok || !rv.settled(pr) {
			rv, ok = reviewed{sha: pr.Head.Sha, updatedAt: pr.UpdatedAt}, true
			if n, aerr := fc.Approvals(pr.Number); aerr == nil {
				rv.approvals = n
			} else {
				ok = false
			}
			if pr.Head.Sha != "" {
				if st, serr := fc.CombinedStatus(pr.Head.Sha); serr == nil {
					rv.checks = st
				} else {
					ok = false
				}
			}
		}
		if ok {
			next[pr.Number] = rv
		}
		p.Approvals, p.Checks = rv.approvals, rv.checks
		out = append(out, p)
	}
	r.setReviewed(key, next)
	return out, nil
}

func (r *Reader) getReviewed(repo string) map[int]reviewed {
	r.reviewMu.Lock()
	defer r.reviewMu.Unlock()
	return r.reviewed[repo]
}

func (r *Reader) setReviewed(repo string, prs map[int]reviewed) {
	r.reviewMu.Lock()
	defer r.reviewMu.Unlock()
	if r.reviewed == nil {
		r.reviewed = map[string]map[int]reviewed{}
	}
	r.reviewed[repo] = prs
}

// proposalRow is a PR's identity as the lane carries it. By comes from the
// head branch the way the task feed attributes merges, since the poster may
// be dotvirt's account. read is the project's mirror, nil when it is
// unavailable.
func (r *Reader) proposalRow(proj project.ProjectInfo, pr forge.PR, read *git.Repo) model.Proposal {
	branch, head := pr.HeadBranch(), ""
	if read != nil && branch != "" {
		head = read.BranchHash(branch)
	}
	return model.Proposal{
		Project: proj.Name, PRNumber: pr.Number, PRURL: r.forge.PullPage(proj.Repo, pr.Number), Title: pr.Title,
		Branch: branch, Head: head, ForgeHead: pr.Head.Sha,
		By:     tasks.MergeAuthor(branch, r.proposed, pr.User.Login),
		Revert: strings.HasPrefix(branch, r.proposed+"/"+tasks.RevertSegment+"/"),
		Seed:   branch == r.seedBranch(),
	}
}

// OwnsProposal reports whether id opened the PR on branch: the per-(user,
// project) draft branch or one of the user's revert branches. Exact by
// construction - both names carry a hash of the raw identity - where the By
// segment a row shows is lossy; a revert branch from before the hash is
// matched by its readable name. Pure string work, safe on the broadcast path.
func (r *Reader) OwnsProposal(id auth.Identity, proj project.ProjectInfo, branch string) bool {
	return branch == r.proposedBranch(id.Username, proj.Name) ||
		strings.HasPrefix(branch, r.revertPrefix(id.Username, proj.Name)) ||
		r.ownsLegacyRevert(id.Username, proj.Name, branch)
}

// ProposedBranch is the branch id's draft for proj is proposed on: exact, as
// it carries the identity hash.
func (r *Reader) ProposedBranch(id auth.Identity, proj project.ProjectInfo) string {
	return r.proposedBranch(id.Username, proj.Name)
}

// defaultTitle names an untitled proposal by what it does, so the history row
// and the forge list read as the change rather than as a count.
func defaultTitle(view model.DraftView) string {
	if len(view.Items) == 0 {
		return ""
	}
	verbs := map[string]string{"edit": "Update", "create": "Create", "delete": "Delete"}
	kind := view.Items[0].Kind
	names := make([]string, 0, len(view.Items))
	for _, it := range view.Items {
		if it.Kind != kind {
			kind = ""
		}
		names = append(names, it.Name)
	}
	list := shortList(names, 3)
	verb, ok := verbs[kind]
	if !ok {
		return fmt.Sprintf("%d changes: %s", len(view.Items), list)
	}
	if kind == "edit" && len(view.Items) == 1 {
		if t := valueTitle(view.Items[0]); t != "" {
			return t
		}
		if c, ok := wholeEdit(view.Items[0]); ok {
			return c.Field + " " + c.To
		}
		return verb + " " + list + ": " + changeSummary(view.Items[0].Changes)
	}
	return verb + " " + list
}

// wholeEdit is it's one change when it is its manifest rewritten whole, the
// row naming its object: "Edit desktop default/brave".
func wholeEdit(it model.DraftItem) (model.Change, bool) {
	if len(it.Changes) != 1 {
		return model.Change{}, false
	}
	c := it.Changes[0]
	return c, c.Action == "change" && c.From == "" && c.To != "" && c.Field == draft.Resource(it.Resource).EditLabel()
}

// valueTitle says what a one-VM edit sets, the way a reviewer reads it:
// "web-1: 4 vCPU, 8 GiB memory". Empty unless every change is a plain value
// on a VM and there are few enough to read in a title.
func valueTitle(it model.DraftItem) string {
	if (it.Resource != "" && it.Resource != "vm") || len(it.Changes) == 0 || len(it.Changes) > 3 {
		return ""
	}
	parts := make([]string, 0, len(it.Changes))
	for _, c := range it.Changes {
		if c.Action != "change" || c.To == "" {
			return ""
		}
		switch c.Field {
		case "CPU", "Instance type":
			parts = append(parts, c.To)
		case "Memory":
			parts = append(parts, binaryUnits(c.To)+" memory")
		case "Power":
			parts = append(parts, "power "+strings.ToLower(c.To))
		default:
			return ""
		}
	}
	return it.Name + ": " + strings.Join(parts, ", ")
}

// binaryUnits spells a Kubernetes quantity's binary suffix out: "8Gi" reads "8 GiB".
func binaryUnits(q string) string {
	for _, s := range []string{"Ki", "Mi", "Gi", "Ti"} {
		if n, ok := strings.CutSuffix(q, s); ok && n != "" {
			return n + " " + s + "B"
		}
	}
	return q
}

// changeSummary is one change spelled out, or the fields a multi-field edit touches.
func changeSummary(changes []model.Change) string {
	if len(changes) == 1 {
		c := changes[0]
		switch c.Action {
		case "change":
			return fmt.Sprintf("%s %s -> %s", c.Field, c.From, c.To)
		case "add":
			return fmt.Sprintf("%s + %s", c.Field, c.To)
		case "remove":
			return fmt.Sprintf("%s - %s", c.Field, c.From)
		}
	}
	fields := make([]string, 0, len(changes))
	seen := map[string]bool{}
	for _, c := range changes {
		if !seen[c.Field] {
			seen[c.Field] = true
			fields = append(fields, c.Field)
		}
	}
	return shortList(fields, 3)
}

// shortList joins up to max names, counting the rest.
func shortList(names []string, max int) string {
	if len(names) <= max {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(names[:max], ", "), len(names)-max)
}
