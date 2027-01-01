package metrics

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// vectorServer answers each instant query with the result of the first
// pattern it contains, an empty vector else, and records every query.
func vectorServer(t *testing.T, results map[string]string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		mu.Lock()
		asked = append(asked, q)
		mu.Unlock()
		result := `[]`
		for pattern, res := range results {
			if strings.Contains(q, pattern) {
				result = res
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}
}

// A worker's room is what its live pods request against what it offers,
// GPUs among them by kube-state-metrics' name.
func TestCapacityCountsRequestsAndExtendedResources(t *testing.T) {
	srv, asked := vectorServer(t, map[string]string{
		`kube_node_status_allocatable{resource="cpu"}`:    `[{"metric":{"node":"w1"},"value":[100,"16"]}]`,
		`kube_node_status_allocatable{resource="memory"}`: `[{"metric":{"node":"w1"},"value":[100,"1000"]}]`,
		`kube_node_role`: `[{"metric":{"node":"w1"},"value":[100,"1"]}]`,
		`kube_pod_container_resource_requests{resource="cpu"}`:    `[{"metric":{"node":"w1"},"value":[100,"6.5"]}]`,
		`kube_pod_container_resource_requests{resource="memory"}`: `[{"metric":{"node":"w1"},"value":[100,"400"]}]`,
		`kube_node_status_allocatable{resource!~`:                 `[{"metric":{"node":"w1","resource":"nvidia_com_gpu"},"value":[100,"12"]},{"metric":{"node":"w2","resource":"nvidia_com_gpu"},"value":[100,"4"]}]`,
		`kube_pod_container_resource_requests{resource!~`:         `[{"metric":{"node":"w1","resource":"nvidia_com_gpu"},"value":[100,"9"]}]`,
	})
	cap, err := mustNew(t, srv.URL).Capacity(context.Background(), wide)
	if err != nil {
		t.Fatal(err)
	}
	w1 := cap.Nodes[0]
	if w1.CPURequested != 6.5 || w1.MemRequested != 400 || w1.Extended["nvidia_com_gpu"].Allocatable != 12 || w1.Extended["nvidia_com_gpu"].Requested != 9 || len(w1.Extended) != 1 {
		t.Fatalf("w1 = %+v", w1)
	}
	for _, match := range []string{`resource="cpu"`, `resource="memory"`, extendedResource} {
		if !slices.ContainsFunc(asked(), func(q string) bool {
			return strings.Contains(q, `or kube_pod_init_container_resource_requests{`+match+`}`) &&
				strings.Contains(q, `kube_pod_init_container_info{restart_policy="Always"}`)
		}) {
			t.Errorf("no query counts the sidecars' %s", match)
		}
	}
}

// A desktop's usage is its desktop container's, never the web bridge's
// beside it, in pods matched by the Deployment's pod names; its home is its
// own claim's volume.
func TestDesktopUsageReadsItsPodAndHome(t *testing.T) {
	srv, asked := vectorServer(t, map[string]string{
		"container_cpu_usage_seconds_total":   `[{"metric":{},"value":[100,"1.25"]}]`,
		"container_memory_working_set_bytes":  `[{"metric":{},"value":[100,"3000"]}]`,
		"kubelet_volume_stats_used_bytes":     `[{"metric":{},"value":[100,"12"]}]`,
		"kubelet_volume_stats_capacity_bytes": `[{"metric":{},"value":[100,"50"]}]`,
	})
	u, err := mustNew(t, srv.URL).DesktopUsage(context.Background(), wide, "team-a", "brave.1")
	if err != nil {
		t.Fatal(err)
	}
	if u.CPU == nil || u.CPU.Used != 1.25 || u.Memory == nil || u.Memory.Used != 3000 || u.Home == nil || u.Home.Used != 12 || u.Home.Total != 50 {
		t.Fatalf("usage = %+v", u)
	}
	for _, q := range asked() {
		if strings.Contains(q, "container_") && !strings.Contains(q, `pod=~"brave\\.1-[a-z0-9]+-[a-z0-9]+"`) {
			t.Errorf("a pod query matches other pods: %s", q)
		}
		if strings.Contains(q, "container_") && !strings.Contains(q, `,container="desktop"}`) {
			t.Errorf("a pod query reads other containers: %s", q)
		}
		if strings.Contains(q, "kubelet_volume") && !strings.Contains(q, `persistentvolumeclaim="brave.1-home"`) {
			t.Errorf("a home query reads another volume: %s", q)
		}
	}
	pods := regexp.MustCompile(`^(?:` + podPattern("brave") + `)$`)
	for name, want := range map[string]bool{"brave-6d4f8b9c7-x2k4p": true, "brave-x-6d4f8b9c7-x2k4p": false, "brave-home": false} {
		if pods.MatchString(name) != want {
			t.Errorf("%s matches the pods of brave: %v", name, !want)
		}
	}
}

// A stopped desktop has no pod: its usage is absent, never a zero.
func TestAStoppedDesktopUsesNothingKnown(t *testing.T) {
	srv, _ := vectorServer(t, map[string]string{})
	u, err := mustNew(t, srv.URL).DesktopUsage(context.Background(), wide, "team-a", "brave")
	if err != nil {
		t.Fatal(err)
	}
	if u.CPU != nil || u.Memory != nil || u.Home != nil {
		t.Fatalf("usage = %+v, want none", u)
	}
}

// A pool's homes are two queries over its desktops' claims, by desktop.
func TestDesktopHomesAreTwoQueries(t *testing.T) {
	srv, asked := vectorServer(t, map[string]string{
		"kubelet_volume_stats_used_bytes":     `[{"metric":{"persistentvolumeclaim":"lab-1-home"},"value":[100,"5"]},{"metric":{"persistentvolumeclaim":"other-home"},"value":[100,"9"]}]`,
		"kubelet_volume_stats_capacity_bytes": `[{"metric":{"persistentvolumeclaim":"lab-1-home"},"value":[100,"20"]}]`,
	})
	h, err := mustNew(t, srv.URL).DesktopHomes(context.Background(), wide, "team-a", []string{"lab-2", "lab-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Homes) != 1 || h.Homes["lab-1"].Used != 5 || h.Homes["lab-1"].Total != 20 {
		t.Fatalf("homes = %+v", h.Homes)
	}
	if got := asked(); len(got) != 2 || !strings.Contains(got[0], `persistentvolumeclaim=~"lab-1-home|lab-2-home"`) {
		t.Fatalf("queries = %q", got)
	}
}
