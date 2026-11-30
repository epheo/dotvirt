package api

import (
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The values each namespace's desktops and claims carry under dash: one
// read in the wrong namespace's answer names what its caller may not list.
var (
	dashWidth   = map[string]int64{"team-a-dev": 1111, "team-b-dev": 2222}
	dashRelease = map[string]string{"team-a-dev": "2026-12-01T01:01:01Z", "team-b-dev": "2026-12-02T02:02:02Z"}
)

// servesDesktopPods answers the pods and Events lists of team-a-dev: one pod
// of solo's, on worker-1, and one Event about it.
func servesDesktopPods(fc *fakeCluster) {
	fc.on(http.MethodGet, "/api/v1/namespaces/team-a-dev/pods", func(w http.ResponseWriter, _ *http.Request) {
		writeObj(w, corev1.PodList{TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"}, Items: []corev1.Pod{{
			ObjectMeta: metav1.ObjectMeta{Name: "solo-6d4f8b9c7-x2k4p", Namespace: "team-a-dev"},
			Spec:       corev1.PodSpec{NodeName: "worker-1"},
		}}})
	})
	fc.on(http.MethodGet, "/api/v1/namespaces/team-a-dev/events", func(w http.ResponseWriter, r *http.Request) {
		var items []corev1.Event
		if r.URL.Query().Get("fieldSelector") == "involvedObject.name=solo-6d4f8b9c7-x2k4p" {
			items = append(items, corev1.Event{
				ObjectMeta:     metav1.ObjectMeta{Name: "e1", Namespace: "team-a-dev"},
				InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "solo-6d4f8b9c7-x2k4p"},
				Reason:         "Started", Type: "Normal",
			})
		}
		writeObj(w, corev1.EventList{TypeMeta: metav1.TypeMeta{Kind: "EventList", APIVersion: "v1"}, Items: items})
	})
}

// The dashboard's one read rule, checked at every door it reads through: a
// caller gets each kind only where it may list it, the claims' names and
// dates only where it may list the claims, and no answer names a namespace
// hidden from it. The pages' reads open only on what the pull shows.
func TestTheDashboardNamesNothingHidden(t *testing.T) {
	fc := newFakeCluster(t)
	// team-b-dev, holding desktops, is hidden from the tenant.
	fc.readsVMs = func(token, ns string) bool {
		return token == tenantToken && (ns == "team-a-dev" || ns == "team-d-dev")
	}
	fc.ssar = listsKinds([]string{"vdipools", "vdiinstances"}, "team-a-dev")
	servesDesktopPods(fc)
	s := desktopsServer(t, fc, &desktopsSource{held: true, dash: true})

	hidden := []string{"team-b-dev", "2222", dashRelease["team-b-dev"],
		// Claims are not listed to the tenant in team-a-dev either.
		dashRelease["team-a-dev"], `"bob"`, `"someone"`, "lab-bob"}
	body := desktopsBody(t, s, tenantToken, "/api/desktops")
	for _, h := range hidden {
		if strings.Contains(body, h) {
			t.Errorf("GET /api/desktops names %s: %s", h, body)
		}
	}
	if !strings.Contains(body, "1111") {
		t.Fatalf("the tenant's own stream is missing: %s", body)
	}

	for _, target := range []string{
		"/api/desktops/team-b-dev/solo/usage",
		"/api/desktops/team-b-dev/solo/events",
		"/api/desktoppools/team-b-dev/lab/homes",
		"/api/desktops/team-a-dev/nobody/usage",
		"/api/desktoppools/team-a-dev/nopool/homes",
	} {
		rec := do(s, tenantToken, http.MethodGet, target, "")
		wantStatus(t, rec, http.StatusNotFound)
		if strings.Contains(rec.Body.String(), "2222") {
			t.Errorf("GET %s answers what it hides: %s", target, rec.Body)
		}
	}
	for target, want := range map[string]string{
		"/api/desktops/team-a-dev/solo/usage":   `"node":"worker-1"`,
		"/api/desktops/team-a-dev/solo/events":  `"reason":"Started"`,
		"/api/desktoppools/team-a-dev/lab/homes": `"homes":{}`,
	} {
		rec := do(s, tenantToken, http.MethodGet, target, "")
		wantStatus(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s = %s, want %s", target, rec.Body, want)
		}
		for _, h := range hidden {
			if strings.Contains(rec.Body.String(), h) {
				t.Errorf("GET %s names %s: %s", target, h, rec.Body)
			}
		}
	}
}

// A pool's homes name its desktops: a caller who may not list the pools, or
// the desktops, there gets none.
func TestAPoolsHomesNeedItsPoolsAndDesktopsListed(t *testing.T) {
	for _, kinds := range [][]string{{"vdipools"}, {"vdiinstances"}} {
		fc := newFakeCluster(t)
		fc.readsVMs = tenantSeesTeams
		fc.ssar = listsKinds(kinds, "team-a-dev")
		s := desktopsServer(t, fc, &desktopsSource{held: true})
		wantStatus(t, do(s, tenantToken, http.MethodGet, "/api/desktoppools/team-a-dev/lab/homes", ""), http.StatusNotFound)
	}
}
