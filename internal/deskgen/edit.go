package deskgen

import (
	"encoding/json"
	"fmt"
	"reflect"

	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
)

// Read is doc, the own document of k's object namespace/name as git declares
// it, as the spec its form edits. A value the form cannot hold, of a type
// other than the one DeskuBe takes, is an error the editor says: its
// manifest is then edited instead.
func Read(k model.Kind, doc []byte, namespace, name string) (any, error) {
	var out any
	switch k {
	case model.KindVdiPool:
		var d struct {
			Spec struct {
				ClassName    string                  `json:"className"`
				Seats        int32                   `json:"seats"`
				Warm         int32                   `json:"warm"`
				Assignment   model.DesktopAssignment `json:"assignment"`
				ReleaseAfter string                  `json:"releaseAfter"`
				IdleTimeout  string                  `json:"idleTimeout"`
				Subjects     []model.DesktopSubject  `json:"subjects"`
				Closed       bool                    `json:"closed"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(doc, &d); err != nil {
			return nil, err
		}
		p := d.Spec
		out = model.DesktopPoolCreate{Namespace: namespace, Name: name, Class: p.ClassName, Seats: p.Seats, Warm: p.Warm, Assignment: p.Assignment,
			ReleaseAfter: p.ReleaseAfter, IdleTimeout: p.IdleTimeout, Subjects: p.Subjects, Closed: p.Closed}
	case model.KindVdiInstance:
		var d struct {
			Spec struct {
				Class   string `json:"className"`
				Image   string `json:"image"`
				Owner   string `json:"owner"`
				Running *bool  `json:"running"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(doc, &d); err != nil {
			return nil, err
		}
		out = model.DesktopCreate{Namespace: namespace, Name: name, Class: d.Spec.Class, Image: d.Spec.Image, Owner: d.Spec.Owner,
			Running: d.Spec.Running == nil || *d.Spec.Running}
	case model.KindVdiClass:
		// Not its resources, which no form edits: a quantity git writes as a
		// number would refuse the whole form.
		var d struct {
			Spec struct {
				Image           string `json:"image"`
				IdleTimeout     string `json:"idleTimeout"`
				NestedSandboxes bool   `json:"nestedSandboxes"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(doc, &d); err != nil {
			return nil, err
		}
		out = model.DesktopClassCreate{Name: name, Image: d.Spec.Image, IdleTimeout: d.Spec.IdleTimeout, NestedSandboxes: d.Spec.NestedSandboxes}
	default:
		return nil, fmt.Errorf("no form edits a %s", k.Kind)
	}
	return out, nil
}

// FormOf is the form of k that raw, the spec its edit form sends, sets.
func FormOf(k model.Kind, raw json.RawMessage) (Form, error) {
	switch k {
	case model.KindVdiPool:
		var s model.DesktopPoolCreate
		err := json.Unmarshal(raw, &s)
		return PoolForm(s), err
	case model.KindVdiInstance:
		var s model.DesktopCreate
		err := json.Unmarshal(raw, &s)
		return DesktopForm(s), err
	case model.KindVdiClass:
		var s model.DesktopClassCreate
		err := json.Unmarshal(raw, &s)
		return ClassForm(s), err
	}
	return Form{}, fmt.Errorf("no form edits a %s", k.Kind)
}

// Overlay is doc, f's object's own document as git declares it, with each
// key f owns that reads otherwise set or removed in place: every other byte,
// and every key the form does not render, stays as it is. A subject git
// already holds keeps what the form does not show of it.
func Overlay(doc []byte, f Form) ([]byte, error) {
	var held struct {
		Spec map[string]any `json:"spec"`
	}
	if err := yaml.Unmarshal(doc, &held); err != nil {
		return nil, fmt.Errorf("%w: the manifest does not parse; fix it in git: %v", model.ErrConflict, err)
	}
	var writes []manifest.SpecWrite
	for _, key := range f.Owns {
		want, set := f.Set[key]
		have, had := held.Spec[key]
		if key == "subjects" {
			list, same, err := subjects(want, have)
			if err != nil {
				return nil, err
			}
			if same {
				continue
			}
			w := manifest.SpecWrite{Key: key}
			if list != nil {
				w.Value = list
			}
			writes = append(writes, w)
			continue
		}
		if !set {
			want, set = f.Defaults[key]
		}
		if !had {
			have, had = f.Defaults[key]
		}
		if set == had && reflect.DeepEqual(asData(want), asData(have)) {
			continue
		}
		w := manifest.SpecWrite{Key: key}
		if v, ok := f.Set[key]; ok {
			w.Value = scalar(v)
		}
		writes = append(writes, w)
	}
	if len(writes) == 0 {
		return doc, nil
	}
	return manifest.SetSpecFields(doc, writes, func(apiVersion, kind, name string) bool {
		return apiVersion == f.Kind.APIVersion() && kind == f.Kind.Kind && name == f.Name
	})
}

// subjects is the list the form's want writes over have, git's, each subject
// git holds by kind and name kept whole; same when both name the same
// subjects in the same order, nil when want names none.
func subjects(want, have any) (list []map[string]string, same bool, err error) {
	wanted, _ := want.([]any)
	held, _ := have.([]any)
	id := func(raw any) (kind, name string) {
		m, _ := raw.(map[string]any)
		kind, _ = m["kind"].(string)
		name, _ = m["name"].(string)
		return kind, name
	}
	same = len(wanted) == len(held)
	for i := 0; same && i < len(wanted); i++ {
		wk, wn := id(wanted[i])
		hk, hn := id(held[i])
		same = wk == hk && wn == hn
	}
	if same || len(wanted) == 0 {
		return nil, same, nil
	}
	for _, w := range wanted {
		k, n := id(w)
		entry := map[string]string{"kind": k, "name": n}
		for _, h := range held {
			if hk, hn := id(h); hk != k || hn != n {
				continue
			}
			m, _ := h.(map[string]any)
			for key, v := range m {
				s, ok := v.(string)
				if !ok {
					return nil, false, fmt.Errorf("%w: subject %s %s carries %s as other than text; edit it in git directly", model.ErrConflict, k, n, key)
				}
				entry[key] = s
			}
			break
		}
		list = append(list, entry)
	}
	return list, false, nil
}

// scalar is v as the manifest editor writes it.
func scalar(v any) any {
	switch x := v.(type) {
	case int32:
		return int64(x)
	case model.DesktopAssignment:
		return string(x)
	}
	return v
}

// asData is v as a YAML reader holds it.
func asData(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}
