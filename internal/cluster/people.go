package cluster

import (
	"context"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/epheo/dotvirt/internal/model"
)

// OpenShift keeps its users and groups as objects (user.openshift.io); other
// clusters name them only in tokens and bindings.
var (
	GVRUsers  = schema.GroupVersionResource{Group: "user.openshift.io", Version: "v1", Resource: "users"}
	GVRGroups = schema.GroupVersionResource{Group: "user.openshift.io", Version: "v1", Resource: "groups"}
)

// People lists the cluster's users, or its groups with each one's member
// count, on the caller's client: one list.
func (c *Client) People(ctx context.Context, kind string) ([]model.Person, error) {
	dyn, err := c.dynamic()
	if err != nil {
		return nil, err
	}
	gvr := GVRUsers
	if kind == "Group" {
		gvr = GVRGroups
	}
	list, err := dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]model.Person, 0, len(list.Items))
	for _, o := range list.Items {
		p := model.Person{Kind: kind, Name: o.GetName()}
		if kind == "Group" {
			users, _, _ := unstructured.NestedStringSlice(o.Object, "users")
			p.Members = new(len(users))
		} else {
			p.FullName, _, _ = unstructured.NestedString(o.Object, "fullName")
		}
		out = append(out, p)
	}
	return out, nil
}

// Bindings lists namespace's RoleBindings on the caller's client: one list.
func (c *Client) Bindings(ctx context.Context, namespace string) ([]rbacv1.RoleBinding, error) {
	list, err := c.kube.RbacV1().RoleBindings(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}
