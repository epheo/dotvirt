package manifest

import "testing"

// Only the documents match names lose the key; an annotations map it empties
// goes with it, and every other byte stays.
func TestStripAnnotation(t *testing.T) {
	in := "# solo and its twin\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n  annotations:\n    restart: r1\nspec: {}\n" +
		"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: twin\n  annotations:\n    restart: r1\n    note: kept # why\n"
	want := "# solo and its twin\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\nspec: {}\n" +
		"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: twin\n  annotations:\n    restart: r1\n    note: kept # why\n"
	desk := func(_, kind string) bool { return kind == "VdiInstance" }
	got, err := StripAnnotation([]byte(in), "restart", desk)
	if err != nil || string(got) != want {
		t.Fatalf("stripped = %q, %v; want %q", got, err, want)
	}
	if got, err := StripAnnotation([]byte(want), "restart", desk); err != nil || string(got) != want {
		t.Fatalf("a file with nothing to strip came back %q, %v", got, err)
	}
}
