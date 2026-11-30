// Package argo is dotvirt's drift-read plane: it reads ArgoCD Application CRs and
// reports each VM's sync/health straight from Argo's own status, so dotvirt never
// re-implements diffing. One SA client drives the background watch feeding the
// Snapshot plus the resync patch; per-user filtering happens on the snapshot's
// in-memory data, never as a per-user Argo read.
package argo

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"

	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/restfactory"
	"github.com/epheo/dotvirt/pkg/forge"
)

// applicationsGVR is the ArgoCD Application resource.
var applicationsGVR = schema.GroupVersionResource{
	Group:    "argoproj.io",
	Version:  "v1alpha1",
	Resource: "applications",
}

// Drift is one VM's sync/health as reported by the managing Application.
type Drift struct {
	Sync   model.SyncStatus
	Health string
	// Message is the apply/sync error from the Application's last operation, when
	// this VM failed to sync (e.g. a KubeVirt webhook rejection). Empty when synced.
	Message string
	// Stalled: not synced, and the Application's last sync failed on the
	// revision it compares now. Automated sync never retries a revision whose
	// sync failed: only a new commit, or a sync someone asks for, applies it.
	Stalled bool
}

// Client reads Application status via the dynamic client - no heavy argo-cd
// module, just the handful of status fields dotvirt needs. One identity.
type Client struct {
	dyn dynamic.Interface
}

// NewSAClient builds the one SA-identity Client. kubeconfig empty means
// in-cluster config.
func NewSAClient(kubeconfig string) (*Client, error) {
	base, err := restfactory.New(kubeconfig, clientFor)
	if err != nil {
		return nil, err
	}
	return base.SA()
}

// clientFor is the restfactory build hook: a token-bearing config -> a drift Client.
func clientFor(cfg *rest.Config) (*Client, error) {
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("dynamic client: %w", err)
	}
	return &Client{dyn: dyn}, nil
}

// applicationsListWatch is the List+Watch source for the cluster-wide ArgoCD
// Application reflector that backs Snapshot - the drift plane's equivalent of
// cluster.VMListWatch.
func (c *Client) applicationsListWatch() *cache.ListWatch {
	return &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, o metav1.ListOptions) (runtime.Object, error) {
			return c.dyn.Resource(applicationsGVR).Namespace(metav1.NamespaceAll).List(ctx, o)
		},
		WatchFuncWithContext: func(ctx context.Context, o metav1.ListOptions) (watch.Interface, error) {
			return c.dyn.Resource(applicationsGVR).Namespace(metav1.NamespaceAll).Watch(ctx, o)
		},
	}
}

// resKey identifies one ArgoCD-managed object across kinds - the key of the general
// per-object drift map that VMs, networks, and any future rendered object share.
// namespace is "" for cluster-scoped kinds (a CUDN, an EgressIP).
type resKey struct{ group, kind, namespace, name string }

func (k resKey) isVM() bool { return k.group == "kubevirt.io" && k.kind == "VirtualMachine" }

// scope is who may see an object's drift: those who see its namespace, or a
// Namespace's own name, since the object is that namespace. Any other
// cluster-scoped object scopes by its kind (ClusterScope): which kinds a
// caller sees is its own authority's call.
func (k resKey) scope() string {
	switch {
	case k.namespace != "":
		return k.namespace
	case k.group == "" && k.kind == "Namespace":
		return k.name
	}
	return ClusterScope(k.group, k.kind)
}

// ClusterScope is the ObjectDriftGen scope of one cluster-scoped kind. The
// separator cannot occur in a namespace name, so it never meets a namespace's
// scope.
func ClusterScope(group, kind string) string { return group + "/" + kind }

// resourceDriftFromApps builds per-object drift keyed by identity from a set of ArgoCD
// Application objects (the reflector store's *unstructured.Unstructured). Un-scoped:
// EVERY kind an Application manages is kept, so a non-VM object (a network, a policy)
// carries the same sync/health VMs always had - the per-VM view (vmView) and the
// per-segment enrichment both read this one map. Objects absent from the result are
// managed by no Application. Only scalar fields are read, so nothing escapes the store
// to be mutated. Always returns a non-nil map.
func resourceDriftFromApps(objs []*unstructured.Unstructured) map[resKey]Drift {
	out := map[resKey]Drift{}
	for _, app := range objs {
		stalled := gaveUp(app)
		for _, raw := range nestedSlice(app.Object, "status", "resources") {
			res, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if asString(res, "name") == "" {
				continue
			}
			sync := syncStatus(asString(res, "status"))
			out[keyOf(res)] = Drift{
				Sync:    sync,
				Health:  nestedString(res, "health", "status"),
				Stalled: stalled && sync != model.SyncSynced,
			}
		}
		mergeSyncMessages(out, app.Object)
	}
	return out
}

// gaveUp reports whether app's last sync ended Failed or Error on the
// revision it compares now, with no sync asked since: automated sync never
// tries that revision again by itself.
func gaveUp(app *unstructured.Unstructured) bool {
	phase := nestedString(app.Object, "status", "operationState", "phase")
	tried := nestedString(app.Object, "status", "operationState", "syncResult", "revision")
	return (phase == "Failed" || phase == "Error") && tried != "" &&
		tried == nestedString(app.Object, "status", "sync", "revision") && !operating(app)
}

// vmView is the VM slice of the general drift map, re-keyed "namespace/name" - the
// shape the inventory VM enrichment consumes.
func vmView(all map[resKey]Drift) map[string]Drift {
	out := make(map[string]Drift, len(all))
	for k, d := range all {
		if k.isVM() {
			out[k.namespace+"/"+k.name] = d
		}
	}
	return out
}

// keyOf reads an object's identity out of an ArgoCD status.resources[] /
// syncResult.resources[] entry.
func keyOf(res map[string]any) resKey {
	return resKey{asString(res, "group"), asString(res, "kind"), asString(res, "namespace"), asString(res, "name")}
}

// mergeSyncMessages attaches per-object apply errors onto the drift map. ArgoCD keeps
// the live tree in status.resources[] (sync/health, no error text) but the actual
// apply failure for each object in status.operationState.syncResult.resources[]. We
// surface the latter so the UI can show *why* an object is OutOfSync. Synced rows carry
// a benign "unchanged" message, so only non-Synced ones are kept.
func mergeSyncMessages(out map[resKey]Drift, app map[string]any) {
	for _, raw := range nestedSlice(app, "status", "operationState", "syncResult", "resources") {
		res, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		msg := asString(res, "message")
		if msg == "" || asString(res, "status") == "Synced" {
			continue
		}
		// Only annotate an object the live tree (status.resources[]) already reported. An
		// object present ONLY here - a failed first apply that never entered the live tree
		// - must NOT be synthesized with a zero Sync (""): that empty status crashes the
		// frontend SyncBadge (it indexes its style table by sync). Such an object stays
		// absent so the caller reports NotTracked.
		d, ok := out[keyOf(res)]
		if !ok {
			continue
		}
		// The syncResult outlives the operation: a resource that has since
		// converged must not keep wearing the old apply error.
		if d.Sync == model.SyncSynced {
			continue
		}
		d.Message = scrubSyncMessage(msg)
		out[keyOf(res)] = d
	}
}

// patchTempFile matches the kubectl temp-file path in apply errors ("error when
// patching \"/dev/shm/261759008\": ..."). The path is meaningless to the user and
// sits ahead of the webhook's actual reason, so a truncated banner showed only it.
var patchTempFile = regexp.MustCompile(`(error when [a-z]+) "(?:/dev/shm|/tmp)/[^"]*":?\s*`)

// scrubSyncMessage drops apply-error noise so what the UI has room for is the
// reason, not kubectl plumbing.
func scrubSyncMessage(msg string) string {
	return patchTempFile.ReplaceAllString(msg, "$1: ")
}

// appSyncFromApps builds each project's overall sync/health keyed by canonical
// repoURL, read straight from the managing Application's own rollup
// (status.sync/health/operationState). Unlike vmView, which keeps only VMs,
// this rollup is exactly what covers every kind the Application manages - networks,
// network policies, tenancy - so a merged PR that fails to apply for a non-VM object
// still surfaces. One repo maps to one Application in dotvirt's model; on the rare
// collision the more severe status wins, so a rollup never hides a degraded app behind
// a healthy one. Always returns a non-nil map.
func appSyncFromApps(objs []*unstructured.Unstructured) map[string]model.ProjectSync {
	out, _ := appSyncAndRevisions(objs)
	return out
}

// appSyncAndRevisions is appSyncFromApps with each rollup's full applied
// revision beside it, picked by the same collision rule. The full revision
// stays server-side: it answers whether a merge is applied without a caller
// learning the revision.
func appSyncAndRevisions(objs []*unstructured.Unstructured) (map[string]model.ProjectSync, map[string]string) {
	out, revs := map[string]model.ProjectSync{}, map[string]string{}
	for _, app := range objs {
		repo := appRepo(app.Object)
		if repo == "" {
			continue
		}
		ps := model.ProjectSync{
			Sync:      syncStatus(nestedString(app.Object, "status", "sync", "status")),
			Health:    nestedString(app.Object, "status", "health", "status"),
			Operation: nestedString(app.Object, "status", "operationState", "phase"),
			Revision:  shortRev(nestedString(app.Object, "status", "sync", "revision")),
		}
		// Surface the apply error only on a TERMINAL failure that still stands. A
		// Running operation's message is retry progress, not a settled outcome. And
		// a Failed operation on an app that has since converged (Synced) is history:
		// Argo never starts a new operation while live matches git, so the Failed
		// phase outlives the problem indefinitely.
		opStands := (ps.Operation == "Failed" || ps.Operation == "Error") && ps.Sync != model.SyncSynced
		if opStands {
			ps.SyncError = scrubSyncMessage(nestedString(app.Object, "status", "operationState", "message"))
		}
		// A comparison failure (unclonable repo, forbidden or invalid manifest) runs no
		// operation, so the message above is absent and only the condition says why.
		if ps.SyncError == "" {
			ps.SyncError = errorCondition(app.Object)
		}
		ps.Unhealthy = unhealthyResources(app.Object, opStands)
		if prev, exists := out[repo]; !exists || rollupSeverity(ps) >= rollupSeverity(prev) {
			out[repo] = ps
			revs[repo] = nestedString(app.Object, "status", "sync", "revision")
		}
	}
	return out, revs
}

// unhealthyResources lists the Application's objects that are degraded or whose
// apply was refused, in a stable order. Suspended is a Halted VM's normal health
// and Progressing a sync in flight, so neither is listed. Refused applies come
// from the syncResult, which outlives the operation: they count only while the
// operation stands (the rollup's SyncError gate) and the object is still in the
// app's tree without having converged. An object that left git leaves the tree,
// so its old refusal leaves with it.
func unhealthyResources(app map[string]any, opStands bool) []model.ObjectHealth {
	byKey := map[resKey]*model.ObjectHealth{}
	var out []*model.ObjectHealth
	entry := func(res map[string]any) *model.ObjectHealth {
		k := keyOf(res)
		if o, ok := byKey[k]; ok {
			return o
		}
		o := &model.ObjectHealth{Group: k.group, Kind: k.kind, Namespace: k.namespace, Name: k.name}
		byKey[k] = o
		out = append(out, o)
		return o
	}
	// Each tracked object, true once it has converged.
	synced := map[resKey]bool{}
	for _, raw := range nestedSlice(app, "status", "resources") {
		res, ok := raw.(map[string]any)
		if !ok || asString(res, "name") == "" {
			continue
		}
		synced[keyOf(res)] = syncStatus(asString(res, "status")) == model.SyncSynced
		switch h := nestedString(res, "health", "status"); h {
		case "", "Healthy", "Progressing", "Suspended":
		default:
			o := entry(res)
			o.Health, o.Message = h, nestedString(res, "health", "message")
		}
	}
	if opStands {
		for _, raw := range nestedSlice(app, "status", "operationState", "syncResult", "resources") {
			res, ok := raw.(map[string]any)
			if !ok || asString(res, "name") == "" {
				continue
			}
			msg := asString(res, "message")
			if converged, tracked := synced[keyOf(res)]; msg == "" || asString(res, "status") == "Synced" || !tracked || converged {
				continue
			}
			entry(res).Message = scrubSyncMessage(msg)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	list := make([]model.ObjectHealth, len(out))
	for i, o := range out {
		list[i] = *o
	}
	return list
}

// appRepos lists the Application's canonical source repo URLs: spec.source.repoURL
// plus every spec.sources[] entry. Every "does this app source repo X" question must
// go through this list, or multi-source Applications fall out of the answer.
func appRepos(app map[string]any) []string {
	var out []string
	if u := nestedString(app, "spec", "source", "repoURL"); u != "" {
		out = append(out, forge.NormalizeRepoURL(u))
	}
	for _, raw := range nestedSlice(app, "spec", "sources") {
		if src, ok := raw.(map[string]any); ok {
			if u := asString(src, "repoURL"); u != "" {
				out = append(out, forge.NormalizeRepoURL(u))
			}
		}
	}
	return out
}

// cleanDir is a source path as a folder of its repo: "" and "." are the
// root, as the ApplicationSet renders a root project.
func cleanDir(dir string) string {
	return strings.TrimPrefix(path.Clean("/"+dir), "/")
}

// appRepo is the Application's canonical primary repoURL, the key tying an
// Application to its dotvirt project (matched against a normalized project.Repo).
func appRepo(app map[string]any) string {
	if rs := appRepos(app); len(rs) > 0 {
		return rs[0]
	}
	return ""
}

// rollupSeverity ranks a project's sync state so a collision (two apps, one repo)
// keeps the worst - and so the frontend can pick the single most-alarming signal.
func rollupSeverity(ps model.ProjectSync) int {
	return max(syncSeverity(ps.Sync), healthSeverity(ps.Health), opSeverity(ps.Operation))
}

func syncSeverity(s model.SyncStatus) int {
	switch s {
	case model.SyncOutOfSync:
		return 3
	case model.SyncUnknown:
		return 2
	case model.SyncSynced:
		return 1
	default:
		return 0
	}
}

func healthSeverity(h string) int {
	switch h {
	case "Degraded", "Missing":
		return 3
	case "Unknown", "Progressing":
		return 2
	case "Healthy", "Suspended":
		return 1
	default:
		return 0
	}
}

func opSeverity(phase string) int {
	switch phase {
	case "Failed", "Error":
		return 3
	case "Running", "Terminating":
		return 2
	case "Succeeded":
		return 1
	default:
		return 0
	}
}

func shortRev(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

func syncStatus(s string) model.SyncStatus {
	switch s {
	case "Synced":
		return model.SyncSynced
	case "OutOfSync":
		return model.SyncOutOfSync
	default:
		return model.SyncUnknown
	}
}

func asString(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func nestedString(m map[string]any, keys ...string) string {
	s, _, _ := unstructured.NestedString(m, keys...)
	return s
}

// nestedSlice reads a list field in place, nil when absent or not a list.
// unstructured.NestedSlice deep-copies every entry, and these lists hold one
// row per managed object; callers only read scalars out of the entries and must
// never write through them (they are the reflector store's objects).
func nestedSlice(m map[string]any, keys ...string) []any {
	v, _, _ := unstructured.NestedFieldNoCopy(m, keys...)
	s, _ := v.([]any)
	return s
}

// errorCondition returns the first error condition's message. Every Application
// condition ends in "Error" or "Warning", so the suffix beats a list that will grow.
// ApplicationSet does not follow this (it uses ErrorOccurred).
func errorCondition(app map[string]any) string {
	for _, c := range nestedSlice(app, "status", "conditions") {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := cond["type"].(string); strings.HasSuffix(t, "Error") {
			if msg, _ := cond["message"].(string); msg != "" {
				return msg
			}
		}
	}
	return ""
}
