// Package deskgen renders DeskuBe's pools, desktops made one by one and
// classes from the create forms' specs, the way netgen renders networks, and
// lays an edit form's spec over the object as git declares it. Only names are
// checked here, as they become file paths: what DeskuBe would refuse of a
// spec is the staging gate's to say (changeset's desktop guard), so a spec
// renders as sent and is weighed there, like any other write.
package deskgen

import (
	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/validate"
)

// Form is what one object's form sets of its spec. Set holds each key it
// renders a value for and Owns every key it renders at all, so a key of Owns
// that Set lacks is unset. An unset key reads as Defaults says, as DeskuBe
// reads it.
type Form struct {
	Kind      model.Kind
	Namespace string // empty for a class
	Name      string
	Set       map[string]any
	Owns      []string
	Defaults  map[string]any
}

// PoolForm is a pool's form, its closed flag included.
func PoolForm(s model.DesktopPoolCreate) Form {
	spec := map[string]any{"className": s.Class, "seats": s.Seats}
	if s.Warm != 0 {
		spec["warm"] = s.Warm
	}
	if s.Assignment != "" {
		spec["assignment"] = s.Assignment
	}
	if s.IdleTimeout != "" {
		spec["idleTimeout"] = s.IdleTimeout
	}
	if s.ReleaseAfter != "" {
		spec["releaseAfter"] = s.ReleaseAfter
	}
	if len(s.Subjects) > 0 {
		subjects := make([]any, len(s.Subjects))
		for i, sub := range s.Subjects {
			subjects[i] = map[string]any{"kind": sub.Kind, "name": sub.Name}
		}
		spec["subjects"] = subjects
	}
	if s.Closed {
		spec["closed"] = true
	}
	return Form{
		Kind: model.KindVdiPool, Namespace: s.Namespace, Name: s.Name, Set: spec,
		Owns:     []string{"className", "seats", "warm", "assignment", "idleTimeout", "releaseAfter", "subjects", "closed"},
		Defaults: map[string]any{"warm": 0, "assignment": model.DesktopPersonal, "closed": false},
	}
}

// DesktopForm is a desktop's form. Its power is always written: git, not
// DeskuBe's default, says whether it runs. It renders no image field, so an
// edit leaves the image as git holds it.
func DesktopForm(s model.DesktopCreate) Form {
	spec := map[string]any{"running": s.Running}
	if s.Class != "" {
		spec["className"] = s.Class
	}
	if s.Image != "" {
		spec["image"] = s.Image
	}
	if s.Owner != "" {
		spec["owner"] = s.Owner
	}
	return Form{
		Kind: model.KindVdiInstance, Namespace: s.Namespace, Name: s.Name, Set: spec,
		Owns:     []string{"className", "owner", "running"},
		Defaults: map[string]any{"running": true},
	}
}

// ClassForm is a class's form.
func ClassForm(s model.DesktopClassCreate) Form {
	spec := map[string]any{"image": s.Image}
	if s.IdleTimeout != "" {
		spec["idleTimeout"] = s.IdleTimeout
	}
	if s.NestedSandboxes {
		spec["nestedSandboxes"] = true
	}
	return Form{
		Kind: model.KindVdiClass, Name: s.Name, Set: spec,
		Owns:     []string{"image", "idleTimeout", "nestedSandboxes"},
		Defaults: map[string]any{"nestedSandboxes": false},
	}
}

// PoolManifest renders a new pool in its namespace's directory.
func PoolManifest(s model.DesktopPoolCreate) (path string, content []byte, err error) {
	if err := placed(s.Namespace, s.Name); err != nil {
		return "", nil, err
	}
	return render(PoolForm(s))
}

// DesktopManifest renders a new desktop made one by one.
func DesktopManifest(s model.DesktopCreate) (path string, content []byte, err error) {
	if err := placed(s.Namespace, s.Name); err != nil {
		return "", nil, err
	}
	return render(DesktopForm(s))
}

// ClassManifest renders a new class, cluster-wide, its resources with it:
// no form edits those, so they stay out of its Form.
func ClassManifest(s model.DesktopClassCreate) (path string, content []byte, err error) {
	if err := validate.RequireDNS1123("name", s.Name); err != nil {
		return "", nil, err
	}
	f := ClassForm(s)
	if r := s.Resources; r != nil && len(r.Requests)+len(r.Limits) > 0 {
		f.Set["resources"] = r
	}
	return render(f)
}

func placed(namespace, name string) error {
	if err := validate.RequireDNS1123("namespace", namespace); err != nil {
		return err
	}
	return validate.RequireDNS1123("name", name)
}

func render(f Form) (string, []byte, error) {
	meta := map[string]any{"name": f.Name}
	if f.Namespace != "" {
		meta["namespace"] = f.Namespace
	}
	out, err := yaml.Marshal(map[string]any{
		"apiVersion": f.Kind.APIVersion(),
		"kind":       f.Kind.Kind,
		"metadata":   meta,
		"spec":       f.Set,
	})
	if err != nil {
		return "", nil, err
	}
	return f.Kind.RepoPath(f.Namespace, f.Name), out, nil
}
