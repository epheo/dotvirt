package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"

	"github.com/epheo/dotvirt/internal/changeset"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/tasks"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

var desktopKinds = tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}

// createServer is deskServer with desktops on in team-a-dev.
func createServer(t *testing.T, kinds tenancy.Policy) *Server {
	t.Helper()
	return deskServer(t, kinds, true, nil)
}

// deskServer serves team-a-dev's repo, declaring pool eng, which does not
// run, and the platform repo, declaring class office and, when on, the
// grant turning desktops on in team-a-dev, through the real coordinator over
// the desktops as they run: pool lab, desktop solo and class workstation
// among them, Argo CD's syncs going to rs. kinds is what a tenant repo may
// declare. author may write
// pools and desktops in team-a-dev and grant nothing; admin may also bind
// and claim there, as DeskuBe asks of whoever grants; classes may create
// classes alone; viewer lists them all.
func deskServer(t *testing.T, kinds tenancy.Policy, on bool, rs changeset.Resyncer) *Server {
	t.Helper()
	tenant, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/desktop-pools/eng.yaml": poolManifest("eng", 2),
	})
	merged := map[string]string{"desktop-classes/office.yaml": classManifest("office", 1)}
	platform, _, _ := seedCommits(t, map[string]string{"side.yaml": "x: 1\n"}, merged)
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = tenant
	fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
	if on {
		fc.sar = syncWritesPools("openshift-gitops", "team-a-dev")
	}
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		desk := a.Group == desktops.Group
		switch token {
		case "author":
			return a.Namespace == "team-a-dev" && desk && (a.Resource == "vdipools" || a.Resource == "vdiinstances" || a.Resource == "vdiclasses" && a.Verb == "use")
		case "admin":
			return a.Namespace == "team-a-dev"
		case "classes":
			return desk && a.Resource == "vdiclasses" && a.Namespace == ""
		case "class-viewer":
			return a.Resource == "vdiclasses" && (a.Verb == verbList && a.Namespace == "" || a.Verb == "use") ||
				a.Verb == verbList && a.Namespace == "team-a-dev" && desk
		case "picker", "picker-nouse":
			if a.Resource == "vdiclasses" {
				return a.Verb == verbList && a.Namespace == "" || token == "picker" && a.Verb == "use" && a.Namespace == "team-a-dev"
			}
			return a.Namespace == "team-a-dev" && desk && (a.Resource == "vdipools" || a.Resource == "vdiinstances")
		case "viewer":
			return a.Verb == verbList && desk && (a.Namespace == "team-a-dev" || a.Resource == "vdiclasses")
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
	co := changeset.New(store, repos, nil, rs, nil, nil, "main", "dotvirt/proposed").WithSyncNamespace("openshift-gitops").WithTenantKinds(kinds).WithPlatformRepo(platform)
	s := desktopsServerWith(t, fc, &desktopsSource{held: true}, co, Config{BaseBranch: "main", TenantKinds: kinds, PlatformRepo: platform})
	co.UseAuthorizer(s)
	co.WithDesktops(s.desktops)
	return s
}

const (
	newPool    = `{"namespace":"team-a-dev","name":"design","class":"workstation","seats":4,"warm":1,"assignment":"Personal","idleTimeout":"30m","releaseAfter":"720h","subjects":[{"kind":"Group","name":"designers"}]}`
	newDesktop = `{"namespace":"team-a-dev","name":"carol-dev","owner":"carol","class":"workstation","running":true}`
	newClass   = `{"name":"cad","image":"quay.io/deskube/desktop-cad:2","idleTimeout":"1h"}`
)

// Each form's spec stages one new file where the repo layout files its kind,
// rendered as the dry run shows it before anything is staged: a pool and a
// desktop in their project's repo, a class in the platform repo.
func TestDesktopCreatesStageTheirFile(t *testing.T) {
	s := createServer(t, desktopKinds)
	for _, c := range []struct {
		name, token, route, body, project, path, yaml string
	}{
		{"a pool", "admin", "/api/desktoppools", newPool, "team-a", "team-a-dev/desktop-pools/design.yaml",
			"apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: design\n  namespace: team-a-dev\nspec:\n" +
				"  assignment: Personal\n  className: workstation\n  idleTimeout: 30m\n  releaseAfter: 720h\n  seats: 4\n" +
				"  subjects:\n  - kind: Group\n    name: designers\n  warm: 1\n"},
		{"a desktop made one by one", "admin", "/api/desktops", newDesktop, "team-a", "team-a-dev/desktops/carol-dev.yaml",
			"apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: carol-dev\n  namespace: team-a-dev\nspec:\n" +
				"  className: workstation\n  owner: carol\n  running: true\n"},
		{"an ownerless desktop of an image, off", "author", "/api/desktops",
			`{"namespace":"team-a-dev","name":"kiosk","image":"quay.io/deskube/desktop:3","running":false}`, "team-a", "team-a-dev/desktops/kiosk.yaml",
			"apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: kiosk\n  namespace: team-a-dev\nspec:\n" +
				"  image: quay.io/deskube/desktop:3\n  running: false\n"},
		{"a class", "classes", "/api/desktopclasses", newClass, "platform", "desktop-classes/cad.yaml",
			"apiVersion: vdi.desku.be/v1alpha1\nkind: VdiClass\nmetadata:\n  name: cad\nspec:\n  idleTimeout: 1h\n  image: quay.io/deskube/desktop-cad:2\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := do(s, c.token, http.MethodPost, c.route+"?dryRun=true", c.body)
			wantStatus(t, rec, http.StatusOK)
			p := decodeBody[model.StagePreview](t, rec)
			if want := []model.PreviewFile{{Kind: "create", Path: c.path, YAML: c.yaml}}; p.Project != c.project || !slices.Equal(p.Files, want) {
				t.Fatalf("dry run = %+v, want %s %+v", p, c.project, want)
			}
			rec = do(s, c.token, http.MethodPost, c.route, c.body)
			wantStatus(t, rec, http.StatusOK)
			v := decodeBody[model.DraftView](t, rec)
			i := slices.IndexFunc(v.Items, func(it model.DraftItem) bool { return it.YAML == c.yaml })
			if i < 0 || v.Items[i].Kind != "create" {
				t.Fatalf("staged %+v, want the dry run's file", v.Items)
			}
		})
	}
}

// What DeskuBe refuses of a new pool, desktop or class is refused as it is
// staged, naming the path, and the dry run refuses it alike; the form says
// the same before it sends (desktopspecs.json). A name git declares, or one
// that runs, is not created over.
func TestDesktopCreatesRefuseWhatDeskuBeRefuses(t *testing.T) {
	s := createServer(t, desktopKinds)
	pool := func(fields string) string {
		return `{"namespace":"team-a-dev","name":"design","class":"workstation",` + fields + `}`
	}
	for _, c := range []struct {
		name, route, body string
		code              int
		says              string
	}{
		{"warm over seats", "/api/desktoppools", pool(`"seats":2,"warm":3`), http.StatusBadRequest, "spec.warm 3 exceeds spec.seats 2"},
		{"a release on a shared pool", "/api/desktoppools", pool(`"seats":2,"assignment":"Shared","releaseAfter":"720h"`), http.StatusBadRequest,
			"spec.releaseAfter needs assignment Personal"},
		{"a release in days", "/api/desktoppools", pool(`"seats":2,"releaseAfter":"30d"`), http.StatusBadRequest, "spec.releaseAfter 30d is not a duration"},
		{"a name DeskuBe starts no desktop with", "/api/desktoppools", `{"namespace":"team-a-dev","name":"9lab","class":"workstation","seats":1}`,
			http.StatusBadRequest, "metadata.name 9lab is no pool name DeskuBe takes"},
		{"a desktop of nothing", "/api/desktops", `{"namespace":"team-a-dev","name":"kiosk","running":true}`, http.StatusBadRequest,
			"spec.className or spec.image is required"},
		{"a pool git declares", "/api/desktoppools", `{"namespace":"team-a-dev","name":"eng","class":"workstation","seats":1}`, http.StatusConflict,
			"git declares team-a-dev/eng already, in team-a-dev/desktop-pools/eng.yaml"},
		{"a pool that runs", "/api/desktoppools", `{"namespace":"team-a-dev","name":"lab","class":"workstation","seats":1}`, http.StatusConflict,
			"desktop pool lab runs in team-a-dev already: open its page to change it"},
		{"a desktop that runs", "/api/desktops", `{"namespace":"team-a-dev","name":"solo","class":"workstation","running":true}`, http.StatusConflict,
			"desktop solo runs in team-a-dev already"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, target := range []string{c.route + "?dryRun=true", c.route} {
				rec := do(s, "admin", http.MethodPost, target, c.body)
				if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) {
					t.Fatalf("%s = %d %q, want %d saying %q", target, rec.Code, rec.Body.String(), c.code, c.says)
				}
			}
		})
	}
	for _, c := range []struct{ name, body, says string }{
		{"no image", `{"name":"cad","image":""}`, "spec.image is required"},
		{"an idle timeout in days", `{"name":"cad","image":"quay.io/deskube/desktop-cad:2","idleTimeout":"1d"}`, "spec.idleTimeout 1d is not a duration"},
		{"a class git declares", `{"name":"office","image":"quay.io/deskube/desktop-cad:2"}`, "git declares office already, in desktop-classes/office.yaml"},
		{"a class that runs", `{"name":"workstation","image":"quay.io/deskube/desktop-cad:2"}`, "desktop class workstation runs already"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := do(s, "classes", http.MethodPost, "/api/desktopclasses", c.body)
			if rec.Code < 400 || !strings.Contains(rec.Body.String(), c.says) {
				t.Fatalf("= %d %q, want refused saying %q", rec.Code, rec.Body.String(), c.says)
			}
		})
	}
}

// Whoever sets a new desktop's owner, or a new pool's subjects, is asked what
// DeskuBe asks of whoever grants them: one who may write desktops and pools
// but bind no one is refused, the refusal naming the missing right; without
// an owner or subjects, nothing is granted and nothing more is asked.
func TestDesktopCreatesAskWhatTheyGrant(t *testing.T) {
	s := createServer(t, desktopKinds)
	for _, c := range []struct{ name, route, body string }{
		{"a pool's subjects", "/api/desktoppools", newPool},
		{"a desktop's owner", "/api/desktops", newDesktop},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := do(s, "author", http.MethodPost, c.route, c.body)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "you may not create rolebindings in team-a-dev") {
				t.Fatalf("= %d %q, want refused naming create on rolebindings", rec.Code, rec.Body.String())
			}
		})
	}
	for _, body := range []string{
		`{"namespace":"team-a-dev","name":"open","class":"workstation","seats":2}`,
	} {
		wantStatus(t, do(s, "author", http.MethodPost, "/api/desktoppools", body), http.StatusOK)
	}
	wantStatus(t, do(s, "author", http.MethodPost, "/api/desktops", `{"namespace":"team-a-dev","name":"spare","class":"workstation","running":true}`), http.StatusOK)
}

// A reader is offered no create and may make none; a class goes to who may
// create classes alone, the pools and desktops to who may write them there.
func TestDesktopCreatesAreTheirWritersAlone(t *testing.T) {
	s := createServer(t, desktopKinds)
	for _, c := range []struct{ token, route, body, says string }{
		{"viewer", "/api/desktoppools", newPool, "you may not create vdipools in team-a-dev"},
		{"viewer", "/api/desktops", newDesktop, "you may not create vdiinstances in team-a-dev"},
		{"viewer", "/api/desktopclasses", newClass, "not authorized to create or update vdiclasses"},
		{"admin", "/api/desktopclasses", newClass, "not authorized to create or update vdiclasses"},
		{"classes", "/api/desktoppools", newPool, "you may not create vdipools in team-a-dev"},
	} {
		rec := do(s, c.token, http.MethodPost, c.route, c.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s %s = %d %q, want refused saying %q", c.token, c.route, rec.Code, rec.Body.String(), c.says)
		}
	}
	for _, token := range []string{"viewer", "classes"} {
		rec := do(s, token, http.MethodGet, "/api/drafts", "")
		wantStatus(t, rec, http.StatusOK)
		if body := rec.Body.String(); strings.Contains(body, "desktop") {
			t.Errorf("%s's drafts after refusals = %s", token, body)
		}
	}

	ns := func(token string) model.NamespaceCaps {
		rec := do(s, token, http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")
		wantStatus(t, rec, http.StatusOK)
		return *decodeBody[model.Capabilities](t, rec).Namespace
	}
	cl := func(token string) model.ClusterCaps {
		rec := do(s, token, http.MethodGet, "/api/capabilities", "")
		wantStatus(t, rec, http.StatusOK)
		return *decodeBody[model.Capabilities](t, rec).Cluster
	}
	if c := ns("viewer"); c.DesktopPool.Create || c.Desktop.Create {
		t.Errorf("a reader is offered pools %+v and desktops %+v", c.DesktopPool, c.Desktop)
	}
	if c := cl("viewer"); c.DesktopClass.Create {
		t.Errorf("a reader is offered classes %+v", c.DesktopClass)
	}
	if c := ns("admin"); !c.DesktopPool.Create || !c.Desktop.Create {
		t.Errorf("a project admin is offered pools %+v and desktops %+v", c.DesktopPool, c.Desktop)
	}
	if c := cl("classes"); !c.DesktopClass.Create {
		t.Errorf("a class author is offered classes %+v", c.DesktopClass)
	}
	if c := cl("admin"); c.DesktopClass.Create {
		t.Errorf("a project admin is offered classes %+v", c.DesktopClass)
	}
}

// Until Argo CD applies desktops as their project's own account, no tenant
// repo takes a new pool or desktop, and whoever could author one is told
// what holds it back, as adopting one is.
func TestDesktopCreatesWaitOnTheSyncAccount(t *testing.T) {
	s := createServer(t, tenancy.Policy{})
	for _, route := range []string{"/api/desktoppools", "/api/desktops"} {
		body := newPool
		if route == "/api/desktops" {
			body = newDesktop
		}
		rec := do(s, "admin", http.MethodPost, route, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "turns sync impersonation on") {
			t.Errorf("%s = %d %q, want held for the sync account", route, rec.Code, rec.Body.String())
		}
	}
	if c := decodeBody[model.Capabilities](t, do(s, "admin", http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")).Namespace; c.DesktopPool.Create || !c.DesktopsHeld {
		t.Errorf("caps = %+v, want no create and held said", c)
	}
}

const desktopsOffSays = "desktops are not on for team-a-dev: a platform admin turns them on from the project's Configure tab"

// Where desktops are not on, no pool or desktop is offered, whoever could
// make one is told why, and each route writing one refuses it, naming the fix
// and who makes it; once on, each passes. Git's pool that never ran is a row
// of its own, with its file.
func TestDesktopsWaitToBeTurnedOn(t *testing.T) {
	put := func(yaml string) string {
		raw, _ := json.Marshal(model.UpdateManifestRequest{YAML: yaml})
		return string(raw)
	}
	pool := `{"namespace":"team-a-dev","name":"open","class":"workstation","seats":2}`
	writes := []struct{ name, method, path, body string }{
		{"a new pool", http.MethodPost, "/api/desktoppools", pool},
		{"a new pool's dry run", http.MethodPost, "/api/desktoppools?dryRun=true", pool},
		{"a new desktop", http.MethodPost, "/api/desktops", `{"namespace":"team-a-dev","name":"spare","class":"workstation","running":true}`},
		{"git's pool, edited", http.MethodPut, "/api/objects/desktoppool/team-a-dev/eng", put(poolManifest("eng", 3))},
	}
	for _, on := range []bool{false, true} {
		s := deskServer(t, desktopKinds, on, nil)
		for _, w := range writes {
			rec := do(s, "admin", w.method, w.path, w.body)
			switch {
			case on && rec.Code != http.StatusOK:
				t.Errorf("%s, desktops on: %d %q", w.name, rec.Code, rec.Body.String())
			case !on && (rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), desktopsOffSays)):
				t.Errorf("%s, desktops off: %d %q, want refused naming the fix", w.name, rec.Code, rec.Body.String())
			}
		}
		for _, token := range []string{"admin", "author"} {
			c := decodeBody[model.Capabilities](t, do(s, token, http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")).Namespace
			if c.DesktopPool.Create != on || c.Desktop.Update != on || c.DesktopsOff == on || c.DesktopsHeld {
				t.Errorf("desktops on=%v, %s's caps %+v", on, token, c)
			}
		}
		if c := decodeBody[model.Capabilities](t, do(s, "viewer", http.MethodGet, "/api/capabilities?namespace=team-a-dev", "")).Namespace; c.DesktopsOff {
			t.Errorf("desktops on=%v, told off to a viewer who may list no rolebindings", on)
		}
		got := getDesktops(t, s, "viewer", "/api/desktops")
		if want := []model.DesktopInGit{{Resource: "vdipools", Namespace: "team-a-dev", Name: "eng", SourceFile: "team-a-dev/desktop-pools/eng.yaml"}}; !slices.Equal(got.InGit, want) {
			t.Errorf("desktops on=%v: in git, not running = %+v, want %+v", on, got.InGit, want)
		}
	}
}

// syncRecorder records each sync asked of Argo CD.
type syncRecorder struct{ synced []string }

func (r *syncRecorder) Resync(_ context.Context, _, project string, k model.Kind, ns, name string) (model.ResyncResult, error) {
	r.synced = append(r.synced, project+" "+k.Kind+" "+ns+"/"+name)
	return model.ResyncResult{Application: "team-a"}, nil
}

// A pool or a desktop git declares is synced alone from its own route, by
// who may change it, through the VMs' Resync: weighed as the caller beside
// the escalation, and only where desktops are on.
func TestDeclaredDesktopsResyncAlone(t *testing.T) {
	for _, on := range []bool{false, true} {
		rs := &syncRecorder{}
		s := deskServer(t, desktopKinds, on, rs)
		s.tasks = tasks.New(s.bus)
		rec := do(s, "admin", http.MethodPost, "/api/objects/desktoppool/team-a-dev/eng/resync", "")
		switch {
		case on && (rec.Code != http.StatusOK || !slices.Equal(rs.synced, []string{"team-a VdiPool team-a-dev/eng"})):
			t.Errorf("desktops on: %d %q, synced %v", rec.Code, rec.Body.String(), rs.synced)
		case !on && (rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), desktopsOffSays) || len(rs.synced) != 0):
			t.Errorf("desktops off: %d %q, synced %v", rec.Code, rec.Body.String(), rs.synced)
		}
		rs.synced = nil
		wantStatus(t, do(s, "viewer", http.MethodPost, "/api/objects/desktoppool/team-a-dev/eng/resync", ""), http.StatusForbidden)
		wantStatus(t, do(s, "admin", http.MethodPost, "/api/objects/desktoppool/team-a-dev/ghost/resync", ""), http.StatusNotFound)
		wantStatus(t, do(s, "admin", http.MethodPost, "/api/objects/network/team-a-dev/eng/resync", ""), http.StatusBadRequest)
		wantStatus(t, do(s, "admin", http.MethodPost, "/api/objects/desktoppool/team-a-dev/Not%20A%20Name/resync", ""), http.StatusBadRequest)
		if len(rs.synced) != 0 {
			t.Errorf("desktops on=%v: refused syncs reached Argo CD: %v", on, rs.synced)
		}
		// Every attempt on a pool is recorded, as dotvirt's account acts on
		// it; a name no object can carry never is.
		var pools []string
		for _, o := range s.tasks.Ops() {
			if !o.Pool || o.Desktop || o.Verb != "Resync" {
				t.Errorf("desktops on=%v: feed op %+v, want pool resyncs alone", on, o)
			}
			pools = append(pools, o.Name+" "+strconv.FormatBool(o.OK))
		}
		if want := []string{"ghost false", "eng " + strconv.FormatBool(on)}; !slices.Equal(pools, want) {
			t.Errorf("desktops on=%v: feed %v, want %v", on, pools, want)
		}
	}
}

// A new pool's or desktop's form asks which classes its maker and the
// project's sync account may both use there: none where the sync account may
// use none, null to who may not list the classes, and to who may make
// nothing there, whatever classes it may use.
func TestDesktopFormsOfferTheUsableClasses(t *testing.T) {
	for _, on := range []bool{true, false} {
		s := deskServer(t, desktopKinds, on, nil)
		for token, want := range map[string][]string{
			"picker":       {"workstation"},
			"picker-nouse": {},
			"author":       nil,
			"class-viewer": nil,
		} {
			if !on && want != nil {
				want = []string{}
			}
			rec := do(s, token, http.MethodGet, "/api/capabilities?classes=team-a-dev", "")
			wantStatus(t, rec, http.StatusOK)
			c := decodeBody[model.Capabilities](t, rec).Classes
			if c == nil || c.Namespace != "team-a-dev" || !slices.Equal(c.Usable, want) || (c.Usable == nil) != (want == nil) {
				t.Errorf("sync account on=%v, %s is offered %+v, want %#v", on, token, c, want)
			}
		}
	}
}
