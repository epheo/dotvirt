package changeset

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

func desktopsCoordinator(t *testing.T, files map[string][]byte) (*Coordinator, project.ProjectInfo) {
	t.Helper()
	bare, _ := seedWork(t, files)
	return newTestCoordinator(t, false).WithSyncNamespace("openshift-gitops"), project.ProjectInfo{Name: "platform", Repo: bare}
}

// namedGrantYAML is a grant other than ns's admin grant: the document
// RoleBindingManifest renders, under name.
func namedGrantYAML(ns, name, role string, subjects ...netgen.Subject) []byte {
	return []byte(strings.Replace(string(grantYAML(ns, role, subjects...)), "name: "+tenancy.AdminBinding(ns), "name: "+name, 1))
}

// Turning desktops on in a namespace grants DeskuBe's pool and desktop writes
// to the project's sync account and its admins, and to nobody else: not its
// authors nor its viewers. The platform repo declares no namespace web, as
// where another repo or tool does: the grant goes alone, the portal label
// being whoever declares it.
func TestStageDesktops(t *testing.T) {
	c, plat := desktopsCoordinator(t, map[string][]byte{
		"rbac/web.yaml":             grantYAML("web", "admin", user("alice"), syncSA("shop")),
		"rbac/web/web-authors.yaml": namedGrantYAML("web", "web-authors", "edit", user("carol")),
		"rbac/web/web-viewers.yaml": namedGrantYAML("web", "web-viewers", "view", user("dave")),
	})
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web"}}
	if unserved, _, err := c.DesktopsNeeds(plat, shop, "web"); err != nil || unserved {
		t.Fatalf("a namespace git does not declare: unserved=%v %v, want no label to stage", unserved, err)
	}
	view, err := c.StageDesktops(auth.Identity{Username: "admin"}, plat, shop, "web")
	if err != nil {
		t.Fatalf("StageDesktops: %v", err)
	}
	items := stagedYAML(t, view)
	if got := slices.Sorted(maps.Keys(items)); !slices.Equal(got, []string{"web-desktops"}) {
		t.Fatalf("staged %v, want web-desktops alone", got)
	}
	role, subjects := grantSubjects(t, items["web-desktops"], "web-desktops")
	if role != tenancy.TenantDesktopsRole || !slices.Equal(subjects, []netgen.Subject{user("alice"), syncSA("shop")}) {
		t.Errorf("web-desktops = %s %+v, want %s to alice and the sync account", role, subjects, tenancy.TenantDesktopsRole)
	}
	entries, err := c.store.List("admin", plat.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Resource != draft.ResourceRoleBinding || entries[0].SourceFile != "rbac/web/web-desktops.yaml" {
		t.Errorf("staged %+v", entries)
	}
}

// webNamespace is the platform repo's file declaring namespace web, with a
// comment and its VM Network beside it, and labels when set.
func webNamespace(labels string) string {
	return "# the shop's web tier\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: web\n  labels:\n    dotvirt.io/project: shop # its project\n" + labels +
		"---\napiVersion: k8s.ovn.org/v1\nkind: UserDefinedNetwork\nmetadata:\n  name: web-net\n  namespace: web\nspec:\n  topology: Layer2\n  layer2:\n    role: Primary\n    subnets: [10.0.0.0/24]\n"
}

// Turning desktops on labels the namespace for DeskuBe's portal in the file
// the platform repo declares it in, one line added and every other byte
// kept, its network included; the change asks update on that namespace.
func TestStageDesktopsLabelsTheNamespace(t *testing.T) {
	c, plat := desktopsCoordinator(t, map[string][]byte{
		"rbac/web.yaml":       grantYAML("web", "admin", user("alice"), syncSA("shop")),
		"namespaces/web.yaml": []byte(webNamespace("")),
	})
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web"}}
	unserved, need, err := c.DesktopsNeeds(plat, shop, "web")
	if err != nil || !unserved {
		t.Fatalf("unserved=%v %v, want unserved", unserved, err)
	}
	if !slices.Contains(need, Access{Verb: verbUpdate, Resource: "namespaces", Name: "web"}) {
		t.Errorf("needs %+v, want update on namespace web", need)
	}
	view, err := c.StageDesktops(auth.Identity{Username: "admin"}, plat, shop, "web")
	if err != nil {
		t.Fatalf("StageDesktops: %v", err)
	}
	items := stagedYAML(t, view)
	if got := slices.Sorted(maps.Keys(items)); !slices.Equal(got, []string{"web", "web-desktops"}) {
		t.Fatalf("staged %v, want web and web-desktops", got)
	}
	if want := webNamespace("    vdi.desku.be/desktops: enabled\n"); items["web"] != want {
		t.Errorf("namespace staged as\n%s\nwant\n%s", items["web"], want)
	}
	entries, err := c.store.List("admin", plat.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Resource == draft.ResourceNamespace && (e.Kind != draft.KindEdit || e.SourceFile != "namespaces/web.yaml" || e.BaseBlob != git.BlobID([]byte(webNamespace("")))) {
			t.Errorf("namespace entry %+v, want an edit of namespaces/web.yaml pinned to base", e)
		}
	}
}

// Desktops on without the label stage the label alone, through the same
// action; with it, nothing is left, and a value other than enabled is set.
func TestDesktopsOnWithoutTheLabel(t *testing.T) {
	path, grant, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "web", Project: "shop", Kept: []netgen.Subject{user("alice")}, SyncAccount: ptr(syncSA("shop"))})
	if err != nil {
		t.Fatal(err)
	}
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web"}}
	for _, c := range []struct {
		name, labels, want string
	}{
		{"unlabeled", "", "    vdi.desku.be/desktops: enabled\n"},
		{"another value", "    vdi.desku.be/desktops: \"on\"\n", "    vdi.desku.be/desktops: enabled\n"},
		{"labeled", "    vdi.desku.be/desktops: enabled\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			co, plat := desktopsCoordinator(t, map[string][]byte{
				"rbac/web.yaml":       grantYAML("web", "admin", user("alice"), syncSA("shop")),
				path:                  grant,
				"namespaces/web.yaml": []byte(webNamespace(c.labels)),
			})
			unserved, _, err := co.DesktopsNeeds(plat, shop, "web")
			if c.want == "" {
				if unserved || !errors.Is(err, ErrDesktopsOn) {
					t.Fatalf("unserved=%v %v, want served, ErrDesktopsOn", unserved, err)
				}
				return
			}
			if !unserved || err != nil {
				t.Fatalf("unserved=%v %v, want unserved", unserved, err)
			}
			view, err := co.StageDesktops(auth.Identity{Username: "admin"}, plat, shop, "web")
			if err != nil {
				t.Fatalf("StageDesktops: %v", err)
			}
			items := stagedYAML(t, view)
			if got := slices.Collect(maps.Keys(items)); !slices.Equal(got, []string{"web"}) {
				t.Fatalf("staged %v, want the namespace alone", got)
			}
			if want := webNamespace(c.want); items["web"] != want {
				t.Errorf("namespace staged as\n%s\nwant\n%s", items["web"], want)
			}
		})
	}
}

// The label is laid on base's file, so another change of the namespace staged
// is refused rather than replaced; the same label staged again is not.
func TestStageDesktopsKeepsAStagedNamespaceChange(t *testing.T) {
	c, plat := desktopsCoordinator(t, map[string][]byte{
		"rbac/web.yaml":       grantYAML("web", "admin", user("alice"), syncSA("shop")),
		"namespaces/web.yaml": []byte(webNamespace("")),
	})
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web"}}
	id := auth.Identity{Username: "admin"}
	if _, err := c.StageDesktops(id, plat, shop, "web"); err != nil {
		t.Fatalf("StageDesktops: %v", err)
	}
	if _, err := c.StageDesktops(id, plat, shop, "web"); err != nil {
		t.Fatalf("staged again: %v", err)
	}
	other := draft.Entry{Kind: draft.KindEdit, Resource: draft.ResourceNamespace, Namespace: "web", Name: "web", SourceFile: "namespaces/web.yaml",
		Manifest: webNamespace("    team: web\n"), BaseBlob: git.BlobID([]byte(webNamespace("")))}
	if err := c.store.Stage(id.Username, plat.Name, other); err != nil {
		t.Fatal(err)
	}
	_, err := c.StageDesktops(id, plat, shop, "web")
	if !errors.Is(err, model.ErrConflict) || !strings.Contains(err.Error(), "namespace web has a staged manifest edit waiting") {
		t.Fatalf("over a staged namespace edit: %v, want a conflict naming it", err)
	}
	entries, err := c.store.List(id.Username, plat.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Resource == draft.ResourceNamespace && e.Manifest != other.Manifest {
			t.Errorf("the staged namespace edit was replaced: %q", e.Manifest)
		}
	}
}

// Staged as git holds it, nothing is left; a person granted admin since gains
// the grant, which keeps who it already names.
func TestDesktopsOnceInGit(t *testing.T) {
	path, writes, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "web", Project: "shop", Kept: []netgen.Subject{user("alice")}, SyncAccount: ptr(syncSA("shop"))})
	if err != nil {
		t.Fatal(err)
	}
	seed := map[string][]byte{
		"rbac/web.yaml": grantYAML("web", "admin", user("alice"), syncSA("shop")),
		path:            writes,
	}
	c, plat := desktopsCoordinator(t, seed)
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web"}}
	if _, _, err := c.DesktopsNeeds(plat, shop, "web"); !errors.Is(err, ErrDesktopsOn) {
		t.Fatalf("all held: %v, want ErrDesktopsOn", err)
	}

	seed["rbac/web.yaml"] = grantYAML("web", "admin", user("alice"), user("bob"), syncSA("shop"))
	c, plat = desktopsCoordinator(t, seed)
	view, err := c.StageDesktops(auth.Identity{Username: "admin"}, plat, shop, "web")
	if err != nil {
		t.Fatalf("a new admin: %v", err)
	}
	if _, subjects := grantSubjects(t, stagedYAML(t, view)["web-desktops"], "web-desktops"); !slices.Equal(subjects, []netgen.Subject{user("alice"), user("bob"), syncSA("shop")}) {
		t.Errorf("grant names %+v", subjects)
	}
}

// The desktop grant follows the admin grant as the egress grant does:
// granting the sync account later rewrites it.
func TestDesktopsFollowTheAdminGrant(t *testing.T) {
	path, writes, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "web", Kept: []netgen.Subject{user("alice")}})
	if err != nil {
		t.Fatal(err)
	}
	c, plat := desktopsCoordinator(t, map[string][]byte{
		"rbac/web.yaml": grantYAML("web", "admin", user("alice")),
		path:            writes,
	})
	view, err := c.StageSyncAccess(auth.Identity{Username: "admin"}, plat, project.ProjectInfo{Name: "shop", Namespaces: []string{"web"}})
	if err != nil {
		t.Fatalf("StageSyncAccess: %v", err)
	}
	items := stagedYAML(t, view)
	_, admin := grantSubjects(t, items["web-admins"], "web-admins")
	if _, got := grantSubjects(t, items["web-desktops"], "web-desktops"); !slices.Equal(got, admin) {
		t.Errorf("desktop grant names %+v, want the admin grant's %+v", got, admin)
	}
}

// Refused: a namespace with no admin-role grant to follow, and one outside
// the project.
func TestDesktopsRefusals(t *testing.T) {
	c, plat := desktopsCoordinator(t, map[string][]byte{
		"rbac/db.yaml": grantYAML("db", "edit", user("bob")),
	})
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web", "db"}}
	for _, ns := range []string{"web", "db"} {
		if _, _, err := c.DesktopsNeeds(plat, shop, ns); !errors.Is(err, ErrDesktopsUngranted) {
			t.Errorf("%s: %v, want ErrDesktopsUngranted", ns, err)
		}
	}
	if _, _, err := c.DesktopsNeeds(plat, shop, "elsewhere"); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("a namespace outside the project: %v", err)
	}
}

// Releasing the project takes its sync account out of the desktop grant too.
func TestReleaseRevokesDesktopWrites(t *testing.T) {
	path, writes, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "web", Kept: []netgen.Subject{user("alice")}, SyncAccount: ptr(syncSA("legacy"))})
	if err != nil {
		t.Fatal(err)
	}
	c, plat := desktopsCoordinator(t, map[string][]byte{
		"rbac/web.yaml": grantYAML("web", "admin", user("alice"), syncSA("legacy")),
		path:            writes,
	})
	id := auth.Identity{Username: "admin"}
	if _, _, err := c.ReleaseDeclared(id, plat, project.ProjectInfo{Name: "legacy", Namespaces: []string{"web"}}); err != nil {
		t.Fatalf("ReleaseDeclared: %v", err)
	}
	d, err := c.store.List(id.Username, plat.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range d {
		if e.Name == "web-desktops" {
			if _, subjects := grantSubjects(t, e.Manifest, e.Name); !slices.Equal(subjects, []netgen.Subject{user("alice")}) {
				t.Errorf("desktop grant after release = %+v, want alice alone", subjects)
			}
			return
		}
	}
	t.Error("the desktop grant kept the released project's sync account")
}

// The portal label follows the desktop grant: a release that removes the
// grant removes the label, one that keeps it for others keeps the label.
func TestReleaseTakesThePortalLabelWithTheDesktopGrant(t *testing.T) {
	ns := "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: web\n  labels:\n    dotvirt.io/project: legacy\n    vdi.desku.be/desktops: enabled\n"
	for _, c := range []struct {
		name    string
		kept    []netgen.Subject
		labeled bool
	}{
		{"the grant stays for alice", []netgen.Subject{user("alice")}, true},
		{"the grant goes", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, writes, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "web", Kept: c.kept, SyncAccount: ptr(syncSA("legacy"))})
			if err != nil {
				t.Fatal(err)
			}
			co, plat := desktopsCoordinator(t, map[string][]byte{
				"rbac/web.yaml":       grantYAML("web", "admin", append(c.kept, syncSA("legacy"))...),
				path:                  writes,
				"namespaces/web.yaml": []byte(ns),
			})
			id := auth.Identity{Username: "admin"}
			if _, _, err := co.ReleaseDeclared(id, plat, project.ProjectInfo{Name: "legacy", Namespaces: []string{"web"}}); err != nil {
				t.Fatalf("ReleaseDeclared: %v", err)
			}
			d, err := co.store.List(id.Username, plat.Name)
			if err != nil {
				t.Fatal(err)
			}
			var released, grant *draft.Entry
			for i, e := range d {
				switch {
				case e.Resource == draft.ResourceNamespace:
					released = &d[i]
				case e.Name == "web-desktops":
					grant = &d[i]
				}
			}
			if released == nil || grant == nil || (grant.Kind == draft.KindDelete) == c.labeled {
				t.Fatalf("staged %+v", d)
			}
			if labeled := strings.Contains(released.Manifest, "vdi.desku.be/desktops"); labeled != c.labeled || strings.Contains(released.Manifest, "dotvirt.io/project") {
				t.Errorf("released namespace:\n%s\nwant the portal label %v, the project label gone", released.Manifest, c.labeled)
			}
		})
	}
}

// A tenant repo declares a pool or a desktop only while Argo syncs it as the
// project's own account: until then staging refuses each, naming the step
// that lets it.
func TestDesktopsWaitOnImpersonation(t *testing.T) {
	proj := project.ProjectInfo{Name: "shop"}
	for _, kind := range []string{"VdiPool", "VdiInstance"} {
		err := tenantDeclarable(KindRule{}, proj, "vdi.desku.be", kind, "design")
		if !errors.Is(err, model.ErrInvalid) || !strings.Contains(err.Error(), "spec.argocd.syncImpersonation") ||
			!strings.Contains(err.Error(), "A cluster admin") || !strings.Contains(err.Error(), "reinstalls the operator guard") || !strings.Contains(err.Error(), "install/guard.yaml") {
			t.Errorf("%s, not impersonating: %v", kind, err)
		}
	}
	on := KindRule{Policy: tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: "vdi.desku.be", Kind: "VdiPool"}, {Group: "vdi.desku.be", Kind: "VdiInstance"}}}}
	for _, kind := range []string{"VdiPool", "VdiInstance"} {
		if err := tenantDeclarable(on, proj, "vdi.desku.be", kind, "design"); err != nil {
			t.Errorf("%s, impersonating: %v", kind, err)
		}
	}
	for _, kind := range []string{"VdiClaim", "VdiPairing"} {
		if err := tenantDeclarable(on, proj, "vdi.desku.be", kind, "alice"); err == nil || strings.Contains(err.Error(), "syncImpersonation") {
			t.Errorf("%s: %v, want refused whatever Argo syncs as", kind, err)
		}
	}
}

// desktopsOnRig is team-a's repo, declaring pool lab and alice's desktop
// solo, each changed once since first, by last; the platform repo holds
// team-a's admin grant and, when on, its desktop grant. rights is the
// caller's RBAC.
func desktopsOnRig(t *testing.T, on bool, rights Authorizer) (c *Coordinator, proj project.ProjectInfo, first, last string) {
	t.Helper()
	bare, work := seedWork(t, map[string][]byte{
		"team-a/desktops/solo.yaml":     []byte(soloManifest("", soloSpec)),
		"team-a/desktop-pools/lab.yaml": []byte(labManifest("", "  className: workstation\n  seats: 2\n")),
	})
	first = head(t, work)
	writeWorkFile(t, work, "team-a/desktops/solo.yaml", []byte(soloManifest("", soloSpec+"  idleTimeout: 1h\n")))
	writeWorkFile(t, work, "team-a/desktop-pools/lab.yaml", []byte(labManifest("", labSpec)))
	gitRun(t, work, "commit", "-qam", "solo idles out, lab grows")
	last = head(t, work)
	gitRun(t, work, "push", "-q", "origin", "main")

	c = newTestCoordinator(t, true).WithSyncNamespace("openshift-gitops").WithTenantKinds(tenancy.Policy{Allowed: []tenancy.GroupKind{
		{Group: "vdi.desku.be", Kind: "VdiPool"}, {Group: "vdi.desku.be", Kind: "VdiInstance"},
	}})
	c.UseAuthorizer(&accountRights{Authorizer: rights, may: func(string) bool { return on }})
	return c, project.ProjectInfo{Name: "team-a", Repo: bare}, first, last
}

// accountRights is rights but for a ServiceAccount's, which may answers by
// namespace, and uses, when set, by class, recording each question.
type accountRights struct {
	Authorizer
	may   func(ns string) bool
	uses  func(class string) bool
	asked []string
}

func (r *accountRights) AccountMay(namespace, name string, a Access) (bool, error) {
	r.asked = append(r.asked, fmt.Sprintf("%s/%s %s %s/%s in %s", namespace, name, a.Verb, a.Group, a.Resource, a.Namespace))
	if a.Resource == "vdiclasses" && r.uses != nil {
		return r.uses(a.Name), nil
	}
	return r.may(a.Namespace), nil
}

// Naming a class asks its writer for use on it, by name, where it goes, as
// DeskuBe's class policy does, and only when git holds another or none; a
// desktop's own nested sandboxes ask what writing them in a class takes. The
// project's sync account, which Argo CD applies as, must hold that use too:
// the refusal names the class and the fix, and goes only to whoever passed
// the caller's own check.
func TestNamingAClassAsksUseOnIt(t *testing.T) {
	use := func(class string) Access {
		return Access{Verb: verbUse, Group: "vdi.desku.be", Resource: "vdiclasses", Namespace: "team-a", Name: class}
	}
	classes := func(asked []Access) []Access {
		var out []Access
		for _, a := range asked {
			if a.Resource == "vdiclasses" {
				out = append(out, a)
			}
		}
		return out
	}
	id := auth.Identity{Username: "alice"}
	for _, c := range []struct {
		name  string
		stage func(*Coordinator, project.ProjectInfo) error
		want  []Access
	}{
		{"a new pool", func(c *Coordinator, proj project.ProjectInfo) error {
			_, err := c.StageCreate(id, proj, draft.ResourceDesktopPool, json.RawMessage(`{"namespace":"team-a","name":"design","class":"cad","seats":2}`))
			return err
		}, []Access{use("cad")}},
		{"a pool keeping its class", func(c *Coordinator, proj project.ProjectInfo) error {
			_, err := c.StageUpdateManifest(id, proj, "desktoppool", "team-a", "lab", model.UpdateManifestRequest{YAML: labManifest("", labSpec+"  warm: 1\n")})
			return err
		}, nil},
		{"a pool changing its class", func(c *Coordinator, proj project.ProjectInfo) error {
			_, err := c.StageUpdateManifest(id, proj, "desktoppool", "team-a", "lab", model.UpdateManifestRequest{YAML: labManifest("", "  className: gpu\n  seats: 4\n")})
			return err
		}, []Access{use("gpu")}},
		{"a desktop with its own nested sandboxes", func(c *Coordinator, proj project.ProjectInfo) error {
			_, err := c.StageUpdateManifest(id, proj, "desktop", "team-a", "solo", model.UpdateManifestRequest{YAML: soloManifest("", soloSpec+"  nestedSandboxes: true\n")})
			return err
		}, []Access{{Verb: verbCreate, Group: "vdi.desku.be", Resource: "vdiclasses"}}},
	} {
		r := &rbac{}
		co, proj, _, _ := desktopsOnRig(t, true, r)
		if err := c.stage(co, proj); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if got := classes(r.questions()); !slices.Equal(got, c.want) {
			t.Errorf("%s asked %+v of the caller, want %+v", c.name, got, c.want)
		}
	}

	r := &rbac{}
	co, proj, _, _ := desktopsOnRig(t, true, r)
	// The sync account uses every class but gpu, and never creates one.
	co.UseAuthorizer(&accountRights{Authorizer: r, may: func(string) bool { return true }, uses: func(class string) bool { return class != "gpu" && class != "" }})
	_, err := co.StageCreate(id, proj, draft.ResourceDesktopPool, json.RawMessage(`{"namespace":"team-a","name":"render","class":"gpu","seats":2}`))
	if !errors.Is(err, ErrClassUnusable) || !strings.Contains(err.Error(), "it names class gpu, which it may not use in team-a: a cluster admin grants that use, by a ClusterRole labelled dotvirt.io/aggregate-to-tenant-desktops") {
		t.Errorf("a class the sync account may not use: %v", err)
	}
	_, err = co.StageUpdateManifest(id, proj, "desktop", "team-a", "solo", model.UpdateManifestRequest{YAML: soloManifest("", soloSpec+"  nestedSandboxes: true\n")})
	if !errors.Is(err, ErrClassUnusable) || !strings.HasSuffix(err.Error(), "name a class that sets it") {
		t.Errorf("a desktop's own sandboxes, by who may create classes: %v, want refused for Argo CD's account", err)
	}
	r.refuse(func(a Access) bool { return a.Resource == "vdiclasses" })
	_, err = co.StageCreate(id, proj, draft.ResourceDesktopPool, json.RawMessage(`{"namespace":"team-a","name":"render","class":"gpu","seats":2}`))
	if !errors.Is(err, model.ErrForbidden) || errors.Is(err, ErrClassUnusable) {
		t.Errorf("a class the caller may not use: %v, want forbidden alone", err)
	}
}

// A pool, or a desktop made one by one, goes into git only where desktops
// are on, through every path that writes one: made, adopted alone or with
// its namespace, edited, restored, turned on or off in git, and reverted.
// The refusal names the namespace, the fix and who makes it; once desktops
// are on, each passes.
func TestDesktopsAreStagedOnlyWhereTheyAreOn(t *testing.T) {
	adoptable := func(kind model.Kind, name, yaml string) model.Adoptable {
		return model.Adoptable{Namespace: "team-a", Name: name, Kind: kind.Kind, Path: kind.RepoPath("team-a", name), Manifest: []byte(yaml)}
	}
	carol := adoptable(model.KindVdiInstance, "carol", strings.ReplaceAll(soloManifest("", "  className: workstation\n  owner: carol\n"), "name: solo", "name: carol"))
	web := adoptable(model.KindVM, "web", "apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: web\n  namespace: team-a\nspec:\n  runStrategy: Always\n")
	paths := func(c *Coordinator, proj project.ProjectInfo, first, last string) map[string]func() error {
		id := auth.Identity{Username: "alice"}
		staged := func(_ model.DraftView, err error) error { return err }
		return map[string]func() error{
			"a new pool": func() error {
				return staged(c.StageCreate(id, proj, draft.ResourceDesktopPool, json.RawMessage(`{"namespace":"team-a","name":"design","class":"workstation","seats":2}`)))
			},
			"a new desktop": func() error {
				return staged(c.StageCreate(id, proj, draft.ResourceDesktop, json.RawMessage(`{"namespace":"team-a","name":"kiosk","image":"quay.io/deskube/desktop:3","running":true}`)))
			},
			"an adopted desktop": func() error { return staged(c.AdoptObject(id, proj, carol)) },
			"a desktop adopted with its namespace": func() error {
				return staged(c.AdoptObjects(id, proj, "team-a", []model.Adoptable{carol}))
			},
			"an edited pool": func() error {
				return staged(c.StageUpdateManifest(id, proj, "desktoppool", "team-a", "lab", model.UpdateManifestRequest{YAML: labManifest("", labSpec+"  warm: 1\n")}))
			},
			"a restored pool": func() error { return staged(c.RestoreVersion(id, proj, "desktoppool", "team-a", "lab", first)) },
			"a desktop turned off in git": func() error {
				return staged(c.StageDesktopRunning(id, proj, "team-a", "solo", false))
			},
			"a reverted merge": func() error {
				_, err := c.Revert(id, proj, last, model.PruneSet{})
				return err
			},
		}
	}

	off, proj, first, last := desktopsOnRig(t, false, allowAll{})
	for name, stage := range paths(off, proj, first, last) {
		err := stage()
		if !errors.Is(err, ErrDesktopsOff) || !errors.Is(err, model.ErrInvalid) ||
			!strings.HasSuffix(err.Error(), "desktops are not on for team-a: a platform admin turns them on from the project's Configure tab") {
			t.Errorf("%s, desktops off: %v, want refused naming the fix", name, err)
		}
	}
	if d, _ := off.store.List("alice", proj.Name); len(d) != 0 {
		t.Errorf("staged where desktops are off: %+v", d)
	}
	// Beside the rest of its namespace, a desktop is left out, and said so.
	v, err := off.AdoptObjects(auth.Identity{Username: "alice"}, proj, "team-a", []model.Adoptable{carol, web})
	if err != nil || len(v.Items) != 1 || v.Items[0].Name != "web" ||
		!strings.Contains(v.Warning, "team-a: desktops are not on there, so its pools and desktops stay outside git until a platform admin turns them on") {
		t.Errorf("team-a adopted, desktops off: %v %+v", err, v)
	}

	on, proj, first, last := desktopsOnRig(t, true, allowAll{})
	for name, stage := range paths(on, proj, first, last) {
		if err := stage(); err != nil {
			t.Errorf("%s, desktops on: %v", name, err)
		}
	}
}

// Whether desktops are on is told only past the caller's rights: one who may
// not write the pool hears that, whatever the platform repo holds.
func TestDesktopsOffIsToldOnlyToTheirWriters(t *testing.T) {
	reader := &rbac{deny: func(a Access) bool { return a.Group == "vdi.desku.be" }}
	c, proj, _, last := desktopsOnRig(t, false, reader)
	id := auth.Identity{Username: "dave"}
	_, err := c.StageUpdateManifest(id, proj, "desktoppool", "team-a", "lab", model.UpdateManifestRequest{YAML: labManifest("", labSpec+"  warm: 1\n")})
	if !errors.Is(err, model.ErrForbidden) || errors.Is(err, ErrDesktopsOff) {
		t.Errorf("an edit by who may not write pools: %v, want forbidden alone", err)
	}
	if _, err := c.Revert(id, proj, last, model.PruneSet{}); !errors.Is(err, model.ErrForbidden) || errors.Is(err, ErrDesktopsOff) {
		t.Errorf("a revert by who may not write pools: %v, want forbidden alone", err)
	}
}

// Desktops are on where Kubernetes lets the project's sync account create
// pools, whatever the platform repo holds: web's grant there is not on. With
// no sync account they are off, and nothing is asked.
func TestDesktopsOnIsTheSyncAccountsRight(t *testing.T) {
	path, grant, err := netgen.DesktopsManifest(netgen.RoleBindingSpec{Namespace: "web", Project: "shop", Kept: []netgen.Subject{user("alice")}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := desktopsCoordinator(t, map[string][]byte{"rbac/web.yaml": grantYAML("web", "admin", user("alice")), path: grant})
	rights := &accountRights{Authorizer: allowAll{}, may: func(ns string) bool { return ns == "db" }}
	c.UseAuthorizer(rights)
	shop := project.ProjectInfo{Name: "shop", Namespaces: []string{"web", "db"}}
	for _, ns := range []string{"web", "db"} {
		if on, err := c.DesktopsOn(shop, ns); err != nil || on != (ns == "db") {
			t.Errorf("%s: on=%v %v, want %v", ns, on, err, ns == "db")
		}
	}
	if want := []string{
		"openshift-gitops/dotvirt-p-shop create vdi.desku.be/vdipools in web",
		"openshift-gitops/dotvirt-p-shop create vdi.desku.be/vdipools in db",
	}; !slices.Equal(rights.asked, want) {
		t.Errorf("asked %q, want %q", rights.asked, want)
	}

	bare := newTestCoordinator(t, false)
	unasked := &accountRights{Authorizer: allowAll{}, may: func(string) bool { return true }}
	bare.UseAuthorizer(unasked)
	if on, err := bare.DesktopsOn(shop, "db"); on || err != nil || len(unasked.asked) != 0 {
		t.Errorf("no sync account: on=%v %v, asked %q; want off, unasked", on, err, unasked.asked)
	}
}

// Adopting a pool or a desktop asks no use of the class it runs with: Argo
// CD's first apply keeps it, and DeskuBe asks nothing then. While what runs
// is not known, and git holds nothing of it, it waits to be read.
func TestAdoptingADesktopKeepsItsClass(t *testing.T) {
	carol := model.Adoptable{
		Namespace: "team-a", Name: "carol", Kind: model.KindVdiInstance.Kind, Path: model.KindVdiInstance.RepoPath("team-a", "carol"),
		Manifest: []byte(strings.ReplaceAll(soloManifest("", "  className: cad\n  owner: carol\n"), "name: solo", "name: carol")),
	}
	for _, c := range []struct {
		name string
		live runningDesktops
		want error
	}{
		{"running cad", runningDesktops{classes: map[string]string{"team-a/carol": "cad"}, known: true}, nil},
		{"what runs unknown", runningDesktops{}, model.ErrUnavailable},
	} {
		r := &rbac{}
		co, proj, _, _ := desktopsOnRig(t, true, r)
		co.WithDesktops(c.live)
		co.UseAuthorizer(&accountRights{Authorizer: r, may: func(string) bool { return true }, uses: func(string) bool { return false }})
		if _, err := co.AdoptObject(auth.Identity{Username: "alice"}, proj, carol); !errors.Is(err, c.want) || c.want == nil && err != nil {
			t.Errorf("%s: adopted %v, want %v", c.name, err, c.want)
		}
	}
}
