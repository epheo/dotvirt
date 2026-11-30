package api

import (
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/internal/tasks"
	"github.com/epheo/dotvirt/pkg/forge"
)

// The Recent Tasks feed. Serving is a pure in-memory read scoped to the caller:
// ops by visible namespace (node ops by the node-read signal), merges by the
// project repos the caller reads whole, their own draft's in any other.
// TasksVersion on the inventory frame tells clients when to re-pull
// (tasksWatermark); the webhook and the proposals refresher keep the feed
// itself fresh.

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	if s.tasks == nil {
		writeJSON(w, []model.TaskEntry{})
		return
	}
	id, c, err := s.userCluster(r)
	if err != nil {
		fail(w, unavailable(err))
		return
	}
	projects, err := s.projectsFor(r.Context(), id, c)
	if err != nil {
		fail(w, err)
		return
	}
	v, err := s.viewFor(r.Context(), id, c)
	if err != nil {
		fail(w, err)
		return
	}
	platform, _ := s.canReadPlatform(r.Context(), id, c)
	canNodes := s.capable(r.Context(), id, c, ask(verbList, ssarNodes, ""))
	narrow := s.narrowRepos(r.Context(), v, projects)
	writeJSON(w, scopeTasks(s.tasks.Ops(), s.tasks.Merges(), s.taskScope(id, projects, v, platform, canNodes, narrow)))
}

// mergeApplied is whether Argo runs merge m: the revision the Application
// sourcing its repo last synced holds the commit the forge merged m with.
// Only the answer leaves the server, never the revision, which moves with
// every merge a partial viewer's feed does not show them.
func (s *Server) mergeApplied(m tasks.Merge) *bool {
	holds, known := false, false
	if s.drift != nil {
		if rev := s.drift.AppliedRevision(m.RepoURL); rev != "" {
			if read, ok := s.repos.Peek(m.RepoURL); ok {
				holds, known = read.Holds(s.cfg.BaseBranch, m.Commit, rev)
			}
		}
	}
	return s.applied.answer(m, holds, known)
}

// appliedMemory keeps each merge's last known answer. Argo can sync a
// revision before the mirror fetches it (the webhook pokes both at once):
// unknown then, the answer would go yes, absent, yes and move a partial
// viewer's watermark exactly when another tenant's merge applied. An answer
// stands until a revision the mirror knows says otherwise; it is dropped with
// its merge from the feed.
type appliedMemory struct {
	mu   sync.Mutex
	seen map[appliedKey]appliedSeen
}

type appliedKey struct{ repo, commit string }

type appliedSeen struct {
	applied bool
	at      time.Time
}

// answer is the verdict to send for m: holds when known, else the last known
// one, else nil.
func (a *appliedMemory) answer(m tasks.Merge, holds, known bool) *bool {
	k := appliedKey{m.RepoURL, m.Commit}
	a.mu.Lock()
	defer a.mu.Unlock()
	if known && m.Commit != "" {
		if a.seen == nil {
			a.seen = map[appliedKey]appliedSeen{}
		}
		cutoff := time.Now().Add(-tasks.MergeRetention)
		for old, v := range a.seen {
			if v.at.Before(cutoff) {
				delete(a.seen, old)
			}
		}
		a.seen[k] = appliedSeen{holds, m.At}
		return &holds
	}
	if v, ok := a.seen[k]; ok {
		return &v.applied
	}
	return nil
}

// recordTask logs one imperative act on a VM or a node into the feed.
func (s *Server) recordTask(verb, namespace, name, by string, ok bool) {
	s.recordOp(tasks.Op{Verb: verb, Namespace: namespace, Name: name, By: by, OK: ok})
}

// recordOp logs op, stamped now. Nil-safe so handlers need no guard (tests and
// degraded wiring construct the Server without a feed).
func (s *Server) recordOp(op tasks.Op) {
	if s.tasks == nil {
		return
	}
	op.At = time.Now()
	s.tasks.RecordOp(op)
}

// taskScope is one caller's view of the feed: ops in a namespace they can read
// (namespace-less node ops behind the node-read signal), merges in a repo
// backing one of their projects. The served feed and the frame's TasksVersion
// both read through it, so the watermark moves exactly when the feed does.
// own is, by repo, the project and draft branch of a caller who may not read
// all of it: the platform repo when they do not read it, a project's when it
// is narrow (narrowRepos). Its merges show only from that branch.
type taskScope struct {
	nsProject, repoProject map[string]string
	canNodes               bool
	own                    map[string]ownLane
	// lists reports whether the caller may list ref where an op ran: VMs, or
	// desktops for an op on one. nil is yes.
	lists func(ref ssarRef, namespace string) bool
	// applied is whether Argo runs a merge, nil while unknown (mergeApplied);
	// a nil func knows none.
	applied func(tasks.Merge) *bool
}

func (sc taskScope) appliedOf(m tasks.Merge) *bool {
	if sc.applied == nil {
		return nil
	}
	return sc.applied(m)
}

// taskScope is id's view of the feed over their projects: every merge of a
// repo they read whole, their own draft's in the platform repo for a caller
// who does not read it and in the repos narrow names.
func (s *Server) taskScope(id auth.Identity, projects []project.ProjectInfo, v callerView, readsPlatform, canNodes bool, narrow map[string]bool) taskScope {
	platform := s.platformProject()
	if readsPlatform {
		projects = append(projects[:len(projects):len(projects)], platform)
	}
	sc := newTaskScope(projects, canNodes)
	sc.lists = v.lists
	sc.applied = s.mergeApplied
	if !readsPlatform && platform.Repo != "" {
		sc.own[forge.NormalizeRepoURL(platform.Repo)] = ownLane{platform.Name, s.reader.ProposedBranch(id, platform)}
	}
	for _, p := range projects {
		if narrow[p.Name] && p.Repo != "" {
			repo := forge.NormalizeRepoURL(p.Repo)
			delete(sc.repoProject, repo)
			sc.own[repo] = ownLane{p.Name, s.reader.ProposedBranch(id, p)}
		}
	}
	return sc
}

type ownLane struct{ project, branch string }

func newTaskScope(projects []project.ProjectInfo, canNodes bool) taskScope {
	sc := taskScope{nsProject: map[string]string{}, repoProject: map[string]string{}, own: map[string]ownLane{}, canNodes: canNodes}
	for _, p := range projects {
		for _, ns := range p.Namespaces {
			sc.nsProject[ns] = p.Name
		}
		if p.Repo != "" {
			sc.repoProject[forge.NormalizeRepoURL(p.Repo)] = p.Name
		}
	}
	return sc
}

// op reports whether the caller sees o, and the project it shows under.
func (sc taskScope) op(o tasks.Op) (project string, ok bool) {
	if o.Namespace == "" {
		return "", sc.canNodes
	}
	project = sc.nsProject[o.Namespace]
	ref := ssarVM
	switch {
	case o.Desktop:
		ref = ssarDesktops
	case o.Pool:
		ref = ssarDesktopPools
	}
	return project, project != "" && (sc.lists == nil || sc.lists(ref, o.Namespace))
}

// merge reports whether the caller sees m, and the project it shows under.
func (sc taskScope) merge(m tasks.Merge) (project string, ok bool) {
	if project, ok = sc.repoProject[m.RepoURL]; ok {
		return project, true
	}
	if own, ok := sc.own[m.RepoURL]; ok && own.branch != "" && m.Branch == own.branch {
		return own.project, true
	}
	return "", false
}

// scopeTasks projects the feed onto one caller's visibility. Pure, so it
// unit-tests without a Server.
func scopeTasks(ops []tasks.Op, merges []tasks.Merge, sc taskScope) []model.TaskEntry {
	out := []model.TaskEntry{}
	for _, o := range ops {
		proj, ok := sc.op(o)
		if !ok {
			continue
		}
		out = append(out, model.TaskEntry{
			Kind: "op", Verb: o.Verb, Namespace: o.Namespace, Name: o.Name, Desktop: o.Desktop, Pool: o.Pool,
			Project: proj, By: o.By, OK: o.OK, At: o.At.UTC().Format(time.RFC3339),
		})
	}
	for _, m := range merges {
		proj, ok := sc.merge(m)
		if !ok {
			continue
		}
		out = append(out, model.TaskEntry{
			Kind: "merge", Verb: "Merged", Project: proj, PRNumber: m.Number,
			PRURL: m.URL, Title: m.Title, By: m.By, OK: true, At: m.At.UTC().Format(time.RFC3339),
			Applied: sc.appliedOf(m),
		})
	}
	// All timestamps are self-formatted RFC3339 UTC, so lexicographic order is
	// chronological.
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}
