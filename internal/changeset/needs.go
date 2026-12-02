package changeset

import (
	"encoding/json"
	"fmt"
	"reflect"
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
// beside what runs. The sync names that one resource, so its own document
// alone is weighed: what its file declares beside it, of any kind, Argo does
// not apply then.
func (c *Coordinator) ResyncNeeds(proj project.ProjectInfo, kind model.Kind, namespace, name string) ([]Access, error) {
	o, err := c.resyncObject(proj, kind, namespace, name)
	if err != nil {
		return nil, err
	}
	need, err := objectAccess(o, false)
	if err != nil {
		return nil, err
	}
	need = append(need, desktopGrants(o, o.body, c.desktops)...)
	classes, err := classNeeds(o, o.body, c.desktops)
	return append(need, classes...), err
}

// resyncObject is the object of kind namespace/name as its own document in
// git declares it, read as Argo reads it. Refused: an object several files
// declare, or its file twice as Argo reads the whole of it (Argo applies the
// last, not the one weighed), and one no separator sets apart from other text
// in its file.
func (c *Coordinator) resyncObject(proj project.ProjectInfo, kind model.Kind, namespace, name string) (object, error) {
	read, err := c.read(proj)
	if err != nil {
		return object{}, err
	}
	idx, err := indexDeclared(read, c.baseBranch)
	if err != nil {
		return object{}, err
	}
	ref := refOf(kind, namespace, name)
	if files := idx.Repeated[ref]; len(files) > 0 {
		return object{}, fmt.Errorf("%w: %s/%s is declared in %s; keep one declaration in git", model.ErrConflict, namespace, name, strings.Join(files, " and "))
	}
	path, ok := idx.Files[ref]
	if !ok {
		noun := kind.Kind
		if kind == model.KindVM {
			noun = "VM"
		}
		return object{}, fmt.Errorf("%w: %s %s/%s is not in git", model.ErrNotFound, noun, namespace, name)
	}
	content, err := read.FileOnBranch(c.baseBranch, path)
	if err != nil {
		return object{}, err
	}
	twice := fmt.Errorf("%w: %s/%s is declared more than once in %s as Argo reads it; keep one declaration in git", model.ErrConflict, namespace, name, path)
	applied, err := argoDeclares(content, kind, namespace, name)
	if err != nil {
		return object{}, fmt.Errorf("%w: %s %v; change it in git", model.ErrConflict, path, err)
	}
	if len(applied) != 1 {
		return object{}, twice
	}
	doc, ok := ownDocument(path, content, GroupRef{ObjectRef: ref, Group: kind.Group})
	if !ok {
		return object{}, fmt.Errorf("%w: %s holds %s in a document it shares with other text; set it apart with a document separator in git",
			model.ErrConflict, path, qualified(namespace, name))
	}
	objs, err := argoObjects(path, []byte(doc.raw))
	if err != nil {
		return object{}, fmt.Errorf("%w: %s's document of %s/%s %v; change it in git", model.ErrConflict, path, namespace, name, err)
	}
	if len(objs) != 1 || objs[0].kind != kind || objs[0].ref != ref {
		return object{}, fmt.Errorf("%w: %s's document of %s/%s does not read as one %s; change it in git", model.ErrConflict, path, namespace, name, kind.Kind)
	}
	if !reflect.DeepEqual(applied[0], objs[0].body) {
		return object{}, twice
	}
	return objs[0], nil
}
