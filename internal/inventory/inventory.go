// Package inventory assembles the multi-tenant project tree: for each project the
// caller's token can see, it reads that project's git repo, keeps the VMs in the
// project's namespaces, and enriches them with the caller's live cluster + Argo
// view. It is the shared core behind both the HTTP /api/inventory handler and the
// per-subscriber WebSocket push, so the two never drift.
package inventory

import (
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/epheo/dotvirt/internal/argo"
	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/clusterstate"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/forge"
)

// Inputs are the facts the build needs. Live and Drift come from the SA-owned
// shared snapshot (identical for every tenant), filtered to the caller's projects
// by enrich(); Projects is the caller's authorized, repo-resolved set. A nil Drift
// means Argo isn't wired (Sync left unset); a non-nil (possibly empty) Drift means
// it is, so a VM absent from the map is NotTracked.
type Inputs struct {
	Projects []project.ProjectInfo
	Branch   string // repo branch to read (e.g. base/main); empty -> repo default
	Repos    *git.RepoSet

	Live  clusterstate.LiveView
	Drift map[string]argo.Drift
	// ProjectDrift is each project's ArgoCD Application rollup keyed by canonical
	// repoURL. Nil (like Drift) means Argo isn't wired or hasn't synced; non-nil with a
	// repo absent means no Application manages it (GitOps left nil, no alarm).
	ProjectDrift map[string]model.ProjectSync
	// ForeignApps are the live apps on other sources than repo
	// (argo.Snapshot.ForeignApps); nil means Argo isn't wired.
	ForeignApps func(repo string) map[string]bool

	// Visible is the caller's visible namespaces, nil meaning all; Owners maps
	// every project namespace to its project (project.Resolver.Owners), nil
	// leaving OutOfProject unreported. A placement issue is shown when its
	// namespace is visible or belongs to no project, so a caller never learns
	// about a tenant namespace hidden from them.
	Visible map[string]bool
	Owners  map[string]string
	// Kinds is what a tenant repo may declare on this install: a repo object
	// it refuses is a PlatformKinds issue.
	Kinds changeset.KindRule
	// ListsVMs reports whether the caller may list VMs in a namespace it sees;
	// nil is yes.
	ListsVMs func(namespace string) bool
	// ListsVMIs reports whether the caller may list running instances there:
	// a VM's address, host and guest facts come from them. nil is yes.
	ListsVMIs func(namespace string) bool
	// ScopeSync narrows a project's GitOps rollup to what the caller may read;
	// nil leaves it whole.
	ScopeSync func(project.ProjectInfo, model.ProjectSync) *model.ProjectSync
	// RepoPage is the browser URL of a project's repo; nil leaves it unset.
	RepoPage func(repoURL string) string
	// Whole reports whether the caller reads a project's whole repo; nil is
	// yes. Only such a caller gets its Head: anyone else's task feed shows
	// them their own merges alone, and Head would time every other.
	Whole func(project.ProjectInfo) bool
}

// Build produces the inventory. A project whose repo can't be read (or that has
// no/conflicting repo) is still listed, with its Error set and namespaces empty,
// so a single broken tenant never blanks the whole tree.
func Build(in Inputs) model.Inventory {
	projects := make([]model.Project, 0, len(in.Projects))
	for _, p := range in.Projects {
		projects = append(projects, buildProject(in, p))
	}
	return model.Inventory{Projects: projects}
}

// repoErrs holds the last repo error logged per project: Build runs per
// identity per frame, so an unchanged failure is logged once, not every frame.
var repoErrs sync.Map

func logRepoErr(project string, err error) {
	if err == nil {
		repoErrs.Delete(project)
		return
	}
	msg := err.Error()
	if prev, loaded := repoErrs.Swap(project, msg); loaded && prev == msg {
		return
	}
	log.Printf("inventory: project %s: %s", project, msg)
}

func buildProject(in Inputs, p project.ProjectInfo) model.Project {
	out := model.Project{Name: p.Name, Title: p.Title, Repo: p.Repo, Error: p.Error, Namespaces: []model.ProjectNamespace{}}
	if in.RepoPage != nil && p.Repo != "" {
		out.RepoPage = in.RepoPage(p.Repo)
	}
	// The GitOps rollup is keyed by the Application's repo, independent of whether
	// dotvirt can read the repo - so it's attached even when the repo read below fails
	// (that's exactly when a "sync unhealthy" badge matters most).
	if in.ProjectDrift != nil && p.Repo != "" {
		if ps, ok := in.ProjectDrift[forge.NormalizeRepoURL(p.Repo)]; ok {
			out.GitOps = &ps
			if in.ScopeSync != nil {
				out.GitOps = in.ScopeSync(p, ps)
			}
		}
	}
	// A dead or unresolved repo must not blind the inventory: live objects are
	// cluster facts. The error becomes a badge; namespaces and running VMs still
	// render (NotTracked). Hiding them made stranded and not-yet-managed projects
	// look empty and invited the wrong recovery actions.
	var vms []model.VM
	if p.Repo != "" {
		// The badge names the failure only: git errors carry the forge URL and
		// transport detail, and every subscriber of the project sees this text.
		read, _, err := in.Repos.Get(p.Repo, p.Path)
		if err != nil {
			out.Error = "repo unavailable"
			err = fmt.Errorf("open repo: %w", err)
		} else if vms, err = changeset.VMsOnBranch(read, in.Branch); err != nil {
			out.Error = "repo unreadable"
			err = fmt.Errorf("read repo: %w", err)
		} else if err = placementIssues(&out, in, read); err != nil {
			out.Error = "repo unreadable"
			err = fmt.Errorf("read repo: %w", err)
		}
		if read != nil && (in.Whole == nil || in.Whole(p)) {
			out.Head = read.FolderHead(in.Branch)
		}
		logRepoErr(p.Name, err)
	}

	allowed := toSet(p.Namespaces)
	byNS := map[string][]model.VM{}
	// Pre-seed the project's namespaces so an empty one still shows as a node
	// (non-nil slice -> serializes as [] not null).
	for _, ns := range p.Namespaces {
		byNS[ns] = []model.VM{}
	}
	inGit := map[string]struct{}{}
	for _, vm := range vms {
		if _, ok := allowed[vm.Namespace]; !ok {
			continue // manifest for a namespace outside this project; ignore
		}
		if in.ListsVMs != nil && !in.ListsVMs(vm.Namespace) {
			continue
		}
		inGit[vm.Namespace+"/"+vm.Name] = struct{}{}
		enrich(&vm, in)
		byNS[vm.Namespace] = append(byNS[vm.Namespace], vm)
	}

	// Cluster-only VMs: live in a project namespace but absent from git on the
	// base branch (a fresh clone target, an out-of-band create). Shown so the
	// inventory matches the cluster and "Adopt into git" has a row to act on.
	// NotTracked by definition (nothing on main for Argo to manage); desired
	// state doesn't exist, so Power is Unknown and config fields stay empty -
	// an empty SourceFile is the UI's "not in git" marker.
	foreign := sync.OnceValue(func() map[string]bool {
		if in.ForeignApps == nil {
			return nil
		}
		return in.ForeignApps(p.Repo)
	})
	for ns := range allowed {
		if in.ListsVMs != nil && !in.ListsVMs(ns) {
			continue
		}
		for name, live := range in.Live[ns] {
			if _, tracked := inGit[ns+"/"+name]; tracked {
				continue
			}
			vm := model.VM{Namespace: ns, Name: name, Power: model.PowerUnknown, Sync: model.SyncNotTracked}
			var apps map[string]bool
			if live.Hold.Claim != "" {
				apps = foreign()
			}
			vm.AdoptBlock = live.Hold.Why(apps)
			applyLiveFor(&vm, live, in)
			byNS[ns] = append(byNS[ns], vm)
		}
	}

	out.Namespaces = groupNamespaces(byNS)
	return out
}

// placementIssues fills the project's Unnamespaced, OutOfProject,
// PlatformKinds and SourceOverrides from the base branch, limited to what the
// caller may see.
func placementIssues(out *model.Project, in Inputs, read *git.Repo) error {
	pl, err := changeset.PlacementOnBranch(read, in.Branch)
	if err != nil {
		return err
	}
	shown := func(ns string) bool {
		return in.Visible == nil || in.Visible[ns] || in.Owners[ns] == ""
	}
	out.SourceOverrides = slices.Clone(pl.SourceOverrides)
	for _, ref := range pl.Implied {
		if shown(ref.Namespace) {
			out.Unnamespaced = append(out.Unnamespaced, ref)
		}
	}
	for _, ref := range pl.Undeclarable(in.Kinds) {
		if shown(ref.Namespace) {
			out.PlatformKinds = append(out.PlatformKinds, ref)
		}
	}
	if in.Owners == nil {
		return nil
	}
	for _, ns := range pl.Namespaces {
		if in.Owners[ns] != out.Name && shown(ns) {
			out.OutOfProject = append(out.OutOfProject, pl.Named[ns]...)
		}
	}
	return nil
}

// groupNamespaces turns a namespace->VMs map into sorted ProjectNamespace
// buckets (VMs by name, namespaces by name).
func groupNamespaces(byNS map[string][]model.VM) []model.ProjectNamespace {
	out := make([]model.ProjectNamespace, 0, len(byNS))
	for ns, vms := range byNS {
		sort.Slice(vms, func(i, j int) bool { return vms[i].Name < vms[j].Name })
		out = append(out, model.ProjectNamespace{Namespace: ns, VMs: vms})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace < out[j].Namespace })
	return out
}

// Adoptable finds the namespaces holding VMs but carrying no project label -
// tenants that predate dotvirt on this cluster. labeled is the project-labeled
// namespace set (the SA snapshot's namespace watch is label-selected, so it IS
// that set); system namespaces are skipped.
func Adoptable(live clusterstate.LiveView, labeled []project.Namespace) []model.AdoptableNamespace {
	owned := make(map[string]bool, len(labeled))
	for _, ns := range labeled {
		owned[ns.Name] = true
	}
	out := []model.AdoptableNamespace{}
	for ns, vms := range live {
		if len(vms) == 0 || owned[ns] || isSystemNamespace(ns) {
			continue
		}
		out = append(out, model.AdoptableNamespace{Namespace: ns, VMs: len(vms)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace < out[j].Namespace })
	return out
}

func isSystemNamespace(ns string) bool {
	return strings.HasPrefix(ns, "openshift-") || strings.HasPrefix(ns, "kube-") ||
		strings.HasSuffix(ns, "-operator-system") // an operator's home is never a tenant
}

func enrich(vm *model.VM, in Inputs) {
	if s, ok := in.Live[vm.Namespace][vm.Name]; ok {
		applyLiveFor(vm, s, in)
	}
	if in.Drift != nil { // nil = Argo not wired; non-nil = configured
		if d, ok := in.Drift[vm.Namespace+"/"+vm.Name]; ok {
			vm.Sync, vm.Health, vm.SyncError = d.Sync, d.Health, d.Message
		} else {
			// This VM IS in git (it was parsed from the repo), so absence from
			// every Application is the awaiting-Argo window, not "not tracked" -
			// that label belongs to cluster-only VMs and invites re-adoption.
			vm.Sync = model.SyncPending
		}
	}
}

// applyLiveFor applies what the caller may read of s: without the instances,
// the phase alone, which the VM's own status carries.
func applyLiveFor(vm *model.VM, s clusterstate.LiveVM, in Inputs) {
	if in.ListsVMIs != nil && !in.ListsVMIs(vm.Namespace) {
		// The VM object's own verdict; the rest is read from its instance.
		vm.Phase, vm.RestartPending, vm.Provisioning = s.Phase, s.RestartPending, s.Provisioning
		return
	}
	applyLive(vm, s)
}

// applyLive copies one VM's snapshot state onto its inventory row.
func applyLive(vm *model.VM, s clusterstate.LiveVM) {
	vm.Phase, vm.GuestIP, vm.NodeName = s.Phase, s.GuestIP, s.NodeName
	vm.Paused = s.Paused
	vm.Failure, vm.RestartPending, vm.MigrateBlock = s.Failure, s.RestartPending, s.MigrateBlock
	vm.Unschedulable = s.Unschedulable
	vm.Provisioning = s.Provisioning
	vm.IPs, vm.OS, vm.MemoryActual = s.IPs, s.OS, s.MemoryActual
	vm.VCPUs = s.VCPUs
	// Merge live per-NIC addresses onto the manifest's adapters (by name). Build a
	// fresh slice so the cached manifest VM isn't mutated across builds.
	if len(s.Interfaces) > 0 && len(vm.Networks) > 0 {
		live := make(map[string]clusterstate.LiveNIC, len(s.Interfaces))
		for _, n := range s.Interfaces {
			live[n.Name] = n
		}
		nics := make([]model.NIC, len(vm.Networks))
		copy(nics, vm.Networks)
		for i := range nics {
			if ln, ok := live[nics[i].Name]; ok {
				nics[i].MAC, nics[i].IP = ln.MAC, ln.IP
			}
		}
		vm.Networks = nics
	}
	if !s.StartedAt.IsZero() {
		vm.StartedAt = s.StartedAt.UTC().Format(time.RFC3339)
	}
	if m := s.Migration; m != nil {
		vm.Migration = &model.Migration{
			SourceNode: m.SourceNode,
			TargetNode: m.TargetNode,
			Completed:  m.Completed,
			Failed:     m.Failed,
		}
		if !m.StartedAt.IsZero() {
			vm.Migration.StartedAt = m.StartedAt.UTC().Format(time.RFC3339)
		}
		if !m.EndedAt.IsZero() {
			vm.Migration.EndedAt = m.EndedAt.UTC().Format(time.RFC3339)
		}
	}
}

func toSet(items []string) map[string]struct{} {
	out := make(map[string]struct{}, len(items))
	for _, it := range items {
		out[it] = struct{}{}
	}
	return out
}
