package manifest

import (
	"errors"
	"testing"

	"github.com/epheo/dotvirt/internal/model"
)

func engOnly(_, kind, name string) bool { return kind == "VdiPool" && name == "eng" }

// Several keys change at once, each where it stands: a scalar on its line, a
// list as a block in its key's place, a removal with its whole value, a
// sequence written at its key's own indent included.
func TestSetSpecFieldsWritesInPlace(t *testing.T) {
	head := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\nspec:\n"
	in := head + "  seats: 2 # two\n  subjects:\n  - kind: Group\n    name: a\n  warm: 1\n  extra:\n  - x\n  - y\n  idleTimeout: 1h\n"
	out, err := SetSpecFields([]byte(in), []SpecWrite{
		{Key: "seats", Value: int64(3)},
		{Key: "subjects", Value: []map[string]string{{"name": "b", "kind": "User", "apiGroup": "rbac.authorization.k8s.io"}}},
		{Key: "extra"},
		{Key: "closed", Value: true},
		{Key: "assignment", Value: "Shared"},
	}, engOnly)
	want := head + "  seats: 3 # two\n  subjects:\n    - kind: User\n      name: b\n      apiGroup: rbac.authorization.k8s.io\n  warm: 1\n  idleTimeout: 1h\n" +
		"  closed: true\n  assignment: Shared\n"
	if err != nil || string(out) != want {
		t.Fatalf("= %q, %v\nwant %q", out, err, want)
	}
}

// What cannot be written in place, or would read back otherwise, is
// refused.
func TestSetSpecFieldsRefuses(t *testing.T) {
	head := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\n"
	for _, in := range []string{
		head + "spec: {seats: 2}\n",
		head,
		head + "spec:\n  seats: 2\n---\n" + head + "spec:\n  seats: 3\n",
	} {
		if _, err := SetSpecFields([]byte(in), []SpecWrite{{Key: "seats", Value: int64(4)}}, engOnly); !errors.Is(err, model.ErrConflict) {
			t.Errorf("%q = %v, want a conflict", in, err)
		}
	}
}
