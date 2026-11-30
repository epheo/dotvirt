package changeset

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"

	"sigs.k8s.io/yaml"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
)

// specFlag is one boolean spec field of a desktop kind a route turns in git
// alone: a desktop's power, a pool's closing.
type specFlag struct {
	resource draft.Resource
	kind     model.Kind
	key      string
	// unset is what DeskuBe reads the field as where git leaves it out.
	unset bool
	// act names the change in a refusal; field and words name its row.
	act   string
	field string
	words [2]string // false, true
}

var (
	desktopRunning = specFlag{
		resource: draft.ResourceDesktop, kind: model.KindVdiInstance, key: "running", unset: true,
		act: "turned on or off in git", field: "Power", words: [2]string{string(model.PowerOff), string(model.PowerOn)},
	}
	poolClosed = specFlag{
		resource: draft.ResourceDesktopPool, kind: model.KindVdiPool, key: "closed", unset: false,
		act: "closed or reopened in git", field: "Closed", words: [2]string{"No", "Yes"},
	}
)

func (f specFlag) word(v bool) string {
	if v {
		return f.words[1]
	}
	return f.words[0]
}

// StageDesktopRunning stages spec.running of the desktop made one by one
// (namespace, name) as running, in the file git declares it in: its power
// through a pull request, as a VM's runStrategy is.
func (c *Coordinator) StageDesktopRunning(id auth.Identity, proj project.ProjectInfo, namespace, name string, running bool) (model.DraftView, error) {
	return c.stageFlag(id, proj, desktopRunning, namespace, name, running)
}

// StagePoolClosed stages spec.closed of the pool (namespace, name): closed,
// it gives no seat to a claim holding none, the first step of draining it.
func (c *Coordinator) StagePoolClosed(id auth.Identity, proj project.ProjectInfo, namespace, name string, closed bool) (model.DraftView, error) {
	return c.stageFlag(id, proj, poolClosed, namespace, name, closed)
}

// stageFlag stages flag f of the object (namespace, name) as v. Only that
// line changes, so a caller who reads the object's own document alone stages
// it too: the text beside it stays as it is. It goes on top of an edit of the
// object already staged, and one that leaves the file as base holds it
// unstages the object. The entry passes the gate as any whole-file edit does.
func (c *Coordinator) stageFlag(id auth.Identity, proj project.ProjectInfo, f specFlag, namespace, name string, v bool) (model.DraftView, error) {
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	kinds := kindsOf(f.resource)
	path, err := c.locate(read, kinds, namespace, name)
	if err != nil {
		return model.DraftView{}, err
	}
	current, err := read.FileOnBranch(c.baseBranch, path)
	if err != nil {
		return model.DraftView{}, err
	}
	if !c.readsRepo(id, proj) {
		if _, ok := ownDeclaration(path, current, kinds, namespace, name); !ok {
			return model.DraftView{}, readApart(path, namespace, name)
		}
	}
	entry := draft.Entry{Kind: draft.KindEdit, Resource: f.resource, Namespace: namespace, Name: name, SourceFile: path, BaseBlob: git.BlobID(current)}
	key := entry.Key()
	staged, held, err := c.stagedEntry(id, proj, key)
	if err != nil {
		return model.DraftView{}, err
	}
	from := current
	if held {
		if staged.Kind != draft.KindEdit || staged.Manifest == "" || staged.SourceFile != path {
			return model.DraftView{}, fmt.Errorf("%w: %s/%s has a staged %s waiting; propose or unstage it before it is %s",
				model.ErrConflict, namespace, name, stagedChange(staged), f.act)
		}
		// A staged edit made on an older base keeps its pin, so the gate
		// refuses it as moved rather than carry it onto the new one.
		from, entry.BaseBlob = []byte(staged.Manifest), staged.BaseBlob
	}
	match := func(apiVersion, kind, doc string) bool {
		return desktopKind(apiVersion, kind) && kind == f.kind.Kind && doc == name
	}
	// Unset reads as DeskuBe's default: setting a flag git leaves unset to
	// that default puts the file back as git holds it, not beside it.
	_, set, err := manifest.SpecField(current, f.key, match)
	if err != nil {
		return model.DraftView{}, fmt.Errorf("%s/%s: %w", namespace, name, err)
	}
	var out []byte
	if v == f.unset && !set {
		out, err = manifest.UnsetSpecField(from, f.key, match)
	} else {
		out, err = manifest.SetSpecField(from, f.key, strconv.FormatBool(v), match)
	}
	if err != nil {
		return model.DraftView{}, fmt.Errorf("%s/%s: %w", namespace, name, err)
	}
	unchanged := func(d map[string]draft.Entry) error {
		if now, ok := d[key]; ok != held || ok && now.Manifest != staged.Manifest {
			return fmt.Errorf("%w: the change staged for %s/%s moved meanwhile; ask again", model.ErrConflict, namespace, name)
		}
		return nil
	}
	if bytes.Equal(out, current) {
		err = c.store.Apply(id.Username, proj.Name, func(d map[string]draft.Entry) error {
			if err := unchanged(d); err != nil {
				return err
			}
			delete(d, key)
			return nil
		})
		if err != nil {
			return model.DraftView{}, err
		}
		return c.Get(id, proj)
	}
	entry.Manifest = string(out)
	if err := c.gate(id, proj, []draft.Entry{entry}); err != nil {
		return model.DraftView{}, err
	}
	err = c.store.Apply(id.Username, proj.Name, func(d map[string]draft.Entry) error {
		if err := unchanged(d); err != nil {
			return err
		}
		d[key] = entry
		return nil
	})
	if err != nil {
		return model.DraftView{}, err
	}
	return c.Get(id, proj)
}

// stagedEntry is id's draft entry of proj under key, held=false when none.
func (c *Coordinator) stagedEntry(id auth.Identity, proj project.ProjectInfo, key string) (e draft.Entry, held bool, err error) {
	entries, err := c.store.List(id.Username, proj.Name)
	if err != nil {
		return draft.Entry{}, false, err
	}
	for _, e := range entries {
		if e.Key() == key {
			return e, true, nil
		}
	}
	return draft.Entry{}, false, nil
}

// flagChange is the row of e's flag, a desktop's power or a pool's closing,
// for a whole-file edit over current, base's file: the flag as base declares
// it, then as e stages it, unset reading as DeskuBe's default. alone reports
// that nothing else of the object moves; ok=false when the flag does not.
func flagChange(e draft.Entry, current []byte) (row model.Change, alone, ok bool) {
	var f specFlag
	switch e.Resource {
	case desktopRunning.resource:
		f = desktopRunning
	case poolClosed.resource:
		f = poolClosed
	default:
		return model.Change{}, false, false
	}
	if current == nil {
		return model.Change{}, false, false
	}
	was, wasOn, ok1 := ownSpec(e, current, f)
	now, nowOn, ok2 := ownSpec(e, []byte(e.Manifest), f)
	if !ok1 || !ok2 || wasOn == nowOn {
		return model.Change{}, false, false
	}
	delete(was["spec"].(map[string]any), f.key)
	delete(now["spec"].(map[string]any), f.key)
	return model.Change{Field: f.field, Action: "change", From: f.word(wasOn), To: f.word(nowOn)}, reflect.DeepEqual(was, now), true
}

// ownSpec is e's object's own document of content, read, and its flag f.
func ownSpec(e draft.Entry, content []byte, f specFlag) (doc map[string]any, on, ok bool) {
	text := ownText(e, content)
	if text == "" || yaml.Unmarshal([]byte(text), &doc) != nil {
		return nil, false, false
	}
	spec, isMap := doc["spec"].(map[string]any)
	if !isMap {
		return nil, false, false
	}
	v, set := spec[f.key].(bool)
	if !set {
		v = f.unset
	}
	return doc, v, true
}
