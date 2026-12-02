package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// The supported personas (docs/personas.md), answered by the rules a real
// apiserver would weigh: view, edit and admin as aggregated on each platform
// (testdata/personas, captured from a cluster), the roles dotvirt's operator
// ships (operand_roles.yaml), and what each platform grants every signed-in
// user. The MicroShift lane proves the captured rules against a real
// apiserver.

// personaRole is one ClusterRole's rules.
type personaRole struct {
	Name  string              `json:"name"`
	Rules []rbacv1.PolicyRule `json:"rules"`
}

// personaGrant is a role bound in namespaces, or cluster-wide when there are none.
type personaGrant struct {
	rules      []rbacv1.PolicyRule
	namespaces []string
}

// allows reports whether any of gs allows a, as RBAC answers it: a
// RoleBinding's rules reach only its namespace, never a cluster-scoped or
// all-namespaces request.
func allows(gs []personaGrant, a *authzv1.ResourceAttributes) bool {
	resource := a.Resource
	if a.Subresource != "" {
		resource += "/" + a.Subresource
	}
	has := func(set []string, v string) bool { return slices.Contains(set, "*") || slices.Contains(set, v) }
	for _, g := range gs {
		if len(g.namespaces) > 0 && (a.Namespace == "" || !slices.Contains(g.namespaces, a.Namespace)) {
			continue
		}
		for _, r := range g.rules {
			if has(r.Verbs, a.Verb) && has(r.APIGroups, a.Group) && has(r.Resources, resource) &&
				(len(r.ResourceNames) == 0 || slices.Contains(r.ResourceNames, a.Name)) {
				return true
			}
		}
	}
	return false
}

// personaRoles loads platform's captured roles and the operator's.
func personaRoles(t *testing.T, platform string) map[string][]rbacv1.PolicyRule {
	t.Helper()
	roles := map[string][]rbacv1.PolicyRule{"cluster-admin": {{Verbs: []string{"*"}, APIGroups: []string{"*"}, Resources: []string{"*"}}}}
	files, err := filepath.Glob(filepath.Join("testdata", "personas", platform, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no captured roles for %s: %v", platform, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var r personaRole
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		roles[r.Name] = r.Rules
	}
	f, err := os.Open(filepath.Join("..", "..", "operator", "config", "rbac", "operand_roles.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var parts []rbacv1.PolicyRule
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		var r rbacv1.ClusterRole
		if err := dec.Decode(&r); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if r.Name != "" {
			roles[r.Name] = r.Rules
		}
		if r.Labels[tenancy.TenantDesktopsAggregate] == "true" {
			parts = append(parts, r.Rules...)
		}
	}
	// Kubernetes fills the aggregate from the roles labelled into it.
	roles[tenancy.TenantDesktopsRole] = parts
	return roles
}

// signedIn are the roles each platform binds to system:authenticated that
// dotvirt's reads touch. OpenShift: basic-user (storage classes, and snapshot
// classes through the CSI snapshot controller's aggregate). MicroShift: the
// operator's dotvirt-storage-catalog (no clusterversions). Both: KubeVirt's
// and CDI's catalog readers.
var signedIn = map[string][]string{
	"openshift":  {"basic-user", "instancetype.kubevirt.io:view", "cdi.kubevirt.io:config-reader"},
	"microshift": {"system:basic-user", "instancetype.kubevirt.io:view", "cdi.kubevirt.io:config-reader", "dotvirt-storage-catalog"},
}

const (
	pViewerToken       = "persona-viewer"
	pAuthorToken       = "persona-author"
	pProjectAdminToken = "persona-project-admin"
	pNetworkAdminToken = "persona-network-admin"
	pClusterAdminToken = "persona-cluster-admin"
	// Not a persona: signed in and bound to nothing, the baseline.
	pSignedInToken = "persona-signed-in"
)

// personaGrants is what each persona holds besides signedIn, as
// docs/personas.md binds it: the project personas in both namespaces of
// team-a, and what turning desktops on in team-a-dev binds there.
func personaGrants(desktops bool) map[string]map[string][]string {
	inTeamA := func(roles ...string) map[string][]string {
		return map[string][]string{"team-a-dev": roles, "team-a-prod": slices.Clone(roles)}
	}
	admin := inTeamA("admin", tenancy.TenantEgressRole)
	if desktops {
		admin["team-a-dev"] = append(admin["team-a-dev"], tenancy.TenantDesktopsRole)
	}
	return map[string]map[string][]string{
		pViewerToken:       inTeamA("view", tenancy.TenantEgressViewRole),
		pAuthorToken:       inTeamA("edit", tenancy.TenantEgressViewRole),
		pProjectAdminToken: admin,
		pNetworkAdminToken: {"": {"dotvirt-platform-network-admin"}},
		pClusterAdminToken: {"": {"cluster-admin"}},
		pSignedInToken:     {},
	}
}

// platformClasses is the class role docs/personas.md has a platform label
// into dotvirt-tenant-desktops: use on every class.
var platformClasses = rbacv1.PolicyRule{Verbs: []string{"use"}, APIGroups: []string{"vdi.desku.be"}, Resources: []string{"vdiclasses"}}

// deskubeAggregated are the rules DeskuBe aggregates into view, and so into
// edit and admin: its pool, claim and desktop viewer roles, never its pairing
// viewer, as a pending pairing carries its PIN.
var deskubeAggregated = []rbacv1.PolicyRule{
	{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{"vdi.desku.be"}, Resources: []string{"vdipools", "vdiclaims", "vdiinstances"}},
	{Verbs: []string{"get"}, APIGroups: []string{"vdi.desku.be"}, Resources: []string{"vdipools/status", "vdiclaims/status", "vdiinstances/status"}},
}

// personaServer is the fake apiserver weighing each persona's rules, serving
// the kinds platform serves, behind a tenant repo declaring every tenant kind
// in team-a-dev and VMs alone in team-a-prod. desktops: the cluster serves
// DeskuBe too, and team-a-dev has desktops on and declares a pool and a
// desktop.
func personaServer(t *testing.T, platform string, desktops bool) *Server {
	t.Helper()
	roles := personaRoles(t, platform)
	if desktops {
		for _, r := range []string{"view", "edit", "admin"} {
			roles[r] = append(slices.Clone(roles[r]), deskubeAggregated...)
		}
		roles[tenancy.TenantDesktopsRole] = append(slices.Clone(roles[tenancy.TenantDesktopsRole]), platformClasses)
	}
	byToken := map[string][]personaGrant{}
	for token, bound := range personaGrants(desktops) {
		var gs []personaGrant
		for _, name := range signedIn[platform] {
			gs = append(gs, personaGrant{rules: roles[name]})
		}
		for ns, names := range bound {
			for _, name := range names {
				rules, ok := roles[name]
				if !ok {
					t.Fatalf("%s: no role %s on %s", token, name, platform)
				}
				g := personaGrant{rules: rules}
				if ns != "" {
					g.namespaces = []string{ns}
				}
				gs = append(gs, g)
			}
		}
		byToken[token] = gs
	}
	fc := newFakeCluster(t)
	fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "team-a-prod", Labels: fc.namespaces[0].Labels, Annotations: fc.namespaces[0].Annotations,
	}})
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool { return allows(byToken[token], a) }
	served := []model.Kind{model.KindNetpol, model.KindDV, model.KindNAD, model.KindEgressFW}
	if platform == "openshift" {
		served = append(served, model.KindUDN)
	}
	kinds := tenancy.TenantKinds
	if desktops {
		served = append(served, model.KindVdiPool, model.KindVdiInstance)
		kinds = slices.Concat(kinds, tenancy.ImpersonatedKinds)
	}
	fc.serveKinds(served...)
	fc.on(http.MethodGet, "/apis/storage.k8s.io/v1/storageclasses", unstructuredList("storage.k8s.io/v1", "StorageClass",
		map[string]any{"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass", "metadata": map[string]any{"name": "fast"}, "provisioner": "csi.example"}))
	var declares []changeset.DeclaredKind
	for _, k := range kinds {
		at := []string{"team-a-dev"}
		if k.Kind == model.KindVM.Kind {
			at = append(at, "team-a-prod")
		}
		declares = append(declares, changeset.DeclaredKind{GroupKind: schema.GroupKind{Group: k.Group, Kind: k.Kind}, Namespaces: at})
	}
	return fc.server(gitReads{&planeDraft{placed: declares}}, Config{PlatformRepo: platformRepo, BaseBranch: "main"})
}

// fingerprint is what one persona is shown and offered.
type fingerprint struct {
	Projects      string // the projects the caller sees
	RepoRead      bool   // team-a's whole repo
	ProdRepoRead  bool   // team-a-prod's history, which declares VMs alone
	PoolCreate    bool   // a desktop pool in team-a-dev, as its RBAC answers
	DesktopCreate bool   // a desktop in team-a-dev, likewise
	// OwnersClaim starts or stops another's claim on a desktop made one by
	// one in team-a-dev, as DeskuBe's claim entitlement policy weighs it.
	OwnersClaim    bool
	VMCreate       bool
	Console        bool
	EgressFWCreate bool
	NetworkCreate  bool // a project network (UDN)
	StorageClasses bool // the wizard's storage classes
	Hosts          bool
	PlatformRead   bool
	Platform       bool // may stage a platform change
}

func personaFingerprint(t *testing.T, s *Server, token string) fingerprint {
	t.Helper()
	var fp fingerprint
	id, c, err := s.userCluster(asUser(httptest.NewRequest(http.MethodGet, "/", nil), token))
	if err != nil {
		t.Fatal(err)
	}
	projs, err := s.projectsFor(t.Context(), id, c)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range projs {
		names = append(names, p.Name)
	}
	fp.Projects = strings.Join(names, ",")
	if rec := do(s, token, http.MethodGet, "/api/capabilities?namespace=team-a-dev", ""); rec.Code != http.StatusOK {
		wantStatus(t, rec, http.StatusNotFound)
	} else if c := decodeBody[model.Capabilities](t, rec).Namespace; c != nil {
		fp.RepoRead, fp.VMCreate, fp.Console = c.Project.RepoRead, c.VM.Create, c.Console
		fp.EgressFWCreate, fp.NetworkCreate = c.EgressFirewall.Create, c.Network.Create
	}
	if rec := do(s, token, http.MethodGet, "/api/capabilities?namespace=team-a-prod", ""); rec.Code == http.StatusOK {
		fp.ProdRepoRead = decodeBody[model.Capabilities](t, rec).Namespace.RepoRead
	}
	fp.PoolCreate = s.capable(t.Context(), id, c, kindAction(verbCreate, model.KindVdiPool, "team-a-dev"))
	fp.DesktopCreate = s.capable(t.Context(), id, c, kindAction(verbCreate, model.KindVdiInstance, "team-a-dev"))
	carols := model.DesktopClaim{Namespace: "team-a-dev", Name: "solo-carol", User: "carol", Desktop: "solo"}
	if fp.OwnersClaim, err = s.anyAllowed(t.Context(), id, c, claimActions(verbPatch, carols, false)); err != nil {
		t.Fatal(err)
	}
	if c := decodeBody[model.Capabilities](t, do(s, token, http.MethodGet, "/api/capabilities", "")).Cluster; c != nil {
		fp.Hosts, fp.PlatformRead, fp.Platform = c.Hosts, c.PlatformRead, c.Platform
	}
	fp.StorageClasses = len(decodeBody[model.Options](t, do(s, token, http.MethodGet, "/api/options", "")).StorageClasses) > 0
	return fp
}

// Each persona gets exactly its answers on each platform. A change here is a
// change to what docs/personas.md promises.
func TestPersonas(t *testing.T) {
	project := fingerprint{Projects: "team-a", RepoRead: true, ProdRepoRead: true, StorageClasses: true}
	author := project
	author.VMCreate, author.Console, author.NetworkCreate = true, true, true
	admin := author
	admin.EgressFWCreate = true
	all := fingerprint{Projects: "orphans,team-a", RepoRead: true, ProdRepoRead: true, PoolCreate: true, DesktopCreate: true, OwnersClaim: true, VMCreate: true,
		Console: true, EgressFWCreate: true, NetworkCreate: true, StorageClasses: true, Hosts: true, PlatformRead: true, Platform: true}
	// Stages platform changes; reading the platform repo would need list on
	// every kind it declares, which no shipped role grants.
	network := fingerprint{StorageClasses: true, Platform: true}
	signedIn := fingerprint{StorageClasses: true}
	want := map[string]map[string]fingerprint{
		"openshift": {pViewerToken: project, pAuthorToken: author, pProjectAdminToken: admin,
			pNetworkAdminToken: network, pClusterAdminToken: all, pSignedInToken: signedIn},
		"microshift": {pViewerToken: project, pAuthorToken: author, pProjectAdminToken: admin,
			pNetworkAdminToken: network, pClusterAdminToken: all, pSignedInToken: signedIn},
	}
	// The captured MicroShift serves no UserDefinedNetworks: whatever RBAC
	// allows, nobody is offered a new one there.
	for _, token := range []string{pAuthorToken, pProjectAdminToken, pClusterAdminToken} {
		fp := want["microshift"][token]
		fp.NetworkCreate = false
		want["microshift"][token] = fp
	}
	for platform, personas := range want {
		s := personaServer(t, platform, false)
		for token, w := range personas {
			if got := personaFingerprint(t, s, token); got != w {
				t.Errorf("%s %s:\n got %+v\nwant %+v", platform, token, got, w)
			}
		}
	}

	// With desktops on in team-a-dev, and a pool and a desktop declared there,
	// every persona keeps its reads, team-a-prod's included: DeskuBe
	// aggregates its pool and desktop reads into view, and a kind is asked
	// only where it is declared. The project admin writes pools and desktops
	// there, and starts and stops a desktop's owner's claim.
	for platform, personas := range want {
		s := personaServer(t, platform, true)
		for token, w := range personas {
			if token == pProjectAdminToken {
				w.PoolCreate, w.DesktopCreate, w.OwnersClaim = true, true, true
			}
			if got := personaFingerprint(t, s, token); got != w {
				t.Errorf("%s with desktops %s:\n got %+v\nwant %+v", platform, token, got, w)
			}
		}
	}
}
