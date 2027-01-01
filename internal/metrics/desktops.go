package metrics

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/epheo/dotvirt/internal/model"
)

// extendedResource matches the extended resources kube-state-metrics names,
// GPUs or shares of one, and none of the resources every node has.
const extendedResource = `resource!~"cpu|memory|pods|ephemeral_storage|storage|hugepages_.*|attachable_volumes_.*"`

// podRequests sums what the running and pending pods request of the
// resources match selects, by the labels of by. A sidecar is an init
// container that keeps running, so the scheduler counts its request beside
// the containers'; a plain init container's is given back. kube-state-metrics
// keeps a finished pod's requests: the phase join drops them, as the
// scheduler does.
func podRequests(match, by string) string {
	const sidecars = `max by(namespace,pod,container)(kube_pod_init_container_info{restart_policy="Always"})`
	return fmt.Sprintf(`sum by(%s)((kube_pod_container_resource_requests{%s} or kube_pod_init_container_resource_requests{%s} * on(namespace,pod,container) group_left() %s) * on(namespace,pod) group_left() max by(namespace,pod)(kube_pod_status_phase{phase=~"Pending|Running"} == 1))`, by, match, match, sidecars)
}

// hostExtended is node's extended resources: what it offers, and what its
// pods request of each.
func hostExtended(node string, alloc, req []labeledValue) map[string]model.HostResource {
	var out map[string]model.HostResource
	for _, lv := range alloc {
		if lv.labels["node"] != node || lv.labels["resource"] == "" || lv.value <= 0 {
			continue
		}
		if out == nil {
			out = map[string]model.HostResource{}
		}
		out[lv.labels["resource"]] = model.HostResource{Allocatable: lv.value}
	}
	for _, lv := range req {
		if r, ok := out[lv.labels["resource"]]; ok && lv.labels["node"] == node {
			r.Requested = lv.value
			out[lv.labels["resource"]] = r
		}
	}
	return out
}

// podPattern matches the pods of desktop name, as Prometheus anchors a
// regex: DeskuBe runs each in a Deployment of the desktop's name, its pods
// named <name>-<hash>-<suffix>. A desktop named a-b's pods never match a's:
// a hash holds no dash.
func podPattern(name string) string { return regexp.QuoteMeta(name) + `-[a-z0-9]+-[a-z0-9]+` }

func desktopPods(name string) string { return fmt.Sprintf(`pod=~%q`, podPattern(name)) }

// homeClaim is the PersistentVolumeClaim of desktop name's home, as DeskuBe
// names it.
func homeClaim(name string) string { return name + "-home" }

// desktopContainer is the container DeskuBe runs a desktop in: its use is
// weighed against that container's own size, which the web bridge beside it
// is no part of.
const desktopContainer = "desktop"

// DesktopUsage is what desktop ns/name uses now: its desktop container's CPU
// and memory, and its home's bytes. Each value absent without a sample: a
// stopped desktop has no pod, and a home no kubelet mounts has no volume
// stats. Read as who, pinned to ns for a caller who may not query wide;
// cached like a VM's usage.
func (c *Client) DesktopUsage(ctx context.Context, who Caller, ns, name string) (model.DesktopUsage, error) {
	if gap := c.unserved(who, 1); gap != "" {
		return model.DesktopUsage{Updated: time.Now().Unix(), Unavailable: gap}, nil
	}
	return cached(ctx, c, c.desktopUsage, who, vmTTL, ns+"/"+name, func(ctx context.Context) (model.DesktopUsage, outcome) {
		r, at := c.read(who.Token), who.in(ns)
		pod := fmt.Sprintf(`namespace=%q,%s,container=%q`, ns, desktopPods(name), desktopContainer)
		home := fmt.Sprintf(`{namespace=%q,persistentvolumeclaim=%q}`, ns, homeClaim(name))
		var cpu, mem, used, capacity []labeledValue
		parallel(
			func() {
				cpu = r.vector(ctx, at, fmt.Sprintf(`sum(rate(container_cpu_usage_seconds_total{%s}[2m]))`, pod))
			},
			func() { mem = r.vector(ctx, at, fmt.Sprintf(`sum(container_memory_working_set_bytes{%s})`, pod)) },
			func() { used = r.vector(ctx, at, "max(kubelet_volume_stats_used_bytes"+home+")") },
			func() { capacity = r.vector(ctx, at, "max(kubelet_volume_stats_capacity_bytes"+home+")") },
		)
		o := r.outcome()
		u := model.DesktopUsage{Updated: time.Now().Unix(), Unavailable: o.gap}
		if len(cpu) > 0 {
			u.CPU = &model.UsageMetric{Used: first(cpu)}
		}
		if len(mem) > 0 {
			u.Memory = &model.UsageMetric{Used: first(mem)}
		}
		if len(used) > 0 {
			u.Home = &model.UsageMetric{Used: first(used), Total: first(capacity)}
		}
		return u, o
	})
}

// DesktopHomes is the home of each of names, desktops in ns: bytes used of
// its capacity, by desktop name. Two queries whatever the count, read as who
// pinned to ns, cached like a VM's usage.
func (c *Client) DesktopHomes(ctx context.Context, who Caller, ns string, names []string) (model.DesktopHomes, error) {
	if gap := c.unserved(who, 1); gap != "" {
		return model.DesktopHomes{Updated: time.Now().Unix(), Homes: map[string]model.UsageMetric{}, Unavailable: gap}, nil
	}
	names = slices.Sorted(slices.Values(names))
	if len(names) == 0 {
		return model.DesktopHomes{Updated: time.Now().Unix(), Homes: map[string]model.UsageMetric{}}, nil
	}
	claims := make([]string, len(names))
	for i, n := range names {
		claims[i] = regexp.QuoteMeta(homeClaim(n))
	}
	sel := fmt.Sprintf(`{namespace=%q,persistentvolumeclaim=~%q}`, ns, strings.Join(claims, "|"))
	return cached(ctx, c, c.desktopHomes, who, vmTTL, ns+"/"+strings.Join(names, ","), func(ctx context.Context) (model.DesktopHomes, outcome) {
		r, at := c.read(who.Token), who.in(ns)
		var used, capacity map[string]float64
		parallel(
			func() {
				used = byLabel(r.vector(ctx, at, "max by(persistentvolumeclaim)(kubelet_volume_stats_used_bytes"+sel+")"), "persistentvolumeclaim")
			},
			func() {
				capacity = byLabel(r.vector(ctx, at, "max by(persistentvolumeclaim)(kubelet_volume_stats_capacity_bytes"+sel+")"), "persistentvolumeclaim")
			},
		)
		o := r.outcome()
		h := model.DesktopHomes{Updated: time.Now().Unix(), Homes: map[string]model.UsageMetric{}, Unavailable: o.gap}
		for _, n := range names {
			if v, ok := used[homeClaim(n)]; ok {
				h.Homes[n] = model.UsageMetric{Used: v, Total: capacity[homeClaim(n)]}
			}
		}
		return h, o
	})
}
