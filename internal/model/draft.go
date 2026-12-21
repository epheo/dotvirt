package model

import "encoding/json"

// DTOs crossing the API boundary: the draft/changeset request and view types.

// Change is one human-readable, YAML-free change item (a semantic diff entry).
// Action is "change" (From->To), "add" (To), or "remove" (From).
type Change struct {
	Field  string `json:"field"`
	Action string `json:"action"` // change | add | remove
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	// Restart marks a change KubeVirt only applies at the VM's next power
	// cycle - the review screen's "restart required" plane.
	Restart bool `json:"restart,omitempty"`
}

// VMEdit is a set of field changes to apply to a VirtualMachine manifest. Nil/
// empty fields are left untouched, so the UI can change just one thing. One
// definition serves the API request body, the persisted draft store, and the
// manifest editor.
type VMEdit struct {
	Power        *string `json:"power,omitempty"` // "On" | "Off" -> runStrategy Always/Halted (or legacy running bool)
	CPUCores     *int    `json:"cpuCores,omitempty"`
	Memory       *string `json:"memory,omitempty"`       // e.g. "4Gi"
	Instancetype *string `json:"instancetype,omitempty"` // spec.instancetype.name
	Preference   *string `json:"preference,omitempty"`   // spec.preference.name

	// Sizing selects which representation owns CPU/memory: "instancetype" (an
	// instancetype reference; inline domain.cpu/memory must be absent) or "custom"
	// (inline domain.cpu/memory; no instancetype). KubeVirt rejects a VM that has
	// both, so the two are mutually exclusive. Nil leaves the representation as-is.
	Sizing *string `json:"sizing,omitempty"`

	// Label edits: keys to set (upsert) and keys to remove.
	SetLabels    map[string]string `json:"setLabels,omitempty"`
	RemoveLabels []string          `json:"removeLabels,omitempty"`

	// DRSExclude toggles the descheduler's prefer-no-eviction annotation on the
	// VM template: true keeps the VM live-migratable for maintenance while the
	// automatic rebalancer leaves it alone; false removes the
	// annotation. Nil leaves it untouched.
	DRSExclude *bool `json:"drsExclude,omitempty"`

	// EvictionStrategy sets spec.template.spec.evictionStrategy (LiveMigrate,
	// None, ...); the empty string removes it, falling back to the cluster
	// default. Nil leaves it untouched.
	EvictionStrategy *string `json:"evictionStrategy,omitempty"`

	// Disk/network edits on the VM template.
	AddDisks       []DiskAdd    `json:"addDisks,omitempty"`
	RemoveDisks    []string     `json:"removeDisks,omitempty"` // disk names to remove
	AddNetworks    []NetworkAdd `json:"addNetworks,omitempty"`
	RemoveNetworks []string     `json:"removeNetworks,omitempty"` // network/interface names to remove

	// MigrateVolumes moves disks to other storage classes (storage live
	// migration): each entry replaces the disk's DataVolume template with a
	// blank one on the target class, and the edit sets
	// spec.updateVolumesStrategy: Migration so KubeVirt live-copies the data
	// on merge. Reverting the commit is the migration cancel.
	MigrateVolumes []VolumeMigration `json:"migrateVolumes,omitempty"`

	// Pin replaces the VM's host pinning with a required node-affinity In-list
	// on kubernetes.io/hostname; an empty list removes it. Nil leaves it alone.
	Pin *[]string `json:"pin,omitempty"`
	// AddGroups/RemoveGroups edit named placement groups: a membership label
	// on the template plus a pod (anti-)affinity term against that label
	// (manifest/scheduling.go holds the encoding). AddGroups upserts, so
	// re-adding a group changes its mode/strictness.
	AddGroups    []PlacementGroup `json:"addGroups,omitempty"`
	RemoveGroups []string         `json:"removeGroups,omitempty"`
}

// Empty reports whether the edit changes nothing.
func (e VMEdit) Empty() bool {
	return e.Power == nil && e.CPUCores == nil && e.Memory == nil &&
		e.Instancetype == nil && e.Preference == nil && e.Sizing == nil &&
		len(e.SetLabels) == 0 && len(e.RemoveLabels) == 0 &&
		e.DRSExclude == nil && e.EvictionStrategy == nil &&
		len(e.AddDisks) == 0 && len(e.RemoveDisks) == 0 &&
		len(e.AddNetworks) == 0 && len(e.RemoveNetworks) == 0 &&
		len(e.MigrateVolumes) == 0 &&
		e.Pin == nil && len(e.AddGroups) == 0 && len(e.RemoveGroups) == 0
}

// EditRequest is the body of an edit: which fields to change. Embedding
// flattens VMEdit's fields into the request body. SourceFile is accepted and
// ignored: the server resolves the VM's file from git, since a client-named
// file could aim the edit at another namespace's manifest.
type EditRequest struct {
	SourceFile string `json:"sourceFile"`
	VMEdit
}

// DiskAdd / NetworkAdd are the add-device entries in an EditRequest body.
type DiskAdd struct {
	Name         string `json:"name"`
	Size         string `json:"size"`
	StorageClass string `json:"storageClass,omitempty"` // blank DataVolume class; empty = cluster default
}

// NetworkAdd's Name is a NetworkAttachmentDefinition (<namespace>/<name> or
// <name>), or PodNetwork. Interface names the VM interface; empty derives it
// from Name, and adoption sets it so the file matches the live NIC.
type NetworkAdd struct {
	Name      string `json:"name"`
	Interface string `json:"interface,omitempty"`
}

// InterfaceName is the VM interface n attaches through.
func (n NetworkAdd) InterfaceName() string {
	if n.Interface != "" {
		return n.Interface
	}
	return InterfaceName(n.Name)
}

// VolumeMigration moves one disk to another storage class (storage live
// migration): Name is the volume name on the VM template, StorageClass the
// target class its replacement DataVolume is provisioned on.
type VolumeMigration struct {
	Name         string `json:"name"`
	StorageClass string `json:"storageClass"`
}

// ProposeRequest is the body of a propose: PR title + description, and the
// prune the caller acknowledged.
type ProposeRequest struct {
	Title    string `json:"title"`
	Message  string `json:"message"`
	PruneSet `tstype:",extends"`
}

// PruneSet is what a merge lets ArgoCD delete beyond the change's own
// deletions, as one caller may be told it: what they may see by name, the
// rest counted. A propose or revert carries the one its review showed, as
// acknowledged; one that would now delete beyond it is refused.
type PruneSet struct {
	Prune       []ObjectRef `json:"prune,omitempty"`
	PruneHidden int         `json:"pruneHidden,omitempty"`
}

// DriftResult is a VM's drift (running vs main) as semantic changes.
type DriftResult struct {
	Drift   bool     `json:"drift"`
	Changes []Change `json:"changes"`
	// CanResync is the caller's verdict on resyncing this VM, weighed as the
	// resync route weighs it: what Argo applying its declared object does
	// (its update, its create when absent, a delete and a create when its
	// sync options replace it). False without ArgoCD.
	CanResync bool `json:"canResync"`
}

// ObjectRef identifies one declared object, kind-agnostic. Namespace is empty for
// cluster-scoped kinds. The identity git manifests, Argo resource status, and the
// draft all share, so coverage can be compared across the three.
type ObjectRef struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// ObjectSpec is a git-declared object read back for editing: GET
// /api/objects/{resource}/{namespace}/{name}. Spec is the same JSON the
// matching create route accepts, when the form can express the manifest; else
// Reason says why not and the manifest itself is what gets edited. A resource
// no form renders carries neither.
type ObjectSpec struct {
	Resource   string          `json:"resource"`
	Namespace  string          `json:"namespace"` // ClusterScopeNS ("cluster") for a cluster-scoped object
	Name       string          `json:"name"`
	SourceFile string          `json:"sourceFile"`
	Manifest   string          `json:"manifest"`
	Spec       json.RawMessage `json:"spec,omitempty" tstype:"unknown"`
	Reason     string          `json:"reason,omitempty"`
	// BaseBlob is the git blob ID of Manifest, for UpdateManifestRequest.
	BaseBlob string `json:"baseBlob,omitempty"`
}

// UpdateManifestRequest edits a declared object: PUT
// /api/objects/{resource}/{namespace}/{name}. YAML replaces its manifest
// verbatim, the edit for what no form expresses. Spec, of a desktop kind
// alone, is its edit form: the JSON its create route takes, laid over its
// document as git holds it, so what the form does not render stays. One of
// the two is set.
type UpdateManifestRequest struct {
	YAML string          `json:"yaml,omitempty"`
	Spec json.RawMessage `json:"spec,omitempty" tstype:"unknown"`
	// BaseBlob is the version the edit was made on (ObjectSpec.BaseBlob); a
	// stale one is refused. Optional.
	BaseBlob string `json:"baseBlob,omitempty"`
}

// DesktopRunningRequest stages a declared desktop's spec.running:
// POST /api/objects/desktop/{namespace}/{name}/running.
type DesktopRunningRequest struct {
	Running *bool `json:"running"`
}

// PoolClosedRequest stages a declared pool's spec.closed:
// POST /api/objects/desktoppool/{namespace}/{name}/closed.
type PoolClosedRequest struct {
	Closed *bool `json:"closed"`
}

// DraftItem is one pending change rendered for the UI.
type DraftItem struct {
	Kind      string   `json:"kind"`               // edit | create | delete
	Resource  string   `json:"resource,omitempty"` // the draft resource ("" == vm); a commit review names an unmanaged kind by its kind
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	Changes   []Change `json:"changes"`
	YAML      string   `json:"yaml,omitempty"` // raw/edited manifest for the collapsed view
	// BaseYAML is the manifest before an edit, so the review can show the two
	// as a text diff; empty for a create, a delete, or a field-level VM edit.
	BaseYAML string `json:"baseYAML,omitempty"`
	// Edit is a field-level VM edit as staged. Staging replaces the entry, so
	// an editor that changes one field sends this plus its own change.
	Edit *VMEdit `json:"edit,omitempty"`
}

// DraftView is the whole draft changeset as semantic items. Warning is DERIVED
// each render (prune risk plus capture caveats), never stored: a stored warning
// outlives the state it describes.
type DraftView struct {
	Base    string      `json:"base"`
	Branch  string      `json:"branch"`
	Count   int         `json:"count"`
	Items   []DraftItem `json:"items"`
	Warning string      `json:"warning,omitempty"`
	// Prune lists the objects the next merged change lets ArgoCD delete (live,
	// not declared, and not spoken for by the draft itself) that the caller
	// may be told of; PruneHidden counts the rest of the project's. The review
	// asks for an explicit yes before proposing when either is non-zero.
	Prune       []ObjectRef `json:"prune,omitempty"`
	PruneHidden int         `json:"pruneHidden,omitempty"`
	// What an untitled, unannotated propose pushes, so the form can show it and
	// let the user accept or edit it instead of guessing.
	DefaultTitle string `json:"defaultTitle,omitempty"`
	DefaultBody  string `json:"defaultBody,omitempty"`
	// CompareURL is set while Branch holds what dotvirt pushed with no pull
	// request on it: where the user opens one.
	CompareURL string `json:"compareURL,omitempty"`
}

// DraftsView is every draft of the caller's that the per-project draft route
// would answer, holding an entry or carrying a warning, and every one whose
// render failed.
type DraftsView struct {
	Drafts []ProjectDraft `json:"drafts"`
	Failed []ProjectError `json:"failed"`
}

// ProjectDraft is one project's draft.
type ProjectDraft struct {
	Project string    `json:"project"`
	Draft   DraftView `json:"draft"`
}

// ProjectError is why one project's draft could not be read, worded for the
// caller.
type ProjectError struct {
	Project string `json:"project"`
	Error   string `json:"error"`
}

// StagePreview is what a create form would stage, rendered by the staging
// path itself but never recorded: the files its pull request would carry.
// Answered by a create route called with ?dryRun=true.
type StagePreview struct {
	// Project names the repo the change lands in: the tenant project owning
	// the object, or the platform project for a cluster-scoped one.
	Project string        `json:"project"`
	Files   []PreviewFile `json:"files"`
}

// What attaching a repo to a project does on the forge.
const (
	RepoCreate = "create" // makes an empty repo
	RepoReuse  = "reuse"  // takes the repo already there, whose contents deploy
	RepoRehome = "rehome" // re-points the project at the same repo on this forge
)

// RepoPlan is what attaching or recovering a project's repo would do, answered
// by the adopt route called with ?dryRun=true.
type RepoPlan struct {
	Action string `json:"action"` // create | reuse | rehome
	Repo   string `json:"repo"`   // the repo the project ends on
	// From is the repo the project names today; empty for one that names none.
	From string `json:"from,omitempty"`
}

// PreviewFile is one file a staged create writes. Kind is "edit" when git
// already declares the object: staging replaces that file instead.
type PreviewFile struct {
	Kind string `json:"kind"` // create | edit
	Path string `json:"path"`
	YAML string `json:"yaml"`
}

// ProposeResult is returned after proposing the draft as a PR.
type ProposeResult struct {
	Branch     string `json:"branch"`
	PRURL      string `json:"prURL,omitempty"`
	PRNumber   int    `json:"prNumber,omitempty"`
	CompareURL string `json:"compareURL,omitempty"`
	Existing   bool   `json:"existing,omitempty"`
	// Warning is what the propose decided on the user's behalf and they
	// should read.
	Warning string `json:"warning,omitempty"`
}

// ReleaseResult is POST /api/projects/{project}/release: namespaces released
// imperatively (label residue nothing in git described) and namespaces staged
// as platform-repo rewrites (declared tenancy - the PR is the release).
type ReleaseResult struct {
	Released []string   `json:"released,omitempty"`
	Staged   []string   `json:"staged,omitempty"`
	Draft    *DraftView `json:"draft,omitempty"`
}

// Proposal is an open pull request backing a project's draft - the staged->PR->
// synced lifecycle's middle state, surfaced as a Recent Tasks row.
type Proposal struct {
	Project  string `json:"project"`
	PRNumber int    `json:"prNumber"`
	PRURL    string `json:"prURL"`
	Title    string `json:"title,omitempty"`
	// Branch is the head branch; By the proposing user, from the branch name
	// (else the forge poster); Revert marks an undo PR, Seed the starter
	// template library, which no user proposed. Mine is set per reader: the
	// lane is project-wide, ownership is the caller's.
	Branch string `json:"branch,omitempty"`
	By     string `json:"by,omitempty"`
	Revert bool   `json:"revert,omitempty"`
	Seed   bool   `json:"seed,omitempty"`
	Mine   bool   `json:"mine,omitempty"`
	// Head is the head branch's commit as dotvirt's mirror holds it: the
	// version a review renders (ProposalDetail), so a review cache keys on
	// it. Not the forge's head, which can lead the mirror until its fetch.
	// Empty while the mirror lacks the branch or is not open yet.
	Head string `json:"head,omitempty"`
	// ForgeHead is the forge's head commit, which Head lags until the mirror
	// fetches. Server-side only.
	ForgeHead string `json:"-"`
	// Review state, read best-effort from the forge each refresh; zero values
	// mean unknown (an unreadable protection rule must not render as "none").
	Approvals         int    `json:"approvals,omitempty"`
	RequiredApprovals int    `json:"requiredApprovals,omitempty"`
	Checks            string `json:"checks,omitempty"` // success | pending | failure | error
}

// ProposalDetail is one open PR under review: what merging it would change,
// as the semantic items a staged draft renders. Proposal carries identity
// only; the lane row holds the review state.
type ProposalDetail struct {
	Proposal Proposal    `json:"proposal"`
	Items    []DraftItem `json:"items"`
}

// TaskEntry is one Recent Tasks row: an imperative runtime op dotvirt performed
// as the caller ("op"), or a PR merged into a project's base branch ("merge").
// Server-derived so every browser sees every admin's acts with real attribution;
// ops live in memory only (the durable audit trail is the cluster's audit log -
// ops run under the caller's own token), merges re-derive from the forge.
type TaskEntry struct {
	Kind      string `json:"kind"` // "op" | "merge"
	Verb      string `json:"verb"`
	Namespace string `json:"namespace,omitempty"` // empty for node-scoped ops
	Name      string `json:"name,omitempty"`      // VM, desktop, pool or node name
	// Desktop marks an op on a desktop, Pool one on a pool; any other op in a
	// namespace acts on a VM.
	Desktop  bool   `json:"desktop,omitempty"`
	Pool     bool   `json:"pool,omitempty"`
	Project  string `json:"project,omitempty"`
	PRNumber int    `json:"prNumber,omitempty"`
	PRURL    string `json:"prURL,omitempty"`
	Title    string `json:"title,omitempty"`
	By       string `json:"by,omitempty"`
	OK       bool   `json:"ok"`
	At       string `json:"at"` // RFC3339
	// Applied says, for a merge, whether Argo runs it: the revision it last
	// synced holds the merge commit. Absent while unknown. The revision itself
	// is never sent: it moves with merges this caller may not see.
	Applied *bool `json:"applied,omitempty"`
}

// Permissions is the caller's effective capability set in one namespace - the
// Permissions tab. Curated to what the UI does under the user's token; config/
// power/delete are PR-gated (the forge decides), so they aren't rows here.
type Permissions struct {
	Namespace    string       `json:"namespace"`
	Capabilities []Capability `json:"capabilities"`
	Incomplete   bool         `json:"incomplete,omitempty"` // the rules review couldn't enumerate everything
}

// Capability is one Permissions row: a UI action and whether the caller's token
// may perform it, with the RBAC behind it for the tooltip.
type Capability struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Allowed bool   `json:"allowed"`
	Detail  string `json:"detail,omitempty"`
}

// Commit is one entry in a project's git history, shown in the Changes pane.
// A forge merge is named by the pull request it merged: Title, PRNumber and
// PRURL come from the merge subject, so the row reads as what the user proposed.
type Commit struct {
	Hash      string `json:"hash"`
	ShortHash string `json:"shortHash"`
	Message   string `json:"message"` // the subject as committed
	Title     string `json:"title"`   // the merged PR's title, else Message
	Author    string `json:"author"`
	When      string `json:"when"`               // RFC3339
	Merge     bool   `json:"merge,omitempty"`    // a merge commit; reverts against the base branch side
	PRNumber  int    `json:"prNumber,omitempty"` // the merged PR, when the subject names one
	PRURL     string `json:"prURL,omitempty"`
	// Withheld: the caller may not read the whole repo, so Message, Title and
	// the PR are left out. A merge's subject speaks for every file it
	// changed, which may name objects the caller cannot read.
	Withheld bool `json:"withheld,omitempty"`
}

// CommitDetail is one past change under review: the commit and what it did, as
// the semantic items a staged draft renders. RevertWarning names the files a
// revert would restore past later commits; Reverted says the base branch already
// carries every touched file's pre-commit content, so a revert would be empty.
type CommitDetail struct {
	Commit        Commit      `json:"commit"`
	Items         []DraftItem `json:"items"`
	RevertWarning string      `json:"revertWarning,omitempty"`
	Reverted      bool        `json:"reverted,omitempty"`
}

// ObjectChange is one declared object's own change in one commit of its
// history, against the commit's first parent. It carries the object's own
// document alone, so whoever may read the object reads it, whatever else the
// commit or the file changed.
type ObjectChange struct {
	// Item is the change, its document before and after; absent when the
	// commit left the document as it was.
	Item *DraftItem `json:"item,omitempty"`
	// From and To are the files holding the document before and after, set
	// when the commit moved it from one file to another.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}
