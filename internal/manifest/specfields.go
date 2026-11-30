package manifest

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/model"
)

// SpecWrite is one key SetSpecFields writes under spec: Value is a string, a
// bool, an int64, or a list of string maps; nil removes the key.
type SpecWrite struct {
	Key   string
	Value any
}

// SetSpecFields applies writes to the spec of the one document of content
// that match names, every other byte left as it was: a scalar on its own
// line, a list as a block in the key's place, a new key under spec. What it
// cannot write so is refused: what it returns reads back as asked, and
// declares nothing else differently.
func SetSpecFields(content []byte, writes []SpecWrite, match Match) ([]byte, error) {
	ed, err := newLineEditor(content)
	if err != nil {
		return nil, fmt.Errorf("%w: edit it in git directly: %v", model.ErrConflict, err)
	}
	specs, err := matchingSpecs(content, match)
	switch {
	case err != nil:
		return nil, err
	case len(specs) != 1:
		return nil, fmt.Errorf("%w: the form edits one document, and %d match; edit it in git directly", model.ErrConflict, len(specs))
	case specs[0] == nil:
		return nil, fmt.Errorf("%w: the document has no spec the form can edit; edit it in git directly", model.ErrConflict)
	}
	spec := specs[0]
	for _, w := range writes {
		switch v := w.Value.(type) {
		case nil:
			ed.deleteChild(spec, w.Key)
		case string:
			ed.upsertChild(spec, w.Key, ed.str(v))
		case bool:
			ed.upsertChild(spec, w.Key, strconv.FormatBool(v))
		case int64:
			ed.upsertChild(spec, w.Key, strconv.FormatInt(v, 10))
		case []map[string]string:
			ed.replaceChildBlock(spec, w.Key, listBlock(ed, w.Key, v))
		default:
			return nil, fmt.Errorf("spec.%s: no YAML for %T", w.Key, v)
		}
	}
	if ed.err != nil {
		return nil, ed.err
	}
	out := ed.bytes()
	if err := readsAsWritten(content, out, writes, match); err != nil {
		return nil, err
	}
	return out, nil
}

// listBlock is key holding items as a block sequence, each item's keys in
// order: kind and name first, as a subject reads, then the rest sorted.
func listBlock(ed *lineEditor, key string, items []map[string]string) []string {
	out := []string{key + ":"}
	for _, it := range items {
		keys := make([]string, 0, len(it))
		for k := range it {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			rank := func(k string) int { return slices.Index([]string{"kind", "name"}, k) + 1 }
			ra, rb := rank(a), rank(b)
			switch {
			case ra != 0 && rb != 0:
				return ra - rb
			case ra != 0:
				return -1
			case rb != 0:
				return 1
			}
			return strings.Compare(a, b)
		})
		for i, k := range keys {
			lead := "    "
			if i == 0 {
				lead = "  - "
			}
			out = append(out, lead+ed.str(k)+": "+ed.str(it[k]))
		}
	}
	return out
}

// replaceChildBlock puts block, a key's line and its value's lines, where
// mapping's key stands, or after its last child when it holds none.
func (e *lineEditor) replaceChildBlock(mapping *yaml.Node, key string, block []string) {
	if mapping == nil || mapping.Kind != yaml.MappingNode || e.inFlow(mapping) || len(mapping.Content) == 0 {
		return
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != key {
			continue
		}
		start := mapping.Content[i].Line - 1
		if start < 1 || start >= len(e.lines) {
			return
		}
		e.deleteChild(mapping, key)
		pad := strings.Repeat(" ", indentOf(e.lines[start]))
		out := make([]string, len(block))
		for j, l := range block {
			out[j] = pad + l
		}
		e.inserts = append(e.inserts, insertion{afterLine: start - 1, text: out})
		return
	}
	e.insertBlock(mapping, block)
}

// readsAsWritten refuses out unless, read as data, its document's spec holds
// each write and nothing else of content moved.
func readsAsWritten(content, out []byte, writes []SpecWrite, match Match) error {
	before, err1 := matchingDoc(content, match)
	after, err2 := matchingDoc(out, match)
	refuse := fmt.Errorf("%w: the form's change could not be made in place; edit it in git directly", model.ErrConflict)
	if err1 != nil || err2 != nil || before == nil || after == nil {
		return refuse
	}
	bs, _ := before["spec"].(map[string]any)
	as, _ := after["spec"].(map[string]any)
	if bs == nil || as == nil {
		return refuse
	}
	for _, w := range writes {
		got, set := as[w.Key]
		if w.Value == nil {
			if set {
				return refuse
			}
		} else if !set || !reflect.DeepEqual(got, asData(w.Value)) {
			return refuse
		}
		delete(as, w.Key)
		delete(bs, w.Key)
	}
	if !reflect.DeepEqual(before, after) {
		return refuse
	}
	return nil
}

// matchingDoc is the document of content that match names, as data.
func matchingDoc(content []byte, match Match) (map[string]any, error) {
	for _, chunk := range documentSeparator.Split(string(content), -1) {
		var doc map[string]any
		if err := sigsyaml.Unmarshal([]byte(chunk), &doc); err != nil {
			return nil, err
		}
		if named(doc, match) {
			return doc, nil
		}
	}
	return nil, nil
}

// named reports whether match names doc, a document as data.
func named(doc map[string]any, match Match) bool {
	meta, _ := doc["metadata"].(map[string]any)
	api, _ := doc["apiVersion"].(string)
	kind, _ := doc["kind"].(string)
	name, _ := meta["name"].(string)
	return doc != nil && match(api, kind, name)
}

var documentSeparator = regexp.MustCompile(`(?m)^---[ \t]*$`)

// asData is v as a YAML reader holds it.
func asData(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}
