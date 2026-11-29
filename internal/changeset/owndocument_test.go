package changeset

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
)

func ownVM(ns, name string, cores int) string {
	return "apiVersion: kubevirt.io/v1\nkind: VirtualMachine\nmetadata:\n  name: " + name + "\n  namespace: " + ns +
		"\nspec:\n  runStrategy: Always\n  template:\n    spec:\n      domain:\n        cpu:\n          cores: " + string(rune('0'+cores)) + "\n"
}

func namedPolicy(group, ns, name, app string) string {
	return "apiVersion: " + group + "/v1\nkind: NetworkPolicy\nmetadata:\n  name: " + name + "\n  namespace: " + ns +
		"\nspec:\n  podSelector:\n    matchLabels:\n      app: " + app + "\n"
}

// Clone to Template derives the VM asked for, wherever its file holds it:
// never the object ahead of it in that file.
func TestStageSaveTemplateDerivesTheVMsOwnDocument(t *testing.T) {
	bare := seedBareFiles(t, map[string][]byte{
		"alpha/pair.yaml":  []byte(ownVM("alpha", "web", 2) + "---\n" + ownVM("beta", "db", 7)),
		"alpha/glued.yaml": []byte(ownVM("alpha", "api", 3) + "--- # glued\n" + ownVM("beta", "cache", 9)),
	})
	c := newTestCoordinator(t, false)
	id := auth.Identity{Username: "alice"}
	proj := project.ProjectInfo{Name: "p", Repo: bare}

	view, err := c.StageSaveTemplate(id, proj, proj, model.SaveTemplateRequest{Name: "db-golden", SourceNamespace: "beta", SourceName: "db"})
	if err != nil {
		t.Fatalf("StageSaveTemplate: %v", err)
	}
	raw, _ := json.Marshal(view)
	if !strings.Contains(string(raw), "cores: 7") || strings.Contains(string(raw), "cores: 2") || strings.Contains(string(raw), "alpha") {
		t.Errorf("template of db = %s, want db's own spec alone", raw)
	}
	_, err = c.StageSaveTemplate(id, proj, proj, model.SaveTemplateRequest{Name: "cache-golden", SourceNamespace: "beta", SourceName: "cache"})
	if !errors.Is(err, model.ErrConflict) || strings.Contains(err.Error(), "cores") {
		t.Errorf("a VM sharing its document: %v, want a conflict", err)
	}
}

// A file the index cannot name apart - one object twice, or the same kind,
// namespace and name under two API groups - is never rewritten whole: the
// gate would weigh one of the two, and the other's text would reach the
// editor and the draft. A refusal over a file declaring another object never
// names that object.
func TestWholeFileWritesRefuseWhatTheyCannotWeigh(t *testing.T) {
	bare := seedBareFiles(t, map[string][]byte{
		"alpha/twin.yaml": []byte(namedPolicy("networking.k8s.io", "alpha", "allow-web", "web") + "---\n" +
			namedPolicy("crd.projectcalico.org", "alpha", "allow-web", "calico-secret")),
		"alpha/pair.yaml": []byte(namedPolicy("networking.k8s.io", "alpha", "allow-db", "db") + "---\n" +
			namedPolicy("networking.k8s.io", "beta", "deny-hidden", "hidden")),
	})
	c := newTestCoordinator(t, false)
	id := auth.Identity{Username: "alice"}
	proj := project.ProjectInfo{Name: "p", Repo: bare}
	np := string(draft.ResourceNetworkPolicy)

	for _, name := range []string{"allow-web", "allow-db"} {
		_, spec := c.ObjectSpec(proj, np, kindsOf(draft.ResourceNetworkPolicy), "alpha", name, false)
		_, edit := c.StageUpdateManifest(id, proj, np, "alpha", name, model.UpdateManifestRequest{YAML: namedPolicy("networking.k8s.io", "alpha", name, "x")})
		_, del := c.StageDelete(id, proj, np, "alpha", name)
		for verb, err := range map[string]error{"spec": spec, "edit": edit, "delete": del} {
			if !errors.Is(err, model.ErrConflict) {
				t.Errorf("%s %s: %v, want a conflict", verb, name, err)
				continue
			}
			for _, leak := range []string{"calico", "beta", "deny-hidden"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("%s %s: %q names %q", verb, name, err, leak)
				}
			}
		}
	}
}

// A whole-file edit's diff shows a reader of the whole repo the file it was
// staged on; once base moved on, only its object's own document of whatever
// the file holds now. Anyone else sees the own document of either side that
// holds more, and whether they read the whole repo is asked only then.
func TestEditSidesShowWhatTheCallerReads(t *testing.T) {
	staged := namedPolicy("networking.k8s.io", "alpha", "allow-web", "web")
	edited := namedPolicy("networking.k8s.io", "alpha", "allow-web", "web-v2")
	headed := "# beta/deny-hidden opens 5432\n---\n" + staged
	sibling := namedPolicy("networking.k8s.io", "beta", "deny-hidden", "hidden")
	entry := func(manifest, pinned string) draft.Entry {
		return draft.Entry{Kind: draft.KindEdit, Resource: draft.ResourceNetworkPolicy, Namespace: "alpha", Name: "allow-web",
			SourceFile: "alpha/allow-web.yaml", Manifest: manifest, BaseBlob: git.BlobID([]byte(pinned))}
	}
	for _, tc := range []struct {
		what            string
		e               draft.Entry
		current         string
		whole, asked    bool
		wantYAML, wantB string
	}{
		{"on the staged version", entry(edited, headed), headed, true, true, edited, headed},
		{"once a sibling joined", entry(edited, headed), staged + "---\n" + sibling, true, true, edited, staged},
		{"once the object left", entry(edited, headed), sibling, true, true, edited, ""},
		{"beside a header, to a reader of it alone", entry(edited, headed), headed, false, true, edited, staged},
		{"a restore keeping a header", entry("# kept\n---\n"+edited, staged), staged, false, true, edited, staged},
		{"of nothing but the document", entry(edited, staged), staged, false, false, edited, staged},
	} {
		asked := false
		yaml, base := editSides(tc.e, []byte(tc.current), func() bool { asked = true; return tc.whole })
		if yaml != tc.wantYAML || base != tc.wantB {
			t.Errorf("%s: sides = %q over %q, want %q over %q", tc.what, yaml, base, tc.wantYAML, tc.wantB)
		}
		if asked != tc.asked {
			t.Errorf("%s: asked whether the caller reads the whole repo = %v, want %v", tc.what, asked, tc.asked)
		}
	}
}

// A VM's settings edit applies to its own document server-side, so it stages
// in a file declaring other objects too: what the stager sees of it, the
// preview and the draft, is the change alone, never the rest of the file.
func TestSettingsEditBesideOtherObjectsCarriesNoneOfThem(t *testing.T) {
	bare := seedBareFiles(t, map[string][]byte{"alpha/pair.yaml": []byte(ownVM("alpha", "web", 2) + "---\n" + ownVM("beta", "db", 7))})
	c := newTestCoordinator(t, false)
	id := auth.Identity{Username: "alice"}
	proj := project.ProjectInfo{Name: "p", Repo: bare}
	cores := 4

	changes, err := c.PreviewEdit(id, proj, "beta", "db", model.VMEdit{CPUCores: &cores})
	if err != nil {
		t.Fatalf("PreviewEdit: %v", err)
	}
	view, err := c.StageEdit(id, proj, "beta", "db", model.EditRequest{VMEdit: model.VMEdit{CPUCores: &cores}})
	if err != nil {
		t.Fatalf("StageEdit: %v", err)
	}
	for what, v := range map[string]any{"preview": changes, "draft": view} {
		raw, _ := json.Marshal(v)
		if !strings.Contains(string(raw), "CPU") || strings.Contains(string(raw), "web") || strings.Contains(string(raw), "alpha/") {
			t.Errorf("%s = %s, want db's CPU change alone", what, raw)
		}
	}
}
