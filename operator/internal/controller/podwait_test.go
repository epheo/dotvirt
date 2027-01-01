package controller

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A pod that does not come up names its cause where the operator can see it,
// else the command that shows it.
func TestPodWait(t *testing.T) {
	class := "standard"
	claim := func(phase corev1.PersistentVolumeClaimPhase, class *string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "dotvirt-drafts"},
			Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: class},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: phase},
		}
	}
	refused := appsv1.DeploymentCondition{Type: appsv1.DeploymentReplicaFailure, Status: corev1.ConditionTrue, Message: "exceeded quota: small"}
	for _, c := range []struct {
		name         string
		claim        *corev1.PersistentVolumeClaim
		conds        []appsv1.DeploymentCondition
		reason, says string
	}{
		{"no default class", claim(corev1.ClaimPending, nil), nil, "NoDefaultStorageClass", "dotvirt-drafts"},
		{"claim waits for its first pod", claim(corev1.ClaimPending, &class), nil, "Progressing", "kubectl -n team describe pod -l app=dotvirt"},
		{"volume bound without a class", claim(corev1.ClaimBound, nil), nil, "Progressing", "describe pod"},
		{"pod refused", claim(corev1.ClaimPending, &class), []appsv1.DeploymentCondition{refused}, "PodRefused", "exceeded quota: small"},
	} {
		d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "dotvirt", Namespace: "team"}, Status: appsv1.DeploymentStatus{Conditions: c.conds}}
		if reason, msg := podWait(d, c.claim); reason != c.reason || !strings.Contains(msg, c.says) {
			t.Errorf("%s: podWait = %s %q, want %s naming %q", c.name, reason, msg, c.reason, c.says)
		}
	}
}
