package install

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	dotvirtv1alpha1 "github.com/epheo/dotvirt/operator/api/v1alpha1"
)

// The workload primitives shared by the operand and the managed Forgejo, so the
// two deployments cannot drift apart in posture (securityContext, probes) or in
// the boilerplate around SAs, PVCs and Services.

func serviceAccount(name string, dv *dotvirtv1alpha1.Dotvirt) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
		ObjectMeta: objectMeta(name, dv),
	}
}

func pvc(name string, dv *dotvirtv1alpha1.Dotvirt, size string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: objectMeta(name, dv),
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(size)},
			},
		},
	}
}

func service(name string, dv *dotvirtv1alpha1.Dotvirt, selector map[string]string, port int32) *corev1.Service {
	return &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: objectMeta(name, dv),
		Spec: corev1.ServiceSpec{
			Selector: selector,
			Ports:    []corev1.ServicePort{{Name: "http", Port: port, TargetPort: intstr.FromInt32(port)}},
		},
	}
}

// hardenedPodSecurityContext is dotvirt's standard restricted-v2-compatible pod
// context.
func hardenedPodSecurityContext() *corev1.PodSecurityContext {
	runAsNonRoot := true
	return &corev1.PodSecurityContext{
		RunAsNonRoot:   &runAsNonRoot,
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// SetFSGroup makes d's volumes group-writable for its non-root user. Vanilla
// Kubernetes only: OpenShift's restricted-v2 refuses any group outside the
// namespace's range ("1000 is not an allowed group") and injects its own.
func SetFSGroup(d *appsv1.Deployment) {
	fsGroup := int64(1000)
	d.Spec.Template.Spec.SecurityContext.FSGroup = &fsGroup
}

func hardenedContainerSecurityContext() *corev1.SecurityContext {
	noPrivilegeEscalation := false
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: &noPrivilegeEscalation,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

// healthProbe probes /api/healthz (both the operand and Forgejo serve it) with a
// generous 5s timeout: the default 1s kills a merely-busy service (the
// SQLite-backed forge under clone bursts), and restarting it makes the overload
// worse. failureThreshold 0 keeps the API default.
func healthProbe(port, delay, period, failureThreshold int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{Path: "/api/healthz", Port: intstr.FromInt32(port)},
		},
		InitialDelaySeconds: delay,
		PeriodSeconds:       period,
		TimeoutSeconds:      5,
		FailureThreshold:    failureThreshold,
	}
}
