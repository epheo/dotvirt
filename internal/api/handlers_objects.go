package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/internal/tasks"
	"github.com/epheo/dotvirt/internal/validate"
)

// The object routes act on one git-declared object of the network family, or
// of the Adopted resources (desktop classes, pools and desktops), by the
// identity its draft entry carries: /api/objects/{resource}/{namespace}/{name},
// namespace "cluster" for a cluster-scoped one. They resolve their tier exactly
// as the matching create route does - a namespaced object to the tenant project
// owning its namespace, a cluster-scoped one to the platform repo - and a
// write opens on its own verb over the resource's kinds (objectActions).

// objectScope is the preamble of every object route: the resource, its
// identity, and the tier resolved from its scope in the kind table. verbs are
// the write's, any of which opens it; none is a read, for which a
// cluster-scoped object needs the authority to author its kind and to list
// it, and a tenant one only the namespace's visibility. A name no object can
// carry goes no further: a route may record it.
func (s *Server) objectScope(w http.ResponseWriter, r *http.Request, verbs ...string) (sc scope, resource, ns, name string, ok bool) {
	resource, ns, name = r.PathValue("resource"), r.PathValue("namespace"), r.PathValue("name")
	if err := validate.RequireObjectName("name", name); err != nil {
		fail(w, err)
		return sc, "", "", "", false
	}
	res, known := model.LookupResource(resource)
	if !known || !res.NetworkFamily && !res.Adopted {
		fail(w, invalid(fmt.Errorf("object routes do not take %s", model.ResourceNoun(resource))))
		return sc, "", "", "", false
	}
	if slices.Contains(verbs, verbCreate) || slices.Contains(verbs, verbUpdate) {
		var kinds []model.Kind
		for _, k := range res.Kinds {
			if k.ClusterScoped == (ns == model.ClusterScopeNS) {
				kinds = append(kinds, k)
			}
		}
		if !s.gateServed(w, r, kinds...) {
			return sc, "", "", "", false
		}
	}
	if ns == model.ClusterScopeNS {
		kind, clusterScoped := res.ClusterKind()
		if !clusterScoped {
			fail(w, invalid(fmt.Errorf("cluster scope does not hold %s", model.ResourceNoun(resource))))
			return sc, "", "", "", false
		}
		if len(verbs) == 0 {
			sc, ok = s.platformScopeWith(w, r, func(ctx context.Context, id auth.Identity, c *cluster.Client) (bool, error) {
				_, ok, err := s.allowed(ctx, id, c, append(kindAction(verbCreate, kind, ""), kindAction(verbList, kind, "")...))
				return ok, err
			}, "not authorized to create and list "+kind.Plural)
		} else {
			sc, ok = s.platformScopeWith(w, r, func(ctx context.Context, id auth.Identity, c *cluster.Client) (bool, error) {
				return s.anyAllowed(ctx, id, c, objectActions(verbs, resource, ns))
			}, fmt.Sprintf("not authorized to %s %s", strings.Join(verbs, " or "), kind.Plural))
		}
		return sc, resource, ns, name, ok
	}
	if !res.Namespaced() {
		fail(w, invalid(fmt.Errorf("a namespace does not hold %s", model.ResourceNoun(resource))))
		return sc, "", "", "", false
	}
	sc, ok = s.resolveProject(w, r, byNamespace(ns))
	if !ok {
		return sc, "", "", "", false
	}
	if len(verbs) == 0 {
		return sc, resource, ns, name, s.gateAny(w, r, sc, objectActions([]string{verbList}, resource, ns))
	}
	return sc, resource, ns, name, s.gateAny(w, r, sc, objectActions(verbs, resource, ns))
}

// readKinds is the kinds of resource the caller may list where an object at
// ns lives, once objectScope opened its read: a read looks the object up
// among these alone. A network opens on a list of any of its namespaced kinds,
// so one of a kind the caller may not list must answer as an undeclared one
// does, never as a refusal that names its kind. A cluster-scoped object's one
// kind was gated whole.
func (s *Server) readKinds(r *http.Request, sc scope, resource, ns string) []model.Kind {
	res, _ := model.LookupResource(resource)
	if ns == model.ClusterScopeNS {
		k, _ := res.ClusterKind()
		return []model.Kind{k}
	}
	var kinds []model.Kind
	for _, k := range res.Kinds {
		if !k.ClusterScoped && s.capable(r.Context(), sc.id, sc.cluster, kindAction(verbList, k, ns)) {
			kinds = append(kinds, k)
		}
	}
	return kinds
}

// handleObjectSpec reads a declared object back as the spec its form edits:
// its file to a reader of the whole repo, its own document to anyone else.
func (s *Server) handleObjectSpec(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r)
	if !ok {
		return
	}
	spec, err := s.reader.ObjectSpec(sc.proj, resource, s.readKinds(r, sc, resource, ns), ns, name, s.readsWholeRepo(r.Context(), sc))
	respond(w, spec, err)
}

// handleObjectUpdateManifest stages a declared object's manifest replaced
// verbatim, the edit for what its form has no field for, or a desktop
// kind's edit form laid over it.
func (s *Server) handleObjectUpdateManifest(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r, verbUpdate)
	if !ok {
		return
	}
	req, ok := decode[model.UpdateManifestRequest](w, r)
	if !ok {
		return
	}
	switch {
	case req.YAML != "" && len(req.Spec) > 0:
		fail(w, invalid(errors.New("send yaml or spec, not both")))
		return
	case len(req.Spec) > 0:
		view, err := s.draft.StageObjectForm(sc.id, sc.proj, resource, ns, name, req.Spec, req.BaseBlob)
		respond(w, view, err)
		return
	case req.YAML == "":
		fail(w, invalid(errors.New("yaml is required")))
		return
	}
	if draft.Resource(resource) == draft.ResourceEgressFirewall {
		if err := s.wildcardsResolved(r.Context(), egressDNSNames(req.YAML)); err != nil {
			fail(w, err)
			return
		}
	}
	view, err := s.draft.StageUpdateManifest(sc.id, sc.proj, resource, ns, name, req)
	respond(w, view, err)
}

// handleObjectDelete stages the removal of a declared object's manifest - the
// same draft-only path as a VM delete; Argo prunes the object on merge. A
// pool's desktop is refused as adopting it is: giving it back is its claim's
// act.
func (s *Server) handleObjectDelete(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r, verbDelete)
	if !ok {
		return
	}
	if draft.Resource(resource) == draft.ResourceDesktop && s.pooledDesktop(r.Context(), sc, ns, name) {
		fail(w, invalid(fmt.Errorf("%s/%s is a pool's desktop: DeskuBe makes it, and giving it back deletes it", ns, name)))
		return
	}
	view, err := s.draft.StageDelete(sc.id, sc.proj, resource, ns, name)
	respond(w, view, err)
}

// handleObjectRemoval tells whoever may delete a declared pool, desktop made
// one by one or class what deleting it takes (model.DesktopRemoval): git's
// facts where the caller may list the kind, a class's file to its authors
// alone as the desktops pull tells it, the pool's held seats where it may
// list pools there, and of the desktops and pools naming a class those it
// may list. It reads git's index and the snapshot, never the cluster.
func (s *Server) handleObjectRemoval(w http.ResponseWriter, r *http.Request) {
	switch draft.Resource(r.PathValue("resource")) {
	case draft.ResourceDesktop, draft.ResourceDesktopPool, draft.ResourceDesktopClass:
	default:
		fail(w, invalid(errors.New("only a pool, a desktop made one by one or a desktop class tells what deleting it takes")))
		return
	}
	sc, resource, ns, name, ok := s.objectScope(w, r, verbDelete)
	if !ok {
		return
	}
	ctx := r.Context()
	if draft.Resource(resource) == draft.ResourceDesktop && s.pooledDesktop(ctx, sc, ns, name) {
		fail(w, invalid(fmt.Errorf("%s/%s is a pool's desktop: DeskuBe makes it, and giving it back deletes it", ns, name)))
		return
	}
	var out model.DesktopRemoval
	res, _ := model.LookupResource(resource)
	k := res.Kinds[0]
	scope := model.ObjectNamespace(ns)
	told := s.capable(ctx, sc.id, sc.cluster, kindAction(verbList, k, scope))
	if told && draft.Resource(resource) == draft.ResourceDesktopClass {
		told = s.capable(ctx, sc.id, sc.cluster, kindAction(verbCreate, k, ""))
	}
	if told {
		spec, err := s.reader.ObjectSpec(sc.proj, resource, []model.Kind{k}, ns, name, s.readsWholeRepo(ctx, sc))
		if err != nil {
			fail(w, err)
			return
		}
		var held struct {
			Owner  string `json:"owner"`
			Closed bool   `json:"closed"`
		}
		_ = json.Unmarshal(spec.Spec, &held)
		out.SourceFile, out.Owner, out.Closed = spec.SourceFile, held.Owner, held.Closed
	}
	if s.desktops == nil {
		respond(w, out, nil)
		return
	}
	v, err := s.viewFor(ctx, sc.id, sc.cluster)
	if err != nil {
		fail(w, err)
		return
	}
	switch draft.Resource(resource) {
	case draft.ResourceDesktopPool:
		if v.lists(ssarDesktopPools, ns) {
			p, runs := s.desktops.Pool(ns, name)
			out.Counted, out.Held = runs, p.Counts.Held
		}
	case draft.ResourceDesktopClass:
		desks, pools, known := s.desktops.NamingClass(name)
		out.Known = known
		for _, d := range desks {
			if v.lists(ssarDesktops, d.Namespace) {
				out.Desktops = append(out.Desktops, model.DesktopUse{Namespace: d.Namespace, Name: d.Name, Pool: d.Pool})
			}
		}
		for _, p := range pools {
			if v.lists(ssarDesktopPools, p.Namespace) {
				out.Pools = append(out.Pools, model.DesktopUse{Namespace: p.Namespace, Name: p.Name})
			}
		}
		out.Unlisted = !v.lists(ssarDesktops, "") || !v.lists(ssarDesktopPools, "")
	}
	respond(w, out, nil)
}

// handleObjectClosed stages a declared pool's spec.closed, closing or
// reopening it in git: an edit of it, opened as its manifest editor is.
// Closed, it gives no seat to a claim holding none, the first step of
// draining it before it is deleted.
func (s *Server) handleObjectClosed(w http.ResponseWriter, r *http.Request) {
	if draft.Resource(r.PathValue("resource")) != draft.ResourceDesktopPool {
		fail(w, invalid(errors.New("only a pool is closed or reopened in git")))
		return
	}
	sc, _, ns, name, ok := s.objectScope(w, r, verbUpdate)
	if !ok {
		return
	}
	req, ok := decode[model.PoolClosedRequest](w, r)
	if !ok {
		return
	}
	if req.Closed == nil {
		fail(w, invalid(errors.New("closed is required")))
		return
	}
	view, err := s.draft.StagePoolClosed(sc.id, sc.proj, ns, name, *req.Closed)
	respond(w, view, err)
}

// handleObjectAdopt stages one running object: the namespace (or cluster)
// capture, narrowed to the object asked for. Adopting creates the declaring
// file, or edits it when git describes the object otherwise, so either right
// opens the route.
func (s *Server) handleObjectAdopt(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r, verbCreate, verbUpdate)
	if !ok {
		return
	}
	desktop := draft.Resource(resource) == draft.ResourceDesktop
	if desktop && s.pooledDesktop(r.Context(), sc, ns, name) {
		fail(w, fmt.Errorf("%w: %s/%s is a pool's desktop: DeskuBe makes it, and git declares its pool", model.ErrInvalid, ns, name))
		return
	}
	objs, unreadable, ok := s.captureAdoptable(w, r, sc, model.ObjectNamespace(ns))
	if !ok {
		return
	}
	kinds := draft.Resource(resource).Kinds()
	var picked []model.Adoptable
	for _, o := range objs {
		if o.Name == name && slices.Contains(kinds, o.Kind) {
			picked = append(picked, o)
		}
	}
	if len(picked) != 1 {
		fail(w, fmt.Errorf("%w: %s/%s is not running, or something else manages it", model.ErrNotFound, ns, name))
		return
	}
	result, err := s.draft.AdoptObject(sc.id, sc.proj, picked[0])
	respond(w, withUnreadable(result, ns, unreadable, nil), err)
}

// pooledDesktop reports whether the snapshot holds desktop ns/name as a
// pool's, told only to a caller who may list the desktops there: the capture
// skips one, so its refusal would otherwise read as not running.
func (s *Server) pooledDesktop(ctx context.Context, sc scope, ns, name string) bool {
	if s.desktops == nil || !s.capable(ctx, sc.id, sc.cluster, ask(verbList, ssarDesktops, ns)) {
		return false
	}
	d, ok := s.desktops.Instance(ns, name)
	return ok && d.Pooled
}

// handleObjectHistory lists the merged changes to one declared object's file,
// to a reader of that object alone only those changing it.
func (s *Server) handleObjectHistory(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r)
	if !ok {
		return
	}
	whole := s.readsWholeRepo(r.Context(), sc)
	commits, err := s.reader.ObjectHistory(sc.proj, s.readKinds(r, sc, resource, ns), ns, name, 10, whole)
	respondHistory(w, whole, commits, err)
}

// handleObjectChange is one declared object's own change in one commit of its
// history, to whoever reads that history.
func (s *Server) handleObjectChange(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r)
	if !ok {
		return
	}
	hash, ok := pathHash(w, r)
	if !ok {
		return
	}
	change, err := s.reader.ObjectChange(sc.proj, s.readKinds(r, sc, resource, ns), ns, name, hash)
	respond(w, change, err)
}

// handleObjectRestore stages one declared object's file as a past commit held it.
func (s *Server) handleObjectRestore(w http.ResponseWriter, r *http.Request) {
	sc, resource, ns, name, ok := s.objectScope(w, r, verbUpdate)
	if !ok {
		return
	}
	hash, ok := hashBody(w, r)
	if !ok {
		return
	}
	result, err := s.draft.RestoreVersion(sc.id, sc.proj, resource, ns, name, hash)
	respond(w, result, err)
}

// handleObjectRunning stages a declared desktop's spec.running, turning it on
// or off in git: an edit of it, opened as its manifest editor is. A pool's
// desktop is refused as adopting it is: its claim starts and stops it.
func (s *Server) handleObjectRunning(w http.ResponseWriter, r *http.Request) {
	if draft.Resource(r.PathValue("resource")) != draft.ResourceDesktop {
		fail(w, invalid(errors.New("only a desktop made one by one is turned on or off in git")))
		return
	}
	sc, _, ns, name, ok := s.objectScope(w, r, verbUpdate)
	if !ok {
		return
	}
	req, ok := decode[model.DesktopRunningRequest](w, r)
	if !ok {
		return
	}
	if req.Running == nil {
		fail(w, invalid(errors.New("running is required")))
		return
	}
	if s.pooledDesktop(r.Context(), sc, ns, name) {
		fail(w, invalid(fmt.Errorf("%s/%s is a pool's desktop: the claim holding it starts and stops it", ns, name)))
		return
	}
	view, err := s.draft.StageDesktopRunning(sc.id, sc.proj, ns, name, *req.Running)
	respond(w, view, err)
}

// handleObjectResync syncs a declared pool, or desktop made one by one, alone
// from git through the VMs' Resync: what applies it once Argo CD gave up on
// the revision declaring it. It opens on the right to change it; the
// coordinator weighs what the sync applies under the caller's token beside
// the escalation.
func (s *Server) handleObjectResync(w http.ResponseWriter, r *http.Request) {
	kind := map[draft.Resource]model.Kind{draft.ResourceDesktopPool: model.KindVdiPool, draft.ResourceDesktop: model.KindVdiInstance}
	k, ok := kind[draft.Resource(r.PathValue("resource"))]
	if !ok {
		fail(w, invalid(errors.New("only a pool or a desktop made one by one is synced here; a VM is synced from its own page")))
		return
	}
	sc, _, ns, name, ok := s.objectScope(w, r, verbUpdate)
	if !ok {
		return
	}
	result, err := s.draft.Resync(r.Context(), sc.id, sc.proj, k, ns, name)
	s.recordOp(tasks.Op{Verb: "Resync", Namespace: ns, Name: name, Desktop: k == model.KindVdiInstance, Pool: k == model.KindVdiPool,
		By: sc.id.Username, OK: err == nil})
	respond(w, result, s.withheld(r.Context(), sc, err))
}

// handlePlatformAdopt stages every cluster-scoped object the platform repo does
// not describe - the platform tier's counterpart of the namespace adoption -
// of the objects the gate would let the caller bring under git.
func (s *Server) handlePlatformAdopt(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.platformScopeGated(w, r)
	if !ok {
		return
	}
	objs, unreadable, ok := s.captureAdoptable(w, r, sc, "")
	if !ok {
		return
	}
	objs, denied, ok := s.adoptableByRight(w, r, sc, "", objs)
	if !ok {
		return
	}
	result, err := s.draft.AdoptObjects(sc.id, sc.proj, "the cluster scope", objs)
	respond(w, withUnreadable(result, "cluster scope", unreadable, denied), err)
}

// sourceFiles answers "which file declares this object" across the caller's
// projects, the platform repo included when withPlatform - the read plane's
// signal that an object can be edited or deleted from here. The repo's
// declared index is memoized per branch head, so a lookup is a cache read. A
// project the resolver flagged has no repo to read.
func (s *Server) sourceFiles(ctx context.Context, id auth.Identity, c *cluster.Client, withPlatform bool) func(kind, namespace, name string) string {
	projects, err := s.projectsFor(ctx, id, c)
	if err != nil {
		return func(string, string, string) string { return "" }
	}
	return s.declaredIn(projects, withPlatform)
}

// declaredIn is sourceFiles over projects, the caller's, each repo's index
// read once per lookup function.
func (s *Server) declaredIn(projects []project.ProjectInfo, withPlatform bool) func(kind, namespace, name string) string {
	byNS := map[string]project.ProjectInfo{}
	for _, p := range projects {
		for _, ns := range p.Namespaces {
			byNS[ns] = p
		}
	}
	read := map[string]map[model.ObjectRef]string{}
	return func(kind, namespace, name string) string {
		var p project.ProjectInfo
		if namespace == "" {
			if !withPlatform || s.cfg.PlatformRepo == "" {
				return ""
			}
			p = s.platformProject()
		} else if p = byNS[namespace]; p.Repo == "" {
			return ""
		}
		if p.Error != "" {
			return ""
		}
		files, ok := read[p.Name]
		if !ok {
			files, _ = s.reader.DeclaredFiles(p)
			read[p.Name] = files
		}
		return files[model.ObjectRef{Kind: kind, Namespace: namespace, Name: name}]
	}
}
