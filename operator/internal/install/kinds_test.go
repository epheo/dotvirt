package install

import (
	"errors"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"testing"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/epheo/dotvirt/pkg/tenancy"
)

// readRoles decodes every ClusterRole in path, by name, an aggregated one with
// the rules of the roles its selectors match, as Kubernetes fills it.
func readRoles(t *testing.T, path string) map[string][]rbacv1.PolicyRule {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	roles := map[string][]rbacv1.PolicyRule{}
	var all []*rbacv1.ClusterRole
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		role := &rbacv1.ClusterRole{}
		if err := dec.Decode(role); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		roles[role.Name] = role.Rules
		all = append(all, role)
	}
	for _, agg := range all {
		if agg.AggregationRule == nil {
			continue
		}
		for _, sel := range agg.AggregationRule.ClusterRoleSelectors {
			for _, part := range all {
				matches := len(sel.MatchLabels) > 0
				for k, v := range sel.MatchLabels {
					matches = matches && part.Labels[k] == v
				}
				if part != agg && matches {
					roles[agg.Name] = append(roles[agg.Name], part.Rules...)
				}
			}
		}
	}
	return roles
}

// deskubeCommit is the DeskuBe release whose roles and owner policy testdata
// copies: bump it with the copies, and dotvirt-tenant-desktops with them.
const deskubeCommit = "9228cfa"

// deskubeVerbs is rules as verbs by "group/resource", each list sorted.
func deskubeVerbs(rules []rbacv1.PolicyRule) map[string][]string {
	out := map[string][]string{}
	for _, r := range rules {
		for _, g := range r.APIGroups {
			for _, res := range r.Resources {
				out[g+"/"+res] = append(out[g+"/"+res], r.Verbs...)
			}
		}
	}
	for k := range out {
		slices.Sort(out[k])
		out[k] = slices.Compact(out[k])
	}
	return out
}

// ownerGrantAsks are the verbs DeskuBe's vdiinstance-owner-grants policy at
// path asks, on DeskuBe's own kinds, of whoever sets a desktop's owner.
func ownerGrantAsks(t *testing.T, path string) []rbacv1.PolicyRule {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var p admissionregistrationv1.ValidatingAdmissionPolicy
	if err := utilyaml.Unmarshal(b, &p); err != nil || p.Name != "vdiinstance-owner-grants" {
		t.Fatalf("%s: %v, %q", path, err, p.Name)
	}
	authorizer := regexp.MustCompile(`authorizer\.group\('vdi\.desku\.be'\)\.resource\('([a-z]+)'\)`)
	resource := map[string]string{}
	for _, v := range p.Spec.Variables {
		if m := authorizer.FindStringSubmatch(v.Expression); m != nil {
			resource[v.Name] = m[1]
		}
	}
	check := regexp.MustCompile(`variables\.(\w+)\.check\('(\w+)'\)`)
	var out []rbacv1.PolicyRule
	for _, v := range p.Spec.Validations {
		for _, m := range check.FindAllStringSubmatch(v.Expression, -1) {
			if res, ok := resource[m[1]]; ok {
				out = append(out, rbacv1.PolicyRule{APIGroups: []string{"vdi.desku.be"}, Resources: []string{res}, Verbs: []string{m[2]}})
			}
		}
	}
	return out
}

// dotvirt-tenant-desktops holds exactly the rules of DeskuBe's vdipool editor,
// vdiinstance editor and vdiclaim user roles, and what its owner grants policy
// asks beyond them: DeskuBe's admission asks whoever sets a pool's subjects
// for every verb the claim user role grants, and whoever sets a desktop's
// owner for what the owner gets, so a verb missing here fails every such sync,
// and one more grants what DeskuBe never asked.
func TestDesktopsRoleIsWhatDeskuBeAsks(t *testing.T) {
	dir := "testdata/deskube-" + deskubeCommit + "/"
	var source []rbacv1.PolicyRule
	for file, role := range map[string]string{
		"vdipool_editor_role.yaml":     "vdipool-editor-role",
		"vdiinstance_editor_role.yaml": "vdiinstance-editor-role",
		"vdiclaim_user_role.yaml":      "vdiclaim-user-role",
	} {
		for name, rules := range readRoles(t, dir+file) {
			if name != role {
				t.Errorf("%s holds %s", file, name)
			}
			source = append(source, rules...)
		}
	}
	asks := ownerGrantAsks(t, dir+"vdiinstance_owner_grants.yaml")
	if !slices.Equal(deskubeVerbs(asks)["vdi.desku.be/vdipairings"], []string{"create"}) {
		t.Errorf("DeskuBe %s's owner grants ask %v, want create on vdipairings among them", deskubeCommit, deskubeVerbs(asks))
	}
	got := deskubeVerbs(readRoles(t, "../../config/rbac/operand_roles.yaml")[tenancy.TenantDesktopsRole])
	if want := deskubeVerbs(slices.Concat(source, asks)); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("%s = %v, want DeskuBe %s's %v", tenancy.TenantDesktopsRole, got, deskubeCommit, want)
	}
}

// Argo gets its apply rights from static roles. A kind a repo may declare and
// no role grants passes every other check, then fails its first sync.
func TestApplyRolesCoverEveryDeclarableKind(t *testing.T) {
	roles := readRoles(t, "../../config/rbac/operand_roles.yaml")
	// The shared controller holds the first alone, so a tenant kind must be there.
	apply, sync := roles["dotvirt-argocd-apply"], roles["dotvirt-platform-sync"]
	if len(apply) == 0 || len(sync) == 0 {
		t.Fatal("the apply roles are gone from operand_roles.yaml")
	}
	grants := func(rules []rbacv1.PolicyRule, k tenancy.Kind) bool {
		return slices.ContainsFunc(rules, func(r rbacv1.PolicyRule) bool {
			return slices.Contains(r.APIGroups, k.Group) && slices.Contains(r.Resources, k.Resource) && slices.Contains(r.Verbs, "create")
		})
	}
	// An impersonated kind is applied as a project's own account alone, through
	// a role its grants bind: neither account the shared controller or the
	// platform tier applies with writes it.
	projectGrant := func(k tenancy.Kind) bool {
		return slices.ContainsFunc(tenancy.ProjectGrantRoles, func(name string) bool { return grants(roles[name], k) })
	}
	for _, k := range tenancy.Kinds {
		switch {
		case k.Tenant && !grants(apply, k):
			t.Errorf("%s/%s: tenant kind without create in dotvirt-argocd-apply", k.Group, k.Resource)
		case k.Platform && !grants(apply, k) && !grants(sync, k):
			t.Errorf("%s/%s: platform kind no apply role grants", k.Group, k.Resource)
		case k.Impersonated && (grants(apply, k) || grants(sync, k)):
			t.Errorf("%s/%s: impersonated kind the shared controller or the platform tier may write", k.Group, k.Resource)
		case k.Impersonated && !projectGrant(k):
			t.Errorf("%s/%s: impersonated kind no project grant role writes", k.Group, k.Resource)
		}
	}
	// Once impersonation is in effect the controller keeps only dotvirt-argocd-read:
	// it still diffs and health-checks every kind the apply role writes and the
	// impersonated ones, and writes none of them.
	read := roles["dotvirt-argocd-read"]
	type gr struct{ group, resource string }
	resources := func(rules []rbacv1.PolicyRule) map[gr]bool {
		out := map[gr]bool{}
		for _, r := range rules {
			for _, g := range r.APIGroups {
				for _, res := range r.Resources {
					out[gr{g, res}] = true
				}
			}
		}
		return out
	}
	want := resources(apply)
	for _, k := range tenancy.ImpersonatedKinds {
		want[gr{k.Group, k.Resource}] = true
	}
	if got := resources(read); !maps.Equal(got, want) {
		t.Errorf("dotvirt-argocd-read covers %v, want %v", got, want)
	}
	for _, r := range read {
		if !slices.Equal(r.Verbs, []string{"get", "list", "watch"}) {
			t.Errorf("dotvirt-argocd-read grants %v on %v %v, want read verbs only", r.Verbs, r.APIGroups, r.Resources)
		}
	}
	// `*` on vdipools holds seat, which lets its holder relabel a pool's
	// desktop to another claim or plant one of any image: DeskuBe's manager's
	// alone. Neither account Argo applies with may hold it.
	for _, name := range []string{"dotvirt-argocd-apply", "dotvirt-argocd-read", "dotvirt-platform-sync"} {
		for _, r := range roles[name] {
			if (slices.Contains(r.APIGroups, "vdi.desku.be") || slices.Contains(r.APIGroups, "*")) &&
				(slices.Contains(r.Verbs, "*") || slices.Contains(r.Verbs, "seat") || slices.Contains(r.Resources, "*")) {
				t.Errorf("%s grants %v on %v %v: seat is DeskuBe's manager's alone", name, r.Verbs, r.APIGroups, r.Resources)
			}
		}
	}
	// No repo declares a claim or a pairing, and the platform repo no
	// namespaced desktop kind: the controller reads desktops, as Argo diffs
	// them and shows a pool's own as its children, and neither it nor the
	// platform tier holds anything on claims or pairings.
	for _, name := range []string{"dotvirt-argocd-apply", "dotvirt-argocd-read", "dotvirt-platform-sync"} {
		for _, r := range roles[name] {
			if slices.Contains(r.APIGroups, "vdi.desku.be") && slices.ContainsFunc(r.Resources, func(res string) bool {
				return res != "vdiclasses" && res != "vdipools" && (res != "vdiinstances" || name != "dotvirt-argocd-read")
			}) {
				t.Errorf("%s grants %v on %v", name, r.Verbs, r.Resources)
			}
		}
	}
	// CDI authorizes a clone as the DataVolume's creator. The shared controller
	// holding datavolumes/source would let any tenant repo clone a disk out of
	// any namespace, so a clone is authorized only as a project's own account.
	for _, r := range apply {
		if slices.Contains(r.APIGroups, "cdi.kubevirt.io") && (slices.Contains(r.Resources, "datavolumes/source") || slices.Contains(r.Resources, "*")) {
			t.Errorf("dotvirt-argocd-apply grants %v on cdi.kubevirt.io: the shared controller could clone any namespace's disks", r.Resources)
		}
	}
}
