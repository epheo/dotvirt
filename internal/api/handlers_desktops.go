package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/epheo/dotvirt/internal/argo"
	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
)

// handleDesktops serves the desktops' live state in the caller's project
// namespaces, narrowed by ?project= or ?namespace=, and what git declares of
// them. Any caller may ask; each kind shows where the caller may list it.
func (s *Server) handleDesktops(w http.ResponseWriter, r *http.Request) {
	sc, nss, ok := s.containerScope(w, r)
	if !ok {
		return
	}
	v, err := s.viewFor(r.Context(), sc.id, sc.cluster)
	if err != nil {
		fail(w, err)
		return
	}
	// Whether the caller lists a kind anywhere reads its whole view: a page
	// narrowed to a namespace it lists nothing in still says what it may not
	// list there.
	projects := s.resolver.Resolve(s.state.Namespaces(), v.names)
	readable, unlisted := s.desktopsReadable(v, nss, repoNamespaces(projects))
	out := s.desktops.Overview(readable, unlisted)
	s.desktopsGitFor(r.Context(), sc.id, sc.cluster, projects, readable).declare(&out)
	writeJSON(w, out)
}

// desktopsReadable is what the caller may list: each namespaced kind in scope,
// and the classes cluster-wide. For a caller who may list some kind in all or
// the classes, unlisted are the kinds it may not list in each namespace of
// scope, and the classes when it may not list them. Both come from its own
// rights, asked whether rows exist or not, which a review would tell it
// anyway: no answer depends on objects it may not read. A caller who may list
// none gets neither. Not readKinds: the view would then review them for every
// token, on clusters with no desktops too.
func (s *Server) desktopsReadable(v callerView, scope, all []string) (readable map[desktops.Kind]bool, unlisted []desktops.Kind) {
	if !s.desktops.Started() {
		return nil, nil
	}
	classes := desktops.Kind{Resource: desktops.GVRClass.Resource}
	readable = map[desktops.Kind]bool{}
	if v.lists(ssarRef{desktops.Group, desktops.GVRClass.Resource}, "") {
		readable[classes] = true
	}
	for _, gvr := range desktops.Namespaced {
		for _, ns := range v.listsIn(ssarRef{gvr.Group, gvr.Resource}, scope) {
			readable[desktops.Kind{Namespace: ns, Resource: gvr.Resource}] = true
		}
	}
	if len(readable) == 0 && !s.listsAnyDesktopKind(v, all) {
		return nil, nil
	}
	if !readable[classes] {
		unlisted = append(unlisted, classes)
	}
	for _, ns := range scope {
		for _, gvr := range desktops.Namespaced {
			if k := (desktops.Kind{Namespace: ns, Resource: gvr.Resource}); !readable[k] {
				unlisted = append(unlisted, k)
			}
		}
	}
	return readable, unlisted
}

// listsAnyDesktopKind reports whether the caller may list a namespaced kind in
// one of namespaces. The frame asks the same reviews, so they are cached.
func (s *Server) listsAnyDesktopKind(v callerView, namespaces []string) bool {
	for _, gvr := range desktops.Namespaced {
		if len(v.listsIn(ssarRef{gvr.Group, gvr.Resource}, namespaces)) > 0 {
			return true
		}
	}
	return false
}

// desktopsGit is what one caller's desktops pull tells of git beside the rows
// readable shows. A pool's file and a desktop's go to whoever reads it, as the
// object routes read its own document to them; a class's to who may create
// classes, the readers of its object routes, who alone read its apply error.
// A pool's or a desktop's apply error goes to who is told whether desktops
// are on in its namespace: Argo CD's refusal of the project's account says
// it, and names that account.
type desktopsGit struct {
	drift   func(kind, namespace, name string) (argo.Drift, bool)
	file    func(kind, namespace, name string) string
	authors bool
	// inGit is each pool and desktop made one by one the caller's repos
	// declare where readable lists its kind, and the cluster does not run,
	// by its file.
	inGit map[model.ObjectRef]string
	// told is, by namespace where readable lists a pool or a desktop,
	// whether the caller reads their apply errors there.
	told map[string]bool
}

func (s *Server) desktopsGitFor(ctx context.Context, id auth.Identity, c *cluster.Client, projects []project.ProjectInfo, readable map[desktops.Kind]bool) desktopsGit {
	authors := readable[desktops.Kind{Resource: desktops.GVRClass.Resource}] && s.cfg.PlatformRepo != "" &&
		s.capable(ctx, id, c, kindAction(verbCreate, model.KindVdiClass, ""))
	declared := s.declaredDesktops(projects, readable)
	inGit := map[model.ObjectRef]string{}
	for _, ref := range s.desktops.NotRunning(slices.Collect(maps.Keys(declared))) {
		inGit[ref] = declared[ref]
	}
	told := map[string]bool{}
	for k := range readable {
		if k.Namespace == "" || k.Resource == desktops.GVRClaim.Resource {
			continue
		}
		if _, ok := told[k.Namespace]; !ok {
			told[k.Namespace] = s.tellsDesktopsOff(ctx, id, c, k.Namespace)
		}
	}
	return desktopsGit{drift: s.driftFor, file: s.declaredIn(projects, authors), authors: authors, inGit: inGit, told: told}
}

// tellsDesktopsOff reports whether the caller is told whether desktops are
// on in ns, as NamespaceCaps.DesktopsOff is: who may list its rolebindings,
// or create or update a pool or a desktop there. A failed review tells none.
func (s *Server) tellsDesktopsOff(ctx context.Context, id auth.Identity, c *cluster.Client, ns string) bool {
	acts := []action{kindAction(verbList, model.KindRB, ns)}
	for _, k := range []model.Kind{model.KindVdiPool, model.KindVdiInstance} {
		acts = append(acts, kindAction(verbCreate, k, ns), kindAction(verbUpdate, k, ns))
	}
	ok, _ := s.anyAllowed(ctx, id, c, acts)
	return ok
}

// desktopErrorForReaders stands in for a pool's or a desktop's apply error to
// a reader not told whether desktops are on there.
const desktopErrorForReaders = "Argo CD could not apply it; a project admin can read why"

// applyError is Argo CD's apply error of a pool or a desktop in ns as the
// caller reads it.
func (g desktopsGit) applyError(ns, message string) string {
	if message == "" || g.told[ns] {
		return message
	}
	return desktopErrorForReaders
}

// declaredResource is the resource of each kind a project's repo declares
// of DeskuBe's.
var declaredResource = map[string]string{
	model.KindVdiPool.Kind:     desktops.GVRPool.Resource,
	model.KindVdiInstance.Kind: desktops.GVRInstance.Resource,
}

// declaredDesktops is each pool and desktop made one by one that projects'
// repos declare in their own namespaces, where readable lists its kind, by
// its file: the git half the pull joins to what runs.
func (s *Server) declaredDesktops(projects []project.ProjectInfo, readable map[desktops.Kind]bool) map[model.ObjectRef]string {
	lists := func(ns string) bool {
		return readable[desktops.Kind{Namespace: ns, Resource: desktops.GVRPool.Resource}] ||
			readable[desktops.Kind{Namespace: ns, Resource: desktops.GVRInstance.Resource}]
	}
	out := map[model.ObjectRef]string{}
	for _, p := range projects {
		if p.Repo == "" || p.Error != "" || !slices.ContainsFunc(p.Namespaces, lists) {
			continue
		}
		files, err := s.reader.DeclaredFiles(p)
		if err != nil {
			continue
		}
		for ref, file := range files {
			resource, ok := declaredResource[ref.Kind]
			if ok && slices.Contains(p.Namespaces, ref.Namespace) && readable[desktops.Kind{Namespace: ref.Namespace, Resource: resource}] {
				out[ref] = file
			}
		}
	}
	return out
}

// classErrorForReaders stands in for a class's apply error to a reader who
// may not author classes: Argo CD's message is the platform repo's.
const classErrorForReaders = "the platform could not apply this class"

// declare sets each class's, pool's and desktop made one by one's file and
// drift in out, and lists each pool and desktop git declares that does not
// run, once out is synced. A pooled desktop gets neither: no repo declares
// it.
func (g desktopsGit) declare(out *model.Desktops) {
	for i := range out.Classes {
		c := &out.Classes[i]
		c.SourceFile = g.file(model.KindVdiClass.Kind, "", c.Name)
		if d, ok := g.drift(model.KindVdiClass.Kind, "", c.Name); ok {
			c.Sync, c.Health, c.SyncError = d.Sync, d.Health, d.Message
			if !g.authors && c.SyncError != "" {
				c.SyncError = classErrorForReaders
			}
		}
	}
	for i := range out.Pools {
		p := &out.Pools[i]
		p.SourceFile = g.file(model.KindVdiPool.Kind, p.Namespace, p.Name)
		if d, ok := g.drift(model.KindVdiPool.Kind, p.Namespace, p.Name); ok {
			p.Sync, p.Health, p.SyncError = d.Sync, d.Health, g.applyError(p.Namespace, d.Message)
		}
	}
	for i := range out.Desktops {
		d := &out.Desktops[i]
		if d.Pooled {
			continue
		}
		d.SourceFile = g.file(model.KindVdiInstance.Kind, d.Namespace, d.Name)
		if dr, ok := g.drift(model.KindVdiInstance.Kind, d.Namespace, d.Name); ok {
			d.Sync, d.Health, d.SyncError = dr.Sync, dr.Health, g.applyError(d.Namespace, dr.Message)
		}
	}
	if !out.Synced {
		return
	}
	for ref, file := range g.inGit {
		row := model.DesktopInGit{Resource: declaredResource[ref.Kind], Namespace: ref.Namespace, Name: ref.Name, SourceFile: file}
		if d, ok := g.drift(ref.Kind, ref.Namespace, ref.Name); ok {
			row.Sync, row.Health, row.SyncError, row.SyncStalled = d.Sync, d.Health, g.applyError(ref.Namespace, d.Message), d.Stalled
		}
		out.InGit = append(out.InGit, row)
	}
	slices.SortFunc(out.InGit, func(a, b model.DesktopInGit) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Resource, b.Resource), strings.Compare(a.Name, b.Name))
	})
}

// notRunning refuses a create form's class, pool or desktop of gvr when one
// runs under its name: git would declare a new spec over it, one DeskuBe may
// refuse at sync (a desktop's owner is set once), where its page adopts it or
// edits it. Told past the route's gate: the apiserver tells whoever may
// create the kind there that a name is taken too.
func (s *Server) notRunning(gvr schema.GroupVersionResource, noun string) func(context.Context, []byte) error {
	return func(_ context.Context, raw []byte) error {
		var at struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		}
		if s.desktops == nil || json.Unmarshal(raw, &at) != nil || !s.desktops.Runs(gvr, at.Namespace, at.Name) {
			return nil
		}
		where := ""
		if at.Namespace != "" {
			where = " in " + at.Namespace
		}
		return fmt.Errorf("%w: %s %s runs%s already: open its page to change it, or pick another name", model.ErrConflict, noun, at.Name, where)
	}
}
