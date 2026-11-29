package manifest

import (
	"errors"
	"testing"

	"github.com/epheo/dotvirt/internal/model"
)

func soloOnly(_, kind, name string) bool { return kind == "VdiInstance" && name == "solo" }

// The value changes on its own line, or the key is added under spec, and every
// other byte stays: comments, quoting, the other documents.
func TestSetSpecFieldTouchesOneLine(t *testing.T) {
	head := "# carol's desktop\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n"
	twin := "---\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: twin\nspec:\n  running: true\n"
	for _, c := range []struct{ name, in, value, want string }{
		{"set in place, its comment kept", head + "spec:\n  className: office\n  running: true # git's\n  owner: carol\n" + twin, "false",
			head + "spec:\n  className: office\n  running: false # git's\n  owner: carol\n" + twin},
		{"quoted", head + "spec:\n  running: \"true\"\n", "false", head + "spec:\n  running: false\n"},
		{"added after the last key", head + "spec:\n  className: office\n  owner: carol\n" + twin, "false",
			head + "spec:\n  className: office\n  owner: carol\n  running: false\n" + twin},
		{"added with the file's indent", head + "spec:\n    className: office\n", "true", head + "spec:\n    className: office\n    running: true\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := SetSpecField([]byte(c.in), "running", c.value, soloOnly)
			if err != nil || string(got) != c.want {
				t.Fatalf("= %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

// Unset, the key's line goes and every other byte stays; read back, a field
// is its scalar's value, unset where the document has none.
func TestUnsetSpecFieldAndSpecField(t *testing.T) {
	head := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n"
	in := head + "spec:\n  className: office # kept\n  running: false\n  owner: carol\n"
	if v, set, err := SpecField([]byte(in), "running", soloOnly); err != nil || !set || v != "false" {
		t.Fatalf("read = %q %v %v", v, set, err)
	}
	want := head + "spec:\n  className: office # kept\n  owner: carol\n"
	got, err := UnsetSpecField([]byte(in), "running", soloOnly)
	if err != nil || string(got) != want {
		t.Fatalf("unset = %q, %v; want %q", got, err, want)
	}
	if v, set, err := SpecField(got, "running", soloOnly); err != nil || set || v != "" {
		t.Fatalf("read after unset = %q %v %v", v, set, err)
	}
	if again, err := UnsetSpecField(got, "running", soloOnly); err != nil || string(again) != want {
		t.Fatalf("unset twice = %q, %v", again, err)
	}
	if _, err := UnsetSpecField([]byte(head+"spec: {running: false}\n"), "running", soloOnly); !errors.Is(err, model.ErrConflict) {
		t.Fatalf("unset in a flow spec = %v, want a conflict", err)
	}
}

// What the editor cannot set on one line is refused, never left as it was.
func TestSetSpecFieldRefusesWhatItCannotSet(t *testing.T) {
	head := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n"
	for name, in := range map[string]string{
		"a flow spec":        head + "spec: {className: office, running: true}\n",
		"an empty flow spec": head + "spec: {}\n",
		"no spec":            head,
		"a scalar spec":      head + "spec: none\n",
		"an anchored value":  head + "spec:\n  running: &on true\n",
		"no such document":   "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: other\nspec:\n  running: true\n",
		"not YAML":           head + "spec:\n  running: [\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := SetSpecField([]byte(in), "running", "false", soloOnly); !errors.Is(err, model.ErrConflict) {
				t.Fatalf("= %q, %v; want a conflict", got, err)
			}
		})
	}
}
