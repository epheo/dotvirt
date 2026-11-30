package changeset

import (
	"bytes"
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
// It labels the namespace for DeskuBe's portal too, where the platform repo
// declares it.

// ErrDesktopsOn answers a namespace whose desktop grant the platform repo
// holds as rendered, and labeled for the portal: nothing to stage.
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
// capabilities and the gate all read this one answer. The portal label is
// no part of it: desktops run without it, only no portal links them, and a
// namespace declared outside the platform repo never carries it there.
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
// (netgen.DesktopsManifest), beside the subjects it already declares, and
// the label DeskuBe's portal serves ns by (grantSource.portal).
func (c *Coordinator) StageDesktops(id auth.Identity, commitProj, target project.ProjectInfo, ns string) (model.DraftView, error) {
	_, _, entries, err := c.desktopsPlan(commitProj, target, ns)
	if err != nil {
		return model.DraftView{}, err
	}
	for _, e := range entries {
		if e.Resource != draft.ResourceNamespace {
			continue
		}
		// The label is laid on base's file: it would replace another change
		// of it staged.
		staged, held, err := c.stagedEntry(id, commitProj, e.Key())
		if err != nil {
			return model.DraftView{}, err
		}
		if held && staged.Manifest != e.Manifest {
			return model.DraftView{}, fmt.Errorf("%w: namespace %s has a staged %s waiting; propose or unstage it before desktops are turned on",
				model.ErrConflict, ns, stagedChange(staged))
		}
	}
	return c.stage(id, commitProj, entries...)
}

// DesktopsNeeds is StageDesktops's accesses, unstaged, whether git holds
// ns's desktop grant (on), which stands beside ErrDesktopsOn and
// ErrDesktopsUngranted, and whether the stage labels ns for DeskuBe's portal
// (unserved).
func (c *Coordinator) DesktopsNeeds(commitProj, target project.ProjectInfo, ns string) (on, unserved bool, need []Access, err error) {
	on, unserved, entries, err := c.desktopsPlan(commitProj, target, ns)
	if err != nil {
		return on, false, nil, err
	}
	need, err = c.needs(commitProj, entries)
	return on, unserved, need, err
}

func (c *Coordinator) desktopsPlan(commitProj, target project.ProjectInfo, ns string) (on, unserved bool, entries []draft.Entry, err error) {
	if err := tenantName(target.Name); err != nil {
		return false, false, nil, err
	}
	if !slices.Contains(target.Namespaces, ns) {
		return false, false, nil, fmt.Errorf("%w: namespace %s of project %s", model.ErrNotFound, ns, target.Name)
	}
	grants, err := c.grantSource(commitProj)
	if err != nil {
		return false, false, nil, err
	}
	if on, err = grants.desktopsOn(ns); err != nil {
		return false, false, nil, err
	}
	spec, ok, err := grants.adminGrant(ns, target.Name)
	switch {
	case err != nil:
		return on, false, nil, err
	case !ok:
		return on, false, nil, fmt.Errorf("%w in %s", ErrDesktopsUngranted, ns)
	}
	if entries, err = grants.follow(ns, tenancy.DesktopsBinding(ns), spec, netgen.DesktopsManifest, true); err != nil {
		return on, false, nil, err
	}
	portal, err := grants.portal(ns)
	if err != nil {
		return on, false, nil, err
	}
	if entries = append(entries, portal...); len(entries) == 0 {
		return on, false, nil, fmt.Errorf("%w in %s", ErrDesktopsOn, ns)
	}
	return on, len(portal) > 0, entries, nil
}

// portal stages ns's Namespace labeled for DeskuBe's portal, in place in the
// file the platform repo declares it in: nothing where the label is there,
// nor where no file there declares ns. Such a namespace carries the label
// where it is declared: dotvirt writes no live object, and declaring it here
// too would have two sources apply it.
func (g grantSource) portal(ns string) ([]draft.Entry, error) {
	if g.declared == nil {
		return nil, nil
	}
	path, content, err := g.declared(model.ObjectRef{Kind: model.KindNS.Kind, Name: ns}, false)
	if err != nil || path == "" {
		return nil, err
	}
	served, err := netgen.ServedNamespace(content, ns)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if bytes.Equal(served, content) {
		return nil, nil
	}
	return []draft.Entry{{
		Kind: draft.KindEdit, Resource: draft.ResourceNamespace, Namespace: ns, Name: ns,
		SourceFile: path, Manifest: string(served), BaseBlob: pinOf(content, true),
	}}, nil
}
