package changeset

import (
	"bytes"
	"fmt"
	"slices"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// Desktops are on in a project namespace where the project's sync account
// may create pools: Argo CD applies the project's pools and desktops as it.
// Kubernetes answers that by whatever grants it, so a namespace a provider
// sets up is on as one dotvirt turns on. Turning them on here grants what
// DeskuBe asks of whoever declares its pools and desktops: one grant in the
// platform repo, beside the namespace's admin grant it follows, as the egress
// grant does. It labels the namespace for DeskuBe's portal too, where the
// platform repo declares it.

// ErrDesktopsOn answers a namespace whose desktop grant the platform repo
// holds as rendered, and labeled for the portal: nothing to stage.
var ErrDesktopsOn = fmt.Errorf("%w: desktops are already on", model.ErrInvalid)

// ErrDesktopsUngranted refuses desktops in a namespace the platform repo holds
// no admin-role grant for: the desktop grant goes to its admins and its repo,
// as egress writes do. Granting the project's sync access stages one.
var ErrDesktopsUngranted = fmt.Errorf("%w: desktops follow the namespace's admin grant, which the platform repo does not hold", model.ErrInvalid)

// ErrDesktopsOff refuses a pool, or a desktop made one by one, staged where
// desktops are not on: Argo CD would apply it as an account that may not
// write it there.
var ErrDesktopsOff = fmt.Errorf("%w: desktops are not on", model.ErrInvalid)

// DesktopsOn reports whether desktops are on in ns, a namespace of proj. The
// capabilities and the gate read this one answer. Without a sync account
// they are not: Argo CD's own controllers may not write pools. The portal
// label is no part of it: desktops run without it, only no portal links them.
func (c *Coordinator) DesktopsOn(proj project.ProjectInfo, ns string) (bool, error) {
	return c.syncMay(proj, Access{Verb: verbCreate, Group: model.KindVdiPool.Group, Resource: model.KindVdiPool.Plural, Namespace: ns})
}

// ErrClassUnusable refuses a pool or a desktop the project's sync account,
// which Argo CD applies as, may not write as staged: DeskuBe's class policy
// would refuse its apply.
var ErrClassUnusable = fmt.Errorf("%w: the project's sync account may not apply it", model.ErrInvalid)

// ClassUsable reports whether proj's sync account may use class in ns: name
// it on a pool or a desktop there, which DeskuBe asks of Argo CD's apply.
// Desktops off, it may not.
func (c *Coordinator) ClassUsable(proj project.ProjectInfo, ns, class string) (bool, error) {
	return c.syncMay(proj, Access{Verb: verbUse, Group: desktops.Group, Resource: desktops.GVRClass.Resource, Namespace: ns, Name: class})
}

// syncMay reports whether proj's sync account may make a: none without one.
func (c *Coordinator) syncMay(proj project.ProjectInfo, a Access) (bool, error) {
	account, ok := tenancy.SyncAccount(proj.Name)
	if !ok || c.syncNS == "" {
		return false, nil
	}
	if c.authz == nil {
		return false, fmt.Errorf("%w: no authorizer is configured, so what the project's sync account may do cannot be read", model.ErrUnavailable)
	}
	return c.authz.AccountMay(c.syncNS, account, a)
}

// desktopsAreOn refuses a write to proj of a pool or a desktop in one of
// namespaces where desktops are not on, and one naming a class, by the use on
// it need holds, that the project's sync account may not use there. The gate
// asks it past the caller's rights, so either goes only to whoever may write
// one there.
func (c *Coordinator) desktopsAreOn(proj project.ProjectInfo, namespaces []string, need []Access) error {
	if proj.Name == project.PlatformName {
		return nil
	}
	for _, ns := range namespaces {
		on, err := c.DesktopsOn(proj, ns)
		switch {
		case err != nil:
			return err
		case !on:
			return fmt.Errorf("%w for %s: a platform admin turns them on from the project's Configure tab", ErrDesktopsOff, ns)
		}
	}
	for _, a := range need {
		if a.Group != desktops.Group || a.Resource != desktops.GVRClass.Resource {
			continue
		}
		may, err := c.syncMay(proj, a)
		switch {
		case err != nil:
			return err
		case may:
		case a.Verb == verbUse:
			return fmt.Errorf("%w: it names class %s, which it may not use in %s: a cluster admin grants that use, by a ClusterRole labelled %s: \"true\" for every namespace with desktops on, or bound in %s alone where only some may use it",
				ErrClassUnusable, a.Name, a.Namespace, tenancy.TenantDesktopsAggregate, a.Namespace)
		default:
			return fmt.Errorf("%w: a desktop's own spec.nestedSandboxes or spec.placement takes create on VdiClasses, which it does not hold: name a class that sets it", ErrClassUnusable)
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
	_, entries, err := c.desktopsPlan(commitProj, target, ns)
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

// DesktopsNeeds is StageDesktops's accesses, unstaged, and whether the stage
// labels ns for DeskuBe's portal (unserved).
func (c *Coordinator) DesktopsNeeds(commitProj, target project.ProjectInfo, ns string) (unserved bool, need []Access, err error) {
	unserved, entries, err := c.desktopsPlan(commitProj, target, ns)
	if err != nil {
		return false, nil, err
	}
	need, err = c.needs(commitProj, entries)
	return unserved, need, err
}

func (c *Coordinator) desktopsPlan(commitProj, target project.ProjectInfo, ns string) (unserved bool, entries []draft.Entry, err error) {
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
	spec, ok, err := grants.adminGrant(ns, target.Name)
	switch {
	case err != nil:
		return false, nil, err
	case !ok:
		return false, nil, fmt.Errorf("%w in %s", ErrDesktopsUngranted, ns)
	}
	if entries, err = grants.follow(ns, tenancy.DesktopsBinding(ns), spec, netgen.DesktopsManifest, true); err != nil {
		return false, nil, err
	}
	portal, err := grants.portal(ns)
	if err != nil {
		return false, nil, err
	}
	if entries = append(entries, portal...); len(entries) == 0 {
		return false, nil, fmt.Errorf("%w in %s", ErrDesktopsOn, ns)
	}
	return len(portal) > 0, entries, nil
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
