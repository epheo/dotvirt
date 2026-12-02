package changeset

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
)

// The two reconcile directions for out-of-band cluster changes: Adopt proposes
// live->main (git catches up to the cluster), Resync forces main->live (the
// cluster catches up to git). VMDrift renders the gap between them.

// liveVM pairs a running object's parsed form with the manifest bytes git would hold,
// so one read serves both the comparison and the adoption.
type liveVM struct {
	vm      model.VM
	content []byte
}

// liveVMs is the "actual" side of every reconcile: the cluster itself, serialized into
// the shape git holds. Parsed with the same parser that reads the repo, so a diff
// compares like with like and never reports the serializer as drift. Callers pass only
// the namespaces they are asking about; a one-VM lookup must not marshal the project.
//
// Refuses while the VM reflector is still on its initial LIST: absent-from-live is what
// makes VMDrift report drift and Adopt say the VM is not running, so a half-filled
// snapshot would flag every tracked VM in the project. Unavailable beats wrong.
func (r *Reader) liveVMs(namespaces []string) ([]liveVM, error) {
	if r.live == nil {
		return nil, fmt.Errorf("%w: live cluster state", model.ErrUnavailable)
	}
	if !r.live.Ready() {
		return nil, fmt.Errorf("%w: live cluster state still loading", model.ErrUnavailable)
	}
	var out []liveVM
	for _, m := range r.live.VMManifests(namespaces) {
		// An exported manifest always carries its namespace, so there is none to default.
		vms, err := manifest.ParseVMs(m.Path, m.Content, "")
		if err != nil {
			// One unreadable VM must not take the project's whole drift view with it; the
			// adapter that serialized it drops its own failures the same way.
			log.Printf("live manifest %s: %v", m.Path, err)
			continue
		}
		for _, vm := range vms {
			out = append(out, liveVM{vm: vm, content: m.Content})
		}
	}
	return out, nil
}

func (r *Reader) findLiveVM(namespace, name string) (liveVM, bool, error) {
	live, err := r.liveVMs([]string{namespace})
	if err != nil {
		return liveVM{}, false, err
	}
	for _, l := range live {
		if l.vm.Namespace == namespace && l.vm.Name == name {
			return l, true, nil
		}
	}
	return liveVM{}, false, nil
}

// Adopt stages a VM's live state into (id, proj)'s draft, so out-of-band cluster
// changes can be proposed INTO main (live->main reconcile): as an edit making base
// match the cluster when the VM is tracked, laid over any edit staged for it (see
// stageEdit), or as a create of its manifest when it exists only in the cluster
// (a fresh clone target, an out-of-band create).
func (c *Coordinator) Adopt(id auth.Identity, proj project.ProjectInfo, namespace, name string) (model.DraftView, error) {
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	desired, okD, err := findVM(read, c.baseBranch, namespace, name)
	if err != nil {
		return model.DraftView{}, err
	}
	actual, okA, err := c.findLiveVM(namespace, name)
	if err != nil {
		return model.DraftView{}, err
	}
	if !okA {
		return model.DraftView{}, fmt.Errorf("%w: %s/%s is not running", model.ErrNotFound, namespace, name)
	}
	if !okD {
		// The VM index skips a file that does not parse; the declared index
		// still names it, and a create would declare the VM a second time.
		if err := c.requireUndeclaredVM(read, namespace, name); err != nil {
			return model.DraftView{}, err
		}
		// No file on base: the live manifest is staged verbatim, so the
		// proposal is exactly what the cluster holds.
		return c.stage(id, proj, draft.Entry{
			Kind:       draft.KindCreate,
			Namespace:  actual.vm.Namespace,
			Name:       actual.vm.Name,
			SourceFile: actual.vm.SourceFile,
			Manifest:   string(actual.content),
		})
	}

	edit := manifest.EditToMatch(desired, actual.vm)
	if edit.Empty() {
		return model.DraftView{}, fmt.Errorf("%w: no drift to adopt for %s/%s", model.ErrInvalid, namespace, name)
	}
	return c.stageEdit(id, proj, draft.Entry{
		Kind:      draft.KindEdit,
		Namespace: namespace,
		Name:      name,
		Edit:      &edit,
	})
}

// AdoptObjects stages every captured object git does not already declare - one
// create entry carrying the live manifest - into (id, proj)'s draft, so a whole
// namespace (or the cluster scope) comes under GitOps in a single PR, not just
// its VMs. The caller captures under its own token (cluster.AdoptableObjects)
// and this only stages, keeping the coordinator cluster-free. Idempotent:
// re-staging replaces the draft entry. Cluster-scoped objects (empty Namespace)
// stage under the model.ClusterScopeNS sentinel, the identity the platform
// tier's edit and delete use. where names the scope in the nothing-to-adopt
// error.
//
// What base already declares is dropped here rather than by the capture, because git
// is the authority on that and only the coordinator can read it. Skipping it would
// restate the repo, overwriting hand-authored manifests with the live defaulted copy.
func (c *Coordinator) AdoptObjects(id auth.Identity, proj project.ProjectInfo, where string, objs []model.Adoptable) (model.DraftView, error) {
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	idx, err := indexDeclared(read, c.baseBranch)
	if err != nil {
		return model.DraftView{}, err
	}
	var entries []draft.Entry
	var platformTier, off error
	for _, o := range objs {
		if _, ok := idx.Files[model.ObjectRef{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}]; ok {
			continue
		}
		// A raw NetworkAttachmentDefinition beside the VMs is the platform's to
		// declare: left out, so the rest of the namespace still comes under git.
		_, k, _ := model.LookupKind(o.Kind)
		if err := tenantDeclarable(c.kindRule(), proj, k.Group, o.Kind, o.Name); err != nil {
			platformTier = err
			continue
		}
		// So are pools and desktops where desktops are not on. Told to who may
		// create them there: the route kept those alone.
		if k == model.KindVdiPool || k == model.KindVdiInstance {
			err := c.desktopsAreOn(proj, []string{o.Namespace}, nil)
			if errors.Is(err, ErrDesktopsOff) {
				off = err
				continue
			}
			if err != nil {
				return model.DraftView{}, err
			}
		}
		entries = append(entries, draft.Entry{
			Kind:       draft.KindCreate,
			Resource:   adoptResource(o.Kind),
			Namespace:  model.DraftNamespace(o.Namespace),
			Name:       o.Name,
			SourceFile: o.Path,
			Manifest:   string(o.Manifest),
		})
	}
	switch {
	case len(entries) == 0 && platformTier != nil:
		return model.DraftView{}, platformTier
	case len(entries) == 0 && off != nil:
		return model.DraftView{}, off
	case len(entries) == 0:
		return model.DraftView{}, fmt.Errorf("%w: nothing to adopt in %s: git already describes everything running there", model.ErrInvalid, where)
	}
	v, err := c.stage(id, proj, entries...)
	if err == nil && off != nil {
		v.Warning = JoinWarning(v.Warning, where+": desktops are not on there, so its pools and desktops stay outside git until a platform admin turns them on from the project's Configure tab.")
	}
	return v, err
}

// adoptResource maps a captured kind onto the draft vocabulary, so the Changes view
// labels an adopted network as a network rather than as a VM (the empty default). A kind
// outside the table (a DataVolume) stays ResourceVM rather than minting a word: the
// vocabulary is a closed set, and an unknown value would render and unstage as nothing.
func adoptResource(kind string) draft.Resource {
	if r, _, ok := model.LookupKind(kind); ok {
		return draft.Resource(r.Name)
	}
	return draft.ResourceVM
}

// Resync triggers an ArgoCD sync of the Application managing one object of
// kind - a VM, a pool or a desktop made one by one - bringing the cluster back
// to git (main->live reconcile). Writes nothing to git. It uses the
// SA-identity resyncer (Argo operations have no user context, but the request's
// ctx still bounds the call so a hung Argo op doesn't outlive the HTTP request).
// Because this is the one operation that escalates to dotvirt's SA, the caller's
// own authority over what the sync applies (ResyncNeeds, weighed by the gate's
// authorizer under the caller's token) is enforced here, beside the escalation -
// not only at the transport layer. A pool or a desktop is synced only where
// desktops are on, as the gate stages one.
func (c *Coordinator) Resync(ctx context.Context, id auth.Identity, proj project.ProjectInfo, kind model.Kind, namespace, name string) (model.ResyncResult, error) {
	if c.resyncer == nil {
		return model.ResyncResult{}, fmt.Errorf("%w: re-sync unavailable (ArgoCD not configured)", model.ErrUnavailable)
	}
	if kind != model.KindVM && kind != model.KindVdiPool && kind != model.KindVdiInstance {
		return model.ResyncResult{}, fmt.Errorf("%w: only a VM, a pool or a desktop made one by one is synced alone", model.ErrInvalid)
	}
	need, err := c.ResyncNeeds(proj, kind, namespace, name)
	if err != nil {
		return model.ResyncResult{}, err
	}
	if err := c.authorize(id, need); err != nil {
		return model.ResyncResult{}, err
	}
	if kind != model.KindVM {
		if err := c.desktopsAreOn(proj, []string{namespace}, need); err != nil {
			return model.ResyncResult{}, err
		}
	}
	return c.resyncer.Resync(ctx, id.Username, proj.Name, kind, namespace, name)
}

// VMDrift returns the semantic diff between a VM as it runs (actual) and as main
// declares it (desired), within proj's repo.
func (r *Reader) VMDrift(proj project.ProjectInfo, namespace, name string) (model.DriftResult, error) {
	read, err := r.read(proj)
	if err != nil {
		return model.DriftResult{}, err
	}
	desired, okD, err := findVM(read, r.baseBranch, namespace, name)
	if err != nil {
		return model.DriftResult{}, err
	}
	actual, okA, err := r.findLiveVM(namespace, name)
	if err != nil {
		return model.DriftResult{}, err
	}
	result := model.DriftResult{}
	if !okD || !okA {
		result.Drift = okD != okA
		return result, nil
	}
	result.Changes = manifest.DiffVMs(desired, actual.vm)
	result.Drift = len(result.Changes) > 0
	return result, nil
}
