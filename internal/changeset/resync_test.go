package changeset

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

type fakeResyncer struct {
	called bool
	synced model.Kind
}

func (f *fakeResyncer) Resync(_ context.Context, _, _ string, kind model.Kind, _, _ string) (model.ResyncResult, error) {
	f.called, f.synced = true, kind
	return model.ResyncResult{Application: "app"}, nil
}

// A pool or a desktop git declares is synced alone, by its kind, as a VM is:
// the caller is asked what Argo applying it asks, a desktop owner's grants
// among them, and the escalation is reached only where desktops are on, told
// only to who may sync it.
func TestResyncSyncsADesktopWhereDesktopsAreOn(t *testing.T) {
	id := auth.Identity{Username: "alice"}
	for _, on := range []bool{false, true} {
		r := &rbac{}
		c, proj, _, _ := desktopsOnRig(t, on, r)
		rs := &fakeResyncer{}
		c.resyncer = rs
		for _, k := range []model.Kind{model.KindVdiInstance, model.KindVdiPool} {
			name := map[model.Kind]string{model.KindVdiInstance: "solo", model.KindVdiPool: "lab"}[k]
			rs.called = false
			_, err := c.Resync(context.Background(), id, proj, k, "team-a", name)
			if !on {
				if !errors.Is(err, ErrDesktopsOff) || rs.called {
					t.Errorf("%s, desktops off: %v, reached %v; want refused before the escalation", k.Kind, err, rs.called)
				}
				continue
			}
			if err != nil || !rs.called || rs.synced != k {
				t.Errorf("%s, desktops on: %v, synced %v", k.Kind, err, rs.synced)
			}
		}
		asked := map[string]bool{}
		for _, a := range r.questions() {
			asked[a.Verb+" "+a.Resource+" "+a.Name] = true
		}
		for _, q := range []string{"create vdiinstances solo", "create rolebindings ", "create vdipools lab"} {
			if !asked[q] {
				t.Errorf("desktops on=%v: asked %v, want %q among them", on, asked, q)
			}
		}
	}

	r := &rbac{deny: func(a Access) bool { return a.Group == "vdi.desku.be" }}
	c, proj, _, _ := desktopsOnRig(t, false, r)
	c.resyncer = &fakeResyncer{}
	if _, err := c.Resync(context.Background(), id, proj, model.KindVdiInstance, "team-a", "solo"); !errors.Is(err, model.ErrForbidden) || errors.Is(err, ErrDesktopsOff) {
		t.Errorf("who may not sync the desktop: %v, want forbidden alone", err)
	}
	if _, err := c.Resync(context.Background(), id, proj, model.KindVdiInstance, "team-a", "ghost"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("a desktop git does not declare: %v", err)
	}
}

// A resync asks what Argo applying the VM's declared object asks - its
// create, which the authorizer weighs as the update of a running VM - and a
// replacing sync option makes it a delete and a create; a refusal never
// reaches the escalation.
func TestResyncWeighsWhatTheSyncApplies(t *testing.T) {
	const vm = "apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: web\n  namespace: alpha\nspec:\n  runStrategy: Always\n"
	const replaced = "apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: db\n  namespace: alpha\n  annotations:\n    argocd.argoproj.io/sync-options: Replace=true\nspec:\n  runStrategy: Always\n"
	bare := seedBareFiles(t, map[string][]byte{"alpha/web.yaml": []byte(vm), "alpha/db.yaml": []byte(replaced)})
	c := newTestCoordinator(t, false)
	rs := &fakeResyncer{}
	c.resyncer = rs
	r := &rbac{}
	c.UseAuthorizer(r)
	id := auth.Identity{Username: "alice"}
	proj := project.ProjectInfo{Name: "p", Repo: bare, Namespaces: []string{"alpha"}}

	verbs := func() []string {
		var out []string
		for _, a := range r.questions() {
			out = append(out, a.Verb+" "+a.Resource+" "+a.Name)
		}
		return out
	}
	if res, err := c.Resync(context.Background(), id, proj, model.KindVM, "alpha", "web"); err != nil || res.Application != "app" {
		t.Fatalf("allowed caller: got %+v, %v", res, err)
	}
	if got := verbs(); len(got) != 1 || got[0] != "create virtualmachines web" {
		t.Errorf("asked %v, want the VM's create", got)
	}
	if _, err := c.Resync(context.Background(), id, proj, model.KindVM, "alpha", "db"); err != nil {
		t.Fatal(err)
	}
	if got := verbs(); len(got) != 3 || got[1] != "delete virtualmachines db" || got[2] != "create virtualmachines db" {
		t.Errorf("asked %v, want a replacing sync's delete and create", got)
	}

	rs.called = false
	r.refuse(func(Access) bool { return true })
	if _, err := c.Resync(context.Background(), id, proj, model.KindVM, "alpha", "web"); !errors.Is(err, model.ErrForbidden) {
		t.Fatalf("denied caller: want ErrForbidden, got %v", err)
	}
	if rs.called {
		t.Fatal("resyncer reached despite the refusal")
	}
	if _, err := c.Resync(context.Background(), id, proj, model.KindVM, "alpha", "ghost"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("a VM git does not declare: %v", err)
	}
}

// A desktop is synced alone whatever its file declares beside it: Argo
// applies that one resource. Only a desktop several files declare is
// refused, as which one Argo applies cannot be told.
func TestResyncSyncsADesktopItsFileSharesAlone(t *testing.T) {
	const policy = "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: deny\n  namespace: team-a\nspec:\n  podSelector: {}\n"
	twice := strings.ReplaceAll(soloManifest("", soloSpec), "name: solo", "name: twice")
	bare := seedBareFiles(t, map[string][]byte{
		"team-a/shared.yaml":  []byte(soloManifest("", soloSpec) + "---\n" + policy),
		"team-a/twice-a.yaml": []byte(twice),
		"team-a/twice-b.yaml": []byte(twice),
	})
	path, grant, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "team-a", Project: "team-a", Kept: []netgen.Subject{user("alice")}})
	if err != nil {
		t.Fatal(err)
	}
	c := newTestCoordinator(t, false).WithPlatformRepo(seedBareFiles(t, map[string][]byte{path: grant})).
		WithTenantKinds(tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: "vdi.desku.be", Kind: "VdiInstance"}}})
	rs := &fakeResyncer{}
	c.resyncer = rs
	proj := project.ProjectInfo{Name: "team-a", Repo: bare}
	id := auth.Identity{Username: "alice"}
	if _, err := c.Resync(context.Background(), id, proj, model.KindVdiInstance, "team-a", "solo"); err != nil || !rs.called {
		t.Errorf("solo, beside a policy in its file: %v, synced %v", err, rs.called)
	}
	rs.called = false
	if _, err := c.Resync(context.Background(), id, proj, model.KindVdiInstance, "team-a", "twice"); !errors.Is(err, model.ErrConflict) ||
		!strings.Contains(err.Error(), "team-a/twice-a.yaml and team-a/twice-b.yaml") || rs.called {
		t.Errorf("a desktop two files declare: %v, synced %v", err, rs.called)
	}
}

func TestResyncUnavailableWithoutArgo(t *testing.T) {
	c := newTestCoordinator(t, false)
	if _, err := c.Resync(context.Background(), auth.Identity{}, project.ProjectInfo{}, model.KindVM, "a", "b"); !errors.Is(err, model.ErrUnavailable) {
		t.Fatalf("want ErrUnavailable, got %v", err)
	}
}
