package changeset

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
)

// The tenancy and DRS changes a route would stage, unstaged: every access the
// gate would ask of each. The API's capability signals weigh exactly these,
// so a signal and the gate never disagree on what a change makes the cluster
// do. Namespaces are rendered carrying nothing live: what they carry changes
// no access, only the bytes a dry run weighs.

// ProjectNeeds is creating the project rawSpec describes, staged into
// commitProj.
func (c *Coordinator) ProjectNeeds(commitProj project.ProjectInfo, rawSpec json.RawMessage) ([]Access, error) {
	spec, ns, err := parseProject(commitProj, rawSpec)
	if err != nil {
		return nil, err
	}
	entries, _, err := c.projectEntries(commitProj, spec, ns, nil)
	if err != nil {
		return nil, err
	}
	return c.needs(commitProj, entries)
}

// NamespaceNeeds is joining the namespace rawSpec describes to joinProj,
// staged into commitProj.
func (c *Coordinator) NamespaceNeeds(commitProj, joinProj project.ProjectInfo, rawSpec json.RawMessage) ([]Access, error) {
	var spec netgen.NamespaceSpec
	if err := json.Unmarshal(rawSpec, &spec); err != nil {
		return nil, invalid(err)
	}
	entries, err := c.namespaceEntries(commitProj, joinProj, spec)
	if err != nil {
		return nil, err
	}
	return c.needs(commitProj, entries)
}

// AdoptNeeds is attaching a repo to target, owners named, staged into
// commitProj.
func (c *Coordinator) AdoptNeeds(commitProj, target project.ProjectInfo, owners []string) ([]Access, error) {
	repoURL, err := tenantRepoURL(commitProj.Repo, target.Name)
	if err != nil {
		return nil, err
	}
	lives := make([]*netgen.LiveNamespace, len(target.Namespaces))
	entries, err := c.projectAdoption(commitProj, tenantNamespaces(target, repoURL, lives), owners)
	if err != nil {
		return nil, err
	}
	return c.needs(commitProj, entries)
}

// SyncAccessNeeds is granting target's sync account, staged into commitProj:
// the error StageSyncAccess answers when there is nothing to grant.
func (c *Coordinator) SyncAccessNeeds(commitProj, target project.ProjectInfo) ([]Access, error) {
	entries, err := c.syncAccessEntries(commitProj, target)
	if err != nil {
		return nil, err
	}
	return c.needs(commitProj, entries)
}

// ReleaseNeeds is releasing target, staged into commitProj, and the
// namespaces the release unlabels on the cluster instead (residue).
func (c *Coordinator) ReleaseNeeds(commitProj, target project.ProjectInfo) (need []Access, residue []string, err error) {
	entries, _, residue, err := c.releaseEntries(commitProj, target)
	if err != nil {
		return nil, nil, err
	}
	need, err = c.needs(commitProj, entries)
	return need, residue, err
}

// EnableDRSNeeds is enabling DRS as rawSpec describes, staged into proj.
func (c *Coordinator) EnableDRSNeeds(proj project.ProjectInfo, rawSpec json.RawMessage) ([]Access, error) {
	entries, err := c.enableDRSEntries(proj, rawSpec)
	if err != nil {
		return nil, err
	}
	return c.needs(proj, entries)
}

// DisableDRSNeeds is disabling DRS, staged into proj.
func (c *Coordinator) DisableDRSNeeds(proj project.ProjectInfo) ([]Access, error) {
	entries, _, err := c.disableDRSEntries(proj)
	if err != nil {
		return nil, err
	}
	return c.needs(proj, entries)
}

// ResyncNeeds is syncing the object of kind namespace/name - a VM, a pool or
// a desktop made one by one - from proj's base branch: Argo applying its
// declared object, a create the authorizer weighs as the update of a running
// one, or a delete and a create when its sync options replace it; for a pool
// or a desktop, what DeskuBe asks of whoever grants what git's version grants
// beside what runs.
func (c *Coordinator) ResyncNeeds(proj project.ProjectInfo, kind model.Kind, namespace, name string) ([]Access, error) {
	path, content, err := c.resyncFile(proj, kind, namespace, name)
	if err != nil {
		return nil, err
	}
	objs, err := standing(path, content)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		if o.kind == kind && o.ref.Namespace == namespace && o.ref.Name == name {
			need, err := objectAccess(o, false)
			if err != nil {
				return nil, err
			}
			return append(need, desktopGrants(o, o.body, c.desktops)...), nil
		}
	}
	noun := kind.Kind
	if kind == model.KindVM {
		noun = "VM"
	}
	return nil, fmt.Errorf("%w: %s %s/%s is not in git", model.ErrNotFound, noun, namespace, name)
}

// resyncFile is the whole file declaring the object of kind namespace/name,
// whatever else it declares: the sync applies that one object alone.
func (c *Coordinator) resyncFile(proj project.ProjectInfo, kind model.Kind, namespace, name string) (string, []byte, error) {
	if kind == model.KindVM {
		return c.Manifest(proj, namespace, name, true)
	}
	read, err := c.read(proj)
	if err != nil {
		return "", nil, err
	}
	idx, err := indexDeclared(read, c.baseBranch)
	if err != nil {
		return "", nil, err
	}
	ref := refOf(kind, namespace, name)
	if files := idx.Repeated[ref]; len(files) > 0 {
		return "", nil, fmt.Errorf("%w: %s/%s is declared in %s; keep one declaration in git", model.ErrConflict, namespace, name, strings.Join(files, " and "))
	}
	path, ok := idx.Files[ref]
	if !ok {
		return "", nil, fmt.Errorf("%w: %s/%s not on %s", model.ErrNotFound, namespace, name, c.baseBranch)
	}
	content, err := read.FileOnBranch(c.baseBranch, path)
	return path, content, err
}
