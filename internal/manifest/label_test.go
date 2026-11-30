package manifest

import (
	"errors"
	"testing"

	"github.com/epheo/dotvirt/internal/model"
)

func webOnly(_, kind, name string) bool { return kind == "Namespace" && name == "web" }

// The label is set on its own line, added under labels, or labels added under
// metadata, and every other byte stays: comments, quoting, the other
// documents.
func TestSetLabelTouchesOneLine(t *testing.T) {
	head := "# web's namespace\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: web\n"
	net := "---\napiVersion: k8s.ovn.org/v1\nkind: UserDefinedNetwork\nmetadata:\n  name: net\n  namespace: web\nspec:\n  topology: Layer2\n"
	for _, c := range []struct{ name, in, want string }{
		{"added after the last label", head + "  labels:\n    dotvirt.io/project: shop # the tenant\n" + net,
			head + "  labels:\n    dotvirt.io/project: shop # the tenant\n    vdi.desku.be/desktops: enabled\n" + net},
		{"labels added", head + net, head + "  labels:\n    vdi.desku.be/desktops: enabled\n" + net},
		{"set in place, its comment kept", head + "  labels:\n    vdi.desku.be/desktops: \"on\" # was\n",
			head + "  labels:\n    vdi.desku.be/desktops: enabled # was\n"},
		{"an empty map", head + "  labels: {}\n", head + "  labels:\n    vdi.desku.be/desktops: enabled\n"},
		{"with the file's indent", "apiVersion: v1\nkind: Namespace\nmetadata:\n    name: web\n    labels:\n        a: b\n",
			"apiVersion: v1\nkind: Namespace\nmetadata:\n    name: web\n    labels:\n        a: b\n        vdi.desku.be/desktops: enabled\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := SetLabel([]byte(c.in), "vdi.desku.be/desktops", "enabled", webOnly)
			if err != nil || string(got) != c.want {
				t.Fatalf("= %q, %v; want %q", got, err, c.want)
			}
			if v, set, err := Label(got, "vdi.desku.be/desktops", webOnly); err != nil || !set || v != "enabled" {
				t.Fatalf("read back = %q %v %v", v, set, err)
			}
		})
	}
	if v, set, err := Label([]byte(head), "vdi.desku.be/desktops", webOnly); err != nil || set || v != "" {
		t.Fatalf("read unset = %q %v %v", v, set, err)
	}
}

// What the editor cannot set on one line is refused, never left as it was.
func TestSetLabelRefusesWhatItCannotSet(t *testing.T) {
	head := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: web\n"
	for name, in := range map[string]string{
		"flow labels":       head + "  labels: {a: b}\n",
		"flow metadata":     "apiVersion: v1\nkind: Namespace\nmetadata: {name: web}\n",
		"an anchored value": head + "  labels:\n    vdi.desku.be/desktops: &v off\n",
		"no such document":  "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: db\n",
		"not YAML":          head + "  labels: [\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := SetLabel([]byte(in), "vdi.desku.be/desktops", "enabled", webOnly); !errors.Is(err, model.ErrConflict) {
				t.Fatalf("= %q, %v; want a conflict", got, err)
			}
		})
	}
}
