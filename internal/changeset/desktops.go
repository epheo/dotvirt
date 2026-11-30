package changeset

import (
	"fmt"
	"slices"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// Turning desktops on in a project namespace grants there what DeskuBe asks
// of whoever declares its pools and desktops: one grant in the platform repo,
// beside the namespace's admin grant it follows, as the egress grant does.

// ErrDesktopsOn answers a namespace whose desktop grant the platform repo
// holds as rendered: nothing to stage.
var ErrDesktopsOn = fmt.Errorf("%w: desktops are already on", model.ErrInvalid)

// ErrDesktopsUngranted refuses desktops in a namespace the platform repo holds
// no admin-role grant for: the desktop grant goes to its admins and its repo,
// as egress writes do. Granting the project's sync access stages one.
var ErrDesktopsUngranted = fmt.Errorf("%w: desktops follow the namespace's admin grant, which the platform repo does not hold", model.ErrInvalid)

// ErrDesktopsOff refuses a pool, or a desktop made one by one, staged where
// desktops are not on: Argo CD applies it as the project's sync account,
// which may write them only where the platform repo grants it.
var ErrDesktopsOff = fmt.Errorf("%w: desktops are not on", model.ErrInvalid)

// DesktopsOn reports whether desktops are on in ns: commitProj, the platform
// repo, holds ns's desktop grant. The project's Configure tab, the
// capabilities and the gate all read this one answer.
func (c *Coordinator) DesktopsOn(commitProj project.ProjectInfo, ns string) (bool, error) {
	grants, err := c.grantSource(commitProj)
	if err != nil {
		return false, err
	}
	return grants.desktopsOn(ns)
}

func (g grantSource) desktopsOn(ns string) (bool, error) {
	path, _, err := g.declared(model.ObjectRef{Kind: model.KindRB.Kind, Namespace: ns, Name: tenancy.DesktopsBinding(ns)}, false)
	return path != "", err
}

// desktopsAreOn refuses a write to proj of a pool or a desktop in one of
// namespaces where desktops are not on. It weighs none in the platform repo,
// or without one. The gate asks it past the caller's rights, so whether
// desktops are on goes only to whoever may write one there, as the Configure
// tab tells it only to who may list rolebindings.
func (c *Coordinator) desktopsAreOn(proj project.ProjectInfo, namespaces []string) error {
	if len(namespaces) == 0 || c.platformRepo == "" || proj.Name == project.PlatformName {
		return nil
	}
	grants, err := c.grantSource(project.ProjectInfo{Name: project.PlatformName, Repo: c.platformRepo})
	if err != nil {
		return fmt.Errorf("whether desktops are on is read from the platform repo: %w", err)
	}
	for _, ns := range namespaces {
		on, err := grants.desktopsOn(ns)
		switch {
		case err != nil:
			return err
		case !on:
			return fmt.Errorf("%w for %s: a platform admin turns them on from the project's Configure tab", ErrDesktopsOff, ns)
		}
	}
	return nil
}

// StageDesktops stages, into the platform draft, what turning desktops on in
// target's namespace ns lacks: the grant of DeskuBe's pool and desktop writes
// (tenancy.TenantDesktopsRole) to the subjects of ns's admin grant and the
// project's sync account
// (netgen.DesktopsManifest), beside the subjects it already declares.
func (c *Coordinator) StageDesktops(id auth.Identity, commitProj, target project.ProjectInfo, ns string) (model.DraftView, error) {
	_, entries, err := c.desktopsPlan(commitProj, target, ns)
	if err != nil {
		return model.DraftView{}, err
	}
	return c.stage(id, commitProj, entries...)
}

// DesktopsNeeds is StageDesktops's accesses, unstaged, and whether git holds
// ns's desktop grant (on), which stands beside ErrDesktopsOn and
// ErrDesktopsUngranted.
func (c *Coordinator) DesktopsNeeds(commitProj, target project.ProjectInfo, ns string) (on bool, need []Access, err error) {
	on, entries, err := c.desktopsPlan(commitProj, target, ns)
	if err != nil {
		return on, nil, err
	}
	need, err = c.needs(commitProj, entries)
	return on, need, err
}

func (c *Coordinator) desktopsPlan(commitProj, target project.ProjectInfo, ns string) (on bool, entries []draft.Entry, err error) {
	if err := tenantName(target.Name); err != nil {
		return false, nil, err
	}
	if !slices.Contains(target.Namespaces, ns) {
		return false, nil, fmt.Errorf("%w: namespace %s of project %s", model.ErrNotFound, ns, target.Name)
	}
	grants, err := c.grantSource(commitProj)
	if err != nil {
		return false, nil, err
	}
	if on, err = grants.desktopsOn(ns); err != nil {
		return false, nil, err
	}
	spec, ok, err := grants.adminGrant(ns, target.Name)
	switch {
	case err != nil:
		return on, nil, err
	case !ok:
		return on, nil, fmt.Errorf("%w in %s", ErrDesktopsUngranted, ns)
	}
	entries, err = grants.follow(ns, tenancy.DesktopsBinding(ns), spec, netgen.DesktopsManifest, true)
	switch {
	case err != nil:
		return on, nil, err
	case len(entries) == 0:
		return on, nil, fmt.Errorf("%w in %s", ErrDesktopsOn, ns)
	}
	return on, entries, nil
}
