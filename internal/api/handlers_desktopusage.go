package api

import (
	"fmt"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/epheo/dotvirt/internal/cluster"
	"github.com/epheo/dotvirt/internal/model"
)

// The reads behind a desktop's and a pool's page, never the overview nor the
// frame: each runs when a person opens one, to a caller who may list what
// the page shows, as that caller. The pods and Events come from the cluster
// and the rest from cluster monitoring, whose own rights decide what returns.

// handleDesktopUsage serves the desktop's pod, and its CPU, memory and home
// in use now.
func (s *Server) handleDesktopUsage(w http.ResponseWriter, r *http.Request) {
	sc, d, _, ok := s.desktopScope(w, r, false)
	if !ok {
		return
	}
	u, err := s.metrics.DesktopUsage(r.Context(), s.metricsCaller(r.Context(), sc.id, sc.cluster), d.Namespace, d.Name)
	if err != nil {
		fail(w, err)
		return
	}
	pods, err := sc.cluster.DesktopPods(r.Context(), d.Namespace, d.Name)
	switch {
	case apierrors.IsForbidden(err):
		u.PodsUnlisted = true
	case err != nil:
		fail(w, err)
		return
	}
	u.Pod = cluster.DesktopPodOf(pods)
	// The metrics answer is shared with every reader of its key: copied,
	// never written.
	if p := u.Pod; p != nil {
		u.CPU = of(u.CPU, p.Limits.CPU, p.Requests.CPU)
		u.Memory = of(u.Memory, float64(p.Limits.Memory), float64(p.Requests.Memory))
	}
	writeJSON(w, u)
}

// of is m out of its pod's limit, else its request.
func of(m *model.UsageMetric, limit, request float64) *model.UsageMetric {
	if m == nil {
		return nil
	}
	out := *m
	out.Total = limit
	if out.Total == 0 {
		out.Total = request
	}
	return &out
}

// handleDesktopEvents serves the desktop's recent Events.
func (s *Server) handleDesktopEvents(w http.ResponseWriter, r *http.Request) {
	sc, d, _, ok := s.desktopScope(w, r, false)
	if !ok {
		return
	}
	pods, err := sc.cluster.DesktopPods(r.Context(), d.Namespace, d.Name)
	if err != nil && !apierrors.IsForbidden(err) {
		fail(w, err)
		return
	}
	names := make([]string, len(pods))
	for i, p := range pods {
		names[i] = p.Name
	}
	events, err := sc.cluster.DesktopEvents(r.Context(), d.Namespace, d.Name, names)
	respond(w, events, err)
}

// handleDesktopHomes serves the home of each desktop of the pool, to a
// caller who may list both the pools and the desktops in its namespace: what
// GET /api/desktops shows them of it. Anything else is a 404.
func (s *Server) handleDesktopHomes(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	sc, ok := s.resolveProject(w, r, byNamespace(ns))
	if !ok {
		return
	}
	v, err := s.viewFor(r.Context(), sc.id, sc.cluster)
	if err != nil {
		fail(w, err)
		return
	}
	var desks []string
	if sc.proj.Repo != "" && v.lists(ssarDesktopPools, ns) && v.lists(ssarDesktops, ns) {
		desks, ok = s.desktops.PoolDesktops(ns, name)
	} else {
		ok = false
	}
	if !ok {
		fail(w, fmt.Errorf("%w: desktop pool %s/%s", model.ErrNotFound, ns, name))
		return
	}
	homes, err := s.metrics.DesktopHomes(r.Context(), s.metricsCaller(r.Context(), sc.id, sc.cluster), ns, desks)
	respond(w, homes, err)
}
