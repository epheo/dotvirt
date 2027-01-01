package model

// The security plane: rule tiers, outbound and cluster edge policies, and the trace.

// PolicyKind classifies a firewall/routing policy by the tier the UI
// presents: project rules (per-project NetworkPolicy) and the cluster rules
// over them (admin/baseline), per-project outbound rules (EgressFirewall), and
// the cluster edge (EgressIP fixed outbound IPs, policy-based external routes).
type PolicyKind string

const (
	PolicyProjectRule PolicyKind = "dfw"      // NetworkPolicy - project rules
	PolicyAdmin       PolicyKind = "admin"    // AdminNetworkPolicy - cluster-wide, priority-ordered
	PolicyBaseline    PolicyKind = "baseline" // BaselineAdminNetworkPolicy - the cluster default
	PolicyGateway     PolicyKind = "gateway"  // EgressFirewall - project outbound rules
	PolicyEgressIP    PolicyKind = "egressip" // EgressIP - fixed outbound IP pool
	PolicyRoute       PolicyKind = "route"    // AdminPolicyBasedExternalRoute - external route next hop
)

// PolicyRuleView is one rule row as the Security view shows it: direction,
// action, a human peer summary, and a compact port list. Summaries, not the
// spec - editing goes through git, the view only has to read well.
type PolicyRuleView struct {
	Direction string `json:"direction"`       // Ingress | Egress
	Action    string `json:"action"`          // Allow | Deny | Pass
	Peer      string `json:"peer,omitempty"`  // source/destination summary; empty = any
	Ports     string `json:"ports,omitempty"` // "TCP/443, UDP/53"; empty = any
	// Text is the rule as one plain sentence from the subject's side
	// ("Accepts TCP 5432 from VMs labeled app=web in web-prod.").
	Text string `json:"text,omitempty"`
}

// Policy is one live firewall/routing object rendered in security vocabulary,
// with the same per-object ArgoCD drift surface networks and VMs carry.
type Policy struct {
	Name      string     `json:"name"`
	Kind      PolicyKind `json:"kind"`
	Namespace string     `json:"namespace,omitempty"` // empty for cluster-scoped kinds
	Backing   string     `json:"backing"`             // the Kubernetes kind behind the row
	Priority  int        `json:"priority,omitempty"`  // ANP precedence (lower wins)
	Target    string     `json:"target,omitempty"`    // what the policy applies to, summarized
	// Applies names the subject in plain words ("VMs labeled app=db in db-prod").
	Applies string `json:"applies,omitempty"`
	// Isolation is what selecting VMs does beyond the rules (a project rule
	// admits only what it allows in each direction it declares); empty otherwise.
	Isolation string `json:"isolation,omitempty"`
	// Namespaces a cluster-scoped policy provably pins to (the metadata.name
	// selector netgen writes). Nil when the selector isn't enumerable - a tenant
	// filter must then keep the row rather than hide a possibly-applying rule.
	Namespaces []string         `json:"namespaces,omitempty"`
	Rules      []PolicyRuleView `json:"rules,omitempty"`
	// SourceFile is the manifest declaring this policy in its project's repo (the
	// platform repo for a cluster-scoped one); empty when git does not declare it.
	SourceFile string `json:"sourceFile,omitempty"`
	// AdoptBlock is why a policy git does not declare cannot be adopted: the
	// object that derives it, or its deletion. Empty when nothing holds it.
	AdoptBlock string `json:"adoptBlock,omitempty"`
	// Withheld: the caller may not read this cluster-scoped policy, so Name is
	// a neutral label, distinct within the response, and names no object.
	Withheld bool `json:"withheld,omitempty"`

	Sync      SyncStatus `json:"sync,omitempty"`
	Health    string     `json:"health,omitempty"`
	SyncError string     `json:"syncError,omitempty"`
}

// PolicyInventory is GET /api/policies: the policies the caller may see -
// namespace-scoped kinds in visible namespaces, cluster-scoped kinds only for
// callers with the matching platform authoring authority.
type PolicyInventory struct {
	Policies []Policy `json:"policies"`
}

// PolicyBinding is one policy bound to a workload in the effective-policy
// answer: the rendered policy plus how certain the match is.
type PolicyBinding struct {
	Policy Policy `json:"policy"`
	// Conditional: a pod-level selector couldn't be resolved (namespace-scoped
	// query, or an unreadable selector), so the policy applies only to the pods
	// matching its target - the binding is kept rather than hidden.
	Conditional bool `json:"conditional,omitempty"`
	// Note carries tier semantics the list order alone can't express (e.g. the
	// baseline tier applies only where nothing above decided).
	Note string `json:"note,omitempty"`
}

// EffectivePolicy answers "what governs this workload, in evaluation order":
// the incoming chain (admin tiers by precedence, then the project rules that
// select it, then baseline) and the egress planes (outbound rules, fixed outbound IPs,
// external routes). Control-plane binding, not flow simulation: it shows which
// policies bind and in what order, it does not verdict a specific connection.
type EffectivePolicy struct {
	Namespace string `json:"namespace"`
	VM        string `json:"vm,omitempty"`
	// Labels pod selectors were matched against: the virt-launcher pod's, the
	// VMI's own plus KubeVirt's fixed set. Live: from the running VMI;
	// otherwise the template's, without the instance UID a start assigns.
	Labels     map[string]string `json:"labels,omitempty"`
	LabelsLive bool              `json:"labelsLive,omitempty"`

	EastWest []PolicyBinding `json:"eastWest,omitempty"`
	// Selected by >=1 NetworkPolicy for the direction, so everything the
	// project tier doesn't explicitly allow is denied there.
	DefaultDenyIngress bool `json:"defaultDenyIngress,omitempty"`
	DefaultDenyEgress  bool `json:"defaultDenyEgress,omitempty"`

	Gateway []PolicyBinding `json:"gateway,omitempty"`
	SNAT    []PolicyBinding `json:"snat,omitempty"`
	Routes  []PolicyBinding `json:"routes,omitempty"`
}

// TraceRequest simulates one flow: a source VM, a destination (an in-cluster
// VM or an external IP), and the protocol/port. Control-plane simulation of
// the live policy objects - no packet is injected.
type TraceRequest struct {
	Source      TraceEndpointRef `json:"source"`
	Destination TraceEndpointRef `json:"destination"`
	Protocol    string           `json:"protocol,omitempty"` // TCP (default) | UDP | SCTP
	Port        int              `json:"port,omitempty"`     // 0 = any port
}

// TraceEndpointRef is one end of a simulated flow: a VM, or (destination only)
// a bare address outside the cluster.
type TraceEndpointRef struct {
	Namespace string `json:"namespace,omitempty"`
	VM        string `json:"vm,omitempty"`
	IP        string `json:"ip,omitempty"`
}

// TraceResult is the simulation's answer: the overall verdict and every
// observation on the path, in evaluation order. Deny is only ever certain: an
// unresolved rule (named port, a stopped VM's unknown addresses, a DNS rule)
// downgrades the verdict to Conditional instead of guessing.
type TraceResult struct {
	Verdict string      `json:"verdict"` // Allow | Deny | Conditional | Unreachable
	Steps   []TraceStep `json:"steps"`
}

// TraceStep is one observation: the stage, the (possibly) deciding policy and
// rule, and its outcome. Decisive marks the rule that fixed a direction's
// verdict; Conditional keeps a maybe-matching rule visible rather than hidden.
type TraceStep struct {
	Stage     string          `json:"stage"`               // connectivity | segment | admin | dfw | baseline | default | gateway | snat | route
	Direction string          `json:"direction,omitempty"` // Egress (source side) | Ingress (destination side)
	Policy    *Policy         `json:"policy,omitempty"`
	Rule      *PolicyRuleView `json:"rule,omitempty"`
	// Action: Allow | Deny | Pass for rule stages; Reachable | Unreachable |
	// Bypass for connectivity; SNAT | Route for the informational planes.
	Action      string `json:"action"`
	Conditional bool   `json:"conditional,omitempty"`
	Decisive    bool   `json:"decisive,omitempty"`
	Note        string `json:"note,omitempty"`
}

// NetworkRules is GET /api/networks/rules: what bears on the VMs of one
// network. Applies holds the policies binding its namespaces, in evaluation
// order (pod-selecting ones conditional); Reaches holds rules elsewhere that
// name those VMs as their other end, each read from the network's side.
type NetworkRules struct {
	Network    string          `json:"network"`
	Namespaces []string        `json:"namespaces"`
	Applies    []PolicyBinding `json:"applies"`
	Reaches    []PeerRule      `json:"reaches"`
}

// PeerRule is one rule whose peer selects a network's VMs.
type PeerRule struct {
	Policy Policy         `json:"policy"`
	Rule   PolicyRuleView `json:"rule"`
	// Text reads the rule from the network's side ("VMs labeled app=web in
	// web-prod can reach VMs labeled app=db in db-prod on TCP 5432.").
	Text string `json:"text"`
	// Conditional: the peer narrows by pod labels, so only the matching VMs.
	Conditional bool `json:"conditional,omitempty"`
	// Wildcard: no peer names these namespaces or their project; one merely
	// matches them ("any namespace", or a label they happen to carry).
	Wildcard bool `json:"wildcard,omitempty"`
}
