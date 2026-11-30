package deskgen

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/epheo/dotvirt/internal/model"
)

const poolDoc = "# eng's pool\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\n  namespace: web\nspec:\n" +
	"  className: office\n  seats: 4\n  warm: 0 # none warm\n  subjects:\n  - kind: Group\n    name: engineers\n    apiGroup: rbac.authorization.k8s.io\n" +
	"  placement:\n    runtimeClassName: gpu\n"

// A pool read back is the spec its form sends; sent back unchanged, it
// changes no byte, git's explicit default included.
func TestReadThenOverlayChangesNothing(t *testing.T) {
	spec, err := Read(model.KindVdiPool, []byte(poolDoc), "web", "eng")
	if err != nil {
		t.Fatal(err)
	}
	want := model.DesktopPoolCreate{Namespace: "web", Name: "eng", Class: "office", Seats: 4, Subjects: []model.DesktopSubject{{Kind: "Group", Name: "engineers"}}}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("read %+v, want %+v", spec, want)
	}
	pool := spec.(model.DesktopPoolCreate)
	pool.Assignment = model.DesktopPersonal
	out, err := Overlay([]byte(poolDoc), PoolForm(pool))
	if err != nil || string(out) != poolDoc {
		t.Fatalf("overlay = %q, %v; want git's bytes", out, err)
	}
}

// What the form changes moves on its own line; what it unsets goes; a
// subject git holds keeps what the form does not show of it.
func TestOverlayKeepsWhatTheFormDoesNotRender(t *testing.T) {
	f := PoolForm(model.DesktopPoolCreate{Namespace: "web", Name: "eng", Class: "office", Seats: 6, Warm: 2, Closed: true,
		Subjects: []model.DesktopSubject{{Kind: "User", Name: "carol"}, {Kind: "Group", Name: "engineers"}}})
	out, err := Overlay([]byte(poolDoc), f)
	if err != nil {
		t.Fatal(err)
	}
	want := "# eng's pool\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\n  namespace: web\nspec:\n" +
		"  className: office\n  seats: 6\n  warm: 2 # none warm\n  subjects:\n    - kind: User\n      name: carol\n    - kind: Group\n      name: engineers\n" +
		"      apiGroup: rbac.authorization.k8s.io\n  placement:\n    runtimeClassName: gpu\n  closed: true\n"
	if string(out) != want {
		t.Fatalf("overlay =\n%s\nwant\n%s", out, want)
	}
	f = PoolForm(model.DesktopPoolCreate{Namespace: "web", Name: "eng", Class: "office", Seats: 4})
	out, err = Overlay([]byte(poolDoc), f)
	want = "# eng's pool\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\n  namespace: web\nspec:\n" +
		"  className: office\n  seats: 4\n  warm: 0 # none warm\n  placement:\n    runtimeClassName: gpu\n"
	if err != nil || string(out) != want {
		t.Fatalf("subjects removed = %q, %v; want %q", out, err, want)
	}
}

// A desktop's form leaves its image alone, and its power unset while on.
func TestDesktopOverlayLeavesItsImage(t *testing.T) {
	doc := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: brave\nspec:\n  image: quay.io/x/brave:1\n  owner: dana\n"
	spec, err := Read(model.KindVdiInstance, []byte(doc), "default", "brave")
	if err != nil {
		t.Fatal(err)
	}
	d := spec.(model.DesktopCreate)
	if !d.Running || d.Image != "quay.io/x/brave:1" || d.Owner != "dana" {
		t.Fatalf("read %+v", d)
	}
	d.Image = "quay.io/x/other:2"
	if out, err := Overlay([]byte(doc), DesktopForm(d)); err != nil || string(out) != doc {
		t.Fatalf("overlay = %q, %v; want git's bytes", out, err)
	}
	d.Running, d.Class = false, "office"
	want := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: brave\nspec:\n  image: quay.io/x/brave:1\n  owner: dana\n  className: office\n  running: false\n"
	if out, err := Overlay([]byte(doc), DesktopForm(d)); err != nil || string(out) != want {
		t.Fatalf("overlay = %q, %v; want %q", out, err, want)
	}
}

// A value the form cannot hold is said, so its manifest is edited instead;
// a spec the editor cannot rewrite in place is refused, never approximated.
func TestWhatTheFormCannotHold(t *testing.T) {
	bad := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\nspec:\n  className: office\n  seats: four\n"
	if _, err := Read(model.KindVdiPool, []byte(bad), "web", "eng"); err == nil {
		t.Fatal("seats: four read")
	}
	flow := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\nspec: {className: office, seats: 4}\n"
	_, err := Overlay([]byte(flow), PoolForm(model.DesktopPoolCreate{Namespace: "web", Name: "eng", Class: "office", Seats: 5}))
	if !errors.Is(err, model.ErrConflict) {
		t.Fatalf("a flow spec = %v, want a conflict", err)
	}
	f, err := FormOf(model.KindVdiClass, json.RawMessage(`{"name":"office","image":"quay.io/x:2"}`))
	if err != nil || f.Name != "office" || f.Set["image"] != "quay.io/x:2" {
		t.Fatalf("class form = %+v, %v", f, err)
	}
}

// A class's resources render as it is made, and its form neither reads nor
// writes them: an edit leaves git's as they are, a quantity written as a
// number among them.
func TestAClassesResourcesAreMadeNeverEdited(t *testing.T) {
	const head = "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiClass\nmetadata:\n  name: desktop\nspec:\n"
	_, out, err := ClassManifest(model.DesktopClassCreate{Name: "desktop", Image: "quay.io/x:1", Resources: &model.DesktopResources{
		Requests: map[string]string{"cpu": model.FirstDesktopClassCPU, "memory": model.FirstDesktopClassMemory},
		Limits:   map[string]string{"memory": model.FirstDesktopClassMemoryLimit},
	}})
	want := head + "  image: quay.io/x:1\n  resources:\n    limits:\n      memory: 4Gi\n    requests:\n      cpu: \"2\"\n      memory: 4Gi\n"
	if err != nil || string(out) != want {
		t.Fatalf("class = %q, %v; want %q", out, err, want)
	}
	if _, out, _ := ClassManifest(model.DesktopClassCreate{Name: "desktop", Image: "quay.io/x:1", Resources: &model.DesktopResources{}}); string(out) != head+"  image: quay.io/x:1\n" {
		t.Fatalf("no resources = %q", out)
	}

	doc := head + "  image: quay.io/x:1\n  resources:\n    requests: {cpu: 2, memory: 4Gi}\n"
	spec, err := Read(model.KindVdiClass, []byte(doc), "", "desktop")
	if err != nil || !reflect.DeepEqual(spec, model.DesktopClassCreate{Name: "desktop", Image: "quay.io/x:1"}) {
		t.Fatalf("read %+v, %v", spec, err)
	}
	f, err := FormOf(model.KindVdiClass, json.RawMessage(`{"name":"desktop","image":"quay.io/x:2","resources":{"requests":{"cpu":"8"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want = head + "  image: quay.io/x:2\n  resources:\n    requests: {cpu: 2, memory: 4Gi}\n"
	if out, err := Overlay([]byte(doc), f); err != nil || string(out) != want {
		t.Fatalf("overlay = %q, %v; want %q", out, err, want)
	}
}
