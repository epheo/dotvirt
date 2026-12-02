package changeset

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// deskubePolicies is DeskuBe's admission at the commit the operator pins.
const deskubePolicies = "../../operator/internal/install/testdata/deskube-9228cfa/"

// policyAsks is every right a ValidatingAdmissionPolicy asks its requester
// for, as "verb group/resource", "named" when it names the object.
func policyAsks(t *testing.T, file string) []string {
	t.Helper()
	raw, err := os.ReadFile(deskubePolicies + file)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Spec struct {
			Variables   []struct{ Name, Expression string }
			Validations []struct{ Expression string }
		}
	}
	if err := yaml.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	target := regexp.MustCompile(`authorizer\.group\('([^']*)'\)\s*\.resource\('([^']*)'\)([^)]*\)\s*)*?`)
	named := func(expr string) string {
		if strings.Contains(expr, ".name(") {
			return " named"
		}
		return ""
	}
	vars := map[string]string{}
	for _, v := range p.Spec.Variables {
		if m := target.FindStringSubmatch(v.Expression); m != nil && !strings.Contains(v.Expression, ".check(") {
			vars[v.Name] = m[1] + "/" + m[2] + named(v.Expression)
		}
	}
	viaVar := regexp.MustCompile(`variables\.(\w+)\.check\('(\w+)'\)`)
	inline := regexp.MustCompile(`authorizer\.group\('([^']*)'\)\s*\.resource\('([^']*)'\)([\s\S]*?)\.check\('(\w+)'\)`)
	var out []string
	for _, v := range p.Spec.Validations {
		for _, m := range viaVar.FindAllStringSubmatch(v.Expression, -1) {
			if on, ok := vars[m[1]]; ok {
				out = append(out, m[2]+" "+on)
			}
		}
		for _, m := range inline.FindAllStringSubmatch(v.Expression, -1) {
			out = append(out, m[4]+" "+m[1]+"/"+m[2]+named(m[3]))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func asked(need []Access) []string {
	var out []string
	for _, a := range need {
		s := a.Verb + " " + a.Group + "/" + a.Resource
		if a.Name != "" {
			s += " named"
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// The gate asks the writer of an owner or of subjects exactly what DeskuBe's
// admission asks: one right fewer would let a merge grant it, one more would
// refuse what DeskuBe takes.
func TestGrantsAreWhatDeskuBeAsks(t *testing.T) {
	for file, need := range map[string][]Access{
		"vdiinstance_owner_grants.yaml": ownerGrants("team-a", "solo"),
		"vdipool_subjects.yaml":         subjectGrants("team-a", "lab"),
	} {
		want := policyAsks(t, file)
		if len(want) == 0 {
			t.Fatalf("%s asks nothing the test can read", file)
		}
		if got := asked(need); !slices.Equal(got, want) {
			t.Errorf("for %s the gate asks %v, DeskuBe %v", file, got, want)
		}
	}
	if !slices.ContainsFunc(ownerGrants("team-a", "solo"), func(a Access) bool { return a.Name == "solo-sunshine-admin" }) {
		t.Error("the owner's grants miss the desktop's own admin Secret")
	}
}

// runningDesktops is what runs, by namespace/name; absent from known reads as
// behind.
type runningDesktops struct {
	owners   map[string]string
	subjects map[string][]model.DesktopSubject
	known    bool
}

func (f runningDesktops) LiveOwner(ns, name string) (string, bool) {
	return f.owners[ns+"/"+name], f.known
}
func (f runningDesktops) LiveSubjects(ns, name string) ([]model.DesktopSubject, bool) {
	return f.subjects[ns+"/"+name], f.known
}

// A write that leaves an owner or subjects as git holds them and as they run
// grants nothing, and asks nothing more; one that differs from either, or
// from what runs when that is not known, asks the writer.
func TestGrantsAreAskedAgainstGitAndWhatRuns(t *testing.T) {
	engineers := []model.DesktopSubject{{Kind: "Group", Name: "engineers"}}
	withSubjects := labSpec + "  subjects:\n  - kind: Group\n    name: engineers\n"
	bare, _ := seedWork(t, map[string][]byte{
		"team-a/desktops/solo.yaml":     []byte(soloManifest("", soloSpec)),
		"team-a/desktop-pools/lab.yaml": []byte(labManifest("", withSubjects)),
	})
	proj := project.ProjectInfo{Name: "team-a", Repo: bare}
	for _, tc := range []struct {
		name  string
		live  DesktopsLive
		asked bool
	}{
		{"as git holds them and they run", runningDesktops{owners: map[string]string{"team-a/solo": "alice"}, subjects: map[string][]model.DesktopSubject{"team-a/lab": engineers}, known: true}, false},
		{"running otherwise", runningDesktops{owners: map[string]string{"team-a/solo": "carol"}, subjects: map[string][]model.DesktopSubject{"team-a/lab": {{Kind: "User", Name: "carol"}}}, known: true}, true},
		{"not running", runningDesktops{known: true}, true},
		{"what runs unknown", runningDesktops{}, true},
		{"no snapshot", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &rbac{}
			c := newTestCoordinator(t, false).WithSyncNamespace("openshift-gitops").WithTenantKinds(desktopKinds).WithDesktops(tc.live)
			c.UseAuthorizer(r)
			id := auth.Identity{Username: "alice"}
			for _, w := range []struct{ resource, name, yaml string }{
				{"desktop", "solo", soloManifest("", soloSpec+"  image: quay.io/deskube/desktop:2\n")},
				{"desktoppool", "lab", labManifest("", strings.Replace(withSubjects, "seats: 4", "seats: 6", 1))},
			} {
				if _, err := c.StageUpdateManifest(id, proj, w.resource, "team-a", w.name, model.UpdateManifestRequest{YAML: w.yaml}); err != nil {
					t.Fatalf("%s: %v", w.name, err)
				}
			}
			binds := slices.ContainsFunc(r.questions(), func(a Access) bool { return a.Resource == "rolebindings" })
			if binds != tc.asked {
				t.Errorf("asked to bind: %v, want %v; asked %v", binds, tc.asked, r.verbs())
			}
		})
	}
}

// A first owner and changed subjects ask the writer whatever runs, on every
// write path: the edit, the restore of an earlier version, and adoption.
func TestFirstOwnerAndNewSubjectsAskTheWriter(t *testing.T) {
	unowned := soloManifest("", "  className: workstation\n")
	withSubjects := labSpec + "  subjects:\n  - kind: User\n    name: bob\n"
	bare, work := seedWork(t, map[string][]byte{
		"team-a/desktops/solo.yaml":     []byte(soloManifest("", soloSpec)),
		"team-a/desktop-pools/lab.yaml": []byte(labManifest("", withSubjects)),
	})
	writeWorkFile(t, work, "team-a/desktops/solo.yaml", []byte(unowned))
	writeWorkFile(t, work, "team-a/desktop-pools/lab.yaml", []byte(labManifest("", labSpec)))
	gitRun(t, work, "commit", "-qam", "solo and lab given back")
	gitRun(t, work, "push", "-q", "origin", "main")
	proj := project.ProjectInfo{Name: "team-a", Repo: bare}
	// What runs holds both already: only git's version asks.
	live := runningDesktops{
		owners:   map[string]string{"team-a/solo": "alice"},
		subjects: map[string][]model.DesktopSubject{"team-a/lab": {{Kind: "User", Name: "bob"}}},
		known:    true,
	}
	r := &rbac{}
	c := newTestCoordinator(t, false).WithSyncNamespace("openshift-gitops").WithTenantKinds(desktopKinds).WithDesktops(live)
	c.UseAuthorizer(r)
	commits, err := c.ObjectHistory(proj, []model.Kind{model.KindVdiInstance}, "team-a", "solo", 10, true)
	if err != nil || len(commits) != 2 {
		t.Fatalf("solo's history = %v %+v", err, commits)
	}
	first := commits[1].Hash
	id := auth.Identity{Username: "alice"}
	adopt := func(kind model.Kind, name, yaml string) func() error {
		return func() error {
			_, err := c.AdoptObject(id, proj, model.Adoptable{Namespace: "team-a", Name: name, Kind: kind.Kind, Path: kind.RepoPath("team-a", name), Manifest: []byte(yaml)})
			return err
		}
	}
	put := func(resource, name, yaml string) func() error {
		return func() error {
			_, err := c.StageUpdateManifest(id, proj, resource, "team-a", name, model.UpdateManifestRequest{YAML: yaml})
			return err
		}
	}
	restore := func(resource, name string) func() error {
		return func() error {
			_, err := c.RestoreVersion(id, proj, resource, "team-a", name, first)
			return err
		}
	}
	for _, w := range []struct {
		name  string
		write func() error
	}{
		{"first owner, edited", put("desktop", "solo", soloManifest("", soloSpec))},
		{"first owner, restored", restore("desktop", "solo")},
		{"first owner, adopted", adopt(model.KindVdiInstance, "solo", soloManifest("", soloSpec))},
		{"subjects, edited", put("desktoppool", "lab", labManifest("", withSubjects))},
		{"subjects, restored", restore("desktoppool", "lab")},
		{"subjects, adopted", adopt(model.KindVdiPool, "lab", labManifest("", withSubjects))},
	} {
		t.Run(w.name, func(t *testing.T) {
			r.refuse(func(a Access) bool { return a.Verb == verbCreate && a.Resource == "rolebindings" })
			if err := w.write(); err == nil || !strings.Contains(err.Error(), "you may not create rolebindings in team-a") {
				t.Errorf("a writer who may not bind staged it: %v", err)
			}
			r.refuse(nil)
			if err := w.write(); err != nil {
				t.Errorf("a writer holding every right refused: %v", err)
			}
		})
	}
}

var desktopKinds = tenancy.Policy{Allowed: []tenancy.GroupKind{{Group: "vdi.desku.be", Kind: "VdiPool"}, {Group: "vdi.desku.be", Kind: "VdiInstance"}}}
