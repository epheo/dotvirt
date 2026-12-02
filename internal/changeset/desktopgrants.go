package changeset

import (
	"reflect"

	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/model"
)

// DeskuBe's admission asks whoever sets a desktop's owner, or sets or changes
// a pool's subjects, for the rights its manager then grants them
// (vdiinstance-owner-grants, vdipool-subjects). Argo CD applies a merged file
// as the project's sync account, which holds them all, so the gate asks the
// caller instead, wherever the write grants: against git's version, which a
// re-create applies again, and against the object as it runs. A dry run of
// the update cannot stand in: DeskuBe weighs it against the running object
// alone, and passes an owner git never held once the cluster holds it.

// DesktopsLive is DeskuBe's pools and desktops as they run:
// *desktops.Snapshot. known is false while it may be behind.
type DesktopsLive interface {
	LiveOwner(namespace, name string) (owner string, known bool)
	LiveSubjects(namespace, name string) (subjects []model.DesktopSubject, known bool)
}

// claimVerbs are the verbs of DeskuBe's claim user role, which a desktop's
// owner and a pool's subjects are bound to.
var claimVerbs = []string{"create", "delete", "get", "list", "patch", "update", "watch"}

const rbacGroup = "rbac.authorization.k8s.io"

// ownerGrants is what vdiinstance-owner-grants asks of whoever sets the owner
// of desktop ns/name, one no pool controls.
func ownerGrants(ns, name string) []Access {
	need := []Access{
		{Verb: verbCreate, Group: rbacGroup, Resource: "rolebindings", Namespace: ns},
		{Verb: "get", Group: desktops.Group, Resource: desktops.GVRInstance.Resource, Namespace: ns, Name: name},
		{Verb: "patch", Group: desktops.Group, Resource: desktops.GVRInstance.Resource, Namespace: ns, Name: name},
		{Verb: verbUpdate, Group: desktops.Group, Resource: desktops.GVRInstance.Resource, Namespace: ns, Name: name},
		{Verb: "get", Resource: "secrets", Namespace: ns, Name: name + "-sunshine-admin"},
		{Verb: verbCreate, Group: desktops.Group, Resource: "vdipairings", Namespace: ns},
	}
	return append(need, claimGrants(ns)...)
}

// subjectGrants is what vdipool-subjects asks of whoever sets or changes the
// subjects of pool ns/name.
func subjectGrants(ns, name string) []Access {
	need := []Access{
		{Verb: verbCreate, Group: rbacGroup, Resource: "rolebindings", Namespace: ns},
		{Verb: verbUse, Group: desktops.Group, Resource: desktops.GVRPool.Resource, Namespace: ns, Name: name},
	}
	return append(need, claimGrants(ns)...)
}

func claimGrants(ns string) []Access {
	need := make([]Access, len(claimVerbs))
	for i, v := range claimVerbs {
		need[i] = Access{Verb: v, Group: desktops.Group, Resource: desktops.GVRClaim.Resource, Namespace: ns}
	}
	return need
}

// desktopGrants is what o, a staged pool or desktop, grants that DeskuBe asks
// its writer for: none when what it grants is what git holds (held, nil for
// none) and what runs, as live knows it.
func desktopGrants(o object, held map[string]any, live DesktopsLive) []Access {
	spec, _ := o.body["spec"].(map[string]any)
	was, _ := held["spec"].(map[string]any)
	ns, name := o.ref.Namespace, o.ref.Name
	switch o.kind {
	case model.KindVdiInstance:
		owner, _ := spec["owner"].(string)
		if owner == "" {
			return nil
		}
		gitOwner, _ := was["owner"].(string)
		var running string
		known := false
		if live != nil {
			running, known = live.LiveOwner(ns, name)
		}
		if owner == gitOwner && known && owner == running {
			return nil
		}
		return ownerGrants(ns, name)
	case model.KindVdiPool:
		subjects, _ := spec["subjects"].([]any)
		gitSubjects, _ := was["subjects"].([]any)
		var running []model.DesktopSubject
		known := false
		if live != nil {
			running, known = live.LiveSubjects(ns, name)
		}
		runs := known && sameAsRunning(subjects, running) || !known && len(subjects) == 0
		if sameSubjects(subjects, gitSubjects) && runs {
			return nil
		}
		return subjectGrants(ns, name)
	}
	return nil
}

// classUse is what DeskuBe's class policy asks of whoever writes o, a staged
// pool or desktop, beside held, git's (nil for none): use on the class it
// names, by name in its namespace, where git holds another or none; and, for
// a desktop that turns on nested sandboxes or sets a placement git does not
// hold, create on VdiClasses, cluster wide, as writing them in a class takes.
func classUse(o object, held map[string]any) []Access {
	spec, _ := o.body["spec"].(map[string]any)
	was, _ := held["spec"].(map[string]any)
	var need []Access
	if class, _ := spec["className"].(string); class != "" && class != was["className"] {
		need = append(need, Access{Verb: verbUse, Group: desktops.Group, Resource: desktops.GVRClass.Resource, Namespace: o.ref.Namespace, Name: class})
	}
	if o.kind != model.KindVdiInstance {
		return need
	}
	sandboxes := spec["nestedSandboxes"] == true && was["nestedSandboxes"] != true
	placed := spec["placement"] != nil && !reflect.DeepEqual(spec["placement"], was["placement"])
	if sandboxes || placed {
		need = append(need, Access{Verb: verbCreate, Group: desktops.Group, Resource: desktops.GVRClass.Resource})
	}
	return need
}

// sameSubjects compares two lists as DeskuBe does, an unset one empty.
func sameSubjects(a, b []any) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

// sameAsRunning compares staged subjects with the running ones by kind and
// name, all the snapshot keeps of them.
func sameAsRunning(staged []any, running []model.DesktopSubject) bool {
	if len(staged) != len(running) {
		return false
	}
	for i, raw := range staged {
		s, _ := raw.(map[string]any)
		kind, _ := s["kind"].(string)
		name, _ := s["name"].(string)
		if kind != running[i].Kind || name != running[i].Name {
			return false
		}
	}
	return true
}
