package changeset

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/model"
)

// What DeskuBe refuses of a class, a pool or a desktop a repo declares, said
// as it is staged: past the merge it surfaces only as a failed sync. A create
// the snapshots cannot place is dry-run, so the apiserver weighs its schema
// and CEL rules then; an edit is weighed as an update, which no dry run
// checks. So these are mirrored for every write: the fields only DeskuBe's
// pool manager sets, a restart request, the owner a desktop keeps for good,
// DeskuBe's cross-field rules, a pool's name, counts and assignment, the
// fields a class and a desktop cannot leave empty, and the durations its
// controller parses, which the apiserver takes as any string. Field formats
// (quantities, ports, encoders, keyboard layouts, placement) are left to the
// apiserver's answer at sync, which the object's Sync shows.
//
// Each refusal names the manifest path it is about first: the create forms
// say the same of the same paths before anything is sent
// (web/src/lib/desktopspec.ts), the cases in testdata/desktopspecs.json
// holding the two to one answer.

// desktopKind reports whether a document's header names a pool or a desktop.
func desktopKind(apiVersion, kind string) bool {
	return strings.HasPrefix(apiVersion, desktops.Group+"/") && (kind == model.KindVdiPool.Kind || kind == model.KindVdiInstance.Kind)
}

// desktopFields refuses what o, a staged class, pool or desktop, carries that
// DeskuBe refuses. base is what git declares of it now, nil for none.
func desktopFields(o object, base map[string]any) error {
	var noun string
	switch o.kind {
	case model.KindVdiClass:
		noun = "desktop class"
	case model.KindVdiPool:
		noun = "desktop pool"
	case model.KindVdiInstance:
		noun = "desktop"
	default:
		return nil
	}
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s %s: %s", model.ErrInvalid, noun, qualified(o.ref.Namespace, o.ref.Name), fmt.Sprintf(format, args...))
	}
	spec, _ := o.body["spec"].(map[string]any)
	if o.kind == model.KindVdiClass {
		return classSpec(spec, refuse)
	}
	u := unstructured.Unstructured{Object: o.body}
	for _, k := range desktops.PoolLabels {
		if _, ok := u.GetLabels()[k]; ok {
			return refuse("metadata.labels %s is DeskuBe's: a pool sets it on the desktops it makes, and refuses it from anyone else; remove it", k)
		}
	}
	if i := slices.IndexFunc(u.GetOwnerReferences(), desktops.PoolReference); i >= 0 {
		return refuse("metadata.ownerReferences names VdiPool %s: a pool sets it on the desktops it makes, and refuses it from anyone else; remove it",
			u.GetOwnerReferences()[i].Name)
	}
	if _, ok := u.GetAnnotations()[desktops.RestartAnnotation]; ok {
		return refuse("metadata.annotations %s asks DeskuBe for a restart, which a desktop's page sends; declared in git it restarts again whenever a sync puts it back; remove it",
			desktops.RestartAnnotation)
	}
	if o.kind == model.KindVdiPool {
		return poolSpec(o.ref.Name, spec, refuse)
	}
	return instanceSpec(spec, base, refuse)
}

// poolName is the name DeskuBe takes for a pool, the start of its desktops'.
var poolName = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

func poolSpec(name string, spec map[string]any, refuse func(string, ...any) error) error {
	if len(name) > model.MaxPoolName || !poolName.MatchString(name) {
		return refuse("metadata.name %s is no pool name DeskuBe takes: its desktops' names start with it, so it is a DNS label that starts with a letter, %d characters at most",
			name, model.MaxPoolName)
	}
	if s, _ := spec["className"].(string); s == "" {
		return refuse("spec.className is required: the class the pool's desktops are made of")
	}
	seats, ok, err := count(spec, "seats", 1)
	if err != nil || !ok {
		return refuse("spec.seats is required, a whole number of at least 1")
	}
	warm, ok, err := count(spec, "warm", 0)
	if err != nil {
		return refuse("spec.warm is a whole number of at least 0")
	}
	if ok && warm > seats {
		return refuse("spec.warm %d exceeds spec.seats %d: a pool keeps warm only desktops it has seats for", warm, seats)
	}
	assignment, isString := spec["assignment"].(string)
	if _, set := spec["assignment"]; set && (!isString || assignment != "Personal" && assignment != "Shared") {
		return refuse("spec.assignment is Personal or Shared")
	}
	if _, set := spec["releaseAfter"]; set && isString && assignment != "Personal" {
		return refuse("spec.releaseAfter needs assignment Personal: a Shared desktop keeps no home to release")
	}
	subjects, _ := spec["subjects"].([]any)
	for i, raw := range subjects {
		s, _ := raw.(map[string]any)
		kind, _ := s["kind"].(string)
		name, _ := s["name"].(string)
		if kind != "User" && kind != "Group" || name == "" {
			return refuse("spec.subjects[%d] is a User or a Group, by name", i)
		}
	}
	return durations(spec, refuse, "idleTimeout", "releaseAfter")
}

func instanceSpec(spec, base map[string]any, refuse func(string, ...any) error) error {
	className, _ := spec["className"].(string)
	image, _ := spec["image"].(string)
	if className == "" && image == "" {
		return refuse("spec.className or spec.image is required: a desktop is made of a class, an image, or both")
	}
	baseSpec, _ := base["spec"].(map[string]any)
	if held, _ := baseSpec["owner"].(string); held != "" {
		if owner, _ := spec["owner"].(string); owner != held {
			return refuse("spec.owner is set once, and git holds %s: hand a desktop over as a new desktop under another name, with a fresh home", held)
		}
	}
	return durations(spec, refuse, "idleTimeout")
}

func classSpec(spec map[string]any, refuse func(string, ...any) error) error {
	if s, _ := spec["image"].(string); s == "" {
		return refuse("spec.image is required: the container image the class's desktops run")
	}
	return durations(spec, refuse, "idleTimeout")
}

// count is spec's whole-number field key, at least floor; ok=false when unset.
func count(spec map[string]any, key string, floor float64) (n int64, ok bool, err error) {
	raw, set := spec[key]
	if !set {
		return 0, false, nil
	}
	f, isNumber := raw.(float64)
	if !isNumber || f != math.Trunc(f) || f < floor || f > math.MaxInt32 {
		return 0, true, fmt.Errorf("%s is not a whole number of at least %v", key, floor)
	}
	return int64(f), true, nil
}

// durations refuses a set field of keys that does not parse as a duration:
// DeskuBe's controller could then read the object no more.
func durations(spec map[string]any, refuse func(string, ...any) error, keys ...string) error {
	for _, k := range keys {
		raw, set := spec[k]
		if !set {
			continue
		}
		s, isString := raw.(string)
		if _, err := time.ParseDuration(s); !isString || err != nil {
			return refuse("spec.%s %v is not a duration, such as 30m or 720h", k, raw)
		}
	}
	return nil
}
