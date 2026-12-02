package model

// Capabilities is GET /api/capabilities: the caller's verdict on each action
// dotvirt gates, each asking every question its route, the coordinator's gate
// on what it stages, or the apiserver on an imperative call asks of it,
// weighed as the gate weighs them, so the UI offers only what the server
// allows. A review that failed reads as false:
// unknown never offers an action. Without ?namespace= it answers Cluster; with
// it, Namespace; with ?desktops=, ?desktop= and ?claim=, Desktops.
type Capabilities struct {
	Cluster   *ClusterCaps   `json:"cluster,omitempty"`
	Namespace *NamespaceCaps `json:"namespace,omitempty"`
	Desktops  *DesktopCaps   `json:"desktops,omitempty"`
	Classes   *ClassCaps     `json:"classes,omitempty"`
}

// ClassCaps are the classes a new pool or desktop in Namespace may name, its
// form's alone to ask.
type ClassCaps struct {
	Namespace string `json:"namespace"`
	// Usable are those the caller and the project's sync account, which Argo
	// CD applies as, may both use there; null where the caller may not list
	// classes or a review failed.
	Usable []string `json:"usable" tstype:"string[] | null"`
}

// DesktopCaps are the acts on one desktop, and those on Claim, the claim
// holding it: a claim of its pool, or on a desktop made one by one its owner's.
// Each needs the desktops listed in Namespace, and those on the claim the
// claims too: the routes act on nothing else.
type DesktopCaps struct {
	Namespace string `json:"namespace"`
	Desktop   string `json:"desktop"`
	// Claim is the claim weighed, empty when none was: none asked, or the
	// claims not listed to the caller.
	Claim string `json:"claim,omitempty"`
	// Restart is get and patch on the desktop, by its name.
	Restart bool `json:"restart"`
	// Power starts and stops the desktop on Claim (patch on it), Release
	// deletes a pool's Claim (delete on it), each beside what DeskuBe's claim
	// entitlement policy asks: on another's claim, assign, or delete on its
	// pool or its desktop; on the caller's own, use on its pool or update on
	// its desktop also opens a start or stop, and a release asks nothing
	// more. Both false without a Claim, and Release on a desktop made one by
	// one: deleting its owner's claim changes neither its power nor its home.
	Power   bool `json:"power"`
	Release bool `json:"release"`
}

// ObjectCaps are creating, updating and deleting one kind through git: the
// create form, the edit form and manifest editor (and restore), and delete.
type ObjectCaps struct {
	Create bool `json:"create"`
	Update bool `json:"update"`
	Delete bool `json:"delete"`
}

// ClusterCaps are the platform tier's actions and the cluster-scoped ones.
type ClusterCaps struct {
	// Platform is any platform-tier field below (OAuthClient aside): the
	// caller may stage a platform change, and so reach their own platform
	// draft once they hold one.
	Platform bool `json:"platform"`
	// PlatformRead opens the platform tier's shared reads: its history, its
	// open proposals and their diffs, revert, and its merges and rollup
	// detail in the frame. A cluster-wide signal: the platform repo names
	// every project, namespace and owner, and holds the objects it declares,
	// so it needs list, cluster-wide, on namespaces and on every kind the
	// repo declares that the cluster serves.
	PlatformRead bool `json:"platformRead"`
	// Replication reads where replicated disks' copies live and the room left:
	// list, cluster-wide, on every kind GET /api/storage/replication shows.
	Replication bool `json:"replication"`
	// ReplicationRepair resolves a split brain and moves copies off a host:
	// Replication, and patch on r-drbd's Volumes.
	ReplicationRepair bool `json:"replicationRepair"`
	// Gateways reads every Gateway and route: list, cluster-wide, on Gateways
	// and HTTPRoutes.
	Gateways bool `json:"gateways"`
	// Network is the shared networks (ClusterUserDefinedNetwork).
	Network                    ObjectCaps `json:"network"`
	Uplink                     ObjectCaps `json:"uplink"`
	EgressIP                   ObjectCaps `json:"egressIP"`
	ExternalRoute              ObjectCaps `json:"externalRoute"`
	AdminNetworkPolicy         ObjectCaps `json:"adminNetworkPolicy"`
	BaselineAdminNetworkPolicy ObjectCaps `json:"baselineAdminNetworkPolicy"`
	// DesktopClass is DeskuBe's classes in the platform repo, adopted and
	// edited as their manifest: no route deletes one, so Delete stays false.
	DesktopClass ObjectCaps `json:"desktopClass"`
	// NamespaceCreate is a new namespace, for New Namespace and New Project;
	// VMNetwork gives it a primary VM Network, false on a cluster that serves
	// no UserDefinedNetwork; GrantAdmin names its owners.
	NamespaceCreate bool `json:"namespaceCreate"`
	VMNetwork       bool `json:"vmNetwork"`
	// ProjectNetwork gives a new project a VM Network its namespaces share,
	// false on a cluster that serves no ClusterUserDefinedNetwork.
	ProjectNetwork bool `json:"projectNetwork"`
	GrantAdmin     bool `json:"grantAdmin"`
	// SharedLibrary writes the shared template library.
	SharedLibrary bool `json:"sharedLibrary"`
	// DRSEnable stages the rebalancing file set, DRSPSI with the PSI MachineConfig;
	// DRSDisable removes the KubeDescheduler.
	DRSEnable  bool `json:"drsEnable"`
	DRSPSI     bool `json:"drsPSI"`
	DRSDisable bool `json:"drsDisable"`
	// OAuthClient registers the SSO OAuthClient (finish SSO).
	OAuthClient bool `json:"oauthClient"`
	// AdminObjects installs the objects the install asks a cluster admin for
	// (GET and POST /api/admin-objects): it reads the install, and may create
	// and patch every object the install may ask for. False without an install.
	AdminObjects bool `json:"adminObjects"`
	// ForgeAdmin reads a managed forge's admin password: the caller may get
	// its Secret. False without a managed forge.
	ForgeAdmin bool `json:"forgeAdmin"`
	// Hosts is listing the cluster's nodes, the read behind the Hosts section.
	Hosts bool `json:"hosts"`
	// ImageUpload is this dotvirt knowing an upload proxy: without one every
	// upload is refused whatever the caller's rights, and the namespace
	// fields DataVolumeCreate and BootImageCreate read false.
	ImageUpload bool `json:"imageUpload"`
	// UploadProxy is that proxy's base URL. The browser sends the image there
	// itself, so it must trust that host's certificate: accepting the
	// console's covers no other host.
	UploadProxy string `json:"uploadProxy,omitempty"`
}

// NamespaceCaps are the actions in one namespace and on its project.
type NamespaceCaps struct {
	Namespace string `json:"namespace"`
	// VM is the VirtualMachines staged through git: create (a new VM, a
	// template deploy), update (edit, adopt, restore), delete.
	VM ObjectCaps `json:"vm"`
	// Resync may resync running VMs here (their update); false without
	// ArgoCD. A list view's signal: the one VM's verdict, an absent or a
	// replaced one included, is DriftResult.CanResync.
	Resync bool `json:"resync"`
	// The imperative operations, run under the caller's token.
	Restart          bool `json:"restart"`
	Migrate          bool `json:"migrate"`
	Pause            bool `json:"pause"`
	Unpause          bool `json:"unpause"`
	Console          bool `json:"console"`
	SnapshotTake     bool `json:"snapshotTake"`
	SnapshotRestore  bool `json:"snapshotRestore"`
	SnapshotDelete   bool `json:"snapshotDelete"`
	Clone            bool `json:"clone"`
	DataVolumeCreate bool `json:"dataVolumeCreate"` // image upload
	// BootImageCreate is an upload registered as a boot image (Add a boot
	// image): the upload plus a DataSource over it.
	BootImageCreate bool `json:"bootImageCreate"`
	// BootImageImport is a boot image the cluster downloads from a registry
	// or a URL: its DataVolume and DataSource. It needs no upload proxy.
	BootImageImport bool `json:"bootImageImport"`
	// BootImageDelete removes a boot image that never finished: its
	// DataSource and DataVolume, whose claim goes with it.
	BootImageDelete bool `json:"bootImageDelete"`
	// RepoRead is this namespace's history in the project's repo. Seeing the
	// namespace is not enough: it needs list here on every kind the repo
	// declares.
	RepoRead bool `json:"repoRead"`
	// The namespaced network family, staged through git. Network is the
	// project networks (UserDefinedNetwork).
	Network ObjectCaps `json:"network"`
	// NetworkAttachment is a NetworkAttachmentDefinition git still declares
	// under the network routes (update, delete): no form creates one.
	NetworkAttachment ObjectCaps `json:"networkAttachment"`
	NetworkPolicy     ObjectCaps `json:"networkPolicy"`
	EgressFirewall    ObjectCaps `json:"egressFirewall"`
	// DesktopPool and Desktop (one made one by one) are adopted and edited as
	// their manifest; no route deletes one, so Delete stays false. Both stay
	// false until a tenant repo may declare them: Argo CD applies them as the
	// project's own account. DesktopsHeld says the caller could author one
	// here but for that.
	DesktopPool  ObjectCaps `json:"desktopPool"`
	Desktop      ObjectCaps `json:"desktop"`
	DesktopsHeld bool       `json:"desktopsHeld,omitempty"`
	// DesktopsOff: desktops are not on here, so both stay false. Told to a
	// caller who may ask Kubernetes that here, as ProjectCaps.DesktopsOn is,
	// or who could author one here but for it, as staging one tells them.
	DesktopsOff bool `json:"desktopsOff,omitempty"`
	// DesktopsUnknown: whether desktops are on here could not be read, so
	// both stay false. Told to a caller who could author one here but for it.
	DesktopsUnknown bool        `json:"desktopsUnknown,omitempty"`
	Project         ProjectCaps `json:"project"`
}

// ProjectCaps are the actions on a namespace's whole project, over every one
// of its namespaces, those hidden from the caller included.
type ProjectCaps struct {
	Name string `json:"name"`
	// RepoRead is the whole repo: the project's history, a past change's
	// review and its Undo, a merge's title in any history, and pull requests
	// and merges other than the caller's own. It needs every namespace of the
	// project in view, and list on every kind the repo declares in each.
	RepoRead bool `json:"repoRead"`
	// TemplateEdit writes the project's template library.
	TemplateEdit bool `json:"templateEdit"`
	// NewNamespace joins a new namespace to the project (with a VM Network,
	// ClusterCaps.VMNetwork too).
	NewNamespace bool `json:"newNamespace"`
	// ProjectNetwork: the project has a VM Network a new namespace may join.
	ProjectNetwork bool `json:"projectNetwork,omitempty"`
	// Adopt attaches a repo to the project: a repoless one's, or Recover repo
	// on one whose forge lost or re-homed it (the route refuses a healthy
	// repo). GrantAdmin names owners while doing so. Release dissolves a
	// repoless project, false for one with a repo.
	Adopt      bool `json:"adopt"`
	GrantAdmin bool `json:"grantAdmin"`
	Release    bool `json:"release"`
	// SyncAccess grants the project's Argo sync account in its namespaces'
	// RoleBindings; false once it holds them, or with no sync namespace.
	SyncAccess bool `json:"syncAccess"`
	// Publishing stages what the project's publishing lacks: its Gateway and
	// certificate, or a reached namespace's HTTPRoute grant. False when
	// nothing is missing, on an install without publishing, and while its
	// network waits (PublishingWaits).
	Publishing bool `json:"publishing"`
	// PublishingWaits: the caller could stage it but for the project's VM
	// Network, which waits on a newer portail.
	PublishingWaits bool `json:"publishingWaits,omitempty"`
	// PublishingUnhoused: the caller could stage it, or its publish
	// namespace, but for that namespace, which the cluster lacks.
	PublishingUnhoused bool `json:"publishingUnhoused,omitempty"`
	// PublishingApart: publishing is not offered, as no namespace of the
	// project shares its publish namespace's network, or could share a new
	// one's: each with a VM Network of its own runs its own gateway.
	PublishingApart bool `json:"publishingApart,omitempty"`
	// PublishNameHeld: another namespace holds the publish namespace's name,
	// PublishNameRequested a user's own project: it must go before the
	// publish namespace is created. Set with PublishingUnhoused.
	PublishNameHeld      bool `json:"publishNameHeld,omitempty"`
	PublishNameRequested bool `json:"publishNameRequested,omitempty"`
	// PublishNamespaceCreate stages the project's publish namespace, which
	// the cluster lacks: false where every namespace of the project has a VM
	// Network of its own, which it cannot join.
	PublishNamespaceCreate bool `json:"publishNamespaceCreate,omitempty"`
	// PublishNamespace holds the project's Gateway. Set with PublishingReach
	// or PublishingUnhoused.
	PublishNamespace string `json:"publishNamespace,omitempty"`
	// PublishingOn: git holds the project's Gateway, told only to a caller
	// who may list gateways in its namespace.
	PublishingOn bool `json:"publishingOn,omitempty"`
	// PublishingReach is the namespaces its Gateway serves, those on its
	// namespace's network; one with a VM Network of its own is not among
	// them. Set with PublishingOn or an allowed stage.
	PublishingReach []string `json:"publishingReach,omitempty"`
	// Desktops are the project's namespaces where the caller may stage
	// turning desktops on: DeskuBe's pool and desktop writes there, to the
	// namespace's admins and its repo, or what that grant lacks. Empty where
	// the cluster serves no DeskuBe.
	Desktops []string `json:"desktops,omitempty"`
	// DesktopsOn are the namespaces where the project's sync account may
	// create pools, told only to a caller who may ask Kubernetes that there
	// (create localsubjectaccessreviews); DesktopsUnseen are those where the
	// caller may not.
	DesktopsOn     []string `json:"desktopsOn,omitempty"`
	DesktopsUnseen []string `json:"desktopsUnseen,omitempty"`
	// DesktopsUnserved are the namespaces the platform repo declares without
	// the label DeskuBe's portal serves by, which turning desktops on adds:
	// told as DesktopsOn is. Desktops on there run, unlinked by the portal.
	DesktopsUnserved []string `json:"desktopsUnserved,omitempty"`
	// DesktopsUngranted are the namespaces where desktops wait on an admin
	// grant in git, which SyncAccess stages: told only to a caller who may.
	DesktopsUngranted []string `json:"desktopsUngranted,omitempty"`
}

// ForgeAdminCredential is a managed forge's admin sign-in.
type ForgeAdminCredential struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// AdminObjects is GET and POST /api/admin-objects: the objects the install
// needs but its operator may not create, which a cluster admin installs. The
// console renders them from its own configuration and from reads under the
// caller's token, and shows the pins it rendered them with.
type AdminObjects struct {
	// Operator, Namespace, ArgoNamespace and ArgoController are the guard's
	// pins; Images the images an admin chose beside the official repositories.
	Operator       string        `json:"operator"`
	Namespace      string        `json:"namespace"`
	ArgoNamespace  string        `json:"argoNamespace"`
	ArgoController string        `json:"argoController"`
	Images         []string      `json:"images"`
	Objects        []AdminObject `json:"objects"`
	// DesktopsGuard is the state of the guard's policy keeping Argo CD's
	// controllers from writing desktops, the worse of it and its binding's:
	// until Installed, no repo declares a pool or a desktop.
	DesktopsGuard string `json:"desktopsGuard,omitempty"`
}

// AdminObject is one of them, as read under the caller's token.
type AdminObject struct {
	Purpose   string `json:"purpose"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	// State is NotInstalled, Outdated or Installed; Detail says what differs,
	// so installing over another admin's change is a choice. Stale is an object
	// the install no longer asks for, still there: Detail says how to remove it.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	// Object is the console's render, which an install applies; none for Stale.
	Object map[string]any `json:"object,omitempty"`
}
