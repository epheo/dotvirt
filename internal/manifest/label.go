package manifest

import (
	"fmt"
	"reflect"

	"go.yaml.in/yaml/v3"
	sigsyaml "sigs.k8s.io/yaml"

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
// is refused: what it returns reads, as Argo reads it, as content with that
// one label set and nothing else changed.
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
		meta := get(root, "metadata")
		// The editor would replace a labels map it reads through an alias or
		// a merge key, and change through an anchor what aliases it.
		if shared(meta) || shared(get(meta, "labels")) {
			return nil, fmt.Errorf("%w: its metadata or labels are written with a YAML anchor, alias or merge key, which the editor cannot change in place; edit it in git directly", model.ErrConflict)
		}
		applyMapEdits(ed, meta, "labels", map[string]string{key: value}, nil)
	}
	if ed.err != nil {
		return nil, ed.err
	}
	out := ed.bytes()
	if labeled, ok := labeledAlone(content, out, key, value, match); !ok || labeled != len(roots) {
		return nil, fmt.Errorf("%w: the label %s could not be set in place; edit it in git directly", model.ErrConflict, key)
	}
	return out, nil
}

func labelNode(root *yaml.Node, key string) *yaml.Node {
	return get(get(get(root, "metadata"), "labels"), key)
}

// shared reports whether n is written as an alias, carries an anchor, or
// merges another mapping in.
func shared(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return true
	}
	for i := 0; n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		if n.Content[i].ShortTag() == "!!merge" {
			return true
		}
	}
	return false
}

// labeledAlone reports whether out, read document by document as Argo reads
// it, is content with metadata.labels[key] set to value in each document
// match names, and nothing else changed; labeled counts those documents.
func labeledAlone(content, out []byte, key, value string, match Match) (labeled int, ok bool) {
	before := documentSeparator.Split(string(content), -1)
	after := documentSeparator.Split(string(out), -1)
	if len(before) != len(after) {
		return 0, false
	}
	for i := range before {
		var b, a map[string]any
		if sigsyaml.Unmarshal([]byte(before[i]), &b) != nil || sigsyaml.Unmarshal([]byte(after[i]), &a) != nil {
			return 0, false
		}
		if named(a, match) {
			if v, _ := takeLabel(a, key); v != value || !named(b, match) {
				return 0, false
			}
			takeLabel(b, key)
			labeled++
		}
		if !reflect.DeepEqual(b, a) {
			return 0, false
		}
	}
	return labeled, true
}

// takeLabel removes metadata.labels[key] from doc, and labels once it holds
// nothing, and is the value it held.
func takeLabel(doc map[string]any, key string) (value any, ok bool) {
	meta, _ := doc["metadata"].(map[string]any)
	switch labels := meta["labels"].(type) {
	case nil:
		delete(meta, "labels")
	case map[string]any:
		value, ok = labels[key]
		delete(labels, key)
		if len(labels) == 0 {
			delete(meta, "labels")
		}
	}
	return value, ok
}
