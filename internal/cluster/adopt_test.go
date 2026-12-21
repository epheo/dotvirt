package cluster

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/pkg/tenancy"
)

// adoptableListKinds registers every kind the sweep visits. The fake panics on an
// unregistered one, where a real cluster answers NoMatch and the sweep skips it.
func adoptableListKinds() map[schema.GroupVersionResource]string {
	kinds := map[schema.GroupVersionResource]string{}
	for _, gvr := range append(append([]schema.GroupVersionResource{}, adoptableKinds...), clusterAdoptableKinds...) {
		singular := strings.TrimSuffix(gvr.Resource, "s")
		kinds[gvr] = strings.ToUpper(singular[:1]) + singular[1:] + "List"
	}
	return kinds
}

func liveObj(apiVersion, kind, ns, name string, meta map[string]any) *unstructured.Unstructured {
	m := map[string]any{"namespace": ns, "name": name}
	for k, v := range meta {
		m[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiVersion,
		"kind":       kind,
		"metadata":   m,
		"spec":       map[string]any{},
		"status":     map[string]any{"phase": "Running"},
	}}
}

// Foreign-claimed objects are declared by another repo; owned ones are derived.
// Capturing either gives one object two sources. The own app is excluded
// upstream so recovery can re-capture what it still tracks.
func TestAdoptableObjectsSkipsClaimedAndOwned(t *testing.T) {
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), adoptableListKinds(),
		liveObj("kubevirt.io/v1", "VirtualMachine", "team-a", "web", nil),
		liveObj("networking.k8s.io/v1", "NetworkPolicy", "team-a", "deny", nil),
		// Declared by another live app's repo: leave it alone.
		liveObj("kubevirt.io/v1", "VirtualMachine", "team-a", "claimed", map[string]any{
			"annotations": map[string]any{trackingIDAnnotation: "dotvirt-platform:kubevirt.io/VirtualMachine:team-a/claimed"},
		}),
		// A clone of it: KubeVirt copies the source's annotations, id included.
		liveObj("kubevirt.io/v1", "VirtualMachine", "team-a", "claimed-clone", map[string]any{
			"annotations": map[string]any{trackingIDAnnotation: "dotvirt-platform:kubevirt.io/VirtualMachine:team-a/claimed"},
		}),
		// Created by a VM's dataVolumeTemplates, not declared beside it.
		liveObj("cdi.kubevirt.io/v1beta1", "DataVolume", "team-a", "web-disk", map[string]any{
			"ownerReferences": []any{map[string]any{"kind": "VirtualMachine", "name": "web"}},
		}),
	)

	got, _, err := NewClient(nil, nil, dc).AdoptableObjects(context.Background(), []string{"team-a"},
		map[string]bool{"dotvirt-platform": true})
	if err != nil {
		t.Fatalf("AdoptableObjects: %v", err)
	}
	paths := map[string]bool{}
	for _, o := range got {
		paths[o.Path] = true
	}
	if len(got) != 3 {
		t.Fatalf("want the unclaimed VMs and policy only, got %d: %v", len(got), paths)
	}
	if !paths["team-a/web.yaml"] || !paths["team-a/claimed-clone.yaml"] || !paths["team-a/networkpolicies/deny.yaml"] {
		t.Errorf("unexpected capture set: %v", paths)
	}
}

// A captured object must land where dotvirt's own generators write it, or adopting and
// then editing it through the UI leaves two files declaring one object in the same
// Application source.
func TestAdoptPathMatchesGeneratorLayout(t *testing.T) {
	for _, tc := range []struct{ apiVersion, kind, want string }{
		{"kubevirt.io/v1", "VirtualMachine", "team-a/web.yaml"},
		{"k8s.ovn.org/v1", "UserDefinedNetwork", "team-a/networks/web.yaml"},
		{"networking.k8s.io/v1", "NetworkPolicy", "team-a/networkpolicies/web.yaml"},
		{"k8s.ovn.org/v1", "EgressFirewall", "team-a/egressfirewalls/default.yaml"},
		{"vdi.desku.be/v1alpha1", "VdiPool", "team-a/desktop-pools/web.yaml"},
		{"vdi.desku.be/v1alpha1", "VdiInstance", "team-a/desktops/web.yaml"},
	} {
		if got := adoptPath(liveObj(tc.apiVersion, tc.kind, "team-a", "web", nil)); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.kind, got, tc.want)
		}
	}
}

// A terminating object still LISTs while its finalizers run, and adoptManifest strips
// exactly the fields that mark it as going away. Capturing one would turn a delete into
// a PR that re-creates it.
func TestAdoptableObjectsSkipsTerminating(t *testing.T) {
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), adoptableListKinds(),
		liveObj("k8s.ovn.org/v1", "UserDefinedNetwork", "team-a", "dying", map[string]any{
			"deletionTimestamp": "2026-07-25T00:00:00Z",
			"finalizers":        []any{"k8s.ovn.org/user-defined-network-protection"},
		}),
	)
	got, _, err := NewClient(nil, nil, dc).AdoptableObjects(context.Background(), []string{"team-a"}, nil)
	if err != nil {
		t.Fatalf("AdoptableObjects: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("adopting a terminating object would resurrect it; got %v", got)
	}
}

// ArgoCD leaves the tracking-id behind when an Application is deleted. Nothing declares
// such an object, and the inventory already reports it NotTracked and offers adoption,
// so skipping on the bare annotation would strand it outside git with a button that
// silently does nothing for it.
func TestAdoptableObjectsTakesResidueOfDeletedApp(t *testing.T) {
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), adoptableListKinds(),
		liveObj("kubevirt.io/v1", "VirtualMachine", "team-a", "orphan", map[string]any{
			"annotations": map[string]any{trackingIDAnnotation: "deleted-app:kubevirt.io/VirtualMachine:team-a/orphan"},
		}),
	)
	got, _, err := NewClient(nil, nil, dc).AdoptableObjects(context.Background(), []string{"team-a"},
		map[string]bool{"some-other-app": true})
	if err != nil {
		t.Fatalf("AdoptableObjects: %v", err)
	}
	if len(got) != 1 || got[0].Name != "orphan" {
		t.Fatalf("a tracking-id naming a deleted Application is residue, not a claim; got %v", got)
	}
}

// Adoption runs under the caller's own token, and the standard OpenShift admin role
// grants no egressfirewalls. Failing hard on an unreadable kind would put adoption out
// of reach of every non-cluster-admin; the kind is skipped and named instead, so the
// caller can be told the capture stopped short of the whole namespace.
func TestAdoptableObjectsReportsUnreadableKind(t *testing.T) {
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), adoptableListKinds(),
		liveObj("kubevirt.io/v1", "VirtualMachine", "team-a", "web", nil),
	)
	dc.PrependReactor("list", "egressfirewalls", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "egressfirewalls"}, "", nil)
	})
	got, unreadable, err := NewClient(nil, nil, dc).AdoptableObjects(context.Background(), []string{"team-a"}, nil)
	if err != nil {
		t.Fatalf("an unreadable kind must not fail the adoption: %v", err)
	}
	if len(got) != 1 || got[0].Name != "web" {
		t.Fatalf("readable kinds must still be captured, got %v", got)
	}
	if len(unreadable) != 1 || unreadable[0] != "egressfirewalls" {
		t.Fatalf("the skipped kind must be reported, got %v", unreadable)
	}
}

// A kind whose CRD is not installed is absent, not withheld, so it is neither captured
// nor reported: nothing of it can exist to adopt.
func TestAdoptableObjectsSkipsAbsentCRDSilently(t *testing.T) {
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), adoptableListKinds())
	dc.PrependReactor("list", "userdefinednetworks", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, &meta.NoKindMatchError{}
	})
	_, unreadable, err := NewClient(nil, nil, dc).AdoptableObjects(context.Background(), []string{"team-a"}, nil)
	if err != nil {
		t.Fatalf("AdoptableObjects: %v", err)
	}
	if len(unreadable) != 0 {
		t.Fatalf("an absent CRD is not a permission gap, got %v", unreadable)
	}
}

// A ControllerRevision pin (older KubeVirt writes spec.instancetype.revisionName
// into the VM spec) must not enter git: declared there, any later matcher edit
// stages a Name change with the stale RevisionName, which the webhook rejects.
func TestAdoptManifestStripsRevisionName(t *testing.T) {
	vm := liveObj("kubevirt.io/v1", "VirtualMachine", "team-a", "web", nil)
	vm.Object["spec"] = map[string]any{
		"instancetype": map[string]any{
			"kind":         "VirtualMachineClusterInstancetype",
			"name":         "u1.medium",
			"revisionName": "web-u1.medium-v1beta1-abc",
		},
		"preference": map[string]any{
			"name":         "fedora",
			"revisionName": "web-fedora-v1beta1-def",
		},
	}
	out, err := adoptManifest(vm)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "revisionName") {
		t.Errorf("revisionName survives adoption:\n%s", s)
	}
	if !strings.Contains(s, "name: u1.medium") || !strings.Contains(s, "name: fedora") {
		t.Errorf("matcher names lost while stripping:\n%s", s)
	}
}

// A pool and a desktop made one by one come under git; a pool's own desktop
// never, held by its owner reference or by a label a pool reads alone.
func TestAdoptableDesktops(t *testing.T) {
	const v = "vdi.desku.be/v1alpha1"
	pooled := func(name string, meta map[string]any) *unstructured.Unstructured {
		return liveObj(v, "VdiInstance", "team-a", name, meta)
	}
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), adoptableListKinds(),
		liveObj(v, "VdiPool", "team-a", "design", nil),
		liveObj(v, "VdiInstance", "team-a", "alice-desk", nil),
		pooled("design-bob", map[string]any{"ownerReferences": []any{map[string]any{"apiVersion": v, "kind": "VdiPool", "name": "design"}}}),
		pooled("design-carol", map[string]any{"labels": map[string]any{"vdi.desku.be/pool": "design"}}),
		pooled("design-dave", map[string]any{"labels": map[string]any{"vdi.desku.be/claim": "dave"}}),
		pooled("design-erin", map[string]any{"labels": map[string]any{"vdi.desku.be/claim-uid": "uid-erin"}}),
	)
	got, _, err := NewClient(nil, nil, dc).AdoptableObjects(context.Background(), []string{"team-a"}, nil)
	if err != nil {
		t.Fatalf("AdoptableObjects: %v", err)
	}
	var paths []string
	for _, o := range got {
		paths = append(paths, o.Path)
	}
	slices.Sort(paths)
	if want := []string{"team-a/desktop-pools/design.yaml", "team-a/desktops/alice-desk.yaml"}; !slices.Equal(paths, want) {
		t.Errorf("captured %v, want %v", paths, want)
	}
}

// A desktop enters git with its owner, which is set once, and without the
// restart it last asked for, a live request.
func TestAdoptManifestOfADesktop(t *testing.T) {
	d := liveObj("vdi.desku.be/v1alpha1", "VdiInstance", "team-a", "alice-desk", map[string]any{
		"annotations": map[string]any{"vdi.desku.be/restart": "2026-11-28T10:00:00Z", "team": "design"},
		"uid":         "uid-1",
	})
	d.Object["spec"] = map[string]any{"className": "workstation", "owner": "alice"}
	d.Object["status"] = map[string]any{"phase": "Ready", "restart": "2026-11-28T10:00:00Z"}
	out, err := adoptManifest(d)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	meta := got["metadata"].(map[string]any)
	if ann := meta["annotations"]; !reflect.DeepEqual(ann, map[string]any{"team": "design"}) || meta["uid"] != nil || got["status"] != nil {
		t.Errorf("metadata %v, status %v: want the restart, uid and status gone", meta, got["status"])
	}
	if spec := got["spec"].(map[string]any); spec["owner"] != "alice" || spec["className"] != "workstation" {
		t.Errorf("spec %v, want its owner and class kept", spec)
	}
}

// Adoption stages into the platform repo: a kind its AppProject refuses would
// fail the whole sync.
func TestClusterAdoptableKindsAreDeclarableOnThePlatform(t *testing.T) {
	platform := map[schema.GroupVersionResource]bool{}
	for _, k := range tenancy.PlatformKinds(true) {
		platform[schema.GroupVersionResource{Group: k.Group, Version: k.Version, Resource: k.Resource}] = true
	}
	for _, gvr := range clusterAdoptableKinds {
		if !platform[gvr] {
			t.Errorf("%s is adopted but not in tenancy.PlatformKinds(true)", gvr)
		}
	}
}
