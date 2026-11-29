package tenancy

import "slices"

// Kind is one Kubernetes kind dotvirt's repos declare.
type Kind struct {
	Group         string // "" for the core group
	Version       string
	Kind          string
	Resource      string // the name RBAC and dynamic clients address it by
	ClusterScoped bool
	// Tenant: a project's repo may declare it. Argo applies it with its own
	// rights, so it must be one a project may hold without doing more than its
	// RBAC allows. Never widen this for one deployment's convenience: it
	// applies to every tenant.
	Tenant bool
	// Impersonated: a project's repo may declare it only while Argo applies
	// tenant repos as their projects' own accounts (sync impersonation in
	// effect), never as the shared controller, which may hold rights over it
	// no project does. The tenant AppProjects whitelist it then alone.
	Impersonated bool
	// Platform: the platform repo may declare it.
	Platform bool
}

// Kinds is every kind dotvirt's repos declare, spelled once. The app's
// vocabulary and the AppProject whitelists derive from it. Adoption is opt-in:
// a kind it should capture also needs a network-family or Adopted row in model's
// resources.
// Order is the whitelists'.
var Kinds = []Kind{
	{Group: "kubevirt.io", Version: "v1", Kind: "VirtualMachine", Resource: "virtualmachines", Tenant: true},
	{Group: "cdi.kubevirt.io", Version: "v1beta1", Kind: "DataVolume", Resource: "datavolumes", Tenant: true},
	{Group: "k8s.ovn.org", Version: "v1", Kind: "UserDefinedNetwork", Resource: "userdefinednetworks", Tenant: true, Platform: true},
	// Outbound rules: they narrow their own namespace's egress only.
	{Group: "k8s.ovn.org", Version: "v1", Kind: "EgressFirewall", Resource: "egressfirewalls", Tenant: true},
	// Project rules.
	{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy", Resource: "networkpolicies", Tenant: true},
	// Desktop pools. DeskuBe's admission asks whoever sets a pool's subjects
	// to hold what they grant, so a repo entitles nobody beyond its own
	// rights. Impersonated: an account holding seat on pools, as a controller
	// holding every verb does, could plant or relabel a pool's desktops.
	{Group: "vdi.desku.be", Version: "v1alpha1", Kind: "VdiPool", Resource: "vdipools", Impersonated: true},
	// Desktops made one by one. DeskuBe's admission asks whoever sets a
	// desktop's owner to hold what the owner gets. Impersonated, as pools.
	// Never a pool's own: only DeskuBe's manager writes the labels and owner
	// reference that make one.
	{Group: "vdi.desku.be", Version: "v1alpha1", Kind: "VdiInstance", Resource: "vdiinstances", Impersonated: true},

	// Not a tenant kind: a project's admin role may only read them, and a raw
	// one joins another project's VLAN, reaches the underlay past
	// NetworkPolicy, or takes over a NAD a CUDN generates.
	{Group: "k8s.cni.cncf.io", Version: "v1", Kind: "NetworkAttachmentDefinition", Resource: "network-attachment-definitions", Platform: true},
	// A project's owners: the namespace-admin grant.
	{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "RoleBinding", Resource: "rolebindings", Platform: true},
	// Publishing: a project's Gateway and its certificate. The platform
	// holds them: a project that wrote its own listener could claim any
	// hostname.
	{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway", Resource: "gateways", Platform: true},
	{Group: "cert-manager.io", Version: "v1", Kind: "Certificate", Resource: "certificates", Platform: true},
	// A Gateway on a VM Network polls portail's controller through the
	// apiserver: its parameters say so.
	{Group: "portail.epheo.eu", Version: "v1alpha1", Kind: "GatewayParameters", Resource: "gatewayparameters", Platform: true},
	// Rebalancing: the descheduler operator install and its configuration.
	{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "Subscription", Resource: "subscriptions", Platform: true},
	{Group: "operators.coreos.com", Version: "v1", Kind: "OperatorGroup", Resource: "operatorgroups", Platform: true},
	{Group: "operator.openshift.io", Version: "v1", Kind: "KubeDescheduler", Resource: "kubedeschedulers", Platform: true},

	{Version: "v1", Kind: "Namespace", Resource: "namespaces", ClusterScoped: true, Platform: true},
	{Group: "k8s.ovn.org", Version: "v1", Kind: "ClusterUserDefinedNetwork", Resource: "clusteruserdefinednetworks", ClusterScoped: true, Platform: true},
	// The cluster edge: fixed outbound IPs and external routes.
	{Group: "k8s.ovn.org", Version: "v1", Kind: "EgressIP", Resource: "egressips", ClusterScoped: true, Platform: true},
	{Group: "k8s.ovn.org", Version: "v1", Kind: "AdminPolicyBasedExternalRoute", Resource: "adminpolicybasedexternalroutes", ClusterScoped: true, Platform: true},
	// The cluster rule tiers.
	{Group: "policy.networking.k8s.io", Version: "v1alpha1", Kind: "AdminNetworkPolicy", Resource: "adminnetworkpolicies", ClusterScoped: true, Platform: true},
	{Group: "policy.networking.k8s.io", Version: "v1alpha1", Kind: "BaselineAdminNetworkPolicy", Resource: "baselineadminnetworkpolicies", ClusterScoped: true, Platform: true},
	{Group: "nmstate.io", Version: "v1", Kind: "NodeNetworkConfigurationPolicy", Resource: "nodenetworkconfigurationpolicies", ClusterScoped: true, Platform: true},
	// Rebalancing: the worker PSI kernel argument its load-aware profile needs.
	{Group: "machineconfiguration.openshift.io", Version: "v1", Kind: "MachineConfig", Resource: "machineconfigs", ClusterScoped: true, Platform: true},
	// The kinds of desktop the platform offers every project.
	{Group: "vdi.desku.be", Version: "v1alpha1", Kind: "VdiClass", Resource: "vdiclasses", ClusterScoped: true, Platform: true},

	// In a repo, never in a whitelist: Argo's source excludes templates/.
	{Group: "template.kubevirt.io", Version: "v1beta1", Kind: "VirtualMachineTemplate", Resource: "virtualmachinetemplates"},
}

// TenantKinds are the listed kinds, which every tenant repo may declare, all
// namespaced: its AppProject's whitelist and what dotvirt stages into a
// tenant repo, beside the allowed ones (Policy).
var TenantKinds = kindsWhere(func(k Kind) bool { return k.Tenant })

// ImpersonatedKinds are the kinds a tenant repo may declare beside the listed
// ones while sync impersonation is in effect, all namespaced.
var ImpersonatedKinds = kindsWhere(func(k Kind) bool { return k.Impersonated })

// Impersonated reports whether group/kind is one of ImpersonatedKinds.
func Impersonated(group, kind string) bool {
	return slices.ContainsFunc(ImpersonatedKinds, func(k Kind) bool { return k.Group == group && k.Kind == kind })
}

// PlatformKinds are the kinds the platform repo may declare at the given
// scope: its AppProject's whitelists.
func PlatformKinds(clusterScoped bool) []Kind {
	return kindsWhere(func(k Kind) bool { return k.Platform && k.ClusterScoped == clusterScoped })
}

func kindsWhere(keep func(Kind) bool) []Kind {
	var out []Kind
	for _, k := range Kinds {
		if keep(k) {
			out = append(out, k)
		}
	}
	return out
}

// LookupKind finds a kind by name, as a manifest header names it.
func LookupKind(kind string) (Kind, bool) {
	i := slices.IndexFunc(Kinds, func(k Kind) bool { return k.Kind == kind })
	if i < 0 {
		return Kind{}, false
	}
	return Kinds[i], true
}

// Listed reports whether group/kind is one of the listed tenant kinds, which
// every tenant repo may declare. It matches group and kind, as the AppProject
// whitelist does: another group's kind of the same name is not listed.
func Listed(group, kind string) bool {
	return slices.ContainsFunc(TenantKinds, func(k Kind) bool { return k.Group == group && k.Kind == kind })
}

// GroupKind names a kind by API group ("" for the core group); Kind "*" is the
// whole group.
type GroupKind struct{ Group, Kind string }

// Covers reports whether g names k: its kind, or its whole group.
func (g GroupKind) Covers(group, kind string) bool {
	return g.Group == group && (g.Kind == "*" || g.Kind == kind)
}

// deniedBase is what no tenant repo applies, whoever names it:
//   - grants and quotas, which a merge would use to widen the project, in both
//     RBAC APIs (OpenShift's authorization.openshift.io still writes real
//     bindings);
//   - what installs or configures with rights beyond the project: OLM, which
//     installs operators with cluster rights; KubeVirt's own configuration,
//     its HyperConverged and SSP operators included;
//     Argo CD's own objects, which an instance reading Applications in any
//     namespace would run;
//   - controllers that act with their own cluster rights on a namespaced
//     request that can name elsewhere: external secrets against a cluster
//     store, Forklift plans with a target namespace, Velero restores, template
//     instances;
//   - DeskuBe's claims: a person's live hold on a desktop, never declared. A
//     merge removing one would give the desktop back and delete its home.
//     And its pairings: a pending PIN, which whoever reads it may pair with
//     first.
var deniedBase = []GroupKind{
	{"rbac.authorization.k8s.io", "*"},
	{"authorization.openshift.io", "*"},
	{"", "ResourceQuota"},
	{"", "LimitRange"},
	{"operators.coreos.com", "*"},
	{"kubevirt.io", "KubeVirt"},
	{"hco.kubevirt.io", "*"},
	{"ssp.kubevirt.io", "*"},
	{"argoproj.io", "*"},
	{"external-secrets.io", "*"},
	{"forklift.konveyor.io", "*"},
	{"velero.io", "*"},
	{"template.openshift.io", "TemplateInstance"},
	{"vdi.desku.be", "VdiClaim"},
	{"vdi.desku.be", "VdiPairing"},
}

// AllowTenantKinds splits the kinds a provider names into those a tenant repo
// may apply beyond the listed ones, each once, and those it never may
// (refused): a whole group, a kind deniedBase covers, or one the kinds table
// keeps from tenant repos. A listed kind is in neither: it holds already.
func AllowTenantKinds(named ...GroupKind) (allowed, refused []GroupKind) {
	for _, g := range named {
		switch {
		case Listed(g.Group, g.Kind), slices.Contains(allowed, g), slices.Contains(refused, g):
		case g.Kind == "" || g.Kind == "*" || neverTenant(g):
			refused = append(refused, g)
		default:
			allowed = append(allowed, g)
		}
	}
	return allowed, refused
}

func neverTenant(g GroupKind) bool {
	return slices.ContainsFunc(deniedBase, func(d GroupKind) bool { return d.Covers(g.Group, g.Kind) }) ||
		slices.ContainsFunc(Kinds, func(k Kind) bool { return !k.Tenant && !k.Impersonated && k.Group == g.Group && k.Kind == g.Kind })
}
