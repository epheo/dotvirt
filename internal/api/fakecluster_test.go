package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	kubevirtcorev1 "kubevirt.io/api/core/v1"

	"github.com/epheo/dotvirt/internal/argo"
	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/clusterstate"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/eventbus"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
)

// fakeCluster is one fake apiserver behind both dotvirt's SA and every caller
// token, so a test drives a handler end to end: the SA snapshot syncs from its
// lists, and the caller's reads and writes land on its routes. admin-token
// passes every SSAR; any other token sees only the namespaces readsVMs grants.
type fakeCluster struct {
	t   *testing.T
	srv *httptest.Server
	sa  *cluster.Client // dotvirt's SA over srv, set by server

	namespaces []corev1.Namespace
	vms        []kubevirtcorev1.VirtualMachine
	vmis       []kubevirtcorev1.VirtualMachineInstance

	mu      sync.Mutex
	routes  map[string]http.HandlerFunc // "METHOD /path"
	watches map[string]chan any         // a watch's events, by path; nil idles
	calls   []string                    // "METHOD /path" of every non-authz, non-snapshot request
	// ssar decides a SelfSubjectAccessReview; nil allows exactly admin-token.
	ssar func(token string, a *authzv1.ResourceAttributes) bool
	// readsVMs grants list on what a namespace shows, VMs first, in one namespace, the visibility
	// probe, ahead of ssar.
	readsVMs func(token, namespace string) bool
	// sar decides a SubjectAccessReview of user, unless a route registered
	// for it does; nil denies every one. Only dotvirt's own account may ask.
	sar func(user string, a *authzv1.ResourceAttributes) bool
	// ssarFail fails a review with the status it returns, ahead of the rest;
	// 0 lets the review through.
	ssarFail func(a *authzv1.ResourceAttributes) int
	// ssrr answers a SelfSubjectRulesReview; nil grants nothing.
	ssrr func(token, namespace string) []authzv1.ResourceRule
	// dryRuns authorizes a dry run no route answers; nil leaves those to 404.
	dryRuns func(token string, a *authzv1.ResourceAttributes) bool
}

const (
	adminToken  = "admin-token"
	tenantToken = "tenant-token"
	repoTeamA   = "https://forge/team-a.git"
)

// listsAll leaves a scope filter to the namespaces alone.
func listsAll(string, string) bool { return true }

// viewReading is a view of visible where the caller may list each kind of
// reads in the namespaces given for it.
func viewReading(visible map[string]bool, reads map[model.Kind][]string) callerView {
	m := viewMemo{ns: visible, reads: map[string]readSet{}}
	for ns := range visible {
		m.reads[ns] = 0
	}
	for k, nss := range reads {
		i := slices.Index(readKinds, ssarFor(k))
		if i < 0 {
			panic("not a read kind: " + k.Kind)
		}
		for _, ns := range nss {
			m.reads[ns] |= 1 << i
		}
	}
	return callerView{names: visible, memo: m}
}

// tenantReadsTeamA is the readsVMs of a tenant scoped to team-a-dev.
func tenantReadsTeamA(token, ns string) bool { return token == tenantToken && ns == "team-a-dev" }

// newFakeCluster seeds team-a (one repo-backed namespace, team-a-dev) and
// orphans (a repoless one, orphans-ns).
func newFakeCluster(t *testing.T) *fakeCluster {
	t.Helper()
	fc := &fakeCluster{t: t, routes: map[string]http.HandlerFunc{}}
	fc.namespaces = []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "team-a-dev", Labels: map[string]string{"dotvirt.io/project": "team-a"}, Annotations: map[string]string{"dotvirt.io/repo": repoTeamA}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "orphans-ns", Labels: map[string]string{"dotvirt.io/project": "orphans"}}},
	}
	return fc
}

// on registers a handler for one method and path.
func (fc *fakeCluster) on(method, path string, h http.HandlerFunc) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.routes[method+" "+path] = h
}

// watch is a send of one object as modified, on a watch on path open then:
// it waits for one.
func (fc *fakeCluster) watch(path string) func(obj map[string]any) {
	events := make(chan any)
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if fc.watches == nil {
		fc.watches = map[string]chan any{}
	}
	fc.watches[path] = events
	return func(obj map[string]any) { events <- map[string]any{"type": "MODIFIED", "object": obj} }
}

// seen reports the recorded calls.
func (fc *fakeCluster) seen() []string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return append([]string(nil), fc.calls...)
}

func (fc *fakeCluster) called(method, path string) bool {
	for _, c := range fc.seen() {
		if c == method+" "+path {
			return true
		}
	}
	return false
}

// syncWritesPools is a sar under which team-a's sync account, in syncNS,
// may create pools and use every class in namespaces: desktops are on there.
func syncWritesPools(syncNS string, namespaces ...string) func(string, *authzv1.ResourceAttributes) bool {
	return func(user string, a *authzv1.ResourceAttributes) bool {
		writes := a.Verb == "create" && a.Resource == "vdipools" || a.Verb == "use" && a.Resource == "vdiclasses"
		return user == "system:serviceaccount:"+syncNS+":dotvirt-p-team-a" &&
			writes && a.Group == "vdi.desku.be" && slices.Contains(namespaces, a.Namespace)
	}
}

func writeObj(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// writeStatus answers a k8s Status error, so client-go maps it to an apierror.
func writeStatus(w http.ResponseWriter, code int, reason metav1.StatusReason) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure, Code: int32(code), Reason: reason, Message: string(reason),
	})
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func (fc *fakeCluster) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("watch") == "true" {
		// An idle watch, unless the test streams events on its path: the
		// snapshot keeps what its LIST returned.
		fc.mu.Lock()
		events := fc.watches[r.URL.Path]
		fc.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case e := <-events:
				_ = json.NewEncoder(w).Encode(e)
				w.(http.Flusher).Flush()
			}
		}
	}
	switch r.URL.Path {
	case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
		body, _ := io.ReadAll(r.Body)
		obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, &authzv1.SelfSubjectAccessReview{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		attrs := obj.(*authzv1.SelfSubjectAccessReview).Spec.ResourceAttributes
		fc.mu.Lock()
		ssarFail, readsVMs, ssar := fc.ssarFail, fc.readsVMs, fc.ssar
		fc.mu.Unlock()
		if ssarFail != nil {
			switch code := ssarFail(attrs); code {
			case 0:
			case http.StatusUnauthorized:
				writeStatus(w, code, metav1.StatusReasonUnauthorized)
				return
			default:
				writeStatus(w, code, metav1.StatusReasonServiceUnavailable)
				return
			}
		}
		allow := bearer(r) == adminToken
		switch {
		case readsVMs != nil && readsVMs(bearer(r), attrs.Namespace) && attrs.Verb == "get" && attrs.Resource == "namespaces":
			allow = true
		case readsVMs != nil && readsVMs(bearer(r), attrs.Namespace) && attrs.Verb == "list" &&
			slices.Contains([]string{"virtualmachines", "userdefinednetworks", "network-attachment-definitions", "networkpolicies", "egressfirewalls", "virtualmachineinstances", "datasources"}, attrs.Resource):
			allow = true
		case ssar != nil:
			allow = ssar(bearer(r), attrs)
		}
		writeObj(w, authzv1.SelfSubjectAccessReview{
			TypeMeta: metav1.TypeMeta{Kind: "SelfSubjectAccessReview", APIVersion: "authorization.k8s.io/v1"},
			Status:   authzv1.SubjectAccessReviewStatus{Allowed: allow},
		})
		return
	case "/apis/authorization.k8s.io/v1/subjectaccessreviews":
		body, _ := io.ReadAll(r.Body)
		obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, &authzv1.SubjectAccessReview{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		spec := obj.(*authzv1.SubjectAccessReview).Spec
		fc.mu.Lock()
		sar, own := fc.sar, fc.routes[r.Method+" "+r.URL.Path]
		fc.mu.Unlock()
		if own != nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			own(w, r)
			return
		}
		if bearer(r) != "sa-token" {
			writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
			return
		}
		writeObj(w, authzv1.SubjectAccessReview{
			TypeMeta: metav1.TypeMeta{Kind: "SubjectAccessReview", APIVersion: "authorization.k8s.io/v1"},
			Status:   authzv1.SubjectAccessReviewStatus{Allowed: sar != nil && sar(spec.User, spec.ResourceAttributes)},
		})
		return
	case "/apis/authorization.k8s.io/v1/selfsubjectrulesreviews":
		body, _ := io.ReadAll(r.Body)
		obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, &authzv1.SelfSubjectRulesReview{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var rules []authzv1.ResourceRule
		if fc.ssrr != nil {
			rules = fc.ssrr(bearer(r), obj.(*authzv1.SelfSubjectRulesReview).Spec.Namespace)
		}
		writeObj(w, authzv1.SelfSubjectRulesReview{
			TypeMeta: metav1.TypeMeta{Kind: "SelfSubjectRulesReview", APIVersion: "authorization.k8s.io/v1"},
			Status:   authzv1.SubjectRulesReviewStatus{ResourceRules: rules},
		})
		return
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/api/v1/namespaces":
			writeObj(w, corev1.NamespaceList{TypeMeta: metav1.TypeMeta{Kind: "NamespaceList", APIVersion: "v1"}, Items: fc.namespaces})
			return
		case "/apis/kubevirt.io/v1":
			writeObj(w, metav1.APIResourceList{TypeMeta: metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"}, GroupVersion: "kubevirt.io/v1",
				APIResources: []metav1.APIResource{{Name: "virtualmachines"}, {Name: "virtualmachineinstances"}}})
			return
		case "/apis/kubevirt.io/v1/virtualmachines":
			writeObj(w, kubevirtcorev1.VirtualMachineList{TypeMeta: metav1.TypeMeta{Kind: "VirtualMachineList", APIVersion: "kubevirt.io/v1"}, Items: fc.vms})
			return
		case "/apis/kubevirt.io/v1/virtualmachineinstances":
			writeObj(w, kubevirtcorev1.VirtualMachineInstanceList{TypeMeta: metav1.TypeMeta{Kind: "VirtualMachineInstanceList", APIVersion: "kubevirt.io/v1"}, Items: fc.vmis})
			return
		case "/apis/rbac.authorization.k8s.io/v1/rolebindings":
			writeObj(w, rbacv1.RoleBindingList{TypeMeta: metav1.TypeMeta{Kind: "RoleBindingList", APIVersion: "rbac.authorization.k8s.io/v1"}})
			return
		}
	}
	key := r.Method + " " + r.URL.Path
	fc.mu.Lock()
	fc.calls = append(fc.calls, key)
	h := fc.routes[key]
	fc.mu.Unlock()
	if h == nil && fc.dryRuns != nil && r.URL.Query().Get("dryRun") == metav1.DryRunAll {
		fc.dryRun(w, r)
		return
	}
	if name, one := strings.CutPrefix(r.URL.Path, "/api/v1/namespaces/"); h == nil && r.Method == http.MethodGet && one && !strings.Contains(name, "/") {
		allow := bearer(r) == adminToken || fc.readsVMs != nil && fc.readsVMs(bearer(r), name)
		if !allow && fc.ssar != nil {
			allow = fc.ssar(bearer(r), &authzv1.ResourceAttributes{Verb: "get", Resource: "namespaces", Namespace: name, Name: name})
		}
		if !allow {
			writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
			return
		}
		for _, ns := range fc.namespaces {
			if ns.Name == name {
				ns.TypeMeta = metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"}
				writeObj(w, ns)
				return
			}
		}
	}
	if h == nil {
		writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
		return
	}
	h(w, r)
}

// dryRun answers a dry-run create (POST) or replace (PUT) no test routed as
// the apiserver would: the caller's RBAC first (dryRuns), a binding's
// escalation rule as bind on its role, then a namespace that does not exist,
// then a create of an object that does.
func (fc *fakeCluster) dryRun(w http.ResponseWriter, r *http.Request) {
	var group string
	rest, core := strings.CutPrefix(r.URL.Path, "/api/v1/")
	if !core {
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/apis/"), "/", 3)
		group, rest = parts[0], parts[2]
	}
	seg := strings.Split(rest, "/")
	attrs := &authzv1.ResourceAttributes{Group: group, Verb: "create"}
	if seg[0] == "namespaces" && len(seg) >= 3 {
		attrs.Namespace, seg = seg[1], seg[2:]
	}
	attrs.Resource = seg[0]
	if len(seg) > 1 {
		attrs.Name = seg[1]
	}
	if core && attrs.Resource == "namespaces" {
		attrs.Namespace = attrs.Name
	}
	if r.Method == http.MethodPut {
		attrs.Verb = "update"
	}
	var obj map[string]any
	_ = json.NewDecoder(r.Body).Decode(&obj)
	meta, _ := obj["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	allow := fc.dryRuns(bearer(r), attrs)
	if ref, ok := obj["roleRef"].(map[string]any); ok && allow {
		role, _ := ref["name"].(string)
		allow = fc.dryRuns(bearer(r), &authzv1.ResourceAttributes{Verb: "bind", Group: group, Resource: "clusterroles", Namespace: attrs.Namespace, Name: role})
	}
	exists := func(ns string) bool {
		for _, n := range fc.namespaces {
			if n.Name == ns {
				return true
			}
		}
		return false
	}
	switch {
	case !allow:
		writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
	case attrs.Namespace != "" && !exists(attrs.Namespace):
		writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
	case attrs.Resource == "namespaces" && r.Method == http.MethodPost && exists(name):
		writeStatus(w, http.StatusConflict, metav1.StatusReasonAlreadyExists)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(obj)
	}
}

// coordinator is the git plane a handler test stands up behind the transport.
type coordinator interface {
	Reader
	Draft
}

// server starts the fake apiserver, syncs the SA snapshot from it, and
// returns the API server under test over d (a planeDraft when nil).
func (fc *fakeCluster) server(d coordinator, cfg Config) *Server {
	t := fc.t
	t.Helper()
	// TLS: client-go drops a kubeconfig bearer token over plain http.
	fc.srv = httptest.NewUnstartedServer(http.HandlerFunc(fc.serve))
	fc.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // handshakes cut by teardown
	fc.srv.StartTLS()
	t.Cleanup(fc.srv.Close)

	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	kc := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: t\n  cluster: {server: %s, insecure-skip-tls-verify: true}\ncontexts:\n- name: t\n  context: {cluster: t, user: t}\ncurrent-context: t\nusers:\n- name: t\n  user: {token: sa-token}\n", fc.srv.URL)
	if err := os.WriteFile(kubeconfig, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := cluster.NewFactory(kubeconfig)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	sa, err := f.SA()
	if err != nil {
		t.Fatalf("SA client: %v", err)
	}
	fc.sa = sa
	bus := eventbus.New()
	// The first lists publish the kinds the RBAC version sums, and WaitForSync
	// does not wait for those publishes (the RoleBinding signal's, nor the
	// namespace store's, which follows its ready mark): landing mid-test, one
	// would move the version every cached verdict is stamped with.
	settled, _ := bus.Subscribe(eventbus.RBACChanged, eventbus.NamespaceChanged)
	state := clusterstate.New(sa, "dotvirt.io/project", bus)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs before srv.Close: the idle watches end first
	state.Run(ctx)
	syncCtx, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	if err := state.WaitForSync(syncCtx); err != nil {
		t.Fatalf("snapshot sync: %v", err)
	}
	for bus.Version(eventbus.RBACChanged) == 0 || bus.Version(eventbus.NamespaceChanged) == 0 {
		select {
		case <-settled:
		case <-syncCtx.Done():
			t.Fatal("snapshot sync: the RBAC version never settled")
		}
	}
	if d == nil {
		d = &planeDraft{}
	}
	if cfg.ProjectLabel == "" {
		cfg.ProjectLabel, cfg.RepoAnnotation = "dotvirt.io/project", "dotvirt.io/repo"
	}
	return NewServer(Deps{
		ClusterFactory: f,
		State:          state,
		Bus:            bus,
		Resolver:       project.NewResolver("dotvirt.io/project", "dotvirt.io/repo", ""),
		Reader:         d,
		Draft:          d,
		Config:         cfg,
	})
}

// serveKinds answers discovery for kinds alone, each in its table version:
// the group list and each group version's resources.
func (fc *fakeCluster) serveKinds(kinds ...model.Kind) {
	versions := map[string][]string{}
	resources := map[string][]metav1.APIResource{}
	for _, k := range kinds {
		gv := schema.GroupVersion{Group: k.Group, Version: k.Version}.String()
		if _, seen := resources[gv]; !seen {
			versions[k.Group] = append(versions[k.Group], gv)
		}
		resources[gv] = append(resources[gv], metav1.APIResource{Name: k.Plural, Kind: k.Kind, Namespaced: !k.ClusterScoped, Verbs: []string{"list", "watch"}})
	}
	fc.on(http.MethodGet, "/api", func(w http.ResponseWriter, _ *http.Request) {
		writeObj(w, metav1.APIVersions{TypeMeta: metav1.TypeMeta{Kind: "APIVersions"}, Versions: []string{"v1"}})
	})
	groups := metav1.APIGroupList{TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"}}
	for g, gvs := range versions {
		if g == "" {
			continue
		}
		group := metav1.APIGroup{Name: g}
		for _, gv := range gvs {
			group.Versions = append(group.Versions, metav1.GroupVersionForDiscovery{GroupVersion: gv, Version: strings.TrimPrefix(gv, g+"/")})
		}
		group.PreferredVersion = group.Versions[0]
		groups.Groups = append(groups.Groups, group)
	}
	fc.on(http.MethodGet, "/apis", func(w http.ResponseWriter, _ *http.Request) { writeObj(w, groups) })
	for gv, rs := range resources {
		path := "/apis/" + gv
		if gv == "v1" {
			path = "/api/v1"
		}
		list := metav1.APIResourceList{TypeMeta: metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"}, GroupVersion: gv, APIResources: rs}
		fc.on(http.MethodGet, path, func(w http.ResponseWriter, _ *http.Request) { writeObj(w, list) })
	}
}

// do runs one request through the full handler chain as token.
func do(s *Server, token, method, target, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, target, rd)
	if token != "" {
		r = asUser(r, token)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d %q, want %d", rec.Code, rec.Body.String(), want)
	}
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

// unstructuredList answers a dynamic-client LIST.
func unstructuredList(apiVersion, kind string, items ...map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if items == nil {
			items = []map[string]any{}
		}
		writeObj(w, map[string]any{"apiVersion": apiVersion, "kind": kind + "List", "metadata": map[string]any{}, "items": items})
	}
}

// echoCreate answers a create by returning the posted object, optionally
// merged with status, and records its body.
func echoCreate(got *map[string]any, status map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var obj map[string]any
		_ = json.NewDecoder(r.Body).Decode(&obj)
		if got != nil {
			*got = obj
		}
		if status != nil {
			obj["status"] = status
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(obj)
	}
}

// planeDraft records which staging call a route reached and with which
// projects; the embedded interfaces panic on anything a test does not expect.
type planeDraft struct {
	Reader
	Draft

	mu    sync.Mutex
	calls []string // "Method commitProject[,otherProject]"
	raw   []byte   // the last staged spec

	drs       model.DRSGitState
	drsErr    error
	drsDraft  model.DRSDraftState
	templates map[string][]model.Template // by library name

	releaseStaged, releaseResidue []string

	declared    map[model.ObjectRef]string // what DeclaredFiles answers
	desktopsOff []string                   // namespaces DesktopsOn reads off
	desktopsErr error                      // what DesktopsOn fails with
	kinds       []schema.GroupKind         // what DeclaredKinds answers, each unplaced
	placed      []changeset.DeclaredKind   // and these, where they say
	staged      bool                       // a call staged something: Get shows a draft
}

var stagedView = model.DraftView{Base: "main", Count: 1}

func (d *planeDraft) record(call string, raw []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, call)
	d.raw = raw
	d.staged = true
}

func (d *planeDraft) only(t *testing.T, want string) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.calls) != 1 || d.calls[0] != want {
		t.Fatalf("draft calls = %q, want [%q]", d.calls, want)
	}
	d.calls = nil
}

func (d *planeDraft) none(t *testing.T) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.calls) != 0 {
		t.Fatalf("draft reached: %q", d.calls)
	}
}

func (d *planeDraft) DRSState(project.ProjectInfo) (model.DRSGitState, error) {
	return d.drs, d.drsErr
}

func (d *planeDraft) DRSDraft(auth.Identity, project.ProjectInfo) (model.DRSDraftState, error) {
	return d.drsDraft, nil
}

func (d *planeDraft) StageEnableDRS(_ auth.Identity, p project.ProjectInfo, spec json.RawMessage) (model.DraftView, error) {
	d.record("StageEnableDRS "+p.Name, spec)
	return stagedView, nil
}

func (d *planeDraft) StageDisableDRS(_ auth.Identity, p project.ProjectInfo) (model.DraftView, error) {
	d.record("StageDisableDRS "+p.Name, nil)
	return stagedView, nil
}

func (d *planeDraft) Templates(p project.ProjectInfo) []model.Template {
	return d.templates[p.Name]
}

func (d *planeDraft) StageDeployFromTemplate(_ auth.Identity, target, lib project.ProjectInfo, _ model.DeployTemplateRequest) (model.DraftView, error) {
	d.record("StageDeployFromTemplate "+target.Name+","+lib.Name, nil)
	return stagedView, nil
}

func (d *planeDraft) StageSaveTemplate(_ auth.Identity, commit, source project.ProjectInfo, _ model.SaveTemplateRequest) (model.DraftView, error) {
	d.record("StageSaveTemplate "+commit.Name+","+source.Name, nil)
	return stagedView, nil
}

func (d *planeDraft) StageUpdateTemplate(_ auth.Identity, commit project.ProjectInfo, _ model.UpdateTemplateRequest) (model.DraftView, error) {
	d.record("StageUpdateTemplate "+commit.Name, nil)
	return stagedView, nil
}

// The tenancy stagers read each namespace through live first, as the
// coordinator does, so the claim gate the handler binds there runs.

func (d *planeDraft) StageCreateNamespace(_ auth.Identity, commit, join project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces) (model.DraftView, error) {
	var p struct{ Name string }
	_ = json.Unmarshal(spec, &p)
	if _, err := live(p.Name); err != nil {
		return model.DraftView{}, err
	}
	d.record("StageCreateNamespace "+commit.Name+","+join.Name, spec)
	return stagedView, nil
}

func (d *planeDraft) StageCreateProject(_ auth.Identity, commit project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces, exists changeset.ProjectExists) (model.DraftView, error) {
	var p struct{ Name, Namespace string }
	_ = json.Unmarshal(spec, &p)
	if p.Namespace == "" {
		p.Namespace = p.Name
	}
	if _, err := live(p.Namespace); err != nil {
		return model.DraftView{}, err
	}
	if exists(p.Name) {
		return model.DraftView{}, fmt.Errorf("%w: that project already exists", model.ErrConflict)
	}
	d.record("StageCreateProject "+commit.Name, spec)
	return stagedView, nil
}

func (d *planeDraft) PreviewCreate(_ auth.Identity, commit project.ProjectInfo, resource draft.Resource, spec json.RawMessage) (model.StagePreview, error) {
	d.record("PreviewCreate "+commit.Name+" "+string(resource), spec)
	return model.StagePreview{Project: commit.Name}, nil
}

// The tenancy previews read through live and exists as their stages do, so a
// dry run meets the same claim gate and the same refusals.

func (d *planeDraft) PreviewCreateNamespace(_ auth.Identity, commit, join project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces) (model.StagePreview, error) {
	var p struct{ Name string }
	_ = json.Unmarshal(spec, &p)
	if _, err := live(p.Name); err != nil {
		return model.StagePreview{}, err
	}
	d.record("PreviewCreateNamespace "+commit.Name+","+join.Name, spec)
	return model.StagePreview{Project: commit.Name}, nil
}

func (d *planeDraft) PreviewCreateProject(_ auth.Identity, commit project.ProjectInfo, spec json.RawMessage, live changeset.LiveNamespaces, exists changeset.ProjectExists) (model.StagePreview, error) {
	var p struct{ Name, Namespace string }
	_ = json.Unmarshal(spec, &p)
	if p.Namespace == "" {
		p.Namespace = p.Name
	}
	if _, err := live(p.Namespace); err != nil {
		return model.StagePreview{}, err
	}
	if exists(p.Name) {
		return model.StagePreview{}, fmt.Errorf("%w: that project already exists", model.ErrConflict)
	}
	d.record("PreviewCreateProject "+commit.Name, spec)
	return model.StagePreview{Project: commit.Name}, nil
}

func (d *planeDraft) AdoptProject(_ auth.Identity, commit, target project.ProjectInfo, owners []string, live changeset.LiveNamespaces) (model.DraftView, error) {
	for _, ns := range target.Namespaces {
		if _, err := live(ns); err != nil {
			return model.DraftView{}, err
		}
	}
	d.record("AdoptProject "+commit.Name+","+target.Name+" "+strings.Join(owners, "+"), nil)
	return stagedView, nil
}

func (d *planeDraft) PreviewAdoptProject(_ auth.Identity, commit, target project.ProjectInfo, _ []string, live changeset.LiveNamespaces) (model.RepoPlan, error) {
	for _, ns := range target.Namespaces {
		if _, err := live(ns); err != nil {
			return model.RepoPlan{}, err
		}
	}
	d.record("PreviewAdoptProject "+commit.Name+","+target.Name, nil)
	return model.RepoPlan{Action: model.RepoCreate}, nil
}

func (d *planeDraft) StageSyncAccess(_ auth.Identity, commit, target project.ProjectInfo) (model.DraftView, error) {
	d.record("StageSyncAccess "+commit.Name+","+target.Name, nil)
	return stagedView, nil
}

func (d *planeDraft) StagePublishing(_ auth.Identity, commit, target project.ProjectInfo, _ changeset.PublishTarget) (model.DraftView, error) {
	d.record("StagePublishing "+commit.Name+","+target.Name, nil)
	return stagedView, nil
}

func (d *planeDraft) StagePublishNamespace(_ auth.Identity, commit, target project.ProjectInfo, _ changeset.PublishTarget, _ changeset.LiveNamespaces) (model.DraftView, error) {
	d.record("StagePublishNamespace "+commit.Name+","+target.Name, nil)
	return stagedView, nil
}

func (d *planeDraft) StageDesktops(_ auth.Identity, commit, target project.ProjectInfo, ns string) (model.DraftView, error) {
	d.record("StageDesktops "+commit.Name+","+target.Name+" "+ns, nil)
	return stagedView, nil
}

func (d *planeDraft) ReleaseDeclared(_ auth.Identity, commit, target project.ProjectInfo) ([]string, []string, error) {
	d.record("ReleaseDeclared "+commit.Name+","+target.Name, nil)
	return d.releaseStaged, d.releaseResidue, nil
}

func (d *planeDraft) StageCreate(_ auth.Identity, p project.ProjectInfo, res draft.Resource, spec json.RawMessage) (model.DraftView, error) {
	d.record("StageCreate "+p.Name+" "+string(res), spec)
	return stagedView, nil
}

func (d *planeDraft) DeclaredFiles(project.ProjectInfo) (map[model.ObjectRef]string, error) {
	return d.declared, nil
}

// A caller's draft branch is their name; "revert/<user>" and "legacy-<user>"
// stand for the revert branches OwnsProposal also gives them.
func (d *planeDraft) OwnsProposal(id auth.Identity, _ project.ProjectInfo, branch string) bool {
	return branch == id.Username || branch == "revert/"+id.Username || branch == "legacy-"+id.Username
}

func (d *planeDraft) ProposedBranch(id auth.Identity, _ project.ProjectInfo) string {
	return id.Username
}

func (d *planeDraft) DeclaredKinds(project.ProjectInfo) ([]changeset.DeclaredKind, error) {
	out := slices.Clone(d.placed)
	for _, k := range d.kinds {
		out = append(out, changeset.DeclaredKind{GroupKind: k, Unplaced: true})
	}
	return out, nil
}

// The Needs answer nothing: a test of what the gate asks runs a real
// coordinator (coordinator_test.go).
func (d *planeDraft) ProjectNeeds(project.ProjectInfo, json.RawMessage) ([]changeset.Access, error) {
	return nil, nil
}
func (d *planeDraft) NamespaceNeeds(project.ProjectInfo, project.ProjectInfo, json.RawMessage) ([]changeset.Access, error) {
	return nil, nil
}
func (d *planeDraft) AdoptNeeds(project.ProjectInfo, project.ProjectInfo, []string) ([]changeset.Access, error) {
	return nil, nil
}
func (d *planeDraft) SyncAccessNeeds(project.ProjectInfo, project.ProjectInfo) ([]changeset.Access, error) {
	return nil, nil
}
func (d *planeDraft) PublishingNeeds(project.ProjectInfo, project.ProjectInfo, changeset.PublishTarget) (changeset.PublishPlan, []changeset.Access, error) {
	return changeset.PublishPlan{}, nil, nil
}
func (d *planeDraft) PublishNamespaceNeeds(project.ProjectInfo, project.ProjectInfo, changeset.PublishTarget) ([]changeset.Access, error) {
	return nil, nil
}
func (d *planeDraft) DesktopsNeeds(project.ProjectInfo, project.ProjectInfo, string) (bool, []changeset.Access, error) {
	return false, nil, nil
}

// DesktopsOn reads desktops on wherever desktopsOff does not name, and
// fails with desktopsErr when set.
func (d *planeDraft) DesktopsOn(_ project.ProjectInfo, ns string) (bool, error) {
	return !slices.Contains(d.desktopsOff, ns), d.desktopsErr
}

// ClassUsable lets every class be used wherever desktops are on.
func (d *planeDraft) ClassUsable(proj project.ProjectInfo, ns, _ string) (bool, error) {
	return d.DesktopsOn(proj, ns)
}

func (d *planeDraft) ReleaseNeeds(project.ProjectInfo, project.ProjectInfo) ([]changeset.Access, []string, error) {
	return nil, d.releaseResidue, nil
}
func (d *planeDraft) EnableDRSNeeds(project.ProjectInfo, json.RawMessage) ([]changeset.Access, error) {
	return nil, nil
}
func (d *planeDraft) DisableDRSNeeds(project.ProjectInfo) ([]changeset.Access, error) {
	return nil, nil
}

// ResyncNeeds is the object's create carrying itself, as the coordinator
// states what Argo applying it does.
func (d *planeDraft) ResyncNeeds(_ project.ProjectInfo, k model.Kind, ns, name string) ([]changeset.Access, error) {
	return []changeset.Access{{Verb: "create", Group: k.Group, Resource: k.Plural, Namespace: ns, Name: name, Object: "{}"}}, nil
}

func (d *planeDraft) Discard(auth.Identity, project.ProjectInfo) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.staged = false
	return nil
}

func (d *planeDraft) Get(auth.Identity, project.ProjectInfo) (model.DraftView, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.staged {
		return model.DraftView{Base: "main"}, nil
	}
	return stagedView, nil
}

func (d *planeDraft) Holds(auth.Identity, project.ProjectInfo) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.staged, nil
}

// syncedApps is the Application snapshot over fc's applications, which must
// hold one naming a repo. Call after server.
func (fc *fakeCluster) syncedApps() *argo.Snapshot {
	t := fc.t
	t.Helper()
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	kc := fmt.Sprintf("apiVersion: v1\nkind: Config\nclusters:\n- name: t\n  cluster: {server: %s, insecure-skip-tls-verify: true}\ncontexts:\n- name: t\n  context: {cluster: t, user: t}\ncurrent-context: t\nusers:\n- name: t\n  user: {token: sa-token}\n", fc.srv.URL)
	if err := os.WriteFile(kubeconfig, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	ac, err := argo.NewSAClient(kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	snap := argo.NewSnapshot(ac, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	snap.Run(ctx)
	for deadline := time.Now().Add(10 * time.Second); len(snap.ProjectDrift()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the Applications never synced")
		}
	}
	return snap
}
