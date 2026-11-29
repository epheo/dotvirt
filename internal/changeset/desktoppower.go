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

// StageDesktopRunning stages spec.running of the desktop made one by one
// (namespace, name) as running, in the file git declares it in: its power
// through a pull request, as a VM's runStrategy is. Only that line changes,
// so a caller who reads the desktop's own document alone stages it too: the
// text beside it stays as it is. It goes on top of an edit of the desktop
// already staged, and one that leaves the file as base holds it unstages the
// desktop. The entry passes the gate as any whole-file edit does.
func (c *Coordinator) StageDesktopRunning(id auth.Identity, proj project.ProjectInfo, namespace, name string, running bool) (model.DraftView, error) {
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	kinds := kindsOf(draft.ResourceDesktop)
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
	entry := draft.Entry{Kind: draft.KindEdit, Resource: draft.ResourceDesktop, Namespace: namespace, Name: name, SourceFile: path, BaseBlob: git.BlobID(current)}
	key := entry.Key()
	staged, held, err := c.stagedEntry(id, proj, key)
	if err != nil {
		return model.DraftView{}, err
	}
	from := current
	if held {
		if staged.Kind != draft.KindEdit || staged.Manifest == "" || staged.SourceFile != path {
			return model.DraftView{}, fmt.Errorf("%w: %s/%s has a staged %s waiting; propose or unstage it before turning it on or off in git",
				model.ErrConflict, namespace, name, stagedChange(staged))
		}
		// A staged edit made on an older base keeps its pin, so the gate
		// refuses it as moved rather than carry it onto the new one.
		from, entry.BaseBlob = []byte(staged.Manifest), staged.BaseBlob
	}
	desktop := func(apiVersion, kind, doc string) bool {
		return desktopKind(apiVersion, kind) && kind == model.KindVdiInstance.Kind && doc == name
	}
	// Unset reads as on: turning on a desktop git leaves unset puts the file
	// back as git holds it, not beside it.
	_, set, err := manifest.SpecField(current, "running", desktop)
	if err != nil {
		return model.DraftView{}, fmt.Errorf("%s/%s: %w", namespace, name, err)
	}
	var out []byte
	if running && !set {
		out, err = manifest.UnsetSpecField(from, "running", desktop)
	} else {
		out, err = manifest.SetSpecField(from, "running", strconv.FormatBool(running), desktop)
	}
	if err != nil {
		return model.DraftView{}, fmt.Errorf("%s/%s: %w", namespace, name, err)
	}
	unchanged := func(d map[string]draft.Entry) error {
		if now, ok := d[key]; ok != held || ok && now.Manifest != staged.Manifest {
			return fmt.Errorf("%w: the change staged for %s/%s moved meanwhile; turn it on or off again", model.ErrConflict, namespace, name)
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

// desktopPower is the Power row of e, a desktop's whole-file edit over
// current, base's file: spec.running as base declares it, then as e stages
// it, unset reading as on. alone reports that nothing else of the desktop
// moves; ok=false when its power does not.
func desktopPower(e draft.Entry, current []byte) (row model.Change, alone, ok bool) {
	if e.Resource != draft.ResourceDesktop || current == nil {
		return model.Change{}, false, false
	}
	was, wasOn, ok1 := ownSpec(e, current)
	now, nowOn, ok2 := ownSpec(e, []byte(e.Manifest))
	if !ok1 || !ok2 || wasOn == nowOn {
		return model.Change{}, false, false
	}
	delete(was["spec"].(map[string]any), "running")
	delete(now["spec"].(map[string]any), "running")
	return model.Change{Field: "Power", Action: "change", From: powerWord(wasOn), To: powerWord(nowOn)}, reflect.DeepEqual(was, now), true
}

// ownSpec is e's object's own document of content, read, and whether its
// spec.running is on.
func ownSpec(e draft.Entry, content []byte) (doc map[string]any, on, ok bool) {
	text := ownText(e, content)
	if text == "" || yaml.Unmarshal([]byte(text), &doc) != nil {
		return nil, false, false
	}
	spec, isMap := doc["spec"].(map[string]any)
	if !isMap {
		return nil, false, false
	}
	running, set := spec["running"].(bool)
	return doc, !set || running, true
}

func powerWord(on bool) string {
	if on {
		return string(model.PowerOn)
	}
	return string(model.PowerOff)
}
