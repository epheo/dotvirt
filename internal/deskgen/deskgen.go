// Package deskgen renders DeskuBe's pools, desktops made one by one and
// classes from the create forms' specs, the way netgen renders networks.
// Only names are checked here, as they become file paths: what DeskuBe would
// refuse of a spec is the staging gate's to say (changeset's desktop guard),
// so a spec renders as sent and is weighed there, like any other write.
package deskgen

import (
	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/validate"
)

// PoolManifest renders a new pool in its namespace's directory.
func PoolManifest(s model.DesktopPoolCreate) (path string, content []byte, err error) {
	if err := placed(s.Namespace, s.Name); err != nil {
		return "", nil, err
	}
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
	return manifest(model.KindVdiPool, s.Namespace, s.Name, spec)
}

// DesktopManifest renders a new desktop made one by one. Its power is always
// written: git, not DeskuBe's default, says whether it runs.
func DesktopManifest(s model.DesktopCreate) (path string, content []byte, err error) {
	if err := placed(s.Namespace, s.Name); err != nil {
		return "", nil, err
	}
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
	return manifest(model.KindVdiInstance, s.Namespace, s.Name, spec)
}

// ClassManifest renders a new class, cluster-wide.
func ClassManifest(s model.DesktopClassCreate) (path string, content []byte, err error) {
	if err := validate.RequireDNS1123("name", s.Name); err != nil {
		return "", nil, err
	}
	spec := map[string]any{"image": s.Image}
	if s.IdleTimeout != "" {
		spec["idleTimeout"] = s.IdleTimeout
	}
	if s.NestedSandboxes {
		spec["nestedSandboxes"] = true
	}
	return manifest(model.KindVdiClass, "", s.Name, spec)
}

func placed(namespace, name string) error {
	if err := validate.RequireDNS1123("namespace", namespace); err != nil {
		return err
	}
	return validate.RequireDNS1123("name", name)
}

func manifest(k model.Kind, namespace, name string, spec map[string]any) (string, []byte, error) {
	meta := map[string]any{"name": name}
	if namespace != "" {
		meta["namespace"] = namespace
	}
	out, err := yaml.Marshal(map[string]any{
		"apiVersion": k.APIVersion(),
		"kind":       k.Kind,
		"metadata":   meta,
		"spec":       spec,
	})
	if err != nil {
		return "", nil, err
	}
	return k.RepoPath(namespace, name), out, nil
}
