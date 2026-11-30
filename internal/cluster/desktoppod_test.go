package cluster

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A desktop's size is its desktop container's: the web bridge's share is
// never counted, so a class that sets none reads as none.
func TestADesktopPodsSizeIsItsDesktopContainers(t *testing.T) {
	bridge := corev1.Container{Name: "bridge", Resources: corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("25m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
	}}
	pod := func(desktop corev1.ResourceRequirements) corev1.Pod {
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "brave-6d4f8b9c7-x2k4p"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "desktop", Resources: desktop}, bridge}},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "desktop", RestartCount: 1}, {Name: "bridge", RestartCount: 2}}},
		}
	}

	unset := DesktopPodOf([]corev1.Pod{pod(corev1.ResourceRequirements{})})
	if unset.Requests.CPU != 0 || unset.Requests.Memory != 0 || unset.Limits.Memory != 0 || unset.Restarts != 3 {
		t.Fatalf("a desktop sizing nothing = %+v", unset)
	}

	sized := DesktopPodOf([]corev1.Pod{pod(corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi"), "nvidia.com/gpu": resource.MustParse("1")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi"), "nvidia.com/gpu": resource.MustParse("1")},
	})})
	if sized.Requests.CPU != 2 || sized.Requests.Memory != 4<<30 || sized.Requests.GPU["nvidia.com/gpu"] != 1 ||
		sized.Limits.CPU != 0 || sized.Limits.Memory != 4<<30 {
		t.Fatalf("a sized desktop = %+v", sized)
	}
}
