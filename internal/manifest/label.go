package manifest

import (
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/epheo/dotvirt/internal/model"
)

// Label is metadata.labels[key] of the first document of content that match
// names, a scalar's value; set=false when it has none.
func Label(content []byte, key string, match Match) (value string, set bool, err error) {
	roots, err := matchingRoots(content, match)
	if err != nil || len(roots) == 0 {
		return "", false, err
	}
	v := labelNode(roots[0], key)
	if v == nil || v.Kind != yaml.ScalarNode {
		return "", false, nil
	}
	return v.Value, true, nil
}

// SetLabel sets metadata.labels[key] to value in every document of content
// that match names, every other byte left as it was: the value is replaced
// on its line, or the key added under labels, and labels under metadata
// where it has none. A document it cannot rewrite so, or no such document,
// is refused: what it returns reads back as asked.
func SetLabel(content []byte, key, value string, match Match) ([]byte, error) {
	ed, err := newLineEditor(content)
	if err != nil {
		return nil, fmt.Errorf("%w: edit it in git directly: %v", model.ErrConflict, err)
	}
	roots, err := matchingRoots(content, match)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("%w: no document to label %s in", model.ErrConflict, key)
	}
	for _, root := range roots {
		applyMapEdits(ed, get(root, "metadata"), "labels", map[string]string{key: value}, nil)
	}
	if ed.err != nil {
		return nil, ed.err
	}
	out := ed.bytes()
	// The editor leaves a flow mapping as it was.
	unset := fmt.Errorf("%w: the label %s could not be set in place; edit it in git directly", model.ErrConflict, key)
	after, err := matchingRoots(out, match)
	if err != nil || len(after) != len(roots) {
		return nil, unset
	}
	for _, root := range after {
		if v := labelNode(root, key); v == nil || v.Kind != yaml.ScalarNode || v.ShortTag() != "!!str" || v.Value != value {
			return nil, unset
		}
	}
	return out, nil
}

func labelNode(root *yaml.Node, key string) *yaml.Node {
	return get(get(get(root, "metadata"), "labels"), key)
}
