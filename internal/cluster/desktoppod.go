package cluster

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/epheo/dotvirt/internal/model"
)

// desktopLabel is what DeskuBe labels a desktop's pods with, its value the
// desktop's name.
const desktopLabel = "vdi.desku.be/instance"

// desktopContainer is the container DeskuBe runs a desktop in. The web
// bridge beside it asks a share of its own: summed in, a class that sets no
// size would read as the bridge's.
const desktopContainer = "desktop"

// DesktopPods are the pods desktop ns/name runs in, read as this client:
// labeled with its name, and named as its Deployment, of its name, names
// them. One while it runs; two through a rollout.
func (c *Client) DesktopPods(ctx context.Context, ns, name string) ([]corev1.Pod, error) {
	list, err := c.kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: desktopLabel + "=" + name})
	if err != nil {
		return nil, fmt.Errorf("list the pods of desktop %s/%s: %w", ns, name, err)
	}
	return slices.DeleteFunc(list.Items, func(p corev1.Pod) bool { return !strings.HasPrefix(p.Name, name+"-") }), nil
}

// DesktopPodOf is the newest of pods as a desktop page shows it, nil for none.
func DesktopPodOf(pods []corev1.Pod) *model.DesktopPod {
	if len(pods) == 0 {
		return nil
	}
	p := slices.MaxFunc(pods, func(a, b corev1.Pod) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })
	out := &model.DesktopPod{Node: p.Spec.NodeName}
	if p.Status.StartTime != nil {
		out.Started = p.Status.StartTime.UTC().Format(time.RFC3339)
	}
	for _, cs := range p.Status.ContainerStatuses {
		out.Restarts += cs.RestartCount
	}
	if i := slices.IndexFunc(p.Spec.Containers, func(c corev1.Container) bool { return c.Name == desktopContainer }); i >= 0 {
		add(&out.Requests, p.Spec.Containers[i].Resources.Requests)
		add(&out.Limits, p.Spec.Containers[i].Resources.Limits)
	}
	return out
}

// add sums list into s: cores, bytes, and the extended resources by name.
func add(s *model.DesktopSize, list corev1.ResourceList) {
	for name, q := range list {
		switch {
		case name == corev1.ResourceCPU:
			s.CPU += float64(q.MilliValue()) / 1000
		case name == corev1.ResourceMemory:
			s.Memory += q.Value()
		case strings.Contains(string(name), "/") && !strings.Contains(string(name), corev1.ResourceDefaultNamespacePrefix):
			if s.GPU == nil {
				s.GPU = map[string]int64{}
			}
			s.GPU[string(name)] += q.Value()
		}
	}
}

// DesktopEvents are the recent Events about desktop ns/name as this client
// reads them, newest first: its Deployment, which bears its name, its home's
// claim, and pods. DeskuBe records none of its own.
func (c *Client) DesktopEvents(ctx context.Context, ns, name string, pods []string) ([]model.Event, error) {
	out := []model.Event{}
	for _, obj := range append([]string{name, name + "-home"}, pods...) {
		list, err := c.kube.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.name=" + obj})
		if err != nil {
			return nil, fmt.Errorf("list the events of desktop %s/%s: %w", ns, name, err)
		}
		for i := range list.Items {
			out = append(out, eventOf(&list.Items[i]))
		}
	}
	sortEventsDesc(out)
	return out, nil
}
