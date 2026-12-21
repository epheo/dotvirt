package model

// Desktops is GET /api/desktops: the desktops' live state in the caller's
// project namespaces, each kind where the caller may list it, and beside a
// class, a pool and a desktop made one by one what git declares of it.
type Desktops struct {
	// Synced is false until every served kind's first list landed, while an
	// empty list means unknown rather than none.
	Synced bool `json:"synced"`
	// Stale are the kinds read, by resource, whose watch is down: their rows
	// are the last known state. An act waits on the kinds it reads alone.
	Stale []string `json:"stale,omitempty"`
	// Classes are shown to a caller who may list them cluster-wide.
	Classes []DesktopClass `json:"classes"`
	Pools   []DesktopPool  `json:"pools"`
	// Desktops are the ones no pool made, and those whose pool the caller is
	// not shown.
	Desktops []Desktop      `json:"desktops"`
	Claims   []DesktopClaim `json:"claims"`
	// InGit are the pools and desktops made one by one that a repo declares
	// and the cluster does not run, where the caller may list their kind.
	InGit []DesktopInGit `json:"inGit"`
	// Unlisted are, for a caller who may list some kind, the kinds it may
	// not list in each namespace of the request, and the classes when it may
	// not list them cluster-wide: its own rights, never what exists. A pool's
	// count beside no desktop then reads as desktops it may not see, not
	// none.
	Unlisted []DesktopKind `json:"unlisted"`
}

// DesktopInGit is a pool, or a desktop made one by one, its project's repo
// declares that does not run: Argo CD has not applied it yet, or could not.
// Sync, Health and SyncError are its own Argo CD drift.
type DesktopInGit struct {
	Resource   string     `json:"resource"` // vdipools | vdiinstances
	Namespace  string     `json:"namespace"`
	Name       string     `json:"name"`
	SourceFile string     `json:"sourceFile"`
	Sync       SyncStatus `json:"sync,omitempty"`
	Health     string     `json:"health,omitempty"`
	SyncError  string     `json:"syncError,omitempty"`
	// SyncStalled: Argo CD's last sync failed on the revision declaring it,
	// which automated sync never tries again: a new merge, or a resync of
	// it, applies it.
	SyncStalled bool `json:"syncStalled,omitempty"`
}

// DesktopKind is one kind in one namespace, "" for the classes.
type DesktopKind struct {
	Namespace string `json:"namespace"`
	Resource  string `json:"resource"` // vdiclasses | vdipools | vdiinstances | vdiclaims
}

// DesktopClass is a kind of desktop an admin offers.
type DesktopClass struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// IdleTimeout is a Go duration, empty when unset.
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// Size is what each desktop of the class asks of a node, nil when it
	// sets no resources.
	Size *DesktopSize `json:"size,omitempty"`
	// Pod is what one running desktop's whole pod asks, as a quota and the
	// scheduler count it: Size, DeskuBe's own containers beside it, and its
	// runtime's overhead.
	Pod DesktopSize `json:"pod"`
	// Runtime is the RuntimeClass it names, and Browser whether doors play
	// it, which Pod is made of.
	Runtime string `json:"-"`
	Browser bool   `json:"-"`
	// SourceFile is the file declaring it in the platform repo, told to a
	// caller who may create classes. The class's own Argo CD drift goes to
	// whoever reads the class, its apply error to that author alone.
	SourceFile string     `json:"sourceFile,omitempty"`
	Sync       SyncStatus `json:"sync,omitempty"`
	Health     string     `json:"health,omitempty"`
	SyncError  string     `json:"syncError,omitempty"`
}

// DesktopPool is a set of desktops of one class that people claim.
type DesktopPool struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Class     string `json:"class"`
	Seats     int32  `json:"seats"`
	// KeepWarm is how many running desktops the pool keeps ahead of claims.
	KeepWarm   int32             `json:"keepWarm"`
	Assignment DesktopAssignment `json:"assignment"`
	Closed     bool              `json:"closed,omitempty"`
	// Subjects may claim a desktop of the pool.
	Subjects []DesktopSubject `json:"subjects,omitempty"`
	// IdleTimeout and ReleaseAfter are Go durations ("30m0s"), empty when
	// unset. An unset IdleTimeout leaves the class's; "0s" is a setting.
	IdleTimeout  string             `json:"idleTimeout,omitempty"`
	ReleaseAfter string             `json:"releaseAfter,omitempty"`
	Counts       DesktopPoolCounts  `json:"counts"`
	Conditions   []DesktopCondition `json:"conditions,omitempty"`
	// Desktops are the ones the pool made, where the caller may list them.
	Desktops []Desktop `json:"desktops"`
	// SourceFile is the file declaring the pool in its project's repo, empty
	// when git does not; Sync, Health and SyncError are its own Argo CD drift.
	SourceFile string     `json:"sourceFile,omitempty"`
	Sync       SyncStatus `json:"sync,omitempty"`
	Health     string     `json:"health,omitempty"`
	SyncError  string     `json:"syncError,omitempty"`
}

// DesktopAssignment says how long a person keeps a desktop of a pool.
type DesktopAssignment string

const (
	DesktopPersonal DesktopAssignment = "Personal" // the desktop and its home stay the person's
	DesktopShared   DesktopAssignment = "Shared"   // any free one, deleted with its home when the person leaves
)

// MaxPoolName is the longest pool name DeskuBe takes: its desktops' names
// start with it.
const MaxPoolName = 40

// DesktopSubject is one User or Group a pool lets claim.
type DesktopSubject struct {
	Kind string `json:"kind"` // User | Group
	Name string `json:"name"`
}

// DesktopPoolCounts is how the pool's seats stand. Held, Warm and Free add
// up to the seats, less the desktops being deleted, unless the seats were
// lowered below what is held.
type DesktopPoolCounts struct {
	Held      int32 `json:"held"`
	InSession int32 `json:"inSession"`
	Ready     int32 `json:"ready"`
	Stopped   int32 `json:"stopped"`
	Warm      int32 `json:"warm"`
	Free      int32 `json:"free"`
	Waiting   int32 `json:"waiting"`
}

// Desktop is one streamed desktop.
type Desktop struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// UID tells this desktop from a later one under its name: a restart
	// names it.
	UID   string `json:"uid"`
	Class string `json:"class,omitempty"`
	// Image is the desktop's own, empty when its class's applies.
	Image   string `json:"image,omitempty"`
	Owner   string `json:"owner,omitempty"`
	Running bool   `json:"running"`
	Phase   string `json:"phase,omitempty"` // Provisioning | Starting | Ready | Stopping | Stopped | Failed
	Address string `json:"address,omitempty"`
	Session string `json:"session,omitempty"` // free | busy
	// Restarting: a restart was asked for that DeskuBe has not rolled out
	// yet, its status.restart not the request's value.
	Restarting bool `json:"restarting,omitempty"`
	// IdleStopped is when DeskuBe stopped a desktop made one by one on top of
	// what git declares: by its idle stop, or by its owner's claim stopping
	// it. With no claim holding it, it stays stopped until its owner's claim
	// starts it, or git turns it off.
	IdleStopped string `json:"idleStopped,omitempty"`
	// Pool is the pool controlling it, empty for one made one by one, and
	// for a pool's desktop its pool let go of.
	Pool string `json:"pool,omitempty"`
	// Pooled: a pool holds it or did, by owner reference or by a label only
	// a pool sets. DeskuBe makes it, so no repo declares it.
	Pooled bool `json:"pooled,omitempty"`
	// Claim is the Bound claim holding it, where the caller may list claims.
	Claim string `json:"claim,omitempty"`
	// ClaimUID is the UID of the claim its pool holds it for, which an act
	// on that claim checks. Never sent: only a caller who may list the claims
	// reads one.
	ClaimUID   string             `json:"-"`
	Conditions []DesktopCondition `json:"conditions,omitempty"`
	// IdleTimeout is its own, a Go duration; empty leaves its class's.
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// Size is its own resources, which replace its class's whole; nil when
	// it sets none.
	Size *DesktopSize `json:"size,omitempty"`
	// GPU is the extended resources its pod requests, GPUs or shares of
	// one, by name: DeskuBe's status.gpu, its own or its class's.
	GPU map[string]int64 `json:"gpu,omitempty"`
	// SessionSince is when DeskuBe first read its session busy, up to one
	// probe late; empty while none runs.
	SessionSince string `json:"sessionSince,omitempty"`
	// LastActive is when a session was last seen, or when it got Ready.
	// Empty while a session runs: DeskuBe rewrites it every probe then, and
	// each rewrite would move every reader's frame.
	LastActive string `json:"lastActive,omitempty"`
	// NoSessionYet: Ready, and no session seen since it got so. Its
	// LastActive is then unset, or still the time it got Ready, which is no
	// use of it.
	NoSessionYet bool `json:"noSessionYet,omitempty"`
	// Stream is what Sunshine logged of the session's stream, nil while
	// none runs.
	Stream *DesktopStream `json:"stream,omitempty"`
	// UnmetNeeds are the fields its image needs true that its pod lacks.
	UnmetNeeds []string `json:"unmetNeeds,omitempty"`
	// Links are where a browser opens it, one per door serving its namespace
	// (<publicURL>/desktops/<namespace>/<name>), as DeskuBe's status.links
	// holds them: http and https URLs alone, sorted, each once.
	Links []string `json:"links,omitempty"`
	// SourceFile, Sync, Health and SyncError read as a pool's, on a desktop
	// made one by one only.
	SourceFile string     `json:"sourceFile,omitempty"`
	Sync       SyncStatus `json:"sync,omitempty"`
	Health     string     `json:"health,omitempty"`
	SyncError  string     `json:"syncError,omitempty"`
	// Sandboxes and Placement are its own spec.nestedSandboxes, and its
	// spec.placement as canonical JSON ("" when unset): what DeskuBe's class
	// policy weighs a write of it against. Never sent.
	Sandboxes bool   `json:"-"`
	Placement string `json:"-"`
}

// DesktopClaim is a person's claim on a desktop: through a pool, or on one
// desktop by name.
type DesktopClaim struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// UID tells this claim from a later one under its name: an act on it
	// names it.
	UID  string `json:"uid"`
	User string `json:"user"`
	// Pool is empty on a claim that names its desktop.
	Pool string `json:"pool,omitempty"`
	// Desktop is the one the claim holds, or names.
	Desktop  string `json:"desktop,omitempty"`
	Running  bool   `json:"running"`
	Phase    string `json:"phase,omitempty"` // Waiting | Bound | Refused
	Position int32  `json:"position,omitempty"`
	Message  string `json:"message,omitempty"`
	// Reason is DeskuBe's word for why it waits: QuotaExceeded where the
	// namespace's quota has no room for its desktop.
	Reason string `json:"reason,omitempty"`
	// LastUsed is when the claim got its desktop, or was last started or
	// stopped: where a pool's release counts from.
	LastUsed string `json:"lastUsed,omitempty"`
	// Created is when the claim was made: a waiting one waits since.
	Created string `json:"created,omitempty"`
	// ReleaseAt is when its pool deletes the claim, its desktop and its
	// home; empty while nothing would.
	ReleaseAt string `json:"releaseAt,omitempty"`
}

// DesktopSize is what a desktop's pod asks of a node: each resource's
// request, else its limit.
type DesktopSize struct {
	CPU    float64 `json:"cpu,omitempty"`    // cores
	Memory int64   `json:"memory,omitempty"` // bytes
	// GPU is the extended resources, by name (nvidia.com/gpu).
	GPU map[string]int64 `json:"gpu,omitempty"`
}

// DesktopStream is what Sunshine logged of a session's stream: numbers and a
// known encoder name, never the log's text. Neither the client's kind nor
// the frame rate delivered: Sunshine logs neither.
type DesktopStream struct {
	// Encoder is libx264 or h264_nvenc for two, or other.
	Encoder string `json:"encoder,omitempty"`
	// GPU: the encoder runs on a GPU.
	GPU     bool  `json:"gpu"`
	Bitrate int64 `json:"bitrate,omitempty"` // bits per second
	Width   int32 `json:"width,omitempty"`
	Height  int32 `json:"height,omitempty"`
	// FPS is the rate the client asked for, absent where the capture does
	// not log it.
	FPS int32 `json:"fps,omitempty"`
}

// DesktopUsage is GET /api/desktops/{namespace}/{name}/usage: the desktop's
// pod and what it uses now, each read as the caller, the pod from the
// cluster and the rest from cluster monitoring.
type DesktopUsage struct {
	Updated int64 `json:"updated"`
	// Pod is nil when none runs, or the caller may not list pods there
	// (PodsUnlisted).
	Pod          *DesktopPod `json:"pod,omitempty"`
	PodsUnlisted bool        `json:"podsUnlisted,omitempty"`
	// CPU is cores and Memory bytes its desktop container uses now, Total
	// that container's limit, else its request, 0 for neither; Home is the
	// home volume's bytes used of its capacity. Each is nil without a sample.
	CPU         *UsageMetric  `json:"cpu,omitempty"`
	Memory      *UsageMetric  `json:"memory,omitempty"`
	Home        *UsageMetric  `json:"home,omitempty"`
	Unavailable MetricsReason `json:"unavailable,omitempty"`
}

// DesktopPod is the pod a desktop runs in. Requests and Limits are its
// desktop container's alone: the web bridge beside it asks a share of its
// own, which is no size of the desktop's.
type DesktopPod struct {
	Node     string      `json:"node,omitempty"`
	Started  string      `json:"started,omitempty"`
	Restarts int32       `json:"restarts"`
	Requests DesktopSize `json:"requests"`
	Limits   DesktopSize `json:"limits"`
}

// DesktopHomes is GET /api/desktoppools/{namespace}/{name}/homes: the home
// volume of each desktop of the pool, by desktop name, bytes used of its
// capacity, from cluster monitoring read as the caller. A desktop without a
// sample is absent.
type DesktopHomes struct {
	Updated     int64                  `json:"updated"`
	Homes       map[string]UsageMetric `json:"homes"`
	Unavailable MetricsReason          `json:"unavailable,omitempty"`
}

// DesktopCondition is one status condition, as its controller wrote it.
type DesktopCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// DesktopRemoval is GET /api/objects/{resource}/{namespace}/{name}/removal
// of a pool, a desktop made one by one or a class: what deleting it takes
// once its pull request merges, for its confirm, to whoever may delete it.
// Each fact goes to a caller who may list what it reads, git's as the object
// routes read it.
type DesktopRemoval struct {
	SourceFile string `json:"sourceFile,omitempty"`
	// Owner is the desktop's, whose files its home holds.
	Owner string `json:"owner,omitempty"`
	// Counted: the pool runs and its count is the latest, Held being how
	// many of its seats a claim holds now. Closed is git's spec.closed.
	Counted bool  `json:"counted,omitempty"`
	Held    int32 `json:"held,omitempty"`
	Closed  bool  `json:"closed,omitempty"`
	// Desktops naming the class hold it Terminating until they go, a pool's
	// among them; Pools naming it do not, and wait for it once it is gone.
	// Known: both are the latest. Unlisted: the caller may not list
	// desktops or pools everywhere, so others may name it too.
	Known    bool         `json:"known,omitempty"`
	Desktops []DesktopUse `json:"desktops,omitempty"`
	Pools    []DesktopUse `json:"pools,omitempty"`
	Unlisted bool         `json:"unlisted,omitempty"`
}

// DesktopUse is a desktop or a pool naming a class; Pool is the pool that
// made a desktop.
type DesktopUse struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Pool      string `json:"pool,omitempty"`
}

// DesktopPoolCreate is POST /api/desktoppools: a pool new to its project's
// repo, and, read back from git, its edit form. The staging gate refuses
// what DeskuBe would of it, as sent.
type DesktopPoolCreate struct {
	Namespace  string            `json:"namespace"`
	Name       string            `json:"name"`
	Class      string            `json:"class"`
	Seats      int32             `json:"seats"`
	Warm       int32             `json:"warm,omitempty"`
	Assignment DesktopAssignment `json:"assignment,omitempty"`
	// ReleaseAfter and IdleTimeout are durations as DeskuBe parses them
	// (30m, 720h); empty leaves them unset.
	ReleaseAfter string           `json:"releaseAfter,omitempty"`
	IdleTimeout  string           `json:"idleTimeout,omitempty"`
	Subjects     []DesktopSubject `json:"subjects,omitempty"`
	// Closed gives no seat to a claim holding none: how a pool is drained.
	Closed bool `json:"closed,omitempty"`
}

// DesktopCreate is POST /api/desktops: a desktop made one by one, of a class,
// an image, or both, and, read back from git, its edit form. Owner, once
// set, is the desktop's for good.
type DesktopCreate struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Owner     string `json:"owner,omitempty"`
	Class     string `json:"class,omitempty"`
	Image     string `json:"image,omitempty"`
	Running   bool   `json:"running"`
}

// DesktopClassCreate is POST /api/desktopclasses: a class new to the
// platform repo, and, read back from git, its edit form.
type DesktopClassCreate struct {
	Name        string `json:"name"`
	Image       string `json:"image"`
	IdleTimeout string `json:"idleTimeout,omitempty"`
	// NestedSandboxes lets programs in its desktops build sandboxes of their
	// own, each desktop in a user namespace of its own (DeskuBe's
	// spec.nestedSandboxes).
	NestedSandboxes bool `json:"nestedSandboxes,omitempty"`
	// Resources is its desktops' spec.resources, written as the class is
	// made: no form edits it, so an edit leaves git's.
	Resources *DesktopResources `json:"resources,omitempty"`
}

// DesktopResources is a desktop container's requests and limits, each a
// quantity by resource name, as Kubernetes writes them ("2", "4Gi").
type DesktopResources struct {
	Requests map[string]string `json:"requests,omitempty"`
	Limits   map[string]string `json:"limits,omitempty"`
}

const (
	// FirstDesktopClassName, its idle timeout, size and nested sandboxes are
	// the class a form offers in one click where none exists: DeskuBe's own,
	// as its README's Classes section and config/samples/vdi_v1alpha1_vdiclass.yaml
	// declare it. Its nested sandboxes are what its image's Chromium needs,
	// as DeskuBe and the deskube-images README say.
	FirstDesktopClassName            = "desktop"
	FirstDesktopClassIdle            = "1h"
	FirstDesktopClassNestedSandboxes = true
	FirstDesktopClassCPU             = "2"
	FirstDesktopClassMemory          = "4Gi"
	// No CPU limit: DeskuBe requests CPU rather than caps it, as a throttled
	// desktop stutters.
	FirstDesktopClassMemoryLimit = "4Gi"
)

// FirstDesktopClassImage is DeskuBe's default desktop image, the one place
// dotvirt names it, pinned by digest. From DeskuBe 0.2.0 on it follows the
// "Desktop images tested with this release" of DeskuBe's release notes.
const FirstDesktopClassImage = "ghcr.io/epheo/deskube-desktop:sha-68b8792@sha256:0c04f573e565ddf9bbd39caee8d55f1f428dacc0b4659a1419d1bed4326df644"
