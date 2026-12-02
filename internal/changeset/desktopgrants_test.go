package changeset

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"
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
	classes  map[string]string
	known    bool
}

func (f runningDesktops) LiveOwner(ns, name string) (string, bool) {
	return f.owners[ns+"/"+name], f.known
}
func (f runningDesktops) LiveSubjects(ns, name string) ([]model.DesktopSubject, bool) {
	return f.subjects[ns+"/"+name], f.known
}
func (f runningDesktops) LiveClass(_ schema.GroupVersionResource, ns, name string) (string, bool, string, bool, bool) {
	return f.classes[ns+"/"+name], false, "", f.classes[ns+"/"+name] != "", f.known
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

// classUse asks what DeskuBe's class policy asks over the object as it runs:
// a class named anew, nested sandboxes turned on, a placement set or
// changed; never one kept, nor one removed.
func TestClassUseIsAskedOverWhatRuns(t *testing.T) {
	desk := func(spec map[string]any) object {
		return object{kind: model.KindVdiInstance, ref: model.ObjectRef{Kind: "VdiInstance", Namespace: "team-a", Name: "solo"}, body: map[string]any{"spec": spec}}
	}
	use := func(class string) []Access {
		return []Access{{Verb: verbUse, Group: "vdi.desku.be", Resource: "vdiclasses", Namespace: "team-a", Name: class}}
	}
	create := []Access{{Verb: verbCreate, Group: "vdi.desku.be", Resource: "vdiclasses"}}
	near := map[string]any{"nodeSelector": map[string]any{"zone": "a"}, "priorityClassName": "low"}
	far := map[string]any{"nodeSelector": map[string]any{"zone": "b"}}
	runs := classBase{class: "cad", sandboxes: true, placement: canonicalJSON(near)}
	for name, c := range map[string]struct {
		spec map[string]any
		base classBase
		want []Access
	}{
		"a new desktop naming a class": {map[string]any{"className": "cad"}, classBase{}, use("cad")},
		"its class kept":               {map[string]any{"className": "cad", "nestedSandboxes": true, "placement": near}, runs, nil},
		"its class changed":            {map[string]any{"className": "gpu", "nestedSandboxes": true, "placement": near}, runs, use("gpu")},
		"its class removed":            {map[string]any{"image": "quay.io/x:1"}, runs, nil},
		"sandboxes turned on":          {map[string]any{"className": "cad", "nestedSandboxes": true}, classBase{class: "cad"}, create},
		"sandboxes kept on":            {map[string]any{"className": "cad", "nestedSandboxes": true}, classBase{class: "cad", sandboxes: true}, nil},
		"sandboxes turned off":         {map[string]any{"className": "cad"}, classBase{class: "cad", sandboxes: true}, nil},
		"a placement set":              {map[string]any{"className": "cad", "placement": near}, classBase{class: "cad"}, create},
		"a placement changed":          {map[string]any{"className": "cad", "nestedSandboxes": true, "placement": far}, runs, create},
		"a placement kept, reordered":  {map[string]any{"className": "cad", "nestedSandboxes": true, "placement": map[string]any{"priorityClassName": "low", "nodeSelector": map[string]any{"zone": "a"}}}, runs, nil},
		"a placement removed":          {map[string]any{"className": "cad", "nestedSandboxes": true}, runs, nil},
	} {
		if got := classUse(desk(c.spec), c.base); !slices.Equal(got, c.want) {
			t.Errorf("%s: asked %+v, want %+v", name, got, c.want)
		}
	}
	// A pool weighs its class alone.
	pool := object{kind: model.KindVdiPool, ref: model.ObjectRef{Kind: "VdiPool", Namespace: "team-a", Name: "lab"}, body: map[string]any{"spec": map[string]any{"className": "cad", "placement": near}}}
	if got := classUse(pool, classBase{class: "cad"}); len(got) != 0 {
		t.Errorf("a pool keeping its class asked %+v", got)
	}
}

// What runs is DeskuBe's old object: a class kept there asks nothing, whatever
// git holds; one that does not run, or that Argo replaces, is a create; while
// what runs is not known, git's version stands in for it.
func TestClassBaseIsWhatRuns(t *testing.T) {
	o := object{kind: model.KindVdiPool, ref: model.ObjectRef{Kind: "VdiPool", Namespace: "team-a", Name: "lab"}, body: map[string]any{"spec": map[string]any{"className": "cad"}}}
	held := map[string]any{"spec": map[string]any{"className": "office"}}
	running := runningDesktops{classes: map[string]string{"team-a/lab": "cad"}, known: true}
	if b, _ := classBaseOf(o, held, running); b.class != "cad" {
		t.Errorf("running cad, git office: base %+v, want what runs", b)
	}
	if b, _ := classBaseOf(o, held, runningDesktops{known: true}); b.class != "" {
		t.Errorf("not running: base %+v, want none", b)
	}
	if b, known := classBaseOf(o, held, runningDesktops{}); b.class != "office" || !known {
		t.Errorf("behind: base %+v, want git's", b)
	}
	if _, known := classBaseOf(o, nil, runningDesktops{}); known {
		t.Error("behind, and git holds none: known, want unknown")
	}
	forced := o
	forced.body = map[string]any{"metadata": map[string]any{"annotations": map[string]any{"argocd.argoproj.io/sync-options": "Replace=true"}}, "spec": o.body["spec"]}
	if b, _ := classBaseOf(forced, held, running); b.class != "" {
		t.Errorf("replaced by Argo: base %+v, want none", b)
	}
}
