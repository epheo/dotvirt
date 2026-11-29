package changeset

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/desktops"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
)

// RestoreVersion stages one object's manifest as commit hash held it: the
// object-level undo. Unlike Revert, which turns a whole merged PR around, this
// touches one file and goes through the caller's draft like any edit, so the
// restore is reviewed and proposed before anything reaches the cluster, and
// passes the gate as any whole-file edit does: the file declares the object
// alone. A reader of the whole repo restores the file as it was; anyone else
// the object's own document of it, into the file as it is now, since the past
// file may have held objects or text they may not read.
func (c *Coordinator) RestoreVersion(id auth.Identity, proj project.ProjectInfo, resource, namespace, name, hash string) (model.DraftView, error) {
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	if err := c.onBase(read, hash); err != nil {
		return model.DraftView{}, err
	}
	kinds := kindsOf(draft.Resource(resource))
	path, err := c.locate(read, kinds, namespace, name)
	if err != nil {
		return model.DraftView{}, err
	}
	restored, err := read.FileAt(hash, path)
	if errors.Is(err, git.ErrNoFile) {
		return model.DraftView{}, fmt.Errorf("%w: %s did not exist at %s", model.ErrNotFound, path, shortCommit(hash))
	}
	if err != nil {
		return model.DraftView{}, gitFailed(hash, err)
	}
	// An old file may carry a restart a desktop's page asked for then:
	// restoring it would ask again. One the editor cannot strip stays, and
	// the gate refuses it by name.
	if r := draft.Resource(resource); r == draft.ResourceDesktop || r == draft.ResourceDesktopPool {
		if out, err := manifest.StripAnnotation(restored, desktops.RestartAnnotation, desktopKind); err == nil {
			restored = out
		}
	}
	current, ok, err := read.LookupOnBranch(c.baseBranch, path)
	if err != nil {
		return model.DraftView{}, err
	}
	if !c.readsRepo(id, proj) {
		if restored, err = ownRestore(path, restored, current, kinds, namespace, name, hash); err != nil {
			return model.DraftView{}, err
		}
	}
	if ok && bytes.Equal(current, restored) {
		return model.DraftView{}, fmt.Errorf("%w: %s/%s already matches %s", model.ErrInvalid, namespace, name, shortCommit(hash))
	}
	return c.stage(id, proj, draft.Entry{
		Kind:        draft.KindEdit,
		Resource:    draft.Resource(resource),
		Namespace:   namespace,
		Name:        name,
		SourceFile:  path,
		Manifest:    string(restored),
		FromVersion: shortCommit(hash),
		BaseBlob:    pinOf(current, ok),
	})
}

// ownRestore is current, the file at path as base holds it (nil when absent),
// with the own document of (namespace, name), as one of kinds, as past held
// it at commit hash.
func ownRestore(path string, past, current []byte, kinds []model.Kind, namespace, name, hash string) ([]byte, error) {
	doc, ok := ownDeclaration(path, past, kinds, namespace, name)
	if !ok {
		objs, _, _ := declared(path, past)
		if !slices.ContainsFunc(kinds, func(k model.Kind) bool {
			return slices.Contains(objs, GroupRef{ObjectRef: refOf(k, namespace, name), Group: k.Group})
		}) {
			return nil, fmt.Errorf("%w: %s did not hold %s at %s", model.ErrNotFound, path, qualified(namespace, name), shortCommit(hash))
		}
		return nil, fmt.Errorf("%w: %s held %s at %s in a document it shared with other text; restoring that version needs a read of the whole repo",
			model.ErrForbidden, path, qualified(namespace, name), shortCommit(hash))
	}
	if current == nil {
		return []byte(doc.raw), nil
	}
	out, ok := withOwnDocument(path, current, kinds, namespace, name, doc.raw)
	if !ok {
		return nil, fmt.Errorf("%w: %s holds %s in a document it shares with other text; restoring it needs a read of the whole repo, or a separator in git",
			model.ErrForbidden, path, qualified(namespace, name))
	}
	return out, nil
}

// withOwnDocument is content with the own document of (namespace, name), as
// the first of kinds content declares it as, replaced by doc: the text beside
// it, and the space around it, stay as they are. ok=false when content sets
// no such document apart.
func withOwnDocument(path string, content []byte, kinds []model.Kind, namespace, name, doc string) ([]byte, bool) {
	own, ok := ownDeclaration(path, content, kinds, namespace, name)
	if !ok {
		return nil, false
	}
	s := string(content)
	seps := documentSeparator.FindAllStringIndex(s, -1)
	start := 0
	for i := 0; i <= len(seps); i++ {
		end := len(s)
		if i < len(seps) {
			end = seps[i][0]
		}
		chunk := s[start:end]
		// The first chunk reading as the own document is the one ownDocuments
		// took: any chunk of that text declares the object alone.
		if text := strings.TrimSpace(chunk); text+"\n" == own.raw {
			at := start + strings.Index(chunk, text)
			return []byte(s[:at] + strings.TrimSpace(doc) + s[at+len(text):]), true
		}
		if i < len(seps) {
			start = seps[i][1]
		}
	}
	return nil, false
}

// onBase refuses a commit the base branch never held: restore and revert
// bring back past states of base, never content only another branch or an
// open proposal carries.
func (r *Reader) onBase(read *git.Repo, hash string) error {
	ok, err := read.OnBranch(r.baseBranch, hash)
	if err != nil {
		return gitFailed(hash, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s is not in the history of %s", model.ErrNotFound, shortCommit(hash), r.baseBranch)
	}
	return nil
}
