package manifest

import (
	"errors"
	"strings"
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

// Read as Argo reads it, the result is the file with that one label set:
// any other change, a sibling label or another document, is caught.
func TestLabeledAloneReadsTheWholeFile(t *testing.T) {
	in := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: web\n  labels:\n    team: web\n---\nkind: ConfigMap\nmetadata:\n  name: c\n"
	for _, c := range []struct {
		name, out string
		ok        bool
	}{
		{"the label alone", strings.Replace(in, "    team: web\n", "    team: web\n    vdi.desku.be/desktops: enabled\n", 1), true},
		{"a sibling dropped", strings.Replace(in, "    team: web\n", "    vdi.desku.be/desktops: enabled\n", 1), false},
		{"another document changed", strings.Replace(in, "    team: web\n", "    team: web\n    vdi.desku.be/desktops: enabled\n", 1) + "data:\n  a: b\n", false},
		{"another value", strings.Replace(in, "    team: web\n", "    team: web\n    vdi.desku.be/desktops: \"on\"\n", 1), false},
		{"not set", in, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if n, ok := labeledAlone([]byte(in), []byte(c.out), "vdi.desku.be/desktops", "enabled", webOnly); (ok && n == 1) != c.ok {
				t.Fatalf("labeled %d, ok %v; want ok %v", n, ok, c.ok)
			}
		})
	}
}

// What the editor cannot set on one line is refused, never left as it was;
// so is labels or metadata written through an alias, an anchor or a merge
// key, whose edit would change what the text beside it says.
func TestSetLabelRefusesWhatItCannotSet(t *testing.T) {
	head := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: web\n"
	for name, in := range map[string]string{
		"flow labels":       head + "  labels: {a: b}\n",
		"flow metadata":     "apiVersion: v1\nkind: Namespace\nmetadata: {name: web}\n",
		"an anchored value": head + "  labels:\n    vdi.desku.be/desktops: &v off\n",
		"labels an alias": head + "  annotations: &l {pod-security.kubernetes.io/enforce: restricted, dotvirt.io/project: team-a}\n" +
			"  labels: *l\n",
		"labels anchored":  head + "  labels: &l\n    dotvirt.io/project: team-a\n  annotations: *l\n",
		"labels merging":   head + "  annotations: &a\n    team: web\n  labels:\n    <<: *a\n    dotvirt.io/project: team-a\n",
		"metadata merging": "apiVersion: v1\nkind: Namespace\nmetadata:\n  <<: {team: web}\n  name: web\n",
		"no such document": "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: db\n",
		"not YAML":         head + "  labels: [\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := SetLabel([]byte(in), "vdi.desku.be/desktops", "enabled", webOnly); !errors.Is(err, model.ErrConflict) {
				t.Fatalf("= %q, %v; want a conflict", got, err)
			}
		})
	}
}
