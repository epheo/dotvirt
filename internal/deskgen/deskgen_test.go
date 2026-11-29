package deskgen

import (
	"errors"
	"testing"

	"github.com/epheo/dotvirt/internal/model"
)

// A name or a namespace becomes a file path: one that is no DNS label never
// renders, so no form writes outside its kind's directory.
func TestNamesThatAreNoLabelAreRefused(t *testing.T) {
	for _, bad := range []struct{ ns, name string }{{"team-a", "../rbac/x"}, {"team-a", "a/b"}, {"../platform", "lab"}, {"team-a", ""}, {"", "lab"}} {
		if _, _, err := PoolManifest(model.DesktopPoolCreate{Namespace: bad.ns, Name: bad.name, Class: "office", Seats: 1}); !errors.Is(err, model.ErrInvalid) {
			t.Errorf("pool %s/%s: %v", bad.ns, bad.name, err)
		}
		if _, _, err := DesktopManifest(model.DesktopCreate{Namespace: bad.ns, Name: bad.name, Class: "office"}); !errors.Is(err, model.ErrInvalid) {
			t.Errorf("desktop %s/%s: %v", bad.ns, bad.name, err)
		}
	}
	if _, _, err := ClassManifest(model.DesktopClassCreate{Name: "../office", Image: "quay.io/x:1"}); !errors.Is(err, model.ErrInvalid) {
		t.Errorf("class ../office: %v", err)
	}
}
