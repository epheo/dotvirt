package changeset

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
)

// locate finds the base-branch file declaring (namespace, name) as one of
// kinds - the object identity every draft entry carries - under soleDeclarer's
// rule, since a delete or rewrite acts on the whole file. namespace is
// model.ClusterScopeNS for a cluster-scoped object.
func (r *Reader) locate(read *git.Repo, kinds []model.Kind, namespace, name string) (string, error) {
	idx, err := indexDeclared(read, r.baseBranch)
	if err != nil {
		return "", err
	}
	k, ok := declaredKind(idx, kinds, namespace, name)
	if !ok {
		return "", fmt.Errorf("%w: %s/%s not on %s", model.ErrNotFound, namespace, name, r.baseBranch)
	}
	return soleDeclarer(idx, []model.ObjectRef{refOf(k, namespace, name)})
}

// kindsOf is every kind of resource ("" the VM): what a write of it may touch.
func kindsOf(resource draft.Resource) []model.Kind {
	row, _ := model.LookupResource(string(resource))
	return row.Kinds
}

// declaredRef is the identity under which idx declares (resource, namespace,
// name), whatever file and document it sits in; ok=false when the branch
// declares no such object.
func declaredRef(idx declaredIndex, resource draft.Resource, namespace, name string) (model.ObjectRef, bool) {
	k, ok := declaredKind(idx, kindsOf(resource), namespace, name)
	if !ok {
		return model.ObjectRef{}, false
	}
	return refOf(k, namespace, name), true
}

// declaredKind is the first of kinds under which idx declares (namespace,
// name), with its API group, which the index does not key on.
func declaredKind(idx declaredIndex, kinds []model.Kind, namespace, name string) (model.Kind, bool) {
	for _, k := range kinds {
		if _, ok := idx.Files[refOf(k, namespace, name)]; ok {
			return k, true
		}
	}
	return model.Kind{}, false
}

// refOf is the index's key for (namespace, name) as kind k.
func refOf(k model.Kind, namespace, name string) model.ObjectRef {
	return model.ObjectRef{Kind: k.Kind, Namespace: model.ObjectNamespace(namespace), Name: name}
}

// AdoptObject makes git say what the cluster runs for one object: a create when
// git declares nothing, an edit of the declaring file when the running state
// differs from it (the network and rule counterpart of a VM's drift adoption).
// Rejected when git already matches, so the draft never carries a no-op.
func (c *Coordinator) AdoptObject(id auth.Identity, proj project.ProjectInfo, o model.Adoptable) (model.DraftView, error) {
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	idx, err := indexDeclared(read, c.baseBranch)
	if err != nil {
		return model.DraftView{}, err
	}
	path, err := soleDeclarer(idx, declaredRefs(o.Path, o.Manifest))
	if err != nil {
		return model.DraftView{}, err
	}
	ns := model.DraftNamespace(o.Namespace)
	entry := draft.Entry{
		Kind:       draft.KindCreate,
		Resource:   adoptResource(o.Kind),
		Namespace:  ns,
		Name:       o.Name,
		SourceFile: o.Path,
		Manifest:   string(o.Manifest),
	}
	if path != "" {
		current, err := read.FileOnBranch(c.baseBranch, path)
		if err != nil {
			return model.DraftView{}, err
		}
		if manifest.SameDocument(current, o.Manifest) {
			return model.DraftView{}, fmt.Errorf("%w: %s/%s already matches git", model.ErrInvalid, ns, o.Name)
		}
		entry.Kind, entry.SourceFile, entry.BaseBlob = draft.KindEdit, path, git.BlobID(current)
	}
	return c.stage(id, proj, entry)
}

// DeclaredFiles maps every object proj's base branch declares to its file - the
// read plane's "declared in git" signal for objects live-first views list.
func (r *Reader) DeclaredFiles(proj project.ProjectInfo) (map[model.ObjectRef]string, error) {
	read, err := r.read(proj)
	if err != nil {
		return nil, err
	}
	idx, err := indexDeclared(read, r.baseBranch)
	if err != nil {
		return nil, err
	}
	return idx.Files, nil
}

// DeclaredKinds lists every kind proj's base branch declares, and where, in
// sorted order; none while the branch does not exist yet (an empty repo).
func (r *Reader) DeclaredKinds(proj project.ProjectInfo) ([]DeclaredKind, error) {
	read, err := r.read(proj)
	if err != nil {
		return nil, err
	}
	idx, err := indexDeclared(read, r.baseBranch)
	if errors.Is(err, git.ErrNoBranch) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return idx.Kinds, nil
}

// ObjectSpec reads a declared object of resource back as the form spec its
// create route accepts, so the same form can edit it. A manifest the form
// cannot represent (hand-written settings) is refused, never approximated.
// A resource no form renders reads back as its manifest alone.
// kinds are those of resource the reader may list where the object lives:
// one of any other kind reads as undeclared. A reader of the whole repo
// (whole) reads the file; anyone else the object's own document of it.
// locate serves only a file declaring the object alone, so either may stage
// the edit, and BaseBlob is the version of what each read: the hash of the
// file would confirm a guess at the text beside the document.
func (r *Reader) ObjectSpec(proj project.ProjectInfo, resource string, kinds []model.Kind, namespace, name string, whole bool) (model.ObjectSpec, error) {
	read, err := r.read(proj)
	if err != nil {
		return model.ObjectSpec{}, err
	}
	path, err := r.locate(read, kinds, namespace, name)
	if err != nil {
		return model.ObjectSpec{}, err
	}
	content, err := read.FileOnBranch(r.baseBranch, path)
	if err != nil {
		return model.ObjectSpec{}, err
	}
	out := model.ObjectSpec{Resource: resource, Namespace: namespace, Name: name, SourceFile: path}
	if !whole {
		doc, ok := ownDeclaration(path, content, kinds, namespace, name)
		if !ok {
			return model.ObjectSpec{}, readApart(path, namespace, name)
		}
		content = []byte(doc.raw)
	}
	out.Manifest, out.BaseBlob = string(content), git.BlobID(content)
	if row, _ := model.LookupResource(resource); !row.NetworkFamily {
		return out, nil
	}
	spec, err := netgen.Decode(content)
	if err != nil {
		out.Reason = err.Error()
		return out, nil
	}
	if out.Spec, err = json.Marshal(spec); err != nil {
		return model.ObjectSpec{}, err
	}
	return out, nil
}

// StageUpdateManifest replaces a declared object's file with req.YAML
// verbatim - the edit for a manifest no form expresses, on the same
// whole-file rule as every other edit. The gate holds the new content to
// exactly the object it replaces: a renamed or extra object is a different
// change. req.BaseBlob, when set, is the version the editor loaded
// (ObjectSpec), of the file or of the object's own document in it: one that
// is no longer base's is refused, since the edit was made on it. A caller who
// does not read the whole repo replaces the object's own document alone, in
// place: the text beside it, which they never read, stays as it is.
func (c *Coordinator) StageUpdateManifest(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string, req model.UpdateManifestRequest) (model.DraftView, error) {
	yaml := req.YAML
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	kinds := kindsOf(draft.Resource(resource))
	path, err := c.locate(read, kinds, namespace, name)
	if err != nil {
		return model.DraftView{}, err
	}
	current, err := read.FileOnBranch(c.baseBranch, path)
	if err != nil {
		return model.DraftView{}, err
	}
	loaded := current
	if doc, ok := ownDeclaration(path, current, kinds, namespace, name); ok && req.BaseBlob == git.BlobID([]byte(doc.raw)) {
		loaded = []byte(doc.raw)
	}
	if err := loadedCurrent(req.BaseBlob, loaded, namespace+"/"+name, c.baseBranch); err != nil {
		return model.DraftView{}, err
	}
	file, was := yaml, current
	if !c.readsRepo(id, proj) {
		own, ok := ownDeclaration(path, current, kinds, namespace, name)
		if !ok {
			return model.DraftView{}, readApart(path, namespace, name)
		}
		in, _ := withOwnDocument(path, current, kinds, namespace, name, yaml)
		file, was = string(in), []byte(own.raw)
	}
	if manifest.SameDocument(was, []byte(yaml)) {
		return model.DraftView{}, fmt.Errorf("%w: %s/%s already matches git", model.ErrInvalid, namespace, name)
	}
	return c.stage(id, proj, draft.Entry{
		Kind:       draft.KindEdit,
		Resource:   draft.Resource(resource),
		Namespace:  namespace,
		Name:       name,
		SourceFile: path,
		Manifest:   file,
		BaseBlob:   git.BlobID(current),
	})
}

// loadedCurrent refuses an edit made on a version of what other than
// current, base's: loaded is the blob the editor read, empty when the
// client did not say.
func loadedCurrent(loaded string, current []byte, what, base string) error {
	if loaded != "" && loaded != git.BlobID(current) {
		return fmt.Errorf("%w: %s changed on %s since the editor loaded it; reload it and make the edit again", model.ErrConflict, what, base)
	}
	return nil
}
