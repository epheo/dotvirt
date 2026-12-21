package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/model"
)

// peopleTTL is how long one caller's list of the cluster's users, of its
// groups, or of a namespace's role bindings answers that caller: a burst of
// keystrokes, or forms opened in turn, costs one list of each.
const peopleTTL = 30 * time.Second

var (
	ssarUsers  = ssarRef{cluster.GVRUsers.Group, cluster.GVRUsers.Resource}
	ssarGroups = ssarRef{cluster.GVRGroups.Group, cluster.GVRGroups.Resource}
)

// personKinds are the kinds a person is, by what lists them.
var personKinds = map[string]struct {
	gk   schema.GroupKind
	ssar ssarRef
}{
	"User":  {schema.GroupKind{Group: cluster.GVRUsers.Group, Kind: "User"}, ssarUsers},
	"Group": {schema.GroupKind{Group: cluster.GVRGroups.Group, Kind: "Group"}, ssarGroups},
}

// handlePeople answers GET /api/people?namespace=: whom the role bindings of
// namespace's project bind, as Kubernetes holds them, each namespace's told
// only to a caller who may list its role bindings, as kubectl shows them;
// and whether the cluster's users and groups are searched. Grants made
// outside the platform repo count as its own do.
func (s *Server) handlePeople(w http.ResponseWriter, r *http.Request) {
	ns := r.URL.Query().Get("namespace")
	if ns == "" {
		fail(w, invalid(errors.New("name the namespace")))
		return
	}
	sc, ok := s.resolveProject(w, r, byNamespace(ns))
	if !ok {
		return
	}
	ctx, id, c := r.Context(), sc.id, sc.cluster
	out := model.People{Project: []model.Person{}}
	out.Users, out.Groups = s.searchable(ctx, id, c, "User"), s.searchable(ctx, id, c, "Group")
	full, ok := s.projectByName(sc.proj.Name)
	if !ok {
		writeJSON(w, out)
		return
	}
	acts := make([]action, len(full.Namespaces))
	for i, n := range full.Namespaces {
		acts[i] = kindAction(verbList, model.KindRB, n)
	}
	// A namespace hidden from the caller is never named: its grants count
	// where it lists their role bindings, and nothing is said where not.
	var seen []string
	for i, lists := range s.capableAll(ctx, id, c, acts) {
		switch n := full.Namespaces[i]; {
		case lists:
			seen = append(seen, n)
		case slices.Contains(sc.proj.Namespaces, n):
			out.Unseen = append(out.Unseen, n)
		}
	}
	bound, denied, err := s.boundIn(ctx, id, c, seen)
	if err != nil {
		fail(w, err)
		return
	}
	for _, n := range denied {
		if slices.Contains(sc.proj.Namespaces, n) {
			out.Unseen = append(out.Unseen, n)
		}
	}
	slices.Sort(out.Unseen)
	out.Project = append(out.Project, bound...)
	if out.Groups && slices.ContainsFunc(out.Project, func(p model.Person) bool { return p.Kind == "Group" }) {
		// Counts are a nicety: a failed list leaves them out.
		if groups, err := s.clusterPeople(ctx, id, c, "Group"); err == nil {
			members := map[string]*int{}
			for _, g := range groups {
				members[g.Name] = g.Members
			}
			for i, p := range out.Project {
				if p.Kind == "Group" {
					out.Project[i].Members = members[p.Name]
				}
			}
		}
	}
	writeJSON(w, out)
}

// boundIn is whom the role bindings of namespaces bind, each namespace's
// listed under id's token and cached per caller for peopleTTL, at most
// authConcurrency lists at once. denied are those whose list was refused: a
// review's cached yes outlives the right it answered for.
func (s *Server) boundIn(ctx context.Context, id auth.Identity, c *cluster.Client, namespaces []string) (bound []model.Person, denied []string, err error) {
	lists := make([][]model.Person, len(namespaces))
	errs := make([]error, len(namespaces))
	var wg sync.WaitGroup
	sem := make(chan struct{}, authConcurrency)
	for i, ns := range namespaces {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			key := id.Key() + "\x00RoleBinding\x00" + ns
			if v, ok := s.people.Get(key); ok {
				lists[i] = v
				return
			}
			lists[i], errs[i] = s.people.Do(ctx, key, func(ctx context.Context) ([]model.Person, error) {
				if v, ok := s.people.Get(key); ok {
					return v, nil
				}
				at := time.Now()
				bindings, err := c.Bindings(ctx, ns)
				if err != nil {
					return nil, err
				}
				v := boundPeople(bindings)
				s.people.PutAt(key, v, at)
				return v, nil
			})
		})
	}
	wg.Wait()
	for i, err := range errs {
		if apierrors.IsForbidden(err) {
			denied = append(denied, namespaces[i])
			errs[i] = nil
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, nil, err
	}
	return mergePeople(slices.Concat(lists...)), denied, nil
}

// handlePeopleSearch answers GET /api/people/search?q=&kind=: the cluster's
// users and groups, of each kind asked (both by default), whose name or full
// name holds q, the closest first, at most model.PeopleCap. Each kind is
// read under the caller's own token, only where the cluster serves it and
// the caller may list it, from that caller's list cached for peopleTTL.
func (s *Server) handlePeopleSearch(w http.ResponseWriter, r *http.Request) {
	id, c, err := s.userCluster(r)
	if err != nil {
		fail(w, unavailable(err))
		return
	}
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		fail(w, invalid(errors.New("type part of a name")))
		return
	}
	kinds := r.URL.Query()["kind"]
	if len(kinds) == 0 {
		kinds = []string{"User", "Group"}
	}
	var all []model.Person
	for _, k := range kinds {
		pk, ok := personKinds[k]
		switch {
		case !ok:
			fail(w, invalid(fmt.Errorf("a person is a User or a Group, not %q", k)))
			return
		case !s.serves(ctx, pk.gk):
			fail(w, fmt.Errorf("%w: this cluster keeps no %s to search: type the name", model.ErrNotFound, strings.ToLower(k)+"s"))
			return
		case !s.capable(ctx, id, c, ask(verbList, pk.ssar, "")):
			act := ask(verbList, pk.ssar, "")
			fail(w, refused(act[0].String(), act))
			return
		}
		people, err := s.clusterPeople(ctx, id, c, k)
		if err != nil {
			fail(w, err)
			return
		}
		all = append(all, people...)
	}
	writeJSON(w, matchPeople(all, q))
}

// searchable reports whether the cluster serves kind and the caller may list
// it: discovery's cached answer and a cached review.
func (s *Server) searchable(ctx context.Context, id auth.Identity, c *cluster.Client, kind string) bool {
	pk := personKinds[kind]
	return s.serves(ctx, pk.gk) && s.capable(ctx, id, c, ask(verbList, pk.ssar, ""))
}

// serves reports whether discovery, as cached for every caller, found gk
// served. A failed read is no: the form then takes a typed name.
func (s *Server) serves(ctx context.Context, gk schema.GroupKind) bool {
	x, err := s.servedKinds(ctx, []schema.GroupKind{gk})
	if err != nil {
		return false
	}
	_, served, err := x.ref(gk)
	return err == nil && served
}

// clusterPeople is the cluster's users or groups as id's token lists them,
// cached per caller for peopleTTL; concurrent misses share one list.
func (s *Server) clusterPeople(ctx context.Context, id auth.Identity, c *cluster.Client, kind string) ([]model.Person, error) {
	key := id.Key() + "\x00" + kind
	if v, ok := s.people.Get(key); ok {
		return v, nil
	}
	return s.people.Do(ctx, key, func(ctx context.Context) ([]model.Person, error) {
		if v, ok := s.people.Get(key); ok {
			return v, nil
		}
		at := time.Now()
		v, err := c.People(ctx, kind)
		if err != nil {
			return nil, err
		}
		s.people.PutAt(key, v, at)
		return v, nil
	})
}

// matchPeople is those of all whose name or full name holds q, ignoring case:
// a name equal to q first, then one starting with it, then the rest, each by
// name; at most model.PeopleCap.
func matchPeople(all []model.Person, q string) model.PeopleFound {
	q = strings.ToLower(q)
	rank := func(p model.Person) int {
		name := strings.ToLower(p.Name)
		switch {
		case name == q:
			return 0
		case strings.HasPrefix(name, q):
			return 1
		case strings.Contains(name, q), strings.Contains(strings.ToLower(p.FullName), q):
			return 2
		}
		return -1
	}
	out := model.PeopleFound{Found: []model.Person{}}
	var hits []model.Person
	for _, p := range all {
		if rank(p) >= 0 {
			hits = append(hits, p)
		}
	}
	slices.SortFunc(hits, func(a, b model.Person) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind))
	})
	if len(hits) > model.PeopleCap {
		hits, out.More = hits[:model.PeopleCap], true
	}
	out.Found = append(out.Found, hits...)
	return out
}

// roleRank orders a person's roles, the widest first.
var roleRank = map[string]int{"admin": 0, "edit": 1, "view": 2}

// boundPeople are the users and groups bindings bind, with the role each
// binds them to. Accounts are not people: a ServiceAccount, and any name
// Kubernetes reserves (system:, its accounts' users and groups among them),
// are left out. A namespace's own Role reads as kubectl writes it, Role/admin:
// it may share a ClusterRole's name and grant something else.
func boundPeople(bindings []rbacv1.RoleBinding) []model.Person {
	var out []model.Person
	for _, b := range bindings {
		role := b.RoleRef.Name
		if b.RoleRef.Kind == "Role" {
			role = "Role/" + role
		}
		for _, sub := range b.Subjects {
			if sub.Kind != rbacv1.UserKind && sub.Kind != rbacv1.GroupKind || sub.Name == "" || strings.HasPrefix(sub.Name, "system:") {
				continue
			}
			out = append(out, model.Person{Kind: sub.Kind, Name: sub.Name, Roles: []string{role}})
		}
	}
	return mergePeople(out)
}

// mergePeople is each of people once, with every role its entries hold, the
// widest first; groups then users, by name.
func mergePeople(people []model.Person) []model.Person {
	byKey := map[[2]string]int{}
	var out []model.Person
	for _, p := range people {
		k := [2]string{p.Kind, p.Name}
		i, ok := byKey[k]
		if !ok {
			i = len(out)
			byKey[k] = i
			out = append(out, model.Person{Kind: p.Kind, Name: p.Name})
		}
		for _, role := range p.Roles {
			if role != "" && !slices.Contains(out[i].Roles, role) {
				out[i].Roles = append(out[i].Roles, role)
			}
		}
	}
	rank := func(role string) int {
		if r, ok := roleRank[role]; ok {
			return r
		}
		return len(roleRank)
	}
	for _, p := range out {
		slices.SortFunc(p.Roles, func(a, b string) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b)) })
	}
	slices.SortFunc(out, func(a, b model.Person) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
	})
	return out
}
