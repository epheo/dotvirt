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

// soloFile is solo as git declares it: its owner the one it runs for, a
// comment the edit keeps, and no spec.running, which reads as on.
const soloFile = "# solo's own desktop\napiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n  namespace: team-a-dev\n" +
	"spec:\n  className: workstation # the team's\n  owner: solo\n"

// powerServer serves team-a-dev's repo declaring solo, a desktop given to bob
// in git alone, one carrying a restart request, a pool's desktop, and a pool,
// through the real coordinator over the desktops as they run. The tenant may
// do anything to desktops and pools there and bind nothing; owner anything
// there; desks the desktops alone, so it reads solo's own document of the
// repo; viewer may list them.
func powerServer(t *testing.T) *Server {
	t.Helper()
	marked := strings.Replace(instanceManifest("marked"), "metadata:\n", "metadata:\n  annotations:\n    vdi.desku.be/restart: \"2026-11-28T10:00:00Z\"\n", 1)
	repo, _, _ := seedCommits(t, map[string]string{"team-a-dev/side.yaml": "x: 1\n"}, map[string]string{
		"team-a-dev/desktops/solo.yaml":     soloFile,
		"team-a-dev/desktops/fresh.yaml":    strings.Replace(instanceManifest("fresh"), "owner: alice", "owner: bob", 1),
		"team-a-dev/desktops/marked.yaml":   marked,
		"team-a-dev/desktops/lab-1.yaml":    instanceManifest("lab-1"),
		"team-a-dev/desktop-pools/lab.yaml": poolManifest("lab", 2),
	})
	fc := newFakeCluster(t)
	fc.namespaces[0].Annotations["dotvirt.io/repo"] = repo
	fc.readsVMs = func(token, ns string) bool { return ns == "team-a-dev" }
	fc.ssar = func(token string, a *authzv1.ResourceAttributes) bool {
		if a.Namespace != "team-a-dev" {
			return false
		}
		desk := a.Group == desktops.Group && (a.Resource == "vdipools" || a.Resource == "vdiinstances" || a.Resource == "vdiclaims" || a.Resource == "vdiclasses" && a.Verb == "use")
		switch token {
		case "owner":
			return true
		case tenantToken:
			return desk
		case "desks":
			return a.Group == desktops.Group && a.Resource == "vdiinstances"
		case "viewer":
			return desk && a.Verb == verbList
		}
		return false
	}
	fc.dryRuns = fc.ssar
	fc.serveKinds(model.KindVdiPool, model.KindVdiInstance)
	store, err := draft.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repos := git.NewRepoSet(t.Context(), "", "", nil, false, nil, time.Hour)
	kinds := tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: desktops.Group, Kind: "VdiPool"}, {Group: desktops.Group, Kind: "VdiInstance"}}}
	fc.sar = syncWritesPools("openshift-gitops", "team-a-dev")
	co := changeset.New(store, repos, nil, nil, nil, nil, "main", "dotvirt/proposed").WithSyncNamespace("openshift-gitops").WithTenantKinds(kinds)
	s := desktopsServerWith(t, fc, &desktopsSource{held: true}, co, Config{BaseBranch: "main", TenantKinds: kinds})
	co.UseAuthorizer(s)
	co.WithDesktops(s.desktops)
	return s
}

func turn(s *Server, token, desktop, body string) (int, string, model.DraftView) {
	rec := do(s, token, http.MethodPost, "/api/objects/desktop/team-a-dev/"+desktop+"/running", body)
	var v model.DraftView
	if rec.Code == http.StatusOK {
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
	}
	return rec.Code, rec.Body.String(), v
}

func stagedDesktop(v model.DraftView, name string) *model.DraftItem {
	i := slices.IndexFunc(v.Items, func(it model.DraftItem) bool { return it.Resource == "desktop" && it.Name == name })
	if i < 0 {
		return nil
	}
	return &v.Items[i]
}

// Turning a declared desktop off in git stages its file with spec.running
// false and nothing else changed, named as its power; on again, the file is
// as git holds it, and nothing stays staged.
func TestDesktopPowerIsStagedInGit(t *testing.T) {
	s := powerServer(t)
	off := strings.Replace(soloFile, "  owner: solo\n", "  owner: solo\n  running: false\n", 1)
	for _, token := range []string{tenantToken, "desks"} {
		code, body, v := turn(s, token, "solo", `{"running":false}`)
		it := stagedDesktop(v, "solo")
		if code != http.StatusOK || it == nil {
			t.Fatalf("%s: off = %d %q", token, code, body)
		}
		if it.Kind != "edit" || it.YAML != off || it.BaseYAML != soloFile {
			t.Fatalf("%s: staged %q over %q, want only spec.running added", token, it.YAML, it.BaseYAML)
		}
		if want := []model.Change{{Field: "Power", Action: "change", From: "On", To: "Off"}}; !slices.Equal(it.Changes, want) {
			t.Fatalf("%s: changes = %+v, want %+v", token, it.Changes, want)
		}
		if v.DefaultTitle != "Update solo: Power On -> Off" {
			t.Errorf("%s: title = %q", token, v.DefaultTitle)
		}
		// Asked again, the same change stays staged.
		if code, _, v := turn(s, token, "solo", `{"running":false}`); code != http.StatusOK || stagedDesktop(v, "solo").YAML != off {
			t.Fatalf("%s: off twice = %d %+v", token, code, v)
		}
		code, body, v = turn(s, token, "solo", `{"running":true}`)
		if code != http.StatusOK || stagedDesktop(v, "solo") != nil {
			t.Fatalf("%s: on again = %d %q, want nothing staged", token, code, body)
		}
		// Already as git declares it: nothing is staged.
		if code, _, v := turn(s, token, "solo", `{"running":true}`); code != http.StatusOK || stagedDesktop(v, "solo") != nil {
			t.Fatalf("%s: on as git holds it = %d %+v", token, code, v)
		}
	}
}

// The power goes on top of an edit of the desktop already staged, and both
// are named.
func TestDesktopPowerGoesOnTopOfAStagedEdit(t *testing.T) {
	s := powerServer(t)
	edited := strings.Replace(soloFile, "className: workstation", "className: cad", 1)
	raw, _ := json.Marshal(model.UpdateManifestRequest{YAML: edited})
	wantStatus(t, do(s, tenantToken, http.MethodPut, "/api/objects/desktop/team-a-dev/solo", string(raw)), http.StatusOK)
	code, body, v := turn(s, tenantToken, "solo", `{"running":false}`)
	it := stagedDesktop(v, "solo")
	if code != http.StatusOK || it == nil {
		t.Fatalf("off over an edit = %d %q", code, body)
	}
	if want := strings.Replace(edited, "  owner: solo\n", "  owner: solo\n  running: false\n", 1); it.YAML != want {
		t.Fatalf("staged %q, want %q", it.YAML, want)
	}
	if len(it.Changes) != 2 || it.Changes[0].Field != "Edit desktop" || it.Changes[1] != (model.Change{Field: "Power", Action: "change", From: "On", To: "Off"}) {
		t.Fatalf("changes = %+v, want the edit and the power", it.Changes)
	}
	// On again leaves the edit staged, as it was.
	if _, _, v := turn(s, tenantToken, "solo", `{"running":true}`); stagedDesktop(v, "solo") == nil || stagedDesktop(v, "solo").YAML != edited {
		t.Fatalf("on again = %+v, want the edit alone", v)
	}
}

// The staging gate weighs the power as it weighs any edit of the desktop:
// the route's right to change desktops, the grants an owner git holds and
// the cluster does not ask of the writer, DeskuBe's rules on the file. A
// pool's desktop, a pool, an undeclared desktop and a request naming no
// power are refused.
func TestDesktopPowerPassesTheStagingGate(t *testing.T) {
	s := powerServer(t)
	for _, c := range []struct {
		name, token, desktop, body string
		code                       int
		says                       string
	}{
		{"a reader who may not change desktops", "viewer", "solo", `{"running":false}`, http.StatusForbidden, "update"},
		{"an owner git holds and the cluster does not", tenantToken, "fresh", `{"running":false}`, http.StatusForbidden, "you may not create rolebindings in team-a-dev"},
		{"a restart request in git", tenantToken, "marked", `{"running":false}`, http.StatusBadRequest, "asks DeskuBe for a restart"},
		{"a pool's desktop", tenantToken, "lab-1", `{"running":false}`, http.StatusBadRequest, "team-a-dev/lab-1 is a pool's desktop: the claim holding it starts and stops it"},
		{"not in git", tenantToken, "mine", `{"running":false}`, http.StatusNotFound, "team-a-dev/mine"},
		{"no power named", tenantToken, "solo", `{}`, http.StatusBadRequest, "running is required"},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, body, _ := turn(s, c.token, c.desktop, c.body)
			if code != c.code || !strings.Contains(body, c.says) {
				t.Fatalf("= %d %q, want %d saying %q", code, body, c.code, c.says)
			}
		})
	}
	// Who may bind gives bob his desktop as git already does.
	if code, body, v := turn(s, "owner", "fresh", `{"running":false}`); code != http.StatusOK || stagedDesktop(v, "fresh") == nil {
		t.Fatalf("fresh as owner = %d %q", code, body)
	}
	rec := do(s, tenantToken, http.MethodPost, "/api/objects/desktoppool/team-a-dev/lab/running", `{"running":false}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "only a desktop made one by one is turned on or off in git") {
		t.Fatalf("a pool turned off = %d %q", rec.Code, rec.Body.String())
	}
}
