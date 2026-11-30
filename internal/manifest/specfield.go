package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v3"

	"github.com/epheo/dotvirt/internal/model"
)

// Match names a document by its apiVersion, kind and metadata.name.
type Match func(apiVersion, kind, name string) bool

// SpecField is spec.key of the first document of content that match names, a
// scalar's value; set=false when it has none.
func SpecField(content []byte, key string, match Match) (value string, set bool, err error) {
	specs, err := matchingSpecs(content, match)
	if err != nil || len(specs) == 0 {
		return "", false, err
	}
	v := get(specs[0], key)
	if v == nil || v.Kind != yaml.ScalarNode {
		return "", false, nil
	}
	return v.Value, true, nil
}

// SetSpecField sets spec.key to value, a plain YAML scalar, in every document
// of content that match names, every other byte left as it was: the value is
// replaced on its line, or the key added under spec. A document it cannot
// rewrite so, one with no spec, or no such document, is refused: what it
// returns reads back as asked.
func SetSpecField(content []byte, key, value string, match Match) ([]byte, error) {
	return editSpec(content, key, &value, match)
}

// UnsetSpecField removes spec.key from every document of content that match
// names, every other byte left as it was, on the same terms as SetSpecField.
func UnsetSpecField(content []byte, key string, match Match) ([]byte, error) {
	return editSpec(content, key, nil, match)
}

// editSpec sets spec.key to *value, or removes it for nil.
func editSpec(content []byte, key string, value *string, match Match) ([]byte, error) {
	ed, err := newLineEditor(content)
	if err != nil {
		return nil, fmt.Errorf("%w: edit it in git directly: %v", model.ErrConflict, err)
	}
	specs, err := matchingSpecs(content, match)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("%w: no document to set spec.%s in", model.ErrConflict, key)
	}
	for _, spec := range specs {
		switch {
		case spec == nil:
			return nil, fmt.Errorf("%w: a document has no spec to set spec.%s in; edit it in git directly", model.ErrConflict, key)
		case value == nil:
			ed.deleteChild(spec, key)
		default:
			ed.upsertChild(spec, key, *value)
		}
	}
	if ed.err != nil {
		return nil, ed.err
	}
	out := ed.bytes()
	// The editor leaves a flow mapping, or an empty one, as it was.
	after, err := matchingSpecs(out, match)
	if err != nil || len(after) != len(specs) {
		return nil, fmt.Errorf("%w: spec.%s could not be set in place; edit it in git directly", model.ErrConflict, key)
	}
	for _, spec := range after {
		v := get(spec, key)
		if value == nil && v != nil || value != nil && (v == nil || v.Kind != yaml.ScalarNode || v.Value != *value) {
			return nil, fmt.Errorf("%w: spec.%s could not be set in place; edit it in git directly", model.ErrConflict, key)
		}
	}
	return out, nil
}

// matchingSpecs is the spec of each document of content that match names, nil
// for one without.
func matchingSpecs(content []byte, match Match) ([]*yaml.Node, error) {
	roots, err := matchingRoots(content, match)
	if err != nil {
		return nil, err
	}
	out := make([]*yaml.Node, len(roots))
	for i, root := range roots {
		if spec := get(root, "spec"); spec != nil && spec.Kind == yaml.MappingNode {
			out[i] = spec
		}
	}
	return out, nil
}

// matchingRoots is the root mapping of each document of content that match
// names.
func matchingRoots(content []byte, match Match) ([]*yaml.Node, error) {
	var out []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: the manifest does not parse; fix it in git: %v", model.ErrConflict, err)
		}
		root := contentRoot(&doc)
		if root == nil || !match(nodeValue(get(root, "apiVersion")), nodeValue(get(root, "kind")), nodeValue(get(get(root, "metadata"), "name"))) {
			continue
		}
		out = append(out, root)
	}
}
