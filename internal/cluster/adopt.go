package cluster

import (
	"context"
	"fmt"
	"maps"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
)

// GVR is the dynamic-client address of one managed kind.
func GVR(k model.Kind) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: k.Group, Version: k.Version, Resource: k.Plural}
}

// trackingIDAnnotation is ArgoCD's resource-tracking key, formatted
// "<app>:<group>/<kind>:<namespace>/<name>" where <app> may be "<ns>/<name>".
const trackingIDAnnotation = "argocd.argoproj.io/tracking-id"

// adoptableKinds are the namespace-scoped kinds captured for adoption: the VM,
// its DataVolumes and the namespaced backings model.AdoptedKinds names, which
// is tenancy.TenantKinds plus the raw NetworkAttachmentDefinition. The
// coordinator leaves that one out of a tenant repo, naming the platform tier,
// rather than the capture going silent about it.
var adoptableKinds = append([]schema.GroupVersionResource{
	GVR(model.KindVM),
	{Group: "cdi.kubevirt.io", Version: "v1beta1", Resource: "datavolumes"},
}, adoptedGVRs(false)...)

// clusterAdoptableKinds are the cluster-scoped kinds adoption captures. Opt-in
// per resource row, not every platform kind: a capture takes each object of a
// kind the caller can read, which a MachineConfig or the next module's kind
// must not get by default. A Namespace joins through AdoptProject with its
// tenancy labels.
var clusterAdoptableKinds = adoptedGVRs(true)

func adoptedGVRs(clusterScoped bool) []schema.GroupVersionResource {
	var out []schema.GroupVersionResource
	for _, k := range model.AdoptedKinds() {
		if k.ClusterScoped == clusterScoped {
			out = append(out, GVR(k))
		}
	}
	return out
}

// What the cluster stamps on every namespace rather than what its author
// declared: the apiserver's name label, the pod-security levels OpenShift's
// label-sync controller derives from SCC grants (declared in git, Argo would
// fight that controller on the next grant; enforce is never controller-set, so
// it stays), and the SCC ranges the policy controller allocates per cluster.
var (
	namespaceLabelsToStrip = []string{
		"kubernetes.io/metadata.name",
		"pod-security.kubernetes.io/audit",
		"pod-security.kubernetes.io/audit-version",
		"pod-security.kubernetes.io/warn",
		"pod-security.kubernetes.io/warn-version",
	}
	namespaceAnnotationPrefixesToStrip = []string{"openshift.io/sa.scc.", "security.openshift.io/"}
)

// LiveNamespace captures what an existing namespace carries, under the caller's
// token, stripped to what its author declared. Nil when the namespace does not
// exist: adoption then renders a fresh one.
func (c *Client) LiveNamespace(ctx context.Context, name string) (*netgen.LiveNamespace, error) {
	ns, err := c.kube.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read namespace %s: %w", name, err)
	}
	labels := maps.Clone(ns.Labels)
	for _, k := range namespaceLabelsToStrip {
		delete(labels, k)
	}
	ann := stripAnnotations(ns.Annotations)
	for k := range ann {
		for _, prefix := range namespaceAnnotationPrefixesToStrip {
			if strings.HasPrefix(k, prefix) {
				delete(ann, k)
				break
			}
		}
	}
	return &netgen.LiveNamespace{Labels: labels, Annotations: ann}, nil
}

// AdoptableObjects: everything running in namespaces that git does not describe,
// plus the kinds the caller could not read.
//
// Skips what AdoptHold holds. So a pool's desktop, and one carrying a pool's
// labels past its pool (desktops.PoolHeld): DeskuBe makes them, and refuses
// those labels to any other writer.
//
// Forbidden kinds are named in unreadable, never an error: capture runs under the
// caller's token and standard admin roles miss some kinds; failing hard would put
// adoption out of their reach, silence would read partial as whole.
func (c *Client) AdoptableObjects(ctx context.Context, namespaces []string, foreignApps map[string]bool) (objs []model.Adoptable, unreadable []string, err error) {
	seen := map[string]bool{}
	for _, ns := range namespaces {
		objs, unreadable, err = c.capture(ctx, adoptableKinds, ns, foreignApps, objs, unreadable, seen)
		if err != nil {
			return nil, nil, err
		}
	}
	return objs, unreadable, nil
}

// ClusterAdoptableObjects is AdoptableObjects for the platform tier: every
// cluster-scoped object of the platform kinds that git does not describe.
func (c *Client) ClusterAdoptableObjects(ctx context.Context, foreignApps map[string]bool) (objs []model.Adoptable, unreadable []string, err error) {
	return c.capture(ctx, clusterAdoptableKinds, "", foreignApps, nil, nil, map[string]bool{})
}

// capture sweeps kinds in one namespace ("" = cluster scope), appending to objs and
// unreadable (seen dedupes the unreadable names across namespaces).
func (c *Client) capture(ctx context.Context, kinds []schema.GroupVersionResource, ns string, foreignApps map[string]bool,
	objs []model.Adoptable, unreadable []string, seen map[string]bool) ([]model.Adoptable, []string, error) {
	for _, gvr := range kinds {
		res := c.dyn.Resource(gvr)
		lister := res.Namespace(ns)
		if ns == "" {
			lister = res
		}
		list, err := lister.List(ctx, metav1.ListOptions{})
		if err != nil {
			if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
				continue
			}
			if apierrors.IsForbidden(err) {
				if !seen[gvr.Resource] {
					seen[gvr.Resource] = true
					unreadable = append(unreadable, gvr.Resource)
				}
				continue
			}
			return nil, nil, fmt.Errorf("read %s in %s: %w", gvr.Resource, ns, err)
		}
		for i := range list.Items {
			obj := &list.Items[i]
			if AdoptHoldOf(obj).Why(foreignApps) != "" || gvr == desktops.GVRInstance && desktops.PoolHeld(obj) {
				continue
			}
			m, err := adoptManifest(obj)
			if err != nil {
				return nil, nil, fmt.Errorf("serialize %s %s/%s: %w", gvr.Resource, ns, obj.GetName(), err)
			}
			objs = append(objs, model.Adoptable{
				Namespace: ns,
				Name:      obj.GetName(),
				Kind:      obj.GetKind(),
				Path:      adoptPath(obj),
				Manifest:  m,
			})
		}
	}
	return objs, unreadable, nil
}

// AdoptHold is what a running object's metadata says against declaring it in
// git. Every adoption weighs it, so a VM adopted alone and one captured with
// its namespace are refused alike.
type AdoptHold struct {
	// Claim is the ArgoCD application its tracking-id names, when the id is this
	// object's own: a clone carries its source's. The annotation alone proves
	// only that some app once declared the object: Why weighs it.
	Claim string
	// Owner is the object that derives it ("Kind name"): dataVolumeTemplates
	// DVs and UDN-rendered NADs must not be declared beside their owner.
	Owner string
	// Deleting: it still LISTs while a finalizer runs, and the capture strips
	// deletionTimestamp, so the merge would re-create what was just deleted.
	Deleting bool
}

// AdoptHoldOf reads obj's hold.
func AdoptHoldOf(obj metav1.Object) AdoptHold {
	h := AdoptHold{Deleting: obj.GetDeletionTimestamp() != nil}
	// A name may hold a colon, so only the first two split. A cluster-scoped
	// object's id may carry its app's namespace: the name alone matches it.
	if id := strings.SplitN(obj.GetAnnotations()[trackingIDAnnotation], ":", 3); len(id) == 3 {
		ns, name, _ := strings.Cut(id[2], "/")
		if name == obj.GetName() && (obj.GetNamespace() == "" || ns == obj.GetNamespace()) {
			h.Claim = id[0]
		}
	}
	if refs := obj.GetOwnerReferences(); len(refs) > 0 {
		h.Owner = refs[0].Kind + " " + refs[0].Name
	}
	return h
}

// Why is the reason the object stays out of git, "" when nothing holds it.
// foreignApps are the live apps on other sources (argo.Snapshot.ForeignApps): one
// of them declares the object, so a second repo would fight it. The OWN app is
// not among them: whether this repo declares an object is git's call, and after
// repo loss the own app survives while git declares nothing (the recovery case).
// A deleted app's annotation is residue; holding on it would strand the object.
func (h AdoptHold) Why(foreignApps map[string]bool) string {
	switch {
	case h.Deleting:
		return "it is being deleted"
	case h.Owner != "":
		return h.Owner + " manages it"
	case foreignApps[h.Claim]:
		return "ArgoCD application " + h.Claim + " manages it"
	}
	return ""
}

// adoptManifest strips a live object to desired state: status, apply-time metadata, and
// the volatile annotations the VM export already drops. Kind-agnostic, so one path
// serves every adoptable kind. Unstructured keeps removed keys gone, unlike the typed
// ExportManifest, which needs its empty status stripped afterwards.
func adoptManifest(obj *unstructured.Unstructured) ([]byte, error) {
	u := obj.DeepCopy()
	unstructured.RemoveNestedField(u.Object, "status")
	for _, f := range []string{
		"uid", "resourceVersion", "generation", "creationTimestamp",
		"deletionTimestamp", "deletionGracePeriodSeconds",
		"managedFields", "selfLink", "ownerReferences", "finalizers",
	} {
		unstructured.RemoveNestedField(u.Object, "metadata", f)
	}
	if ann := u.GetAnnotations(); len(ann) > 0 {
		if cleaned := stripAnnotations(ann); len(cleaned) == 0 {
			unstructured.RemoveNestedField(u.Object, "metadata", "annotations")
		} else {
			u.SetAnnotations(cleaned)
		}
	}
	// Older KubeVirt pins the matcher's ControllerRevision into spec; declared in
	// git it turns any later matcher edit into a webhook reject ("Name updated
	// without updating RevisionName"). KubeVirt's own GitOps guidance is to strip it.
	unstructured.RemoveNestedField(u.Object, "spec", "instancetype", "revisionName")
	unstructured.RemoveNestedField(u.Object, "spec", "preference", "revisionName")
	return yaml.Marshal(u.Object)
}

// adoptPath places a captured object where dotvirt's own generators would have written
// it (model.Kind.RepoPath), so adopting then editing through the UI lands on ONE file. A
// layout of its own would leave the same object declared twice in the same Application
// source, which Argo reports as a duplicate and neither file's deletion resolves. A kind
// the layout does not place falls back to a kind-suffixed name, which cannot collide
// with a VM of the same name.
func adoptPath(obj *unstructured.Unstructured) string {
	ns, name := obj.GetNamespace(), obj.GetName()
	if _, k, ok := model.LookupKind(obj.GetKind()); ok {
		if p := k.RepoPath(ns, name); p != "" {
			return p
		}
	}
	if ns == "" {
		return name + "." + strings.ToLower(obj.GetKind()) + ".yaml"
	}
	return ns + "/" + name + "." + strings.ToLower(obj.GetKind()) + ".yaml"
}

// ApplyOAuthClient converges the OAuthClient SSO needs under THIS client's
// identity: the caller's RBAC is the gate, so neither dotvirt's SA nor the
// operator ever holds oauthclients permissions.
func (c *Client) ApplyOAuthClient(ctx context.Context, id, secret, redirectURL string) error {
	gvr := schema.GroupVersionResource{Group: "oauth.openshift.io", Version: "v1", Resource: "oauthclients"}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion":   "oauth.openshift.io/v1",
		"kind":         "OAuthClient",
		"metadata":     map[string]any{"name": id},
		"secret":       secret,
		"redirectURIs": []any{redirectURL},
		"grantMethod":  "auto",
	}}
	_, err := c.dyn.Resource(gvr).Apply(ctx, id, obj, metav1.ApplyOptions{FieldManager: "dotvirt", Force: true})
	return err
}

// DeleteOwnOAuthToken revokes one of THIS client's user's OAuth access tokens
// cluster-wide, by object name (auth.OAuthTokenName). useroauthaccesstokens is
// OpenShift's self-service view: any user may delete their own tokens, and
// another user's answer NotFound.
func (c *Client) DeleteOwnOAuthToken(ctx context.Context, name string) error {
	gvr := schema.GroupVersionResource{Group: "oauth.openshift.io", Version: "v1", Resource: "useroauthaccesstokens"}
	return c.dyn.Resource(gvr).Delete(ctx, name, metav1.DeleteOptions{})
}
