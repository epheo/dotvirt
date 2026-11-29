package changeset

import (
	"fmt"

	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/internal/vmtemplate"
)

// Read-only git views served over the API. They live here, not in the transport
// layer, so branch names and source-file matching stay behind the coordinator.

// Manifest returns a VM's declaration as committed on the base branch and its
// file's repo path (the download filename): dotvirt's VM-export path. A
// reader of the whole repo (whole) gets the file; anyone else the VM's own
// document of it, since the file may declare objects they may not read.
func (r *Reader) Manifest(proj project.ProjectInfo, namespace, name string, whole bool) (path string, content []byte, err error) {
	read, err := r.read(proj)
	if err != nil {
		return "", nil, err
	}
	vm, found, err := findVM(read, r.baseBranch, namespace, name)
	if err != nil {
		return "", nil, err
	}
	if !found {
		return "", nil, fmt.Errorf("%w: VM %s/%s is not in git", model.ErrNotFound, namespace, name)
	}
	content, err = read.FileOnBranch(r.baseBranch, vm.SourceFile)
	if err != nil {
		return "", nil, err
	}
	if whole {
		return vm.SourceFile, content, nil
	}
	doc, ok := ownDeclaration(vm.SourceFile, content, []model.Kind{model.KindVM}, namespace, name)
	if !ok {
		return "", nil, readApart(vm.SourceFile, namespace, name)
	}
	return vm.SourceFile, []byte(doc.raw), nil
}

// Templates lists proj's library as committed on the base branch. An unreadable
// repo degrades to an empty library - the caller's other libraries still list.
func (r *Reader) Templates(proj project.ProjectInfo) []model.Template {
	read, err := r.read(proj)
	if err != nil {
		return nil
	}
	files, err := read.TemplatesOnBranch(r.baseBranch)
	if err != nil {
		return nil
	}
	out := make([]model.Template, 0, len(files))
	for _, f := range files {
		t := vmtemplate.Parse(f.Path, f.Content, proj.Name)
		t.BaseBlob = git.BlobID(f.Content)
		out = append(out, t)
	}
	return out
}
