package manifest

import (
	"bytes"
	"errors"
	"io"

	"go.yaml.in/yaml/v3"
)

// StripAnnotation removes annotation key from every document of content that
// match names by apiVersion and kind, every other byte left as it was.
// content comes back unchanged when no such document carries the key.
func StripAnnotation(content []byte, key string, match func(apiVersion, kind string) bool) ([]byte, error) {
	ed, err := newLineEditor(content)
	if err != nil {
		return nil, err
	}
	stripped := false
	dec := yaml.NewDecoder(bytes.NewReader(content))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		root := contentRoot(&doc)
		if root == nil || !match(nodeValue(get(root, "apiVersion")), nodeValue(get(root, "kind"))) {
			continue
		}
		meta := get(root, "metadata")
		if get(get(meta, "annotations"), key) == nil {
			continue
		}
		applyMapEdits(ed, meta, "annotations", nil, []string{key})
		stripped = true
	}
	if ed.err != nil {
		return nil, ed.err
	}
	if !stripped {
		return content, nil
	}
	return ed.bytes(), nil
}
