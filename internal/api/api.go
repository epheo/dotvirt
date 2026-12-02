// Package api wires dotvirt's JSON API. The frontend is a separate service
// (SvelteKit), so this serves /api only and applies CORS for the UI origin.
// Every request is identity-scoped: the auth middleware injects the caller's
// Identity, and handlers resolve the caller's projects (and the repo behind each)
// with the caller's own token, so cluster RBAC + per-project repos are the sole
// isolation boundary.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/epheo/dotvirt/internal/argo"
	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/branding"
	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/clusterstate"
	"github.com/epheo/dotvirt/internal/config"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/drs"
	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/metrics"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/modules"
	"github.com/epheo/dotvirt/internal/netstate"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/internal/publish"
	"github.com/epheo/dotvirt/internal/replication"
	"github.com/epheo/dotvirt/internal/routes"
	"github.com/epheo/dotvirt/internal/tasks"
	"github.com/epheo/dotvirt/internal/ttlcache"
	"github.com/epheo/dotvirt/pkg/forge"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// Reader serves the read-only views of a project's git and forge state that
// need no draft: history, proposals, manifests, templates, declared files,
// drift. Implemented by changeset.Reader, which the coordinator embeds, so
// one value serves this and Draft. Request/result DTOs live in model so the
// implementation needn't depend on this package.
type Reader interface {
	// Read-only git views: the coordinator owns branch names and source-file
	// matching, so the transport never reads the repo tree itself. whole, on
	// Manifest and ObjectSpec, is readsWholeRepo's verdict: the file to that
	// caller, else the object's own document of it; on the narrowed
	// histories, every commit touching the file or directory to that caller,
	// else those changing a document of what the caller reads.
	Manifest(proj project.ProjectInfo, namespace, name string, whole bool) (path string, content []byte, err error)
	History(proj project.ProjectInfo, limit int) ([]model.Commit, error)
	NamespaceHistory(proj project.ProjectInfo, namespace string, limit int, whole bool) ([]model.Commit, error)
	// ObjectHistory lists the merged changes to one object's manifest; empty
	// when git does not declare it as one of kinds. kinds are those of its
	// resource the caller may list where it lives (readKinds), here as for
	// ObjectChange and ObjectSpec: one of any other kind reads as undeclared.
	ObjectHistory(proj project.ProjectInfo, kinds []model.Kind, namespace, name string, limit int, whole bool) ([]model.Commit, error)
	// ObjectChange is that object's own document before and after one commit
	// of base.
	ObjectChange(proj project.ProjectInfo, kinds []model.Kind, namespace, name, hash string) (model.ObjectChange, error)
	Commit(proj project.ProjectInfo, hash string) (model.CommitDetail, error)
	Proposal(proj project.ProjectInfo, number int) (model.ProposalDetail, error)
	// OwnProposal reviews id's own open PR (a lane row) for a caller who may
	// read nothing else of the repo: git.ErrForeignCommit once anyone else's
	// commit is on its branch.
	OwnProposal(id auth.Identity, proj project.ProjectInfo, row model.Proposal) (model.ProposalDetail, error)
	// OpenProposals is project-wide (the lane is shared by every reader of the
	// repo); OwnsProposal marks the caller's own rows without the forge.
	// ProposedBranch is id's draft branch: the one PR owning opens to a caller
	// who may not read the repo. A revert is not, as opening one takes read.
	OpenProposals(proj project.ProjectInfo) ([]model.Proposal, error)
	OwnsProposal(id auth.Identity, proj project.ProjectInfo, branch string) bool
	ProposedBranch(id auth.Identity, proj project.ProjectInfo) string
	// RecentlyMerged lists PRs merged into proj's base branch since 'since' - the
	// task feed's poll backstop behind the forge webhook (and its restart reseed).
	RecentlyMerged(proj project.ProjectInfo, since time.Time) ([]tasks.Merge, error)
	Templates(proj project.ProjectInfo) []model.Template
	// DeclaredFiles maps every object proj's base branch declares to its file.
	DeclaredFiles(proj project.ProjectInfo) (map[model.ObjectRef]string, error)
	// DeclaredKinds lists every kind proj's base branch declares, and where.
	DeclaredKinds(proj project.ProjectInfo) ([]changeset.DeclaredKind, error)
	// ObjectSpec reads a declared object back as the spec its create form accepts.
	ObjectSpec(proj project.ProjectInfo, resource string, kinds []model.Kind, namespace, name string, whole bool) (model.ObjectSpec, error)
	DRSState(proj project.ProjectInfo) (model.DRSGitState, error)
	VMDrift(proj project.ProjectInfo, namespace, name string) (model.DriftResult, error)
}

// Draft is the per-(user,project) staging area for pending changes, proposed
// as one PR to the project's repo. Implemented by the changeset coordinator. Each
// method takes the caller's Identity and the resolved target project.
type Draft interface {
	StageEdit(id auth.Identity, proj project.ProjectInfo, namespace, name string, req model.EditRequest) (model.DraftView, error)
	PreviewEdit(id auth.Identity, proj project.ProjectInfo, namespace, name string, edit model.VMEdit) ([]model.Change, error)
	StageCreateVM(id auth.Identity, proj project.ProjectInfo, spec json.RawMessage) (model.DraftView, error)
	// StageCreate renders one network-family object from its form spec; the
	// route resolved proj from the object's scope, resource picks the form.
	StageCreate(id auth.Identity, proj project.ProjectInfo, resource draft.Resource, spec json.RawMessage) (model.DraftView, error)
	// The tenancy stagers take the caller-token namespace capture: a namespace
	// that already exists keeps what it carries.
	StageCreateNamespace(id auth.Identity, commitProj, joinProj project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces) (model.DraftView, error)
	StageCreateProject(id auth.Identity, commitProj project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces, exists changeset.ProjectExists) (model.DraftView, error)
	StageDeployFromTemplate(id auth.Identity, targetProj, libraryProj project.ProjectInfo, req model.DeployTemplateRequest) (model.DraftView, error)
	// Each Preview* renders exactly what its Stage* twin would stage, through
	// the same gate under the caller's identity, and stages nothing: a create
	// route's ?dryRun=true, the form's Show YAML.
	PreviewCreateVM(id auth.Identity, proj project.ProjectInfo, spec json.RawMessage) (model.StagePreview, error)
	PreviewCreate(id auth.Identity, proj project.ProjectInfo, resource draft.Resource, spec json.RawMessage) (model.StagePreview, error)
	PreviewCreateNamespace(id auth.Identity, commitProj, joinProj project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces) (model.StagePreview, error)
	PreviewCreateProject(id auth.Identity, commitProj project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces, exists changeset.ProjectExists) (model.StagePreview, error)
	PreviewDeployFromTemplate(id auth.Identity, targetProj, libraryProj project.ProjectInfo, req model.DeployTemplateRequest) (model.StagePreview, error)
	StageSaveTemplate(id auth.Identity, commitProj, sourceProj project.ProjectInfo, req model.SaveTemplateRequest) (model.DraftView, error)
	StageUpdateTemplate(id auth.Identity, commitProj project.ProjectInfo, req model.UpdateTemplateRequest) (model.DraftView, error)
	StageEnableDRS(id auth.Identity, proj project.ProjectInfo, spec json.RawMessage) (model.DraftView, error)
	StageDisableDRS(id auth.Identity, proj project.ProjectInfo) (model.DraftView, error)
	DRSDraft(id auth.Identity, proj project.ProjectInfo) (model.DRSDraftState, error)
	// StageDelete removes a declared object (a VM when resource is empty).
	StageDelete(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string) (model.DraftView, error)
	// StageUpdateManifest replaces a declared object's manifest verbatim.
	StageUpdateManifest(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string, req model.UpdateManifestRequest) (model.DraftView, error)
	// StageObjectForm stages a desktop kind's edit form laid over its
	// declared manifest, which keeps what the form does not render.
	StageObjectForm(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string, spec json.RawMessage, baseBlob string) (model.DraftView, error)
	// StageDesktopRunning stages a declared desktop's spec.running: its power
	// through a pull request.
	StageDesktopRunning(id auth.Identity, proj project.ProjectInfo, namespace, name string, running bool) (model.DraftView, error)
	// StagePoolClosed stages a declared pool's spec.closed: its drain.
	StagePoolClosed(id auth.Identity, proj project.ProjectInfo, namespace, name string, closed bool) (model.DraftView, error)
	Unstage(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string) error
	Get(id auth.Identity, proj project.ProjectInfo) (model.DraftView, error)
	// Drafts renders id's draft of each of projs, in order, that holds an
	// entry or carries a warning; a failed render is its project's Err.
	Drafts(id auth.Identity, projs []project.ProjectInfo) ([]changeset.DraftResult, error)
	// SettlePushed takes the forge's word on a pull request from branch of
	// repo at head: a PR on what dotvirt pushed with no PR recorded carries
	// that draft, open or merged.
	SettlePushed(repo, branch string, number int, head string, merged bool) error
	// Holds reports whether id's draft of proj holds an entry, without
	// rendering it.
	Holds(id auth.Identity, proj project.ProjectInfo) (bool, error)
	Discard(id auth.Identity, proj project.ProjectInfo) error
	Propose(id auth.Identity, proj project.ProjectInfo, req model.ProposeRequest) (model.ProposeResult, error)
	Adopt(id auth.Identity, proj project.ProjectInfo, namespace, name string) (model.DraftView, error)
	// AdoptObjects stages what the caller captured from the cluster, a namespace
	// or the cluster scope; the capture runs under the caller's own token, so the
	// coordinator stays cluster-free.
	AdoptObjects(id auth.Identity, proj project.ProjectInfo, where string, objs []model.Adoptable) (model.DraftView, error)
	// AdoptObject makes git match one running object: create, or edit when it drifted.
	AdoptObject(id auth.Identity, proj project.ProjectInfo, obj model.Adoptable) (model.DraftView, error)
	AdoptProject(id auth.Identity, commitProj, target project.ProjectInfo, owners []string, live changeset.LiveNamespaces) (model.DraftView, error)
	ReleaseDeclared(id auth.Identity, commitProj, target project.ProjectInfo) (staged, residue []string, err error)
	// StageSyncAccess stages target's grants to its Argo sync account into the
	// platform draft: the PR a project made before sync impersonation needs.
	StageSyncAccess(id auth.Identity, commitProj, target project.ProjectInfo) (model.DraftView, error)
	// StagePublishing stages what target's publishing lacks into the
	// platform draft.
	StagePublishing(id auth.Identity, commitProj, target project.ProjectInfo, pt changeset.PublishTarget) (model.DraftView, error)
	// StagePublishNamespace stages target's publish namespace into the
	// platform draft, for a project the cluster holds none for.
	StagePublishNamespace(id auth.Identity, commitProj, target project.ProjectInfo, pt changeset.PublishTarget, live changeset.LiveNamespaces) (model.DraftView, error)
	// StageDesktops stages what turning desktops on in target's namespace ns
	// lacks into the platform draft.
	StageDesktops(id auth.Identity, commitProj, target project.ProjectInfo, ns string) (model.DraftView, error)
	// Resync runs with dotvirt's SA (Argo operations carry no user context);
	// the implementation weighs what the sync applies under id's own token
	// before escalating, so no future caller can reach the SA-privileged patch
	// unchecked.
	Resync(ctx context.Context, id auth.Identity, proj project.ProjectInfo, kind model.Kind, namespace, name string) (model.ResyncResult, error)
	// The Needs are what the gate would ask of a tenancy or DRS change the
	// matching route stages, unstaged: the capability signals weigh them.
	ProjectNeeds(commitProj project.ProjectInfo, spec json.RawMessage) ([]changeset.Access, error)
	NamespaceNeeds(commitProj, joinProj project.ProjectInfo, spec json.RawMessage) ([]changeset.Access, error)
	AdoptNeeds(commitProj, target project.ProjectInfo, owners []string) ([]changeset.Access, error)
	SyncAccessNeeds(commitProj, target project.ProjectInfo) ([]changeset.Access, error)
	PublishingNeeds(commitProj, target project.ProjectInfo, pt changeset.PublishTarget) (changeset.PublishPlan, []changeset.Access, error)
	PublishNamespaceNeeds(commitProj, target project.ProjectInfo, pt changeset.PublishTarget) ([]changeset.Access, error)
	DesktopsNeeds(commitProj, target project.ProjectInfo, ns string) (unserved bool, need []changeset.Access, err error)
	// DesktopsOn reports whether desktops are on in ns, a namespace of proj:
	// the one answer the gate refuses a pool or a desktop by.
	DesktopsOn(proj project.ProjectInfo, ns string) (bool, error)
	// ClassUsable reports whether proj's sync account may use class in ns,
	// as the gate asks of a pool or a desktop naming it.
	ClassUsable(proj project.ProjectInfo, ns, class string) (bool, error)
	// Grants are the RoleBindings commitProj, the platform repo, declares in
	// namespaces: who a project already grants, read from git alone.
	Grants(commitProj project.ProjectInfo, namespaces []string) ([]changeset.Grant, error)
	ReleaseNeeds(commitProj, target project.ProjectInfo) (need []changeset.Access, residue []string, err error)
	EnableDRSNeeds(proj project.ProjectInfo, spec json.RawMessage) ([]changeset.Access, error)
	DisableDRSNeeds(proj project.ProjectInfo) ([]changeset.Access, error)
	ResyncNeeds(proj project.ProjectInfo, kind model.Kind, namespace, name string) ([]changeset.Access, error)
	Revert(id auth.Identity, proj project.ProjectInfo, hash string, ack model.PruneSet) (model.ProposeResult, error)
	RevertPrune(id auth.Identity, proj project.ProjectInfo, hash string) (model.PruneSet, error)
	// RestoreVersion stages one object's manifest as a past commit held it:
	// the object-level undo, through the caller's draft like any edit. A
	// caller who does not read the whole repo (changeset.Authorizer's
	// ReadsRepo) restores the object's own document alone.
	RestoreVersion(id auth.Identity, proj project.ProjectInfo, resource, namespace, name, hash string) (model.DraftView, error)
}

// TemplateSeeder offers the starter template library to project repos that
// have none, and reports the pending offer. Implemented by the changeset
// coordinator; a Draft without it offers nothing.
type TemplateSeeder interface {
	// SeedTemplates decides from lane (the repo's open PRs, just read) and the
	// mirror; any forge write runs off the caller.
	SeedTemplates(proj project.ProjectInfo, lane []model.Proposal)
	TemplateSeed(proj project.ProjectInfo) (model.TemplateSeed, bool)
}

// StreamHandler upgrades a request to a WebSocket that pushes live inventory.
type StreamHandler interface {
	Handler(w http.ResponseWriter, r *http.Request)
}

// VNCHandler upgrades a request to a WebSocket bridged to a VMI's VNC console.
type VNCHandler interface {
	Handler(w http.ResponseWriter, r *http.Request)
}

// Config carries the non-collaborator settings the handlers need.
type Config struct {
	BaseBranch        string               // repo branch the inventory reads + drafts target
	ProposedBranch    string               // proposal-branch prefix; attributes merged PRs to their proposing user
	AllowOrigin       string               // CORS origin for the SvelteKit frontend; empty disables CORS
	AppSetPluginToken string               // bearer for the ArgoCD ApplicationSet plugin endpoint; empty disables it
	StaticDir         string               // built SPA dir to serve at the same origin; empty = dev (SPA on Vite)
	WebhookSecret     string               // HMAC secret for the Forgejo webhook endpoint; empty disables it
	UploadProxyURL    string               // cdi-uploadproxy base for image uploads; empty disables it
	PlatformRepo      string               // platform-tier repo for cluster-scoped + tenancy manifests; empty disables those creates
	ProjectLabel      string               // namespace label naming the project (release strips it)
	RepoAnnotation    string               // namespace annotation holding the repo URL (release strips it)
	TenantKinds       tenancy.Policy       // what a tenant repo may declare, as the tenant AppProjects carry it
	Publish           publish.Settings     // the platform's publishing settings; zero: publishing off
	Branding          branding.Settings    // a provider's dress for the console; zero: dotvirt's own
	ForgeAdmin        config.ForgeAdminRef // a managed forge's admin credential, read as the caller; zero: none
	Install           config.InstallRef    // set by the operator: the console offers admin objects; zero: none
	OwnNamespace      string               // the console pod's namespace, from its ServiceAccount mount: the install's namespace
}

// visibleTTL bounds a token's cached verdicts, and the view derived from them,
// while every RBAC watch runs. Freshness comes from the RBAC version stamps
// (grantVersion, visLevels): the RBAC signal watches move them on every grant
// change they observe, and the entry is invalidated lazily, that token and
// that namespace only. The TTL is the safety net for what no watch observes (see
// RunTTLBackstop), so it runs to minutes: each expiry costs a visibility probe
// of one review per project namespace a binding names the token in. While a watch is not
// running, entries serve unwatchedTTL instead (authTTL). An expired entry is only
// re-evaluated by a rebuild, which RunTTLBackstop causes for open streams, so an
// unwatched change reaches an open frame within backstopBound(authTTL).
const visibleTTL = 5 * time.Minute

// optionsTTL caches the wizard catalog (instancetypes/preferences/datasources).
// It's SA-read, identical for every user, and changes rarely - so one shared cache
// spares 3 cluster-wide LISTs on each wizard open. (The network catalog is served
// live from the netstate snapshot instead, so it needs no cache.)
const optionsTTL = 60 * time.Second

// storageTTL caches the storage-class fact sheet (SA-read, identical for all).
// Shorter than the options catalog: it carries the CSI driver's free
// capacity, which the Storage summary polls to keep current.
const storageTTL = 20 * time.Second

// Server holds the long-lived collaborators and builds per-request, identity-
// scoped state.
type Server struct {
	clusterF      *cluster.Factory
	state         *clusterstate.State // SA-owned live+topology snapshot; the read path's source
	drift         *argo.Snapshot      // nil when Argo disabled; SA-owned, watch-fed Application snapshot
	holdFacts     holdMemo            // what git says of each held app's revisions (EmptyHold)
	drs           *drs.Snapshot       // nil disables the DRS live plane; SA-owned KubeDescheduler snapshot
	netstate      *netstate.Snapshot  // SA-owned, watch-fed networking catalog (networks + fabric)
	modules       *modules.Snapshot   // what the cluster serves; nil leaves GET /api/modules unmounted
	indexBindings bool
	replication   *replication.Snapshot // r-drbd's SA-held read model; nil leaves its routes unmounted
	gateways      *routes.Snapshot      // Gateways and routes, SA-held; nil leaves their routes unmounted
	desktops      *desktops.Snapshot    // DeskuBe's SA-held read model; nil leaves its route unmounted
	bus           *eventbus.Bus         // change-version source for the version-stamped auth caches
	resolver      *project.Resolver
	repos         *git.RepoSet
	views         *ttlcache.Cache[viewMemo]         // per-identity view (auth.Identity.Key), derived from ssar
	cands         atomic.Pointer[candidates]        // project namespaces and projects at the last namespace version
	ssar          *ttlcache.Cache[ssarVerdict]      // per-(token, question) SSAR verdict, RBAC-version-stamped
	accountFails  *ttlcache.Cache[grantStamps]      // AccountMay's failed reviews, by the grant version they failed at
	kinds         atomic.Pointer[kindIndex]         // discovery's answer for the repos' kinds
	kindFill      *ttlcache.Cache[*kindIndex]       // single-flights its refresh
	proposals     *ttlcache.Cache[[]model.Proposal] // per-project open-PR set; written by the refresher, read on broadcast
	options       *ttlcache.Cache[model.Options]    // shared wizard catalog (SA-read, identical for all)
	people        *ttlcache.Cache[[]model.Person]   // per-(identity, kind) list of the cluster's users or groups
	storage       *ttlcache.Cache[[]cluster.SheetClass]
	metrics       *metrics.Client // Prometheus/Thanos for the Performance tab; nil disables it
	tasks         *tasks.Feed     // recent-activity feed (ops + merged PRs); nil disables it
	applied       appliedMemory   // each merge's last known applied answer (mergeApplied)
	forge         *forge.Factory  // forge links; nil-safe
	reader        Reader
	draft         Draft
	auth          *auth.Authenticator // nil leaves the API open (dev)
	oauth         *auth.OAuth         // nil hides the OpenShift SSO login path
	oidc          *auth.OIDC          // nil hides the OIDC sign-in path
	delegated     *auth.Forge         // users' own forge accounts (pullRequests: Delegated); nil when off
	stream        StreamHandler
	vnc           VNCHandler
	cfg           Config

	revokeTimeout time.Duration // bounds an SSO logout's token delete (revokeTimeout; tests shorten it)

	// Proposals-refresher state (see proposals.go): who to refresh, the coalesced
	// out-of-cycle trigger, the repos a nudge named, and the repo version each
	// project's lane was last read at.
	propMu      sync.Mutex
	propTargets map[string]propTarget
	propNudge   chan struct{}
	propDirty   map[string]struct{}
	propSeen    map[string]uint64

	// Open inventory streams per token key (see streams.go).
	streamMu sync.Mutex
	streams  map[string]int

	// namespaceLabels, built at nsListGen (see handlers_effective.go).
	nsListMu  sync.Mutex
	nsList    []netstate.NamespaceLabels
	nsListGen [2]uint64
}

// Deps are the collaborators for NewServer. Reader and Draft are required:
// without the coordinator there is no product, and every git-backed route
// dereferences them. The other nil pieces each disable one feature. The stream + VNC handlers
// aren't here: they're wired post-construction via UseStream/UseVNC, because
// the hub is built over the server's own InventoryForIdentity (chicken-and-egg
// otherwise).
type Deps struct {
	ClusterFactory *cluster.Factory
	State          *clusterstate.State
	Drift          *argo.Snapshot        // SA-owned drift snapshot (watch-fed); nil when Argo disabled
	DRS            *drs.Snapshot         // SA-owned KubeDescheduler snapshot; nil disables the DRS live plane
	Netstate       *netstate.Snapshot    // SA-owned networking catalog snapshot (watch-fed)
	Modules        *modules.Snapshot     // what the cluster serves; nil leaves GET /api/modules unmounted
	IndexBindings  bool                  // ask only the namespaces a RoleBinding names the caller in (Server.boundOnly)
	Replication    *replication.Snapshot // r-drbd's SA-held read model; nil leaves its routes unmounted
	Gateways       *routes.Snapshot      // Gateways and routes, SA-held; nil leaves their routes unmounted
	Desktops       *desktops.Snapshot    // DeskuBe's SA-held read model; nil leaves its route unmounted
	Bus            *eventbus.Bus         // change-version source for version-stamped caches
	Resolver       *project.Resolver
	Repos          *git.RepoSet
	Metrics        *metrics.Client // Prometheus/Thanos query client; nil disables the Performance tab
	Tasks          *tasks.Feed     // recent-activity feed; nil disables GET /api/tasks
	Forge          *forge.Factory  // builds the forge links the UI opens; nil links repos as written
	Reader         Reader
	Draft          Draft
	Auth           *auth.Authenticator
	OAuth          *auth.OAuth // OpenShift SSO flow; nil hides it
	OIDC           *auth.OIDC  // OIDC sign-in flow; nil hides it, and it excludes OAuth
	Delegated      *auth.Forge // users' own forge accounts; nil keeps every forge action dotvirt's
	Config         Config
}

// NewServer builds the API server from its collaborators. It panics on a nil
// Reader or Draft so a stripped-down wiring fails at startup, not on the first
// request.
func NewServer(d Deps) *Server {
	if d.Reader == nil || d.Draft == nil {
		panic("api: NewServer requires a Reader and a Draft")
	}
	return &Server{
		clusterF:      d.ClusterFactory,
		state:         d.State,
		drift:         d.Drift,
		drs:           d.DRS,
		netstate:      d.Netstate,
		modules:       d.Modules,
		indexBindings: d.IndexBindings,
		replication:   d.Replication,
		gateways:      d.Gateways,
		desktops:      d.Desktops,
		bus:           d.Bus,
		resolver:      d.Resolver,
		repos:         d.Repos,
		views:         ttlcache.New[viewMemo](visibleTTL),
		ssar:          ttlcache.New[ssarVerdict](visibleTTL),
		accountFails:  ttlcache.New[grantStamps](unwatchedTTL),
		kindFill:      ttlcache.New[*kindIndex](kindProbe),
		proposals:     ttlcache.New[[]model.Proposal](proposalsCacheTTL),
		options:       ttlcache.New[model.Options](optionsTTL),
		storage:       ttlcache.New[[]cluster.SheetClass](storageTTL),
		people:        ttlcache.New[[]model.Person](peopleTTL),
		metrics:       d.Metrics,
		tasks:         d.Tasks,
		forge:         d.Forge,
		reader:        d.Reader,
		draft:         d.Draft,
		auth:          d.Auth,
		oauth:         d.OAuth,
		oidc:          d.OIDC,
		delegated:     d.Delegated,
		cfg:           d.Config,

		revokeTimeout: revokeTimeout,

		propTargets: map[string]propTarget{},
		propNudge:   make(chan struct{}, 1),
		propDirty:   map[string]struct{}{},
		propSeen:    map[string]uint64{},
		streams:     map[string]int{},
	}
}

// UseStream attaches the live-inventory WebSocket hub. Set after construction
// because the hub is built over the server's own InventoryForIdentity (chicken-
// and-egg otherwise). nil leaves the stream route unmounted.
func (s *Server) UseStream(h StreamHandler) { s.stream = h }

// UseVNC attaches the VNC-console WebSocket proxy. nil leaves it unmounted.
func (s *Server) UseVNC(h VNCHandler) { s.vnc = h }

// Handler builds the API http.Handler with auth + CORS applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)

	// CORS wraps the outside so it can answer preflight OPTIONS without auth; auth
	// gates everything inside.
	var handler http.Handler = mux
	if s.auth != nil {
		handler = s.auth.Middleware(mux)
	}
	// Every API body is small JSON (upload image bytes go straight to
	// cdi-uploadproxy, never through here), so one cap bounds them all -
	// including the pre-auth /api/login, which would otherwise buffer an
	// unbounded body.
	handler = withBodyLimit(1<<20, handler)
	handler = withCrossOriginProtection(s.cfg.AllowOrigin, handler)
	apiHandler := withCORS(s.cfg.AllowOrigin, handler)

	// In production the same binary serves the built SPA at the same origin (so
	// ui-origin/CORS is empty). /api/* goes to the API; everything else is a static
	// file or the SPA shell. Dev keeps the SPA on Vite, so StaticDir is empty.
	if s.cfg.StaticDir == "" {
		return apiHandler
	}
	var csp string
	index, err := os.ReadFile(filepath.Join(s.cfg.StaticDir, "index.html"))
	if err == nil {
		csp = buildCSP(index, s.cfg.UploadProxyURL)
	} else {
		log.Printf("api: no CSP: reading index.html: %v", err)
	}
	return withSecurityHeaders(csp, spaRouter(s.cfg.StaticDir, index, s.cfg.Branding, apiHandler))
}

// spaRouter serves /api/* via the API handler and every other path from the static
// SPA build dir - a real file when one exists, else the shell, index dressed in
// the branding, so client-side routes resolve. Static assets bypass auth (the SPA
// authenticates via /api/login). A nil index, unread at startup, is served from
// the dir as it is.
func spaRouter(dir string, index []byte, brand branding.Settings, apiHandler http.Handler) http.Handler {
	fileServer := http.FileServer(http.Dir(dir))
	indexPath := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			apiHandler.ServeHTTP(w, r)
			return
		}
		clean := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if fi, err := os.Stat(clean); err == nil && !fi.IsDir() {
			fileServer.ServeHTTP(w, r)
			return
		}
		if index == nil {
			http.ServeFile(w, r, indexPath)
			return
		}
		// ServeFile's own guard, kept for the shell: a dot-dot path names nothing.
		if slices.Contains(strings.Split(r.URL.Path, "/"), "..") {
			http.Error(w, "invalid URL path", http.StatusBadRequest)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		_, _ = w.Write(brand.Shell(index))
	})
}

// withCORS adds CORS headers for the configured UI origin and answers preflight
// OPTIONS requests. Credentials are allowed (the session cookie is sent
// cross-origin in dev), which requires echoing a specific origin - never "*".
func withCORS(origin string, next http.Handler) http.Handler {
	if origin == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Expose-Headers", nextHeader)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withCrossOriginProtection rejects a cross-origin, state-changing browser
// request. SameSite=Lax alone is not enough: every Route under one OpenShift
// apps domain is same-site, so a sibling app could POST with the session
// cookie. Safe methods pass (the WS upgrades check Origin themselves), and so
// do requests without browser fetch metadata: the forge webhook and the
// ApplicationSet plugin carry their own credentials.
func withCrossOriginProtection(uiOrigin string, next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	if uiOrigin != "" {
		if err := cop.AddTrustedOrigin(uiOrigin); err != nil {
			// config.Load rejects such an origin at startup.
			panic(fmt.Sprintf("api: ui-origin %q: %v", uiOrigin, err))
		}
	}
	return cop.Handler(next)
}

// readBody reads the whole request body and decodes it into T, handing back
// the raw bytes too for a route that peeks at routing fields and leaves the
// full decode to the staging layer. ok=false means the 400 (413 past
// withBodyLimit) is written.
// optional lets an empty body stand for the zero T.
func readBody[T any](w http.ResponseWriter, r *http.Request, optional bool) (raw []byte, v T, ok bool) {
	raw, ok = readRaw(w, r)
	if !ok {
		return nil, v, false
	}
	if optional && len(raw) == 0 {
		return raw, v, true
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		fail(w, invalid(err))
		return nil, v, false
	}
	return raw, v, true
}

// readRaw reads the whole request body; a body past withBodyLimit is a 413.
// ok=false means the response is written.
func readRaw(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return nil, false
		}
		fail(w, invalid(err))
		return nil, false
	}
	return raw, true
}

// decode is the body reader for a route that consumes the whole request itself.
func decode[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	_, v, ok := readBody[T](w, r, false)
	return v, ok
}

// decodeOptional is decode for a route whose body may be omitted.
func decodeOptional[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	_, v, ok := readBody[T](w, r, true)
	return v, ok
}

// withBodyLimit caps every request body so a decoder errors instead of
// buffering whatever a client streams. It is the only cap: a second one at a
// read site would truncate silently instead of letting MaxBytesReader error.
func withBodyLimit(n int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, n)
		}
		next.ServeHTTP(w, r)
	})
}

// respond writes v as JSON, or the error mapped to a status by its kind.
// dryRun reports a create route asked to render without staging: the same
// gates and the same render as the stage, and nothing recorded.
func isDryRun(r *http.Request) bool { return r.URL.Query().Get("dryRun") == "true" }

func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, v)
}

// fail writes err mapped to a status by statusFor, worded by publicMessage,
// naming in nextHeader the way forward the console offers as one click.
func fail(w http.ResponseWriter, err error) {
	if next := nextStep(err); next != "" {
		w.Header().Set(nextHeader, next)
	}
	http.Error(w, publicMessage(err), statusFor(err))
}

// nextHeader names, on a refusal, the one-click way forward the console
// offers beside the server's sentence.
const nextHeader = "Dotvirt-Next"

// nextStep is the way forward err names, "" for none: connect the caller's
// git account, or ask for write on the repo in the forge.
func nextStep(err error) string {
	switch {
	case errors.Is(err, model.ErrForgeConnect):
		return "forge-connect"
	case errors.Is(err, model.ErrForgeWrite):
		return "forge-write"
	}
	return ""
}

// publicMessage is what the caller reads of err. A classified error (a
// model.Err* kind or the apiserver's verdict on the caller's object) echoes its
// message; an unclassified one is internal: the detail is logged, never echoed -
// it can carry k8s, git, or forge internals (URLs, credentials, object paths)
// the caller must not see.
func publicMessage(err error) string {
	if statusFor(err) == http.StatusInternalServerError {
		log.Printf("api: internal error: %v", err)
		return "internal error"
	}
	return err.Error()
}

// invalid wraps a request-parsing error as a 400. The detail is the caller's own
// malformed input, safe to echo back.
func invalid(err error) error { return fmt.Errorf("%w: %v", model.ErrInvalid, err) }

// unavailable logs err and returns a 503 kind that names only the failure: dial
// errors from the cluster can embed endpoints and tokens. It drops err's
// apiserver status, which makes it the wrapper for every error from dotvirt's
// own identity.
func unavailable(err error) error {
	log.Printf("api: cluster access unavailable: %v", err)
	return fmt.Errorf("%w: cluster access", model.ErrUnavailable)
}

// errSessionRejected is the one error that answers 401, so the UI signs out. It
// is produced only by reviewFailed, after a fresh TokenReview rejected the
// token.
var errSessionRejected = fmt.Errorf("%w: session expired", auth.ErrRejected)

// reviewFailed answers an authorization review that failed under the caller's
// token. A 401 there is checked against a fresh TokenReview: only a rejected
// token ends the session, and its open streams and consoles with it; a token
// that still validates, or a review that cannot run, is a 503. Either way the
// answer is a fixed line and the detail is only logged: a visibility probe's
// error can name other tenants' namespaces.
func (s *Server) reviewFailed(ctx context.Context, id auth.Identity, err error) error {
	if apierrors.IsUnauthorized(err) && s.auth != nil {
		if errors.Is(s.auth.Recheck(ctx, id), auth.ErrRejected) {
			log.Printf("api: %s: session rejected: %v", id.Username, err)
			s.bus.Publish(eventbus.SessionEnded)
			return errSessionRejected
		}
	}
	return unavailable(err)
}

// statusFor maps an error to an HTTP status by the kind it wraps: a model.Err*
// kind, or an apiserver status from an operation run under the caller's token
// (Forbidden is the caller's RBAC verdict; Conflict and BadRequest both mean
// the object's state refuses the act, e.g. pausing a stopped VM; Invalid is
// its validation refusing the caller's write; throttling, timeouts and a bare
// Unauthorized are transient). Only errSessionRejected is
// a 401: an apiserver 401 alone can be a subresource's or an authenticator
// outage, and must not sign a valid session out. Anything unclassified is a
// 500. An apiserver status from dotvirt's own identity must never reach here
// unwrapped (see unavailable).
func statusFor(err error) int {
	switch {
	case errors.Is(err, auth.ErrRejected):
		return http.StatusUnauthorized
	case errors.Is(err, model.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, model.ErrNotFound), apierrors.IsNotFound(err):
		return http.StatusNotFound
	case errors.Is(err, model.ErrForbidden), apierrors.IsForbidden(err):
		return http.StatusForbidden
	case errors.Is(err, model.ErrConflict), apierrors.IsConflict(err), apierrors.IsBadRequest(err):
		return http.StatusConflict
	case apierrors.IsInvalid(err):
		return http.StatusUnprocessableEntity
	case errors.Is(err, model.ErrUnavailable), apierrors.IsUnauthorized(err), apierrors.IsTooManyRequests(err),
		apierrors.IsTimeout(err), apierrors.IsServiceUnavailable(err):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}
