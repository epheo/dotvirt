package changeset

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

func soloManifest(meta, spec string) string {
	return "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: solo\n  namespace: team-a\n" + meta + "spec:\n" + spec
}

func labManifest(meta, spec string) string {
	return "apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: lab\n  namespace: team-a\n" + meta + "spec:\n" + spec
}

const (
	soloSpec = "  className: workstation\n  owner: alice\n"
	labSpec  = "  className: workstation\n  seats: 4\n"
	kept     = "  annotations:\n    note: kept\n"
)

// desktopRig is a coordinator over team-a's repo, whose tenant repos may
// declare pools and desktops: solo, alice's, and pool lab. Its first commit
// still carries a restart solo's page asked for then; first is its hash.
func desktopRig(t *testing.T) (c *Coordinator, proj project.ProjectInfo, first string) {
	t.Helper()
	bare, work := seedWork(t, map[string][]byte{
		"team-a/desktops/solo.yaml":     []byte(soloManifest("  annotations:\n    note: kept\n    vdi.desku.be/restart: r1\n", soloSpec)),
		"team-a/desktop-pools/lab.yaml": []byte(labManifest("", "  className: workstation\n  seats: 2\n")),
	})
	writeWorkFile(t, work, "team-a/desktops/solo.yaml", []byte(soloManifest(kept, soloSpec+"  idleTimeout: 1h\n")))
	writeWorkFile(t, work, "team-a/desktop-pools/lab.yaml", []byte(labManifest("", labSpec)))
	gitRun(t, work, "commit", "-qam", "solo idles out, lab grows")
	gitRun(t, work, "push", "-q", "origin", "main")

	c = newTestCoordinator(t, false).WithSyncNamespace("openshift-gitops").WithTenantKinds(tenancy.Policy{Allowed: []tenancy.GroupKind{
		{Group: "vdi.desku.be", Kind: "VdiPool"}, {Group: "vdi.desku.be", Kind: "VdiInstance"},
	}})
	proj = project.ProjectInfo{Name: "team-a", Repo: bare}
	commits, err := c.ObjectHistory(proj, []model.Kind{model.KindVdiInstance}, "team-a", "solo", 10, true)
	if err != nil || len(commits) != 2 {
		t.Fatalf("solo's history = %v %+v", err, commits)
	}
	return c, proj, commits[1].Hash
}

// What DeskuBe refuses of a pool or a desktop is refused as it is staged,
// naming the field, never left to a failed sync after the merge.
func TestDesktopEditsDeskuBeRefusesAreRefused(t *testing.T) {
	c, proj, _ := desktopRig(t)
	id := auth.Identity{Username: "alice"}
	for _, tc := range []struct {
		name, resource, object, yaml, want string
	}{
		{"owner changed", "desktop", "solo", soloManifest(kept, "  className: workstation\n  owner: bob\n"),
			"spec.owner is set once, and git holds alice: hand a desktop over as a new desktop under another name"},
		{"owner removed", "desktop", "solo", soloManifest(kept, "  className: workstation\n"), "spec.owner is set once"},
		{"pool label", "desktop", "solo", soloManifest("  labels:\n    vdi.desku.be/pool: lab\n", soloSpec), "metadata.labels vdi.desku.be/pool is DeskuBe's"},
		{"claim label", "desktop", "solo", soloManifest("  labels:\n    vdi.desku.be/claim: alice\n", soloSpec), "metadata.labels vdi.desku.be/claim is DeskuBe's"},
		{"claim UID label", "desktoppool", "lab", labManifest("  labels:\n    vdi.desku.be/claim-uid: u1\n", labSpec), "metadata.labels vdi.desku.be/claim-uid is DeskuBe's"},
		{"pool owner reference", "desktop", "solo",
			soloManifest("  ownerReferences:\n  - apiVersion: vdi.desku.be/v1alpha1\n    kind: VdiPool\n    name: lab\n    uid: u1\n", soloSpec),
			"metadata.ownerReferences names VdiPool lab"},
		{"restart", "desktop", "solo", soloManifest("  annotations:\n    vdi.desku.be/restart: r2\n", soloSpec), "metadata.annotations vdi.desku.be/restart asks DeskuBe for a restart"},
		{"pool restart", "desktoppool", "lab", labManifest("  annotations:\n    vdi.desku.be/restart: r2\n", labSpec), "metadata.annotations vdi.desku.be/restart"},
		{"no class nor image", "desktop", "solo", soloManifest(kept, "  owner: alice\n"), "spec.className or spec.image is required"},
		{"idle timeout", "desktop", "solo", soloManifest(kept, soloSpec+"  idleTimeout: soon\n"), "spec.idleTimeout soon is not a duration"},
		{"no class", "desktoppool", "lab", labManifest("", "  seats: 4\n"), "spec.className is required"},
		{"no seat", "desktoppool", "lab", labManifest("", "  className: workstation\n  seats: 0\n"), "spec.seats is required, a whole number of at least 1"},
		{"warm past seats", "desktoppool", "lab", labManifest("", labSpec+"  warm: 5\n"), "spec.warm 5 exceeds spec.seats 4"},
		{"assignment", "desktoppool", "lab", labManifest("", labSpec+"  assignment: Weekly\n"), "spec.assignment is Personal or Shared"},
		{"release of a shared pool", "desktoppool", "lab", labManifest("", labSpec+"  assignment: Shared\n  releaseAfter: 720h\n"),
			"spec.releaseAfter needs assignment Personal"},
		{"release after", "desktoppool", "lab", labManifest("", labSpec+"  releaseAfter: a month\n"), "spec.releaseAfter a month is not a duration"},
		{"subject", "desktoppool", "lab", labManifest("", labSpec+"  subjects:\n  - kind: ServiceAccount\n    name: robot\n"), "spec.subjects[0] is a User or a Group"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.StageUpdateManifest(id, proj, tc.resource, "team-a", tc.object, model.UpdateManifestRequest{YAML: tc.yaml})
			if !errors.Is(err, model.ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("staged: %v, want refused with %q", err, tc.want)
			}
		})
	}

	// What DeskuBe takes stages.
	for _, ok := range []struct{ resource, object, yaml string }{
		{"desktop", "solo", soloManifest(kept, soloSpec+"  image: quay.io/deskube/desktop:2\n")},
		{"desktoppool", "lab", labManifest("  labels:\n    team: a\n", labSpec+"  warm: 4\n  assignment: Personal\n  releaseAfter: 720h\n  subjects:\n  - kind: Group\n    name: engineers\n")},
	} {
		if _, err := c.StageUpdateManifest(id, proj, ok.resource, "team-a", ok.object, model.UpdateManifestRequest{YAML: ok.yaml}); err != nil {
			t.Errorf("%s %s refused: %v", ok.resource, ok.object, err)
		}
	}
}

// Adoption passes the same refusals: a desktop whose owner git holds as
// another's, and one carrying a pool's labels, are not brought under git.
func TestAdoptingADesktopDeskuBeRefusesIsRefused(t *testing.T) {
	c, proj, _ := desktopRig(t)
	id := auth.Identity{Username: "alice"}
	adopt := func(name, yaml string) error {
		_, err := c.AdoptObject(id, proj, model.Adoptable{
			Namespace: "team-a", Name: name, Kind: model.KindVdiInstance.Kind,
			Path: model.KindVdiInstance.RepoPath("team-a", name), Manifest: []byte(yaml),
		})
		return err
	}
	if err := adopt("solo", soloManifest("", "  className: workstation\n  owner: bob\n")); !errors.Is(err, model.ErrInvalid) || !strings.Contains(err.Error(), "spec.owner is set once") {
		t.Errorf("solo, bob's in the cluster, adopted: %v", err)
	}
	other := strings.ReplaceAll(soloManifest("  labels:\n    vdi.desku.be/pool: lab\n", soloSpec), "name: solo", "name: lab-7")
	if err := adopt("lab-7", other); !errors.Is(err, model.ErrInvalid) || !strings.Contains(err.Error(), "metadata.labels vdi.desku.be/pool") {
		t.Errorf("a pool's desktop adopted: %v", err)
	}
	fresh := strings.ReplaceAll(soloManifest("", "  className: workstation\n  owner: carol\n"), "name: solo", "name: carol")
	if err := adopt("carol", fresh); err != nil {
		t.Errorf("carol's desktop, which git lacks, refused: %v", err)
	}
}

// Restoring a version a desktop's page asked a restart in strips that
// request alone: restored, it would restart the desktop again.
func TestRestoringADesktopStripsItsRestart(t *testing.T) {
	c, proj, first := desktopRig(t)
	view, err := c.RestoreVersion(auth.Identity{Username: "alice"}, proj, "desktop", "team-a", "solo", first)
	if err != nil {
		t.Fatalf("RestoreVersion: %v", err)
	}
	if len(view.Items) != 1 {
		t.Fatalf("draft = %+v", view.Items)
	}
	if got, want := view.Items[0].YAML, soloManifest(kept, soloSpec); got != want {
		t.Errorf("restored = %q, want %q: the version without its restart, every other byte kept", got, want)
	}
}

// The create forms say what the guard refuses before they send: each case of
// testdata/desktopspecs.json, rendered as its route renders it, is refused
// naming the manifest path the case names, or passes. The forms' validation
// (web/src/lib/desktopspec.test.ts) answers the same cases alike.
func TestDesktopFormCasesAsTheGuardWeighsThem(t *testing.T) {
	raw, err := os.ReadFile("testdata/desktopspecs.json")
	if err != nil {
		t.Fatal(err)
	}
	type formCase struct {
		Case    string
		Spec    json.RawMessage
		Refuses string
	}
	var cases struct {
		Durations            struct{ Read, Refused []string }
		Pool, Desktop, Class []formCase
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, d := range cases.Durations.Read {
		if _, err := time.ParseDuration(d); err != nil {
			t.Errorf("Go does not read %q: %v", d, err)
		}
	}
	for _, d := range cases.Durations.Refused {
		if _, err := time.ParseDuration(d); err == nil {
			t.Errorf("Go reads %q", d)
		}
	}
	for form, list := range map[draft.Resource][]formCase{
		draft.ResourceDesktopPool:  cases.Pool,
		draft.ResourceDesktop:      cases.Desktop,
		draft.ResourceDesktopClass: cases.Class,
	} {
		if len(list) < 3 {
			t.Fatalf("%d cases for %s", len(list), form)
		}
		for _, c := range list {
			e, err := renderers[form](c.Spec)
			if err != nil {
				t.Errorf("%s %q does not render: %v", form, c.Case, err)
				continue
			}
			objs, err := argoObjects(e.SourceFile, []byte(e.Manifest))
			if err != nil || len(objs) != 1 {
				t.Fatalf("%s %q renders %v %+v", form, c.Case, err, objs)
			}
			err = desktopFields(objs[0], nil)
			switch {
			case c.Refuses == "" && err != nil:
				t.Errorf("%s %q refused: %v", form, c.Case, err)
			case c.Refuses != "" && (!errors.Is(err, model.ErrInvalid) || !strings.Contains(err.Error(), ": "+c.Refuses)):
				t.Errorf("%s %q: %v, want refused naming %s", form, c.Case, err, c.Refuses)
			}
		}
	}
}
