package changeset

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/forge"
)

// Past changes: the base branch's history, one commit reviewed as the semantic
// items a staged draft renders, and what a revert of it would touch. Every
// dotvirt change reaches main as a forge merge, so a merge is the unit reviewed
// and reverted here.

// History lists recent commits on the project's base branch, newest first.
func (r *Reader) History(proj project.ProjectInfo, limit int) ([]model.Commit, error) {
	return r.history(proj, func(read *git.Repo) ([]model.Commit, error) {
		return read.History(r.baseBranch, limit)
	})
}

// NamespaceHistory is History narrowed to the commits that touched one
// namespace's directory - the Changes section scoped to a namespace. Its
// files may declare objects of other namespaces, so a reader of the
// namespace alone (not whole) gets only the commits changing the own document
// of one of its objects, of a kind base declares there: the kinds whose list
// reading the namespace asked.
func (r *Reader) NamespaceHistory(proj project.ProjectInfo, namespace string, limit int, whole bool) ([]model.Commit, error) {
	return r.history(proj, func(read *git.Repo) ([]model.Commit, error) {
		commits, err := read.DirHistory(r.baseBranch, namespace, limit)
		if err != nil || whole {
			return commits, err
		}
		idx, err := indexDeclared(read, r.baseBranch)
		if err != nil {
			return nil, err
		}
		listed := map[schema.GroupKind]bool{}
		for _, k := range idx.Kinds {
			listed[k.GroupKind] = k.Unplaced || slices.Contains(k.Namespaces, namespace)
		}
		return changing(read, commits, func(o GroupRef) bool {
			return o.Namespace == namespace && listed[schema.GroupKind{Group: o.Group, Kind: o.Kind}]
		})
	})
}

// ObjectHistory is History narrowed to the commits that changed one object's
// file: what changed on it and when, from its page. kinds are those of its
// resource the reader may list where it lives: one of any other kind reads as
// undeclared. An object not in git has no history, not an error - the page
// already says it is untracked. Reading touches nothing, so the file may
// declare other objects too, unlike the whole-file rewrites locate serves: a
// reader of the object alone (not whole) gets only the commits ObjectChange
// answers a change or a move for.
func (r *Reader) ObjectHistory(proj project.ProjectInfo, kinds []model.Kind, namespace, name string, limit int, whole bool) ([]model.Commit, error) {
	return r.history(proj, func(read *git.Repo) ([]model.Commit, error) {
		idx, err := indexDeclared(read, r.baseBranch)
		if err != nil {
			return nil, err
		}
		k, ok := declaredKind(idx, kinds, namespace, name)
		if !ok {
			return []model.Commit{}, nil
		}
		id := GroupRef{ObjectRef: refOf(k, namespace, name), Group: k.Group}
		commits, err := read.FileHistory(r.baseBranch, idx.Files[id.ObjectRef], limit)
		if err != nil || whole {
			return commits, err
		}
		return changing(read, commits, func(o GroupRef) bool { return o == id })
	})
}

// changing keeps those of commits that change, or move, the own document of
// an object objs accepts, as ObjectChange reads each: one diff per commit, so
// the history's limit bounds the work.
func changing(read *git.Repo, commits []model.Commit, objs func(GroupRef) bool) ([]model.Commit, error) {
	out := []model.Commit{}
	for _, c := range commits {
		d, err := read.CommitDiff(c.Hash)
		if err != nil {
			return nil, gitFailed(c.Hash, err)
		}
		before, after := ownSides(d.Files, objs)
		ids := slices.Concat(slices.Collect(maps.Keys(before)), slices.Collect(maps.Keys(after)))
		if slices.ContainsFunc(ids, func(id GroupRef) bool {
			ch := objectChange(before[id], after[id])
			return ch.Item != nil || ch.From != ""
		}) {
			out = append(out, c)
		}
	}
	return out, nil
}

// history is the one body behind the three views. A repoless project has no
// history, not an error. A forge merge is named by the pull request it merged,
// so the row reads as what the user proposed rather than the forge's merge
// boilerplate.
func (r *Reader) history(proj project.ProjectInfo, list func(read *git.Repo) ([]model.Commit, error)) ([]model.Commit, error) {
	if proj.Repo == "" {
		return []model.Commit{}, nil
	}
	read, err := r.read(proj)
	if err != nil {
		return nil, err
	}
	commits, err := list(read)
	if err != nil {
		return nil, err
	}
	for i := range commits {
		r.nameByPR(&commits[i], proj)
	}
	return commits, nil
}

// Commit renders what one past commit did, so it reviews exactly like a pending
// change, plus what reverting it now would do to the base branch.
func (r *Reader) Commit(proj project.ProjectInfo, hash string) (model.CommitDetail, error) {
	read, err := r.read(proj)
	if err != nil {
		return model.CommitDetail{}, err
	}
	d, err := read.CommitDiff(hash)
	if err != nil {
		return model.CommitDetail{}, gitFailed(hash, err)
	}
	r.nameByPR(&d.Commit, proj)
	out := model.CommitDetail{Commit: d.Commit, Items: commitItems(d.Files)}
	out.RevertWarning, out.Reverted = r.revertState(read, d.Files)
	return out, nil
}

// Proposal renders what merging one open PR would change: the diff from the
// PR's fork point to its head, as the same semantic items a staged draft and a
// past commit render. The head is read from the local mirror, so a branch
// pushed moments ago may not be there until the next fetch - that reads as not
// found, with the retry spelled out.
func (r *Reader) Proposal(proj project.ProjectInfo, number int) (model.ProposalDetail, error) {
	read, err := r.read(proj)
	if err != nil {
		return model.ProposalDetail{}, err
	}
	fc := r.forge.For(proj.Repo)
	if fc == nil {
		return model.ProposalDetail{}, fmt.Errorf("%w: no forge serves %s", model.ErrInvalid, proj.Name)
	}
	pr, err := fc.PR(number)
	if err != nil {
		return model.ProposalDetail{}, forgeFailed(fmt.Sprintf("pull request #%d", number), err)
	}
	if pr.HeadBranch() == "" {
		return model.ProposalDetail{}, fmt.Errorf("%w: pull request #%d has no branch in this repository; review it in the forge", model.ErrInvalid, number)
	}
	files, err := read.BranchDiff(r.baseBranch, pr.HeadBranch())
	if errors.Is(err, git.ErrNoBranch) {
		return model.ProposalDetail{}, fmt.Errorf("%w: branch %s is not mirrored yet; retry in a moment", model.ErrNotFound, pr.HeadBranch())
	}
	if err != nil {
		return model.ProposalDetail{}, err
	}
	return model.ProposalDetail{Proposal: r.proposalRow(proj, pr, read), Items: commitItems(files)}, nil
}

// OwnProposal is Proposal for id's own open PR, row as the lane lists it,
// for a caller who may read nothing else of the repo: the forge is not asked,
// and the items render only while every commit on the branch past its fork
// is dotvirt's for id. Anyone else's push could name what id may not read, so
// that answers git.ErrForeignCommit.
func (r *Reader) OwnProposal(id auth.Identity, proj project.ProjectInfo, row model.Proposal) (model.ProposalDetail, error) {
	read, err := r.read(proj)
	if err != nil {
		return model.ProposalDetail{}, err
	}
	files, head, err := read.BranchDiffBy(r.baseBranch, row.Branch, r.author(id, proj))
	if errors.Is(err, git.ErrNoBranch) {
		return model.ProposalDetail{}, fmt.Errorf("%w: branch %s is not mirrored yet; retry in a moment", model.ErrNotFound, row.Branch)
	}
	if err != nil {
		return model.ProposalDetail{}, fmt.Errorf("pull request #%d: %w", row.PRNumber, err)
	}
	return model.ProposalDetail{
		Proposal: model.Proposal{
			Project: proj.Name, PRNumber: row.PRNumber, PRURL: row.PRURL, Title: row.Title,
			Branch: row.Branch, Head: head, By: row.By, Revert: row.Revert,
		},
		Items: commitItems(files),
	}, nil
}

// nameByPR replaces a forge merge subject with the merged PR's title and link.
// The link is built only for a repo this forge serves: For discards the host,
// so a repo hosted elsewhere would get a link into the wrong forge.
func (r *Reader) nameByPR(commit *model.Commit, proj project.ProjectInfo) {
	title, n, ok := forge.MergeSubject(commit.Message)
	if !ok {
		return
	}
	commit.Title, commit.PRNumber = title, n
	if r.forge.SameForge(proj.Repo) {
		if fc := r.forge.For(proj.Repo); fc != nil {
			commit.PRURL = fc.PullURL(n)
		}
	}
}

// revertState: a revert restores each touched file to its pre-commit content
// wholesale, so anything committed to that file since is undone with it. The
// warning names those files. Reverted is true when the base branch already
// carries every file's pre-commit content: a revert would be empty.
func (r *Reader) revertState(read *git.Repo, files []git.FileChange) (warning string, reverted bool) {
	var later []string
	reverted = len(files) > 0
	for _, f := range files {
		current, ok, err := read.LookupOnBranch(r.baseBranch, f.Path)
		if err != nil {
			return "", false
		}
		if !ok {
			current = nil
		}
		if !bytes.Equal(current, f.After) {
			later = append(later, f.Path)
		}
		if !bytes.Equal(current, f.Before) {
			reverted = false
		}
	}
	if reverted {
		return "", true
	}
	if len(later) > 0 {
		warning = "Reverting also undoes later changes to " + strings.Join(later, ", ") + "."
	}
	return warning, false
}

// revertFiles is what a revert would do to the base branch as it stands now:
// each restored file against its current content, so the PR body shows the real
// diff of the PR - later changes included - not the commit's mirror image.
func (r *Reader) revertFiles(read *git.Repo, items []git.ChangesetItem) []git.FileChange {
	out := make([]git.FileChange, 0, len(items))
	for _, it := range items {
		current, ok, err := read.LookupOnBranch(r.baseBranch, it.Path)
		if err != nil || !ok {
			current = nil
		}
		f := git.FileChange{Path: it.Path, Before: current}
		if !it.Delete {
			f.After = it.NewContent
		}
		out = append(out, f)
	}
	return out
}

// commitItems renders file changes as the draft's semantic items: one per
// declared object. A VM is diffed field by field; every other kind renders as a
// whole-manifest edit, the same shape the draft gives a template or network
// edit. Objects a multi-document file carries unchanged render nothing.
func commitItems(files []git.FileChange) []model.DraftItem {
	items := []model.DraftItem{}
	for _, f := range files {
		before := documentsIn(f.Path, f.Before)
		after := documentsIn(f.Path, f.After)
		for _, doc := range after.order {
			var prev *document
			if p, existed := before.byRef[doc.ref]; existed {
				prev = &p
			}
			if item, changed := changeItem(prev, &doc); changed {
				items = append(items, item)
			}
		}
		for _, doc := range before.order {
			if _, kept := after.byRef[doc.ref]; !kept {
				item, _ := changeItem(&doc, nil)
				items = append(items, item)
			}
		}
	}
	return items
}

// changeItem is one object's change from prev to doc, either nil where that
// side lacks the object, not both; changed is false when both hold the same
// text.
func changeItem(prev, doc *document) (item model.DraftItem, changed bool) {
	if doc == nil {
		return model.DraftItem{
			Kind: "delete", Namespace: prev.ref.Namespace, Name: prev.ref.Name, Resource: kindRow(prev.ref.Kind).Name, YAML: prev.raw,
			Changes: []model.Change{{Field: "lifecycle", Action: "remove", From: qualified(prev.ref.Namespace, prev.ref.Name)}},
		}, true
	}
	item = model.DraftItem{Namespace: doc.ref.Namespace, Name: doc.ref.Name, Resource: kindRow(doc.ref.Kind).Name, YAML: doc.raw}
	switch {
	case prev == nil:
		item.Kind, item.Changes = "create", createChanges(*doc)
	case prev.raw == doc.raw:
		return model.DraftItem{}, false
	default:
		item.Kind, item.Changes, item.BaseYAML = "edit", editChanges(*prev, *doc), prev.raw
	}
	return item, true
}

// ObjectChange is the declared object's own change in commit hash, a state
// the base branch held, against the commit's first parent: its document on
// each side, cut from whichever files the commit touched and matched by API
// group, kind, namespace and name, never by place. The object is the one base
// declares now as one of kinds, as for ObjectHistory, whose commits may have
// added, removed or edited it, moved it between files, or changed only other
// objects.
func (r *Reader) ObjectChange(proj project.ProjectInfo, kinds []model.Kind, namespace, name, hash string) (model.ObjectChange, error) {
	read, err := r.read(proj)
	if err != nil {
		return model.ObjectChange{}, err
	}
	idx, err := indexDeclared(read, r.baseBranch)
	if err != nil {
		return model.ObjectChange{}, err
	}
	kind, ok := declaredKind(idx, kinds, namespace, name)
	if !ok {
		return model.ObjectChange{}, fmt.Errorf("%w: %s/%s not on %s", model.ErrNotFound, namespace, name, r.baseBranch)
	}
	if err := r.onBase(read, hash); err != nil {
		return model.ObjectChange{}, err
	}
	d, err := read.CommitDiff(hash)
	if err != nil {
		return model.ObjectChange{}, gitFailed(hash, err)
	}
	id := GroupRef{ObjectRef: refOf(kind, namespace, name), Group: kind.Group}
	before, after := ownSides(d.Files, func(o GroupRef) bool { return o == id })
	return objectChange(before[id], after[id]), nil
}

// placedDoc is one document and the file holding it.
type placedDoc struct {
	path string
	doc  document
}

// ownSides is the own document of each object objs accepts in each of files,
// before and after the change, in file order.
func ownSides(files []git.FileChange, objs func(GroupRef) bool) (before, after map[GroupRef][]placedDoc) {
	before, after = map[GroupRef][]placedDoc{}, map[GroupRef][]placedDoc{}
	for _, f := range files {
		for id, doc := range ownDocuments(f.Path, f.Before, objs) {
			before[id] = append(before[id], placedDoc{f.Path, doc})
		}
		for id, doc := range ownDocuments(f.Path, f.After, objs) {
			after[id] = append(after[id], placedDoc{f.Path, doc})
		}
	}
	return before, after
}

// objectChange pairs one object's documents across the files a commit
// touched: a file holding it on both sides first, else the first file on
// each side, a move when the two differ.
func objectChange(before, after []placedDoc) model.ObjectChange {
	var out model.ObjectChange
	b, a := pairing(before, after), pairing(after, before)
	if b == nil && a == nil {
		return out
	}
	if b != nil && a != nil && b.path != a.path {
		out.From, out.To = b.path, a.path
	}
	var prev, doc *document
	if b != nil {
		prev = &b.doc
	}
	if a != nil {
		doc = &a.doc
	}
	if item, changed := changeItem(prev, doc); changed {
		out.Item = &item
	}
	return out
}

// pairing is side's document in a file other also holds one in, else its
// first; nil when side has none.
func pairing(side, other []placedDoc) *placedDoc {
	for i := range side {
		if slices.ContainsFunc(other, func(o placedDoc) bool { return o.path == side[i].path }) {
			return &side[i]
		}
	}
	if len(side) == 0 {
		return nil
	}
	return &side[0]
}

// document is one declared object of a manifest file with its own YAML text; vm
// is set when the object parsed as a VirtualMachine.
type document struct {
	ref model.ObjectRef
	raw string
	vm  *model.VM
}

// documentSeparator splits a multi-document file. Splitting the text rather
// than re-encoding keeps each object's YAML as committed for the manifest view.
var documentSeparator = regexp.MustCompile(`(?m)^---[ \t]*$`)

// chunks is content cut at its document separators; none for an empty file.
func chunks(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	return documentSeparator.Split(string(content), -1)
}

// documentsIn is content's declared objects in order, keyed by identity. An
// undeclared chunk (comments, an empty document) contributes nothing.
func documentsIn(path string, content []byte) orderedDocs {
	out := orderedDocs{byRef: map[model.ObjectRef]document{}}
	for _, chunk := range chunks(content) {
		if refs := declaredRefs(path, []byte(chunk)); len(refs) == 1 {
			out.add(newDocument(path, chunk, refs[0]))
		}
	}
	return out
}

// ownDocument is the document of content declaring id and nothing else.
func ownDocument(path string, content []byte, id GroupRef) (document, bool) {
	doc, ok := ownDocuments(path, content, func(o GroupRef) bool { return o == id })[id]
	return doc, ok
}

// ownDocuments is the first document of content declaring each object objs
// accepts and nothing else. A chunk the separator left holding more than one
// document is never one, whatever it declares: the rest may be another
// object's text.
func ownDocuments(path string, content []byte, objs func(GroupRef) bool) map[GroupRef]document {
	out := map[GroupRef]document{}
	for _, chunk := range chunks(content) {
		decl, _, docs := declared(path, []byte(chunk))
		if docs != 1 || len(decl) != 1 || !objs(decl[0]) {
			continue
		}
		if _, seen := out[decl[0]]; !seen {
			out[decl[0]] = newDocument(path, chunk, decl[0].ObjectRef)
		}
	}
	return out
}

// ownDeclaration is ownDocument for (namespace, name) as the first of kinds
// content declares it as.
func ownDeclaration(path string, content []byte, kinds []model.Kind, namespace, name string) (document, bool) {
	for _, k := range kinds {
		if doc, ok := ownDocument(path, content, GroupRef{ObjectRef: refOf(k, namespace, name), Group: k.Group}); ok {
			return doc, true
		}
	}
	return document{}, false
}

// readApart refuses a reader of one object alone the object whose document
// in path no separator sets apart from other text.
func readApart(path, namespace, name string) error {
	return fmt.Errorf("%w: %s holds %s in a document it shares with other text; reading it needs a read of the whole repo, or a separator in git",
		model.ErrForbidden, path, qualified(namespace, name))
}

// newDocument is chunk of the file at path, declaring ref.
func newDocument(path, chunk string, ref model.ObjectRef) document {
	doc := document{ref: ref, raw: strings.TrimSpace(chunk) + "\n"}
	if ref.Kind == model.KindVM.Kind {
		if vms, err := manifest.ParseVMs(path, []byte(chunk), defaultNamespace(path)); err == nil && len(vms) == 1 {
			doc.vm = &vms[0]
		}
	}
	return doc
}

// orderedDocs keeps file order for rendering and identity lookup for pairing.
type orderedDocs struct {
	order []document
	byRef map[model.ObjectRef]document
}

func (o *orderedDocs) add(d document) {
	if _, dup := o.byRef[d.ref]; dup {
		return
	}
	o.order = append(o.order, d)
	o.byRef[d.ref] = d
}

// editChanges is the field diff between two versions of one object. A VM whose
// summarized fields all match still changed (cloud-init, a device detail), so
// it renders as a whole-manifest edit rather than nothing.
func editChanges(prev, doc document) []model.Change {
	if prev.vm != nil && doc.vm != nil {
		if changes := manifest.DiffVMs(*prev.vm, *doc.vm); len(changes) > 0 {
			return changes
		}
	}
	return []model.Change{{Field: kindRow(doc.ref.Kind).EditLabel, Action: "change", To: doc.ref.Name}}
}

// createChanges summarizes a new object: a VM by its sizing and devices, any
// other kind by its identity. A committed VM was created, never adopted, so
// the VM row keeps the wizard's label rather than the table's adoption one.
func createChanges(doc document) []model.Change {
	nsName := qualified(doc.ref.Namespace, doc.ref.Name)
	if doc.ref.Kind != model.KindVM.Kind {
		return []model.Change{{Field: kindRow(doc.ref.Kind).CreateLabel, Action: "add", To: nsName}}
	}
	out := []model.Change{{Field: "Create VM", Action: "add", To: nsName}}
	vm := doc.vm
	if vm == nil {
		return out
	}
	add := func(field, to string) {
		if to != "" {
			out = append(out, model.Change{Field: field, Action: "add", To: to})
		}
	}
	add("Instance type", vm.Instancetype)
	add("Preference", vm.Preference)
	if vm.CPUCores > 0 {
		add("CPU", fmt.Sprintf("%d vCPU", vm.CPUCores))
	}
	add("Memory", vm.Memory)
	for _, d := range vm.Disks {
		if d.Size == "" {
			add("Disk", d.Name)
			continue
		}
		add("Disk", manifest.DiskLabel(d.Name, d.Size, d.StorageClass))
	}
	for _, n := range vm.Networks {
		add("Network", n.Name)
	}
	add("Power", string(vm.Power))
	return out
}

// qualified is ns/name, or the bare name for a cluster-scoped object under
// either spelling of its scope.
func qualified(namespace, name string) string {
	if model.ObjectNamespace(namespace) == "" {
		return name
	}
	return namespace + "/" + name
}

// kindRow is a declared kind's table row, so a commit reviews with the rows the
// proposal showed. Its Name is DraftItem.Resource: "" for a VM, the draft's
// default. A kind dotvirt does not manage reads as a row of its own name, so
// the row still says what it is.
func kindRow(kind string) model.Resource {
	r, _, ok := model.LookupKind(kind)
	switch {
	case !ok:
		return model.Resource{Name: kind, CreateLabel: "Create " + kind, EditLabel: "Edit " + kind}
	case draft.Resource(r.Name) == draft.ResourceVM:
		r.Name = ""
	}
	return r
}
