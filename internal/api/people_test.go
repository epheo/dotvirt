package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/pkg/adminobjects"
)

var (
	userKind  = model.Kind{Kind: "User", Group: "user.openshift.io", Version: "v1", Plural: "users", ClusterScoped: true}
	groupKind = model.Kind{Kind: "Group", Group: "user.openshift.io", Version: "v1", Plural: "groups", ClusterScoped: true}
)

const (
	usersPath  = "/apis/user.openshift.io/v1/users"
	groupsPath = "/apis/user.openshift.io/v1/groups"
)

// peopleServer serves project team-a over team-a-dev and team-a-prod. Their
// role bindings, as the cluster holds them: in team-a-dev the admin grant to
// alice and the project's sync account, the desktop grant following it, a
// viewer group, a grant to a user naming a ServiceAccount and OpenShift's
// image pullers; in team-a-prod an operators group. A grant in team-b-dev
// names bob. The platform repo declares team-a-dev's admin and desktop
// grants. served says the cluster serves OpenShift's users and groups:
// alice (Alice Martin), user-00 to user-24, and the groups team-a-viewers
// (3) and ops (1). Every caller sees team-a-dev alone. lister may list
// team-a-dev's role bindings alone, prodlister team-a-prod's alone; searcher
// every namespace's, and the users and groups; outsider may list none of
// them.
func peopleServer(t *testing.T, served bool) (*Server, *fakeCluster) {
	t.Helper()
	sa := netgen.ServiceAccountSubject("openshift-gitops", "dotvirt-p-team-a")
	alice := netgen.Subject{Kind: "User", APIGroup: "rbac.authorization.k8s.io", Name: "alice"}
	spec := netgen.RoleBindingSpec{Namespace: "team-a-dev", Project: "team-a", Kept: []netgen.Subject{alice}, SyncAccount: sa}
	files := map[string]string{}
	for _, render := range []func(netgen.RoleBindingSpec) (string, []byte, error){netgen.RoleBindingManifest, netgen.DesktopsManifest} {
		path, content, err := render(spec)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(content)
	}
	platform, _, _ := seedCommits(t, map[string]string{"side.yaml": "x: 1\n"}, files)

	fc := newFakeCluster(t)
	fc.namespaces = append(fc.namespaces, corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "team-a-prod", Labels: map[string]string{"dotvirt.io/project": "team-a"}, Annotations: map[string]string{"dotvirt.io/repo": repoTeamA},
	}})
	fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
	lists := func(token string, a *authzv1.ResourceAttributes) bool {
		// A namespace's admin: lists its bindings, and asks Kubernetes what
		// another account may do there.
		bindings := a.Verb == verbList && a.Resource == "rolebindings" || a.Verb == verbCreate && a.Resource == "localsubjectaccessreviews"
		people := a.Verb == verbList && a.Group == "user.openshift.io" && a.Namespace == ""
		switch {
		case token == "lister":
			return bindings && a.Namespace == "team-a-dev"
		case token == "prodlister":
			return bindings && a.Namespace == "team-a-prod"
		case strings.HasPrefix(token, "searcher"):
			return bindings || people
		}
		return false
	}
	fc.ssar = lists
	fc.sar = syncWritesPools("openshift-gitops", "team-a-dev")
	kinds := []model.Kind{model.KindVdiPool, model.KindVdiInstance, model.KindVdiClass}
	if served {
		kinds = append(kinds, userKind, groupKind)
	}
	fc.serveKinds(kinds...)
	item := func(kind, name string, fields map[string]any) map[string]any {
		o := map[string]any{"apiVersion": "user.openshift.io/v1", "kind": kind, "metadata": map[string]any{"name": name}}
		for k, v := range fields {
			o[k] = v
		}
		return o
	}
	users := []any{item("User", "alice", map[string]any{"fullName": "Alice Martin"})}
	for i := range 25 {
		users = append(users, item("User", fmt.Sprintf("user-%02d", i), nil))
	}
	groups := []any{
		item("Group", "team-a-viewers", map[string]any{"users": []any{"alice", "user-01", "user-02"}}),
		item("Group", "ops", map[string]any{"users": []any{"user-03"}}),
	}
	for path, items := range map[string][]any{usersPath: users, groupsPath: groups} {
		kind := map[string]string{usersPath: "UserList", groupsPath: "GroupList"}[path]
		fc.on(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
			if !lists(bearer(r), &authzv1.ResourceAttributes{Verb: verbList, Group: "user.openshift.io", Resource: strings.TrimPrefix(path, "/apis/user.openshift.io/v1/")}) {
				writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
				return
			}
			writeObj(w, map[string]any{"apiVersion": "user.openshift.io/v1", "kind": kind, "metadata": map[string]any{}, "items": items})
		})
	}

	sub := func(kind, name string) rbacv1.Subject {
		if kind == rbacv1.ServiceAccountKind {
			return rbacv1.Subject{Kind: kind, Namespace: "openshift-gitops", Name: name}
		}
		return rbacv1.Subject{Kind: kind, APIGroup: rbacv1.GroupName, Name: name}
	}
	binding := func(name, role string, subjects ...rbacv1.Subject) rbacv1.RoleBinding {
		return rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role}, Subjects: subjects}
	}
	bindings := map[string][]rbacv1.RoleBinding{
		"team-a-dev": {
			binding("team-a-dev-admins", "admin", sub("User", "alice"), sub(rbacv1.ServiceAccountKind, "dotvirt-p-team-a")),
			binding("team-a-dev-desktops", "dotvirt-tenant-desktops", sub("User", "alice"), sub(rbacv1.ServiceAccountKind, "dotvirt-p-team-a")),
			binding("team-a-dev-viewers", "view", sub("Group", "team-a-viewers")),
			binding("team-a-dev-robot", "edit", sub("User", "system:serviceaccount:team-a-dev:robot")),
			binding("system:image-pullers", "system:image-puller", sub("Group", "system:serviceaccounts:team-a-dev")),
		},
		"team-a-prod": {binding("team-a-prod-ops", "edit", sub("Group", "ops"))},
		"team-b-dev":  {binding("team-b-dev-admins", "admin", sub("User", "bob"))},
	}
	for ns, items := range bindings {
		fc.on(http.MethodGet, bindingsPath(ns), func(w http.ResponseWriter, r *http.Request) {
			if !lists(bearer(r), &authzv1.ResourceAttributes{Verb: verbList, Group: rbacv1.GroupName, Resource: "rolebindings", Namespace: ns}) {
				writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
				return
			}
			writeObj(w, rbacv1.RoleBindingList{TypeMeta: metav1.TypeMeta{Kind: "RoleBindingList", APIVersion: "rbac.authorization.k8s.io/v1"}, Items: items})
		})
	}

	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	co := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed").WithSyncNamespace("openshift-gitops").WithPlatformRepo(platform)
	s := desktopsServerWith(t, fc, &desktopsSource{}, co, Config{BaseBranch: "main", PlatformRepo: platform})
	co.UseAuthorizer(s)
	return s, fc
}

func bindingsPath(ns string) string {
	return "/apis/rbac.authorization.k8s.io/v1/namespaces/" + ns + "/rolebindings"
}

// peopleListed counts the caller-token lists of path.
func peopleListed(fc *fakeCluster, path string) int {
	n := 0
	for _, c := range fc.seen() {
		if c == http.MethodGet+" "+path {
			n++
		}
	}
	return n
}

// A form offers whom the role bindings of the project's namespaces bind, as
// the cluster holds them, each namespace's only to a caller who may list its
// role bindings, as kubectl would show them: people, not accounts or the
// names Kubernetes reserves, each once with the roles it holds, the widest
// first. Each namespace is listed under the caller's token, once per
// peopleTTL; a caller who may list groups gets each one's member count from
// its own list.
func TestPeopleAreWhomTheProjectsBindingsBind(t *testing.T) {
	s, fc := peopleServer(t, true)
	// Every caller sees team-a-dev alone: team-a-prod is never named to one.
	people := func(token string) model.People {
		t.Helper()
		rec := do(s, token, http.MethodGet, "/api/people?namespace=team-a-dev", "")
		wantStatus(t, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), "team-a-prod") {
			t.Errorf("%s was told of a namespace hidden from it: %s", token, rec.Body.String())
		}
		return decodeBody[model.People](t, rec)
	}
	viewers := model.Person{Kind: "Group", Name: "team-a-viewers", Roles: []string{"view"}}
	alice := model.Person{Kind: "User", Name: "alice", Roles: []string{"admin", "dotvirt-tenant-desktops"}}
	ops := model.Person{Kind: "Group", Name: "ops", Roles: []string{"edit"}}

	got := people("lister")
	if want := []model.Person{viewers, alice}; !peopleEqual(got.Project, want) {
		t.Errorf("lister's project = %+v, want %+v", got.Project, want)
	}
	if len(got.Unseen) != 0 || got.Users || got.Groups {
		t.Errorf("lister = unseen %v, users %v, groups %v; want none unseen, no search", got.Unseen, got.Users, got.Groups)
	}
	people("lister")
	if n := peopleListed(fc, bindingsPath("team-a-dev")); n != 1 || peopleListed(fc, usersPath)+peopleListed(fc, groupsPath) != 0 {
		t.Errorf("two reads by lister listed team-a-dev's role bindings %d times, and users or groups: %v; want once, and neither", n, fc.seen())
	}
	if slices.ContainsFunc(fc.seen(), func(c string) bool { return strings.Contains(c, "team-a-prod") || strings.Contains(c, "team-b-dev") }) {
		t.Errorf("lister's read listed a namespace it may not list, or outside the project: %v", fc.seen())
	}

	if got := people("outsider"); len(got.Project) != 0 || !slices.Equal(got.Unseen, []string{"team-a-dev"}) {
		t.Errorf("outsider = %+v, want nothing it may not list, team-a-dev unseen", got)
	}

	// The role bindings of a namespace hidden from the caller still count
	// where it may list them, unnamed.
	if got := people("prodlister"); !peopleEqual(got.Project, []model.Person{ops}) || !slices.Equal(got.Unseen, []string{"team-a-dev"}) {
		t.Errorf("prodlister = %+v, want ops and team-a-dev unseen", got)
	}

	got = people("searcher")
	ops.Members = new(1)
	viewers.Members = new(3)
	if want := []model.Person{ops, viewers, alice}; !peopleEqual(got.Project, want) || len(got.Unseen) != 0 || !got.Users || !got.Groups {
		t.Errorf("searcher = %+v, want %+v and the search", got, want)
	}
	if peopleListed(fc, groupsPath) != 1 || peopleListed(fc, usersPath) != 0 {
		t.Errorf("member counts listed groups %d and users %d times, want 1 and 0", peopleListed(fc, groupsPath), peopleListed(fc, usersPath))
	}

	wantStatus(t, do(s, "lister", http.MethodGet, "/api/people?namespace=elsewhere", ""), http.StatusNotFound)
	wantStatus(t, do(s, "lister", http.MethodGet, "/api/people", ""), http.StatusBadRequest)
}

// A list refused after its review said yes leaves that namespace unseen, and
// the others' people offered: never the whole answer refused, and never a
// hidden namespace named.
func TestPeopleOutliveARefusedList(t *testing.T) {
	for refused, want := range map[string]struct {
		project int
		unseen  []string
	}{
		"team-a-dev":  {1, []string{"team-a-dev"}},
		"team-a-prod": {2, nil},
	} {
		s, fc := peopleServer(t, false)
		fc.on(http.MethodGet, bindingsPath(refused), func(w http.ResponseWriter, _ *http.Request) {
			writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
		})
		rec := do(s, "searcher", http.MethodGet, "/api/people?namespace=team-a-dev", "")
		wantStatus(t, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), "team-a-prod") {
			t.Errorf("%s refused: a hidden namespace is named: %s", refused, rec.Body.String())
		}
		if got := decodeBody[model.People](t, rec); len(got.Project) != want.project || !slices.Equal(got.Unseen, want.unseen) {
			t.Errorf("%s refused: %+v, want %d people and %v unseen", refused, got, want.project, want.unseen)
		}
	}
}

// A namespace's own Role named admin is not the ClusterRole.
func TestANamespacesRoleIsToldFromAClusterRole(t *testing.T) {
	bind := func(kind, role string) rbacv1.RoleBinding {
		return rbacv1.RoleBinding{
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind, Name: role},
			Subjects: []rbacv1.Subject{{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "carol"}},
		}
	}
	got := boundPeople([]rbacv1.RoleBinding{bind("Role", "admin"), bind("ClusterRole", "view")})
	if want := []model.Person{{Kind: "User", Name: "carol", Roles: []string{"view", "Role/admin"}}}; !peopleEqual(got, want) {
		t.Errorf("people = %+v, want %+v", got, want)
	}
}

// The capabilities never name a project namespace hidden from the caller:
// whether it may list role bindings there or not, team-a-prod goes unsaid,
// and team-a-dev is told as the caller would see it.
func TestDesktopsCapsNameNoHiddenNamespace(t *testing.T) {
	s, _ := peopleServer(t, false)
	for token, want := range map[string]model.ProjectCaps{
		"outsider":   {DesktopsUnseen: []string{"team-a-dev"}},
		"lister":     {DesktopsOn: []string{"team-a-dev"}},
		"prodlister": {DesktopsUnseen: []string{"team-a-dev"}},
	} {
		rec := do(s, token, http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")
		wantStatus(t, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), "team-a-prod") {
			t.Errorf("%s was told of a namespace hidden from it: %s", token, rec.Body.String())
		}
		got := decodeBody[model.Capabilities](t, rec).Namespace.Project
		if !slices.Equal(got.DesktopsUnseen, want.DesktopsUnseen) || !slices.Equal(got.DesktopsOn, want.DesktopsOn) {
			t.Errorf("%s: unseen %v, on %v; want %v, %v", token, got.DesktopsUnseen, got.DesktopsOn, want.DesktopsUnseen, want.DesktopsOn)
		}
	}
}

func peopleEqual(a, b []model.Person) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// The cluster's users and groups are searched under the caller's own token,
// only where the cluster serves them and the caller may list them: an exact
// name first, then a name starting with what was typed, then the rest, a
// full name too, at most model.PeopleCap. A burst of searches lists each
// kind once.
func TestPeopleSearchIsGatedAndCached(t *testing.T) {
	s, fc := peopleServer(t, true)
	search := func(token, query string, code int) model.PeopleFound {
		t.Helper()
		rec := do(s, token, http.MethodGet, "/api/people/search?"+query, "")
		wantStatus(t, rec, code)
		if code != http.StatusOK {
			return model.PeopleFound{}
		}
		return decodeBody[model.PeopleFound](t, rec)
	}
	names := func(f model.PeopleFound) []string {
		var out []string
		for _, p := range f.Found {
			out = append(out, p.Kind+"/"+p.Name)
		}
		return out
	}

	got := search("searcher", "q=user-1&kind=User", http.StatusOK)
	var want []string
	for i := range 10 {
		want = append(want, fmt.Sprintf("User/user-%02d", 10+i))
	}
	if !slices.Equal(names(got), want) || got.More {
		t.Errorf("user-1 found %v (more %v), want %v", names(got), got.More, want)
	}
	if got := search("searcher", "q=USER-07&kind=User", http.StatusOK); !slices.Equal(names(got), []string{"User/user-07"}) {
		t.Errorf("USER-07 found %v, want the one user", names(got))
	}
	if got := search("searcher", "q=martin", http.StatusOK); !slices.Equal(names(got), []string{"User/alice"}) || got.Found[0].FullName != "Alice Martin" {
		t.Errorf("martin found %+v, want alice by her full name", got.Found)
	}
	if got := search("searcher", "q=user", http.StatusOK); len(got.Found) != model.PeopleCap || !got.More {
		t.Errorf("user found %d (more %v), want the cap and more", len(got.Found), got.More)
	}
	if got := search("searcher", "q=view&kind=Group", http.StatusOK); len(got.Found) != 1 || got.Found[0].Name != "team-a-viewers" || *got.Found[0].Members != 3 {
		t.Errorf("view found %+v, want team-a-viewers of 3", got.Found)
	}
	if peopleListed(fc, usersPath) != 1 || peopleListed(fc, groupsPath) != 1 {
		t.Errorf("five searches listed users %d and groups %d times, want each once", peopleListed(fc, usersPath), peopleListed(fc, groupsPath))
	}

	search("lister", "q=al&kind=User", http.StatusForbidden)
	search("searcher", "q=al&kind=ServiceAccount", http.StatusBadRequest)
	search("searcher", "q=+&kind=User", http.StatusBadRequest)
	if peopleListed(fc, usersPath) != 1 {
		t.Error("a refused search listed users")
	}

	// Another caller's search reads its own list.
	search("searcher-2", "q=al&kind=User", http.StatusOK)
	if peopleListed(fc, usersPath) != 2 {
		t.Errorf("a second caller listed users %d times in all, want its own list", peopleListed(fc, usersPath))
	}
}

// A cluster that keeps no user or group objects is searched for neither: the
// form takes a typed name.
func TestPeopleSearchWaitsOnTheClusterServingThem(t *testing.T) {
	s, fc := peopleServer(t, false)
	rec := do(s, "searcher", http.MethodGet, "/api/people?namespace=team-a-dev", "")
	wantStatus(t, rec, http.StatusOK)
	if got := decodeBody[model.People](t, rec); got.Users || got.Groups || len(got.Project) != 3 {
		t.Errorf("people = %+v, want the project's and no search", got)
	}
	wantStatus(t, do(s, "searcher", http.MethodGet, "/api/people/search?q=al", ""), http.StatusNotFound)
	if peopleListed(fc, usersPath)+peopleListed(fc, groupsPath) != 0 {
		t.Error("an unserved kind was listed")
	}
}

// The first class a form offers in one click is DeskuBe's own, with the
// nested sandboxes its image's Chromium needs and its size, CPU requested and
// never capped, staged into the platform repo by a class author as any new
// class is, and refused to another.
func TestFirstClassStagesDeskuBesOwn(t *testing.T) {
	s := createServer(t, desktopKinds)
	body, err := json.Marshal(model.DesktopClassCreate{Name: model.FirstDesktopClassName, Image: model.FirstDesktopClassImage, IdleTimeout: model.FirstDesktopClassIdle,
		NestedSandboxes: model.FirstDesktopClassNestedSandboxes, Resources: &model.DesktopResources{
			Requests: map[string]string{"cpu": model.FirstDesktopClassCPU, "memory": model.FirstDesktopClassMemory},
			Limits:   map[string]string{"memory": model.FirstDesktopClassMemoryLimit},
		}})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, do(s, "author", http.MethodPost, "/api/desktopclasses", string(body)), http.StatusForbidden)
	rec := do(s, "classes", http.MethodPost, "/api/desktopclasses", string(body))
	wantStatus(t, rec, http.StatusOK)
	want := "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiClass\nmetadata:\n  name: desktop\nspec:\n  idleTimeout: 1h\n  image: " + model.FirstDesktopClassImage +
		"\n  nestedSandboxes: true\n  resources:\n    limits:\n      memory: 4Gi\n    requests:\n      cpu: \"2\"\n      memory: 4Gi\n"
	v := decodeBody[model.DraftView](t, rec)
	if !slices.ContainsFunc(v.Items, func(it model.DraftItem) bool { return it.Kind == "create" && it.YAML == want }) {
		t.Fatalf("staged %+v, want the class:\n%s", v.Items, want)
	}
	rec = do(s, "classes", http.MethodPost, "/api/desktopclasses?dryRun=true", string(body))
	wantStatus(t, rec, http.StatusOK)
	if p := decodeBody[model.StagePreview](t, rec); p.Project != "platform" {
		t.Errorf("the class goes to %q, want the platform repo", p.Project)
	}
}

// The desktops guard reads as the worse of its policy and its binding.
func TestDesktopsGuardIsTheWorseOfItsPair(t *testing.T) {
	for _, c := range []struct {
		pair []adminobjects.State
		want string
	}{
		{[]adminobjects.State{adminobjects.Installed, adminobjects.Installed}, "Installed"},
		{[]adminobjects.State{adminobjects.Installed, adminobjects.Outdated}, "Outdated"},
		{[]adminobjects.State{adminobjects.Outdated, adminobjects.NotInstalled}, "NotInstalled"},
		{[]adminobjects.State{adminobjects.NotInstalled, adminobjects.Installed}, "NotInstalled"},
	} {
		got := ""
		for _, s := range c.pair {
			got = worseState(got, s)
		}
		if got != c.want {
			t.Errorf("%v = %q, want %q", c.pair, got, c.want)
		}
	}
}
