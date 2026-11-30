package changeset

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/deskgen"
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
// A desktop kind's form edits its own document in place, keeping what it
// does not render (StageObjectForm), so only a value it cannot hold, or a
// document no separator sets apart, refuses it.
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
	own, apart := ownDeclaration(path, content, kinds, namespace, name)
	if !whole {
		if !apart {
			return model.ObjectSpec{}, readApart(path, namespace, name)
		}
		content = []byte(own.raw)
	}
	out.Manifest, out.BaseBlob = string(content), git.BlobID(content)
	row, _ := model.LookupResource(resource)
	var spec any
	switch {
	case row.Adopted && !apart:
		out.Reason = "its document shares its file with other text"
		return out, nil
	case row.Adopted:
		if spec, err = deskgen.Read(ownKind(own, kinds), []byte(own.raw), model.ObjectNamespace(namespace), name); err != nil {
			out.Reason = "a field holds what the form cannot show: " + err.Error()
			return out, nil
		}
	case row.NetworkFamily:
		if spec, err = netgen.Decode(content); err != nil {
			out.Reason = err.Error()
			return out, nil
		}
	default:
		return out, nil
	}
	if out.Spec, err = json.Marshal(spec); err != nil {
		return model.ObjectSpec{}, err
	}
	return out, nil
}

// ownKind is the one of kinds doc declares its object as.
func ownKind(doc document, kinds []model.Kind) model.Kind {
	for _, k := range kinds {
		if k.Kind == doc.ref.Kind {
			return k
		}
	}
	return model.Kind{}
}

// editBase is the base-branch file declaring (namespace, name) as one of
// kinds, and the object's own document of it (apart=false when the file
// sets none apart). loaded, when set, is the version an editor read, of the
// file or of that document: one that is no longer base's is refused, since
// the edit was made on it.
func (c *Coordinator) editBase(read *git.Repo, kinds []model.Kind, namespace, name, loaded string) (path string, current []byte, own document, apart bool, err error) {
	if path, err = c.locate(read, kinds, namespace, name); err != nil {
		return "", nil, document{}, false, err
	}
	if current, err = read.FileOnBranch(c.baseBranch, path); err != nil {
		return "", nil, document{}, false, err
	}
	own, apart = ownDeclaration(path, current, kinds, namespace, name)
	seen := current
	if apart && loaded == git.BlobID([]byte(own.raw)) {
		seen = []byte(own.raw)
	}
	if err := loadedCurrent(loaded, seen, namespace+"/"+name, c.baseBranch); err != nil {
		return "", nil, document{}, false, err
	}
	return path, current, own, apart, nil
}

// StageUpdateManifest replaces a declared object's file with req.YAML
// verbatim - the edit for a manifest no form expresses, on the same
// whole-file rule as every other edit. The gate holds the new content to
// exactly the object it replaces: a renamed or extra object is a different
// change. req.BaseBlob, when set, is the version the editor loaded
// (ObjectSpec), as editBase weighs it. A caller who does not read the whole
// repo replaces the object's own document alone, in place: the text beside
// it, which they never read, stays as it is.
func (c *Coordinator) StageUpdateManifest(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string, req model.UpdateManifestRequest) (model.DraftView, error) {
	yaml := req.YAML
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	kinds := kindsOf(draft.Resource(resource))
	path, current, own, apart, err := c.editBase(read, kinds, namespace, name, req.BaseBlob)
	if err != nil {
		return model.DraftView{}, err
	}
	file, was := yaml, current
	if !c.readsRepo(id, proj) {
		if !apart {
			return model.DraftView{}, readApart(path, namespace, name)
		}
		in, _ := withOwnDocument(path, current, kinds, namespace, name, yaml)
		file, was = string(in), []byte(own.raw)
	}
	if manifest.SameDocument(was, []byte(yaml)) {
		return model.DraftView{}, fmt.Errorf("%w: %s/%s already matches git", model.ErrInvalid, namespace, name)
	}
	return c.stageEditOf(id, proj, resource, namespace, name, path, current, file)
}

// StageObjectForm stages a declared pool's, desktop's or class's edit form,
// raw being the spec it sends, laid over the object's own document as base
// holds it (deskgen.Overlay): what the form renders is set or removed in
// place, and the rest of the document, and the text beside it, stay as they
// are. Its name and its place are set once. loaded is the version the form
// was read at, as editBase weighs it; the edit then stages as a manifest
// edit does, through the same gate.
func (c *Coordinator) StageObjectForm(id auth.Identity, proj project.ProjectInfo, resource, namespace, name string, raw json.RawMessage, loaded string) (model.DraftView, error) {
	kinds := kindsOf(draft.Resource(resource))
	if !adoptedOnly(draft.Resource(resource)) || len(kinds) != 1 {
		return model.DraftView{}, fmt.Errorf("%w: %s has no edit form of its own", model.ErrInvalid, model.ResourceNoun(resource))
	}
	f, err := deskgen.FormOf(kinds[0], raw)
	if err != nil {
		return model.DraftView{}, fmt.Errorf("%w: invalid %s spec: %v", model.ErrInvalid, model.ResourceNoun(resource), err)
	}
	switch {
	case f.Name == "":
		return model.DraftView{}, fmt.Errorf("%w: the form sends no name for %s %s: a name and a namespace are set once",
			model.ErrInvalid, model.ResourceNoun(resource), qualified(namespace, name))
	case f.Name != name || f.Namespace != model.ObjectNamespace(namespace):
		return model.DraftView{}, fmt.Errorf("%w: the form names %s, not %s: a name and a namespace are set once, and another is %s of its own",
			model.ErrInvalid, qualified(model.DraftNamespace(f.Namespace), f.Name), qualified(namespace, name), model.ResourceNoun(resource))
	}
	read, err := c.read(proj)
	if err != nil {
		return model.DraftView{}, err
	}
	path, current, own, apart, err := c.editBase(read, kinds, namespace, name, loaded)
	if err != nil {
		return model.DraftView{}, err
	}
	if !apart {
		return model.DraftView{}, readApart(path, namespace, name)
	}
	doc, err := deskgen.Overlay([]byte(own.raw), f)
	if err != nil {
		return model.DraftView{}, err
	}
	if manifest.SameDocument([]byte(own.raw), doc) {
		return model.DraftView{}, fmt.Errorf("%w: %s/%s already matches git", model.ErrInvalid, namespace, name)
	}
	file, _ := withOwnDocument(path, current, kinds, namespace, name, string(doc))
	return c.stageEditOf(id, proj, resource, namespace, name, path, current, string(file))
}

// stageEditOf stages file as the whole-file edit of resource's object
// namespace/name, declared at path, which base holds as current.
func (c *Coordinator) stageEditOf(id auth.Identity, proj project.ProjectInfo, resource, namespace, name, path string, current []byte, file string) (model.DraftView, error) {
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
