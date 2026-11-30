package api

import (
	"net/http"

	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/model"
)

// routes mounts every /api route on mux; Handler wraps it in auth and the
// transport middleware.
func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	// The login screen wears the branding too, so it is read before any session.
	mux.HandleFunc("GET /api/branding", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.cfg.Branding.Info())
	})
	mux.HandleFunc("GET /api/branding/theme.css", s.cfg.Branding.ServeTheme)
	mux.HandleFunc("GET /api/branding/logo", s.cfg.Branding.ServeLogo)
	mux.HandleFunc("GET /api/branding/icon/{name}", s.cfg.Branding.ServeIcon)

	if s.auth != nil {
		mux.HandleFunc("POST /api/login", s.auth.Login)
		mux.HandleFunc("POST /api/logout", s.handleLogout)
		mux.HandleFunc("GET /api/me", s.auth.Me)
		// The login screen asks which sign-in paths exist before any session.
		// ssoPending says SSO is configured but its OAuthClient isn't registered yet,
		// so the screen can say "finish setup" instead of offering a button that fails.
		// oidc names the issuer the OIDC button signs in with.
		mux.HandleFunc("GET /api/auth/methods", func(w http.ResponseWriter, r *http.Request) {
			m := authMethods{SSO: s.oauth != nil}
			m.SSOPending = s.oauth != nil && !s.oauth.ClientRegistered(r.Context())
			if s.oidc != nil {
				m.OIDC = s.oidc.Name()
			}
			writeJSON(w, m)
		})
		if s.oidc != nil {
			mux.HandleFunc("GET /api/auth/oidc", s.oidc.LoginRedirect)
			mux.HandleFunc("GET /api/auth/callback", s.oidc.Callback)
		} else if s.oauth != nil {
			mux.HandleFunc("GET /api/auth/openshift", s.oauth.LoginRedirect)
			mux.HandleFunc("GET /api/auth/callback", s.oauth.Callback)
			mux.HandleFunc("POST /api/auth/oauthclient", s.handleFinishSSO)
		}
	}

	// The session's own forge account, for pullRequests: Delegated. Connect
	// and its callback are page loads the forge round-trips through.
	mux.HandleFunc("GET /api/forge/session", s.handleForgeSession)
	if s.auth != nil && s.delegated != nil {
		mux.HandleFunc("GET /api/forge/connect", s.delegated.Connect)
		mux.HandleFunc("GET /api/forge/callback", s.delegated.Callback)
		mux.HandleFunc("POST /api/forge/disconnect", s.handleForgeDisconnect)
	}

	mux.HandleFunc("GET /api/inventory", s.handleInventory)
	if s.cfg.ForgeAdmin.Name != "" {
		mux.HandleFunc("POST /api/forge/admin-password", s.handleForgeAdminPassword)
	}
	if s.adminObjectsOffered() {
		mux.HandleFunc("GET /api/admin-objects", s.handleAdminObjects)
		mux.HandleFunc("POST /api/admin-objects", s.handleInstallAdminObjects)
	}
	mux.HandleFunc("GET /api/tasks", s.handleTasks)
	mux.HandleFunc("GET /api/options", s.handleOptions)
	mux.HandleFunc("GET /api/storage/classes", s.handleStorageClasses)
	mux.HandleFunc("GET /api/storage/snapshots", s.handleStorageSnapshots)
	mux.HandleFunc("GET /api/storage/claims", s.handleStorageClaims)
	mux.HandleFunc("GET /api/networks", s.handleNetworks)
	mux.HandleFunc("GET /api/networks/rules", s.handleNetworkRules)
	mux.HandleFunc("GET /api/policies", s.handlePolicies)
	mux.HandleFunc("POST /api/networks", s.handleCreateNetwork)
	// The single-scope network-family creates, by tier (see handlers_networks.go):
	// an Uplink (nmstate NNCP) is always cluster-scoped, so always the platform
	// tier, gated on the caller's authority to create NNCPs.
	mux.HandleFunc("POST /api/uplinks", s.platformCreate(model.KindNNCP, draft.ResourceUplink))
	// An egress firewall (a project's outbound rules) is namespace-scoped, so it
	// routes to the tenant project owning the namespace, the same path as a
	// project-scoped UDN; the tenant's Argo app applies it on merge (its AppProject
	// must permit k8s.ovn.org/EgressFirewall).
	mux.HandleFunc("POST /api/egressfirewalls", s.namespacedCreate("an egress firewall", draft.ResourceEgressFirewall, model.KindEgressFW, s.resolvesWildcards))
	// An EgressIP (a fixed outbound IP pool) is always platform-tier, gated on
	// the caller's authority to create EgressIPs.
	mux.HandleFunc("POST /api/egressips", s.platformCreate(model.KindEgressIP, draft.ResourceEgressIP))
	// An AdminPolicyBasedExternalRoute (an external next-hop route) is
	// always platform-tier, gated on the caller's authority to create them.
	mux.HandleFunc("POST /api/externalroutes", s.platformCreate(model.KindExtRoute, draft.ResourceExternalRoute))
	// A NetworkPolicy (a project rule) is namespace-scoped, so
	// it routes to the tenant project owning the namespace; the tenant's Argo app
	// applies it on merge.
	mux.HandleFunc("POST /api/networkpolicies", s.namespacedCreate("a network policy", draft.ResourceNetworkPolicy, model.KindNetpol))
	mux.HandleFunc("POST /api/adminnetworkpolicies", s.handleCreateAdminNetworkPolicy)
	// Every create above stages an EDIT when git already declares the object, so
	// the same form and route change one. Read-back for that form, and delete,
	// address the object by its draft identity (see handlers_objects.go).
	mux.HandleFunc("GET /api/objects/{resource}/{namespace}/{name}", s.handleObjectSpec)
	mux.HandleFunc("DELETE /api/objects/{resource}/{namespace}/{name}", s.handleObjectDelete)
	mux.HandleFunc("PUT /api/objects/{resource}/{namespace}/{name}", s.handleObjectUpdateManifest)
	// Adoption for the rest of the inventory: one object by its draft identity,
	// or every cluster-scoped object the platform repo does not yet describe -
	// the namespace adoption's capture and staging, scoped differently.
	mux.HandleFunc("POST /api/objects/{resource}/{namespace}/{name}/adopt", s.handleObjectAdopt)
	// The VM page's history and restore, for every other declared object.
	mux.HandleFunc("GET /api/objects/{resource}/{namespace}/{name}/history", s.handleObjectHistory)
	mux.HandleFunc("GET /api/objects/{resource}/{namespace}/{name}/history/{hash}", s.handleObjectChange)
	mux.HandleFunc("POST /api/objects/{resource}/{namespace}/{name}/restore", s.handleObjectRestore)
	// A desktop's power in git, staged as a VM's is; a pool's closing, its
	// drain; and what deleting a desktop kind takes, for its confirm.
	mux.HandleFunc("POST /api/objects/{resource}/{namespace}/{name}/running", s.handleObjectRunning)
	mux.HandleFunc("POST /api/objects/{resource}/{namespace}/{name}/closed", s.handleObjectClosed)
	mux.HandleFunc("GET /api/objects/{resource}/{namespace}/{name}/removal", s.handleObjectRemoval)
	// A pool's or a desktop's sync of git, alone, as a VM's is.
	mux.HandleFunc("POST /api/objects/{resource}/{namespace}/{name}/resync", s.handleObjectResync)
	mux.HandleFunc("POST /api/platform/adopt", s.handlePlatformAdopt)
	mux.HandleFunc("POST /api/namespaces", s.handleCreateNamespace)
	mux.HandleFunc("POST /api/projects", s.handleCreateProject)
	mux.HandleFunc("GET /api/templates", s.handleTemplates)
	mux.HandleFunc("POST /api/templates", s.handleSaveTemplate)
	mux.HandleFunc("PUT /api/templates", s.handleUpdateTemplate)
	mux.HandleFunc("POST /api/templates/deploy", s.handleDeployTemplate)
	mux.HandleFunc("GET /api/drs", s.handleDRS)
	mux.HandleFunc("POST /api/drs", s.handleDRSEnable)
	mux.HandleFunc("DELETE /api/drs", s.handleDRSDisable)
	// ArgoCD ApplicationSet plugin generator (auth: its own shared token, not a
	// user session - exempted in auth.isOpenPath). Emits projects from labels.
	mux.HandleFunc("POST /api/v1/getparams.execute", s.handleAppSetPlugin)
	// Forgejo webhook (auth: HMAC delivery signature, not a user session -
	// exempted in auth.isOpenPath). Pokes the repo's poller for instant updates.
	mux.HandleFunc("POST /api/webhooks/forge", s.handleForgeWebhook)
	mux.HandleFunc("GET /api/events", s.handleAllEvents)
	mux.HandleFunc("GET /api/permissions", s.handlePermissions)
	mux.HandleFunc("GET /api/capabilities", s.handleCapabilities)
	if s.modules != nil {
		mux.HandleFunc("GET /api/modules", s.handleModules)
	}
	if s.gateways != nil {
		mux.HandleFunc("GET /api/networking/gateways", s.handleGateways)
		mux.HandleFunc("GET /api/networking/routes", s.handleRoutes)
	}
	if s.desktops != nil {
		mux.HandleFunc("GET /api/desktops", s.handleDesktops)
		// Each names the claim the caller saw holding the desktop, by its UID.
		mux.HandleFunc("POST /api/desktops/{namespace}/{name}/start", s.handleDesktopStart)
		mux.HandleFunc("POST /api/desktops/{namespace}/{name}/stop", s.handleDesktopStop)
		mux.HandleFunc("POST /api/desktops/{namespace}/{name}/release", s.handleDesktopRelease)
		// Names the desktop the caller saw, by its UID.
		mux.HandleFunc("POST /api/desktops/{namespace}/{name}/restart", s.handleDesktopRestart)
		// A desktop's or a pool's page alone reads these, as its caller.
		mux.HandleFunc("GET /api/desktops/{namespace}/{name}/usage", s.handleDesktopUsage)
		mux.HandleFunc("GET /api/desktops/{namespace}/{name}/events", s.handleDesktopEvents)
		mux.HandleFunc("GET /api/desktoppools/{namespace}/{name}/homes", s.handleDesktopHomes)
		// The create forms: a pool or a desktop made one by one goes to the
		// tenant repo owning its namespace, a class to the platform repo. None
		// edits: no form reads one back.
		mux.HandleFunc("POST /api/desktoppools", s.namespacedCreate("a desktop pool", draft.ResourceDesktopPool, model.KindVdiPool,
			s.notRunning(desktops.GVRPool, "desktop pool")))
		mux.HandleFunc("POST /api/desktops", s.namespacedCreate("a desktop", draft.ResourceDesktop, model.KindVdiInstance,
			s.notRunning(desktops.GVRInstance, "desktop")))
		mux.HandleFunc("POST /api/desktopclasses", s.platformCreate(model.KindVdiClass, draft.ResourceDesktopClass,
			s.notRunning(desktops.GVRClass, "desktop class")))
		// Who a pool's or a desktop's form offers: the project's grants in
		// git, and the cluster's users and groups, searched on typing.
		mux.HandleFunc("GET /api/people", s.handlePeople)
		mux.HandleFunc("GET /api/people/search", s.handlePeopleSearch)
	}
	if s.replication != nil {
		mux.HandleFunc("GET /api/storage/replication", s.handleReplication)
		mux.HandleFunc("GET /api/storage/protection", s.handleProtection)
		mux.HandleFunc("POST /api/storage/replication/volumes/{volume}/resolve", s.handleResolveSplitBrain)
		mux.HandleFunc("POST /api/storage/replication/hosts/{node}/evict", s.handleEvictHost)
	}
	mux.HandleFunc("GET /api/metrics/cluster", s.handleClusterSummary)
	mux.HandleFunc("GET /api/metrics/scope", s.handleScopeMetrics)
	mux.HandleFunc("GET /api/metrics/hosts", s.handleHostLoad)
	mux.HandleFunc("GET /api/metrics/capacity", s.handleHostCapacity)
	mux.HandleFunc("GET /api/metrics/network", s.handleNetworkTraffic)
	mux.HandleFunc("GET /api/alarms", s.handleAlarms)
	mux.HandleFunc("GET /api/quotas", s.handleQuotas)
	mux.HandleFunc("GET /api/nodes", s.handleNodes)
	mux.HandleFunc("GET /api/nodes/{node}", s.handleNodeInfo)
	mux.HandleFunc("POST /api/nodes/{node}/cordon", s.handleNodeCordon)
	mux.HandleFunc("POST /api/nodes/{node}/maintenance", s.handleNodeMaintenance)
	mux.HandleFunc("POST /api/nodes/{node}/evacuate", s.handleNodeEvacuate)
	mux.HandleFunc("POST /api/uploads", s.handleCreateUpload)
	mux.HandleFunc("POST /api/imports", s.handleCreateImport)
	mux.HandleFunc("GET /api/uploads/{namespace}/{name}", s.handleUploadStatus)
	mux.HandleFunc("POST /api/uploads/{namespace}/{name}/token", s.handleUploadToken)
	mux.HandleFunc("DELETE /api/images/{namespace}/{name}", s.handleDeleteBootImage)
	mux.HandleFunc("GET /api/projects/{project}/history", s.handleHistory)
	mux.HandleFunc("GET /api/projects/{project}/history/{hash}", s.handleCommit)
	mux.HandleFunc("GET /api/projects/{project}/history/{hash}/prune", s.handleRevertPrune)
	mux.HandleFunc("GET /api/projects/{project}/proposals/{number}", s.handleProposal)
	mux.HandleFunc("POST /api/projects/{project}/revert", s.handleRevert)
	mux.HandleFunc("POST /api/projects/{project}/adopt", s.handleAdoptProject)
	mux.HandleFunc("POST /api/projects/{project}/release", s.handleReleaseProject)
	mux.HandleFunc("POST /api/projects/{project}/sync-access", s.handleProjectSyncAccess)
	mux.HandleFunc("POST /api/projects/{project}/publishing", s.handlePublishing)
	mux.HandleFunc("POST /api/projects/{project}/publish-namespace", s.handlePublishNamespace)
	mux.HandleFunc("POST /api/projects/{project}/namespaces/{namespace}/desktops", s.handleDesktopsOn)

	if s.stream != nil {
		mux.HandleFunc("GET /api/inventory/stream", s.streaming(s.stream.Handler))
	}
	if s.vnc != nil {
		mux.HandleFunc("GET /api/vms/{namespace}/{name}/vnc", s.vnc.Handler)
	}

	// Draft changeset routes (all project-scoped).
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/edit", s.handleEdit)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/edit/preview", s.handleEditPreview)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/delete", s.handleDelete)
	mux.HandleFunc("POST /api/vms", s.handleCreate)
	mux.HandleFunc("GET /api/drafts", s.handleDrafts)
	mux.HandleFunc("DELETE /api/draft", s.handleDraftDiscard)
	mux.HandleFunc("DELETE /api/draft/{namespace}/{name}", s.handleUnstage)
	mux.HandleFunc("POST /api/draft/propose", s.handlePropose)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/drift", s.handleDrift)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/policy", s.handleVMPolicy)
	mux.HandleFunc("GET /api/namespaces/{namespace}/policy", s.handleNamespacePolicy)
	mux.HandleFunc("POST /api/networking/trace", s.handleTrace)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/manifest", s.handleManifest)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/history", s.handleVMHistory)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/history/{hash}", s.handleVMChange)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/restore", s.handleRestore)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/events", s.handleEvents)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/screenshot", s.handleScreenshot)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/metrics", s.handleMetrics)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/usage", s.handleVMUsage)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/adopt", s.handleAdopt)
	mux.HandleFunc("POST /api/namespaces/{namespace}/adopt", s.handleAdoptNamespace)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/resync", s.handleResync)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/restart", s.handleRestart)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/migrate", s.handleMigrate)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/pause", s.handlePause)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/unpause", s.handleUnpause)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/snapshots", s.handleSnapshots)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/snapshots", s.handleTakeSnapshot)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/snapshots/{snapshot}/restore", s.handleRestoreSnapshot)
	mux.HandleFunc("DELETE /api/vms/{namespace}/{name}/snapshots/{snapshot}", s.handleDeleteSnapshot)
	mux.HandleFunc("GET /api/vms/{namespace}/{name}/clones", s.handleClones)
	mux.HandleFunc("POST /api/vms/{namespace}/{name}/clone", s.handleCreateClone)
}

// authMethods is what GET /api/auth/methods answers.
type authMethods struct {
	SSO        bool   `json:"sso"`
	SSOPending bool   `json:"ssoPending"`
	OIDC       string `json:"oidc,omitempty"`
}
