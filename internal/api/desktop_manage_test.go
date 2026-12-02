package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// manageSolo and manageLab are solo and lab as git declares them, each with
// a comment and a field no form renders, which an edit from the form keeps.
const (
	manageSolo = "# solo's own desktop\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n  namespace: team-a-dev\n" +
		"spec:\n  className: workstation # the team's\n  owner: solo\n  idleTimeout: 30m\n"
	manageLab = "# lab's seats\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: lab\n  namespace: team-a-dev\n" +
		"spec:\n  className: workstation\n  seats: 2 # two for now\n  subjects:\n  - apiGroup: rbac.authorization.k8s.io\n    kind: Group\n    name: designers\n" +
		"  placement:\n    nodeSelector:\n      gpu: \"true\"\n"
)

// manageServer serves team-a-dev's repo declaring solo and lab, and the
// platform repo declaring class workstation and, when on, the grant turning
// desktops on in team-a-dev, through the real coordinator over src. tenant
// may do anything to pools, desktops and claims in team-a-dev and bind no
// one; owner may do anything there; viewer lists them; classes may write
// and list classes, and list pools and desktops in team-a-dev alone;
// deleter may delete and list classes, and create none.
func manageServer(t *testing.T, on bool, src *desktopsSource) *Server {
	t.Helper()
	tenant, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/desktops/solo.yaml":     manageSolo,
		"team-a-dev/desktop-pools/lab.yaml": manageLab,
	})
	merged := map[string]string{"desktop-classes/workstation.yaml": classManifest("workstation", 1)}
	platform, _, _ := seedCommits(t, map[string]string{"side.yaml": "x: 1\n"}, merged)
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = tenant
	fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
	if on {
		fc.sar = syncWritesPools("openshift-gitops", "team-a-dev")
	}
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		desk := a.Group == desktops.Group && a.Namespace == "team-a-dev" && (a.Resource == "vdipools" || a.Resource == "vdiinstances" || a.Resource == "vdiclaims" || a.Resource == "vdiclasses" && a.Verb == "use")
		switch token {
		case adminToken:
			return true
		case "owner":
			return a.Namespace == "team-a-dev"
		case tenantToken:
			return desk
		case "viewer":
			return a.Verb == verbList && (desk || a.Resource == "vdiclasses")
		case "classes":
			return a.Group == desktops.Group && (a.Resource == "vdiclasses" && a.Namespace == "" ||
				a.Verb == verbList && a.Namespace == "team-a-dev" && (a.Resource == "vdipools" || a.Resource == "vdiinstances"))
		case "deleter":
			return a.Group == desktops.Group && a.Resource == "vdiclasses" && a.Namespace == "" && (a.Verb == verbDelete || a.Verb == verbList)
		}
		return false
	}
	fc.dryRuns = fc.ssar
	fc.serveKinds(model.KindVdiPool, model.KindVdiInstance, model.KindVdiClass)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	kinds := tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}
	co := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed").WithSyncNamespace("openshift-gitops").WithTenantKinds(kinds).WithPlatformRepo(platform)
	s := desktopsServerWith(t, fc, src, co, Config{BaseBranch: "main", TenantKinds: kinds, PlatformRepo: platform})
	co.UseAuthorizer(s)
	co.WithDesktops(s.desktops)
	return s
}

const (
	soloPath  = "/api/objects/desktop/team-a-dev/solo"
	labPath   = "/api/objects/desktoppool/team-a-dev/lab"
	classPath = "/api/objects/desktopclass/cluster/workstation"
)

func staged(v model.DraftView, resource, name string) *model.DraftItem {
	i := slices.IndexFunc(v.Items, func(it model.DraftItem) bool { return it.Resource == resource && it.Name == name })
	if i < 0 {
		return nil
	}
	return &v.Items[i]
}

// A pool, a desktop made one by one and a class are deleted through git, as
// a VM is, by whoever may delete them: their file's removal is staged, and
// Argo CD prunes them once it merges. A pool's desktop never is, nor one git
// does not declare.
func TestDesktopKindsAreDeletedThroughGit(t *testing.T) {
	s := manageServer(t, true, &desktopsSource{held: true})
	for _, c := range []struct {
		token, path, resource, name string
	}{
		{tenantToken, labPath, "desktoppool", "lab"},
		{tenantToken, soloPath, "desktop", "solo"},
		{adminToken, classPath, "desktopclass", "workstation"},
	} {
		rec := do(s, c.token, http.MethodDelete, c.path, "")
		wantStatus(t, rec, http.StatusOK)
		it := staged(decodeBody[model.DraftView](t, rec), c.resource, c.name)
		if it == nil || it.Kind != "delete" {
			t.Errorf("DELETE %s = %s, want its removal staged", c.path, rec.Body.String())
		}
	}
	for _, c := range []struct {
		name, token, path string
		code              int
		says              string
	}{
		{"a reader", "viewer", soloPath, http.StatusForbidden, "delete"},
		{"a tenant, of a class", tenantToken, classPath, http.StatusForbidden, "delete"},
		{"a pool's desktop", tenantToken, "/api/objects/desktop/team-a-dev/lab-1", http.StatusBadRequest, "team-a-dev/lab-1 is a pool's desktop"},
		{"one git does not declare", tenantToken, "/api/objects/desktop/team-a-dev/mine", http.StatusNotFound, "team-a-dev/mine"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := do(s, c.token, http.MethodDelete, c.path, "")
			if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) {
				t.Fatalf("= %d %q, want %d saying %q", rec.Code, rec.Body.String(), c.code, c.says)
			}
		})
	}
}

// Where desktops are off, a removal still stages: the gate weighs only what
// a write puts there. An edit is refused.
func TestDesktopRemovalWaitsOnNoGrant(t *testing.T) {
	s := manageServer(t, false, &desktopsSource{held: true})
	wantStatus(t, do(s, tenantToken, http.MethodDelete, labPath, ""), http.StatusOK)
	raw, _ := json.Marshal(model.UpdateManifestRequest{Spec: json.RawMessage(`{"namespace":"team-a-dev","name":"solo","owner":"solo","class":"cad","running":true}`)})
	rec := do(s, tenantToken, http.MethodPut, soloPath, string(raw))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "desktops are not on") {
		t.Fatalf("an edit where desktops are off = %d %q", rec.Code, rec.Body.String())
	}
}

// A delete's confirm is told what deleting takes, of what the caller may
// list: a desktop's owner, whose files its home holds; a pool's seats held
// now, which DeskuBe refuses its delete for; the desktops and pools naming a
// class, and whether others may.
func TestDesktopRemovalTellsWhatDeletingTakes(t *testing.T) {
	s := manageServer(t, true, &desktopsSource{held: true, poolHeld: 2})
	removal := func(token, path string) model.DesktopRemoval {
		t.Helper()
		rec := do(s, token, http.MethodGet, path+"/removal", "")
		wantStatus(t, rec, http.StatusOK)
		return decodeBody[model.DesktopRemoval](t, rec)
	}
	if got := removal(tenantToken, labPath); got.SourceFile != "team-a-dev/desktop-pools/lab.yaml" || !got.Counted || got.Held != 2 || got.Closed {
		t.Errorf("lab = %+v, want 2 seats held, open in git", got)
	}
	if got := removal(tenantToken, soloPath); got.SourceFile != "team-a-dev/desktops/solo.yaml" || got.Owner != "solo" {
		t.Errorf("solo = %+v, want its owner", got)
	}
	use := func(ns, name, pool string) model.DesktopUse {
		return model.DesktopUse{Namespace: ns, Name: name, Pool: pool}
	}
	in := func(ns string) []model.DesktopUse {
		return []model.DesktopUse{use(ns, "lab-1", "lab"), use(ns, "lab-2", "lab"), use(ns, "mine", ""), use(ns, "solo", "")}
	}
	got := removal(adminToken, classPath)
	if want := append(in("team-a-dev"), in("team-b-dev")...); !got.Known || got.Unlisted || !slices.Equal(got.Desktops, want) ||
		!slices.Equal(got.Pools, []model.DesktopUse{use("team-a-dev", "lab", ""), use("team-b-dev", "lab", "")}) || got.SourceFile != "desktop-classes/workstation.yaml" {
		t.Errorf("workstation to an admin = %+v", got)
	}
	got = removal("classes", classPath)
	if !got.Unlisted || !slices.Equal(got.Desktops, in("team-a-dev")) || !slices.Equal(got.Pools, []model.DesktopUse{use("team-a-dev", "lab", "")}) ||
		got.SourceFile != "desktop-classes/workstation.yaml" {
		t.Errorf("workstation to who lists team-a-dev alone = %+v, want its rows, its file, and others unlisted", got)
	}
	// A class's file goes to its authors alone, as the desktops pull tells it.
	got = removal("deleter", classPath)
	if got.SourceFile != "" || len(got.Desktops) != 0 || len(got.Pools) != 0 || !got.Unlisted {
		t.Errorf("workstation to who may delete and list classes, and create none = %+v, want no file and no rows", got)
	}
	wantStatus(t, do(s, "viewer", http.MethodGet, soloPath+"/removal", ""), http.StatusForbidden)
	rec := do(s, tenantToken, http.MethodGet, "/api/objects/desktop/team-a-dev/lab-1/removal", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "is a pool's desktop") {
		t.Errorf("lab-1's removal = %d %q", rec.Code, rec.Body.String())
	}
}

// putForm stages spec, sent as path's edit form on the version read.
func putForm(s *Server, token, path, spec, baseBlob string) (int, string, model.DraftView) {
	raw, _ := json.Marshal(model.UpdateManifestRequest{Spec: json.RawMessage(spec), BaseBlob: baseBlob})
	rec := do(s, token, http.MethodPut, path, string(raw))
	var v model.DraftView
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
	}
	return rec.Code, rec.Body.String(), v
}

// The edit form stages what it changes in place over git's version: a
// comment, a field it does not render, and what it does not show of a
// subject git holds, all stay. It passes the same gate as the manifest
// editor, on the version it read.
func TestDesktopFormEditKeepsWhatItDoesNotRender(t *testing.T) {
	s := manageServer(t, true, &desktopsSource{held: true})
	read := func(token, path string) model.ObjectSpec {
		t.Helper()
		rec := do(s, token, http.MethodGet, path, "")
		wantStatus(t, rec, http.StatusOK)
		return decodeBody[model.ObjectSpec](t, rec)
	}

	lab := read("owner", labPath)
	if want := `{"namespace":"team-a-dev","name":"lab","class":"workstation","seats":2,"subjects":[{"kind":"Group","name":"designers"}]}`; string(lab.Spec) != want {
		t.Fatalf("lab's form = %s, want %s", lab.Spec, want)
	}
	code, body, v := putForm(s, "owner", labPath,
		`{"namespace":"team-a-dev","name":"lab","class":"workstation","seats":4,"assignment":"Personal","subjects":[{"kind":"Group","name":"designers"},{"kind":"User","name":"carol"}]}`, lab.BaseBlob)
	if code != http.StatusOK {
		t.Fatalf("lab edited = %d %q", code, body)
	}
	want := strings.Replace(manageLab, "  seats: 2 # two for now\n  subjects:\n  - apiGroup: rbac.authorization.k8s.io\n    kind: Group\n    name: designers\n",
		"  seats: 4 # two for now\n  subjects:\n    - kind: Group\n      name: designers\n      apiGroup: rbac.authorization.k8s.io\n    - kind: User\n      name: carol\n", 1)
	if it := staged(v, "desktoppool", "lab"); it == nil || it.Kind != "edit" || it.YAML != want || it.BaseYAML != manageLab {
		t.Fatalf("lab staged %+v, want %q", it, want)
	}
	if v.DefaultTitle != "Edit desktop pool team-a-dev/lab" {
		t.Errorf("title = %q", v.DefaultTitle)
	}
	// A new subject asks its writer what DeskuBe asks of whoever grants it.
	code, body, _ = putForm(s, tenantToken, labPath,
		`{"namespace":"team-a-dev","name":"lab","class":"workstation","seats":2,"subjects":[{"kind":"User","name":"carol"}]}`, lab.BaseBlob)
	if code != http.StatusForbidden || !strings.Contains(body, "rolebindings") {
		t.Errorf("a subject granted by who may bind no one = %d %q", code, body)
	}

	solo := read(tenantToken, soloPath)
	code, body, v = putForm(s, tenantToken, soloPath, `{"namespace":"team-a-dev","name":"solo","owner":"solo","class":"cad","running":false}`, solo.BaseBlob)
	if code != http.StatusOK {
		t.Fatalf("solo edited = %d %q", code, body)
	}
	want = strings.Replace(manageSolo, "className: workstation # the team's", "className: cad # the team's", 1) + "  running: false\n"
	if it := staged(v, "desktop", "solo"); it == nil || it.YAML != want {
		t.Fatalf("solo staged %+v, want %q", it, want)
	}

	cls := read(adminToken, classPath)
	code, body, v = putForm(s, adminToken, classPath, `{"name":"workstation","image":"quay.io/deskube/desktop:3","nestedSandboxes":true}`, cls.BaseBlob)
	if code != http.StatusOK {
		t.Fatalf("workstation edited = %d %q", code, body)
	}
	want = classManifest("workstation", 3) + "  nestedSandboxes: true\n"
	if it := staged(v, "desktopclass", "workstation"); it == nil || it.YAML != want {
		t.Fatalf("workstation staged %+v, want %q", it, want)
	}

	for _, c := range []struct {
		name, token, path, spec, blob string
		code                          int
		says                          string
	}{
		{"an owner changed", tenantToken, soloPath, `{"namespace":"team-a-dev","name":"solo","owner":"bob","class":"workstation","running":true}`, solo.BaseBlob,
			http.StatusBadRequest, "spec.owner is set once"},
		{"another name", tenantToken, soloPath, `{"namespace":"team-a-dev","name":"solo-2","owner":"solo","class":"workstation","running":true}`, solo.BaseBlob,
			http.StatusBadRequest, "a name and a namespace are set once"},
		{"another namespace", tenantToken, soloPath, `{"namespace":"team-b-dev","name":"solo","owner":"solo","class":"workstation","running":true}`, solo.BaseBlob,
			http.StatusBadRequest, "a name and a namespace are set once"},
		{"git moved since it was read", tenantToken, soloPath, `{"namespace":"team-a-dev","name":"solo","owner":"solo","class":"cad","running":true}`, "0123456789abcdef0123456789abcdef01234567",
			http.StatusConflict, "changed on main since the editor loaded it"},
		{"a reader", "viewer", soloPath, string(solo.Spec), solo.BaseBlob, http.StatusForbidden, "update"},
		{"as git holds it", "owner", soloPath, string(solo.Spec), solo.BaseBlob, http.StatusBadRequest, "already matches git"},
		{"what DeskuBe refuses", "owner", labPath, `{"namespace":"team-a-dev","name":"lab","class":"workstation","seats":2,"warm":3,"subjects":[{"kind":"Group","name":"designers"}]}`, lab.BaseBlob,
			http.StatusBadRequest, "spec.warm 3 exceeds spec.seats 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, body, _ := putForm(s, c.token, c.path, c.spec, c.blob)
			if code != c.code || !strings.Contains(body, c.says) {
				t.Fatalf("= %d %q, want %d saying %q", code, body, c.code, c.says)
			}
		})
	}
	rec := do(s, tenantToken, http.MethodPut, soloPath, `{"yaml":"kind: VdiInstance","spec":{}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not both") {
		t.Errorf("yaml and spec = %d %q", rec.Code, rec.Body.String())
	}
}

// A pool is closed in git as a desktop is turned off there: its one line,
// named as its own change; reopened, nothing stays staged.
func TestPoolIsClosedInGit(t *testing.T) {
	s := manageServer(t, true, &desktopsSource{held: true, poolHeld: 1})
	closeLab := func(token, body string) (int, string, model.DraftView) {
		rec := do(s, token, http.MethodPost, labPath+"/closed", body)
		var v model.DraftView
		if rec.Code == http.StatusOK {
			_ = json.Unmarshal(rec.Body.Bytes(), &v)
		}
		return rec.Code, rec.Body.String(), v
	}
	code, body, v := closeLab("owner", `{"closed":true}`)
	it := staged(v, "desktoppool", "lab")
	if code != http.StatusOK || it == nil {
		t.Fatalf("closed = %d %q", code, body)
	}
	if want := strings.Replace(manageLab, "  placement:\n    nodeSelector:\n      gpu: \"true\"\n", "  placement:\n    nodeSelector:\n      gpu: \"true\"\n  closed: true\n", 1); it.YAML != want {
		t.Fatalf("staged %q, want %q", it.YAML, want)
	}
	if want := []model.Change{{Field: "Closed", Action: "change", From: "No", To: "Yes"}}; !slices.Equal(it.Changes, want) || v.DefaultTitle != "Update lab: Closed No -> Yes" {
		t.Fatalf("changes = %+v, title %q", it.Changes, v.DefaultTitle)
	}
	if code, _, v := closeLab("owner", `{"closed":false}`); code != http.StatusOK || staged(v, "desktoppool", "lab") != nil {
		t.Fatalf("reopened = %d %+v, want nothing staged", code, v)
	}
	for _, c := range []struct {
		token, path, body string
		code              int
		says              string
	}{
		{"viewer", labPath, `{"closed":true}`, http.StatusForbidden, "update"},
		{"owner", labPath, `{}`, http.StatusBadRequest, "closed is required"},
		{"owner", soloPath, `{"closed":true}`, http.StatusBadRequest, "only a pool is closed or reopened in git"},
	} {
		rec := do(s, c.token, http.MethodPost, c.path+"/closed", c.body)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s %s %s = %d %q", c.token, c.path, c.body, rec.Code, rec.Body.String())
		}
	}
}

// A desktop no claim holds yet is started and stopped in git: its power is
// staged as it is once a claim holds it.
func TestDesktopWithNoClaimTurnsInGit(t *testing.T) {
	s := manageServer(t, true, &desktopsSource{})
	if _, held, _ := s.desktops.Desktop("team-a-dev", "solo"); held.Name != "" {
		t.Fatalf("solo is held by %s", held.Name)
	}
	rec := do(s, tenantToken, http.MethodPost, soloPath+"/running", `{"running":false}`)
	wantStatus(t, rec, http.StatusOK)
	it := staged(decodeBody[model.DraftView](t, rec), "desktop", "solo")
	if it == nil || it.YAML != manageSolo+"  running: false\n" {
		t.Fatalf("solo turned off in git = %+v", it)
	}
}
