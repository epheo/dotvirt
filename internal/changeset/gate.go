package changeset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/epheo/dotvirt/internal/auth"
	"github.com/epheo/dotvirt/internal/draft"
	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/manifest"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/project"
	"github.com/epheo/dotvirt/pkg/tenancy"
)

// The gate every write to a repo passes, at stage and again at propose: what
// a file will declare is read the way Argo reads it, must be exactly what the
// change claims, and each object it creates, changes or removes must be one
// the caller may create, update or delete themselves. Argo applies a merged
// file with its own rights, so this is where a user's RBAC bounds a change.

// Access is one act a change makes the cluster perform once merged, as an
// access review asks it. Name is set for a create too: the authorizer reads a
// create of an object that already runs as the update Argo makes of it, and
// leaves the name out of the review, as the apiserver's own check of a create
// does. Object, set for a RoleBinding, is the binding as Argo applies it: the
// authorizer has the apiserver weigh it, escalation rule included.
// Subresource is set only for an act the API asks of the apiserver directly
// (a VM restart), never by a change.
type Access struct {
	Verb, Group, Resource, Subresource, Namespace, Name string
	Object                                              string
}

func (a Access) String() string {
	if a.Group == model.KindDV.Group && a.Resource == model.KindDV.Plural && a.Subresource == "source" {
		return "clone a disk from " + a.Namespace + " (create datavolumes/source there)"
	}
	what := a.Resource
	if a.Subresource != "" {
		what += "/" + a.Subresource
	}
	if a.Name != "" {
		what += " " + a.Name
	}
	if a.Namespace == "" {
		return a.Verb + " " + what
	}
	return a.Verb + " " + what + " in " + a.Namespace
}

// Authorizer asks the cluster whether id may perform every access, under id's
// own token: nil when all are allowed, else model.ErrForbidden naming one that
// is not, or the review's own failure. The API implements it over its cached
// access reviews.
type Authorizer interface {
	Authorize(id auth.Identity, need []Access) error
	// ClusterScoped reports whether the cluster serves group/kind without a
	// namespace, for a kind the table does not know; reading nothing new.
	ClusterScoped(group, kind string) bool
	// ProjectNamespace reports whether namespace belongs to a project,
	// from the API's snapshot; reading nothing new. known is false until the
	// snapshot has listed the project namespaces: before that every namespace
	// would read as no project's.
	ProjectNamespace(namespace string) (project, known bool)
	// Tellable is those of refs id may be told of by name: what its RBAC
	// would show it in Kubernetes. A failed review tells none.
	Tellable(id auth.Identity, refs []model.ObjectRef) []model.ObjectRef
	// ReadsRepo reports whether id reads all of proj's repo, as the read
	// routes weigh it; anyone else reads an object's own document of a
	// file. A failed review reads as no.
	ReadsRepo(id auth.Identity, proj project.ProjectInfo) bool
	// AccountMay reports whether ServiceAccount namespace/name may make a,
	// as Kubernetes answers it by whatever grants it.
	AccountMay(namespace, name string, a Access) (bool, error)
}

// readsRepo is the authorizer's ReadsRepo, no without one.
func (c *Coordinator) readsRepo(id auth.Identity, proj project.ProjectInfo) bool {
	return c.authz != nil && c.authz.ReadsRepo(id, proj)
}

// UseAuthorizer attaches the caller's RBAC to every stage, propose, restore
// and revert. Set after construction: the API server implementing it is built
// over the coordinator. Until it is set every write is refused.
func (c *Coordinator) UseAuthorizer(a Authorizer) { c.authz = a }

// WithTenantKinds sets what a tenant repo may declare on this install, as the
// operator put it on the tenant AppProjects. Set once, before serving; the
// zero Policy keeps the listed kinds.
func (c *Coordinator) WithTenantKinds(p tenancy.Policy) *Coordinator {
	c.tenantKinds = p
	return c
}

// kindRule is the install's tenant kind rule, with the authorizer's view of
// what the cluster serves without a namespace.
func (c *Coordinator) kindRule() KindRule {
	rule := KindRule{Policy: c.tenantKinds}
	if c.authz != nil {
		rule.ClusterScoped = c.authz.ClusterScoped
		rule.ProjectNamespace = c.authz.ProjectNamespace
	}
	return rule
}

func (c *Coordinator) authorize(id auth.Identity, need []Access) error {
	if c.authz == nil {
		return fmt.Errorf("%w: no authorizer is configured, so no change can be made", model.ErrUnavailable)
	}
	if len(need) == 0 {
		return nil
	}
	return c.authz.Authorize(id, need)
}

// gate refuses entries whose files say more than the entries claim, or would
// make the cluster do what id may not; proj's base branch is what they land
// on. It pins each entry writing or removing a file to the version of that
// file it weighed (draft.Entry.BaseBlob) and answers *git.BaseMovedError for
// one pinned to another: its accesses would be read off the wrong version.
// A pool or a desktop goes only where desktops are on.
func (c *Coordinator) gate(id auth.Identity, proj project.ProjectInfo, entries []draft.Entry) error {
	need, desks, err := c.weigh(proj, entries)
	if err != nil {
		return err
	}
	if err := c.authorize(id, need); err != nil {
		return err
	}
	return c.desktopsAreOn(proj, desks, need)
}

// needs is every access committing entries to proj's base branch makes the
// cluster perform once merged.
func (c *Coordinator) needs(proj project.ProjectInfo, entries []draft.Entry) ([]Access, error) {
	need, _, err := c.weigh(proj, entries)
	return need, err
}

// weigh is needs, and the namespaces entries write a pool or a desktop in.
func (c *Coordinator) weigh(proj project.ProjectInfo, entries []draft.Entry) (need []Access, desks []string, err error) {
	if len(entries) == 0 {
		return nil, nil, nil
	}
	read, err := c.read(proj)
	if err != nil {
		return nil, nil, err
	}
	idx, err := indexDeclared(read, c.baseBranch)
	if err != nil {
		return nil, nil, err
	}
	for i := range entries {
		a, err := c.entryAccess(read, idx, proj, &entries[i], &desks)
		if err != nil {
			return nil, nil, err
		}
		need = append(need, a...)
	}
	return need, desks, nil
}

// write is how an entry changes its file: the one reading the gate weighs
// and propose commits (toChangesetItems).
type write int

const (
	noWrite    write = iota
	wholeFile        // Manifest replaces the file
	fieldWrite       // Edit is applied to the VM in the file
	removal          // the file goes
)

func writeOf(e draft.Entry) write {
	switch {
	case e.Kind == draft.KindDelete:
		return removal
	case e.Manifest != "" && (e.Kind == draft.KindCreate || e.Kind == draft.KindEdit):
		return wholeFile
	case e.Kind == draft.KindEdit && e.Edit != nil:
		return fieldWrite
	}
	return noWrite
}

// entryAccess is what committing e does to the cluster, adding to desks each
// namespace it writes a pool or a desktop in.
func (c *Coordinator) entryAccess(read *git.Repo, idx declaredIndex, proj project.ProjectInfo, e *draft.Entry, desks *[]string) ([]Access, error) {
	if e.Manifest != "" && e.Edit != nil {
		return nil, fmt.Errorf("%w: %s carries both a manifest and a settings edit; unstage it and make the change again", model.ErrInvalid, objectLabel(*e))
	}
	switch writeOf(*e) {
	case wholeFile:
		before, err := c.based(read, e)
		if err != nil {
			return nil, err
		}
		return fileAccess(c.kindRule(), proj, idx, fileChange{path: e.SourceFile, before: before, after: []byte(e.Manifest), declared: c.declaredBody(read, idx), live: c.desktops, desks: desks}, expected(*e))
	case removal:
		before, err := c.based(read, e)
		if err != nil || before == nil {
			return nil, err
		}
		return fileAccess(c.kindRule(), proj, idx, fileChange{path: e.SourceFile, before: before, remove: true}, nil)
	case fieldWrite:
		ref, ok := declaredRef(idx, draft.ResourceVM, e.Namespace, e.Name)
		if !ok {
			return []Access{access(verbUpdate, model.KindVM, model.ObjectRef{Namespace: e.Namespace, Name: e.Name})}, nil
		}
		content, err := read.FileOnBranch(c.baseBranch, idx.Files[ref])
		if err != nil {
			return nil, err
		}
		return fieldEditAccess(idx.Files[ref], content, e.Namespace, e.Name)
	}
	return nil, nil
}

// declaredBody is what base declares of an object, read from whatever file
// declares it; nil when none does, or it no longer reads.
func (c *Coordinator) declaredBody(read *git.Repo, idx declaredIndex) func(model.ObjectRef) map[string]any {
	return func(ref model.ObjectRef) map[string]any {
		path, ok := idx.Files[ref]
		if !ok {
			return nil
		}
		content, err := read.FileOnBranch(c.baseBranch, path)
		if err != nil {
			return nil
		}
		objs, err := argoObjects(path, content)
		if err != nil {
			return nil
		}
		for _, o := range objs {
			if o.ref == ref {
				return o.body
			}
		}
		return nil
	}
}

// based is what base holds at e's file (nil when absent), the version its
// accesses are read off: e is pinned to it when unpinned, and refused when
// pinned to another. A removal whose file is gone already is satisfied, as
// the commit's own pin check reads it.
func (c *Coordinator) based(read *git.Repo, e *draft.Entry) ([]byte, error) {
	content, ok, err := read.LookupOnBranch(c.baseBranch, e.SourceFile)
	if err != nil {
		return nil, err
	}
	pin := pinOf(content, ok)
	switch {
	case e.BaseBlob == "":
		e.BaseBlob = pin
	case e.BaseBlob != pin && (ok || e.Kind != draft.KindDelete):
		return nil, &movedPin{BaseMovedError: git.BaseMovedError{Path: e.SourceFile}, base: c.baseBranch}
	}
	if !ok {
		return nil, nil
	}
	return content, nil
}

// requirePinned refuses an entry writing or removing a file without a pin:
// one staged before entries were pinned, which the gate would weigh against
// one version and the commit apply to whatever base holds then.
func requirePinned(entries []draft.Entry) error {
	for _, e := range entries {
		if w := writeOf(e); (w == wholeFile || w == removal) && e.BaseBlob == "" {
			return fmt.Errorf("%w: %s was staged without the version it was made from; unstage it and stage it again", model.ErrConflict, objectLabel(e))
		}
	}
	return nil
}

// movedPin is an entry pinned to a version of its file base has moved past:
// a conflict to the stager, and to propose the *git.BaseMovedError the commit
// would meet.
type movedPin struct {
	git.BaseMovedError
	base string
}

func (m *movedPin) Error() string {
	return fmt.Sprintf("%v: %s changed on %s after this change was made from it; make the change again on the current version", model.ErrConflict, m.Path, m.base)
}

func (m *movedPin) Unwrap() []error { return []error{model.ErrConflict, &m.BaseMovedError} }

// fieldEditAccess is a settings edit's access, read off the VM as content
// declares it: its update, or its delete and create when Argo replaces it,
// disks from its templates included. What the edit writes is checked where it
// is applied: staging's dry run and the commit (keepsDeclared).
func fieldEditAccess(path string, content []byte, namespace, name string) ([]Access, error) {
	objs, err := standing(path, content)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		if o.kind == model.KindVM && o.ref.Namespace == namespace && o.ref.Name == name {
			return objectAccess(o, true)
		}
	}
	return nil, fmt.Errorf("%w: %s no longer declares %s/%s; try again", model.ErrConflict, path, namespace, name)
}

// keepsDeclared refuses a settings edit's result unless, read as Argo reads
// it, it declares what the file declared and passes the placement guard.
// manifest.ApplyEdit already holds the edit to the VM's own fields in its own
// decoding; this is Argo's, so a value breaking into another document adds no
// object no gate weighed.
func keepsDeclared(rule KindRule, proj project.ProjectInfo, path string, content, out []byte) error {
	before, err := standing(path, content)
	if err != nil {
		return err
	}
	after, err := argoObjects(path, out)
	if err == nil && len(after) == len(before) {
		for i, o := range after {
			if o.ref != before[i].ref {
				err = errors.New("declares other objects")
			}
		}
	}
	if err != nil || len(after) != len(before) {
		return fmt.Errorf("%w: the settings edit would change what %s declares", model.ErrInvalid, path)
	}
	if err := requirePlacement(rule, proj, path, out); err != nil {
		return &WholeFileError{Path: path, Err: err}
	}
	return nil
}

// standing is content, the file at path as base holds it, read as Argo reads
// it.
func standing(path string, content []byte) ([]object, error) {
	objs, err := argoObjects(path, content)
	if err != nil {
		return nil, &WholeFileError{Path: path, Err: fmt.Errorf("%w: %s as it stands %v; change it in git", model.ErrConflict, path, err)}
	}
	return objs, nil
}

// WholeFileError is a refusal read off the whole of the file at Path, which
// may declare objects beside the one asked about (a settings edit is made in
// such a file): Err may quote any document of it or name any object it
// declares, so a caller who may not read all of the file hears Withheld.
type WholeFileError struct {
	Path string
	Err  error
}

func (e *WholeFileError) Error() string { return e.Err.Error() }

func (e *WholeFileError) Unwrap() error { return e.Err }

// Withheld is e without its cause, of the same kind.
func (e *WholeFileError) Withheld() error {
	kind := model.ErrConflict
	if errors.Is(e.Err, model.ErrInvalid) {
		kind = model.ErrInvalid
	}
	return fmt.Errorf("%w: the console cannot act on %s as it stands; someone who can read the whole repo can see why and change it in git", kind, e.Path)
}

const (
	verbCreate = "create"
	verbUse    = "use"
	verbUpdate = "update"
	verbDelete = "delete"
)

// fileChange is one file write: what base holds at path (nil when absent) and
// what the write leaves there.
type fileChange struct {
	path          string
	before, after []byte
	remove        bool
	// declared is what base declares of an object in another file, nil when
	// none does: a desktop's owner holds wherever git keeps it.
	declared func(model.ObjectRef) map[string]any
	// live is DeskuBe's pools and desktops as they run, nil for unknown.
	live DesktopsLive
	// desks, when set, collects each namespace the write puts a pool or a
	// desktop in, which desktopsAreOn weighs.
	desks *[]string
}

// fileAccess validates what ch leaves at its path and derives the accesses it
// makes. An object the branch does not declare is created; one it declares,
// in this file or another, is updated when this file changes it; one only
// this file declared, and no longer does, is deleted. An object Argo replaces
// rather than patches (see replaced) is deleted and created. want, when set,
// is the identity the write claims; a revert claims none and may restore any
// managed object.
func fileAccess(rule KindRule, proj project.ProjectInfo, idx declaredIndex, ch fileChange, want func(after []object) error) ([]Access, error) {
	if git.ArgoSourceOverride(ch.path) {
		// Removing one gives the repo's layout back its say; it declares no
		// object, so the removal makes no access of its own.
		if ch.remove {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %s is a file Argo CD reads as the Application's source settings, not a manifest: it would change which files sync, and how; the console never writes one", model.ErrInvalid, ch.path)
	}
	var before, after []object
	if ch.before != nil {
		var err error
		if before, err = standing(ch.path, ch.before); err != nil {
			return nil, err
		}
	}
	if !ch.remove {
		var err error
		if after, err = argoObjects(ch.path, ch.after); err != nil {
			return nil, fmt.Errorf("%w: %s %v", model.ErrInvalid, ch.path, err)
		}
	}
	if git.InTemplatesDir(ch.path) {
		return libraryAccess(proj, ch, before, after, want)
	}
	if !ch.remove {
		if err := requirePlacement(rule, proj, ch.path, ch.after); err != nil {
			return nil, err
		}
	}
	if want != nil {
		if err := want(after); err != nil {
			return nil, err
		}
	}
	was := make(map[model.ObjectRef]object, len(before))
	for _, o := range before {
		was[o.ref] = o
	}
	declared := make(map[model.ObjectRef]bool, len(after))
	var need []Access
	for _, o := range after {
		if declared[o.ref] {
			return nil, fmt.Errorf("%w: %s declares %s %s twice", model.ErrInvalid, ch.path, o.ref.Kind, o.ref.Name)
		}
		declared[o.ref] = true
		prev, inFile := was[o.ref]
		_, onBranch := idx.Files[o.ref]
		if inFile && reflect.DeepEqual(prev.body, o.body) {
			continue
		}
		if err := ownNetworks(rule, o); err != nil {
			return nil, err
		}
		desk := o.kind == model.KindVdiInstance || o.kind == model.KindVdiPool
		if desk && ch.desks != nil && !slices.Contains(*ch.desks, o.ref.Namespace) {
			*ch.desks = append(*ch.desks, o.ref.Namespace)
		}
		held := prev.body
		if !inFile && onBranch && desk && ch.declared != nil {
			held = ch.declared(o.ref)
		}
		if err := desktopFields(o, held); err != nil {
			return nil, err
		}
		a, err := objectAccess(o, inFile || onBranch)
		if err != nil {
			return nil, err
		}
		need = append(need, a...)
		need = append(need, desktopGrants(o, held, ch.live)...)
		if desk {
			classes, err := classNeeds(o, held, ch.live)
			if err != nil {
				return nil, err
			}
			need = append(need, classes...)
		}
		var had []string
		if inFile {
			had = cloneSources(prev)
		}
		for _, ns := range cloneSources(o) {
			if !slices.Contains(had, ns) {
				need = append(need, Access{Verb: verbCreate, Group: model.KindDV.Group, Resource: model.KindDV.Plural, Subresource: "source", Namespace: ns})
			}
		}
	}
	for _, o := range before {
		if declared[o.ref] {
			continue
		}
		if p, ok := idx.Files[o.ref]; ok && p != ch.path {
			continue
		}
		need = append(need, access(verbDelete, o.kind, o.ref))
	}
	return need, nil
}

// objectAccess is what Argo applying o does: a create, or an update when the
// object is declared already, or a delete and a create when Argo replaces it.
// A RoleBinding carries itself, for the apiserver to weigh the escalation
// rule bindings face.
func objectAccess(o object, declared bool) ([]Access, error) {
	verb := verbCreate
	if declared {
		verb = verbUpdate
	}
	var need []Access
	if replaced(o) {
		verb = verbCreate
		need = append(need, access(verbDelete, o.kind, o.ref))
	}
	a := access(verb, o.kind, o.ref)
	if verb == verbCreate || o.kind == model.KindRB {
		raw, err := json.Marshal(o.body)
		if err != nil {
			return nil, err
		}
		a.Object = string(raw)
	}
	return append(need, a), nil
}

// ownNetworks refuses a VM whose NIC names a network in another project's
// namespace, or the same project's other one: Multus isolation (OpenShift,
// MicroShift) refuses it when the VM starts, and where isolation is off it
// would attach the VM across the boundary. A non-project namespace (a shared
// one such as openshift-cnv) is Multus's to allow.
func ownNetworks(rule KindRule, o object) error {
	if o.kind != model.KindVM || rule.ProjectNamespace == nil {
		return nil
	}
	spec, _ := o.body["spec"].(map[string]any)
	tmpl, _ := spec["template"].(map[string]any)
	tspec, _ := tmpl["spec"].(map[string]any)
	nets, _ := tspec["networks"].([]any)
	for _, e := range nets {
		n, _ := e.(map[string]any)
		m, _ := n["multus"].(map[string]any)
		ref, _ := m["networkName"].(string)
		ns, name, ok := strings.Cut(ref, "/")
		if !ok || ns == o.ref.Namespace {
			continue
		}
		project, known := rule.ProjectNamespace(ns)
		if !known {
			return fmt.Errorf("%w: the cluster's project namespaces are still loading, so %s's network %s in %s cannot be checked yet; try again in a moment",
				model.ErrUnavailable, o.ref.Name, name, ns)
		}
		if project {
			return fmt.Errorf("%w: %s attaches to network %s of namespace %s, which a VM in %s cannot join; use %s's network %s, or one in a shared namespace",
				model.ErrConflict, o.ref.Name, name, ns, o.ref.Namespace, o.ref.Namespace, name)
		}
	}
	return nil
}

// cloneSources are the other namespaces o's DataVolumes clone from: a VM's
// dataVolumeTemplates and a DataVolume's own spec, each from a PVC, a
// snapshot or a DataSource (asked where the DataSource lives). CDI lets a
// clone read another namespace's data only for who may create
// datavolumes/source there; without sync impersonation Argo's controller
// would clone for anyone this gate let through.
func cloneSources(o object) []string {
	spec, _ := o.body["spec"].(map[string]any)
	var dvs []map[string]any
	switch o.kind {
	case model.KindVM:
		tmpls, _ := spec["dataVolumeTemplates"].([]any)
		for _, t := range tmpls {
			tm, _ := t.(map[string]any)
			if s, ok := tm["spec"].(map[string]any); ok {
				dvs = append(dvs, s)
			}
		}
	case model.KindDV:
		dvs = append(dvs, spec)
	}
	var out []string
	add := func(m map[string]any) {
		if ns, _ := m["namespace"].(string); ns != "" && ns != o.ref.Namespace && !slices.Contains(out, ns) {
			out = append(out, ns)
		}
	}
	for _, dv := range dvs {
		source, _ := dv["source"].(map[string]any)
		for _, k := range []string{"pvc", "snapshot"} {
			if m, ok := source[k].(map[string]any); ok {
				add(m)
			}
		}
		if ref, ok := dv["sourceRef"].(map[string]any); ok {
			add(ref)
		}
	}
	return out
}

// replaced reports whether Argo deletes and re-creates o instead of patching
// it: a sync option forcing a replace, or a hook, which a sync creates anew
// and deletes by its policy.
func replaced(o object) bool {
	meta, _ := o.body["metadata"].(map[string]any)
	annotations, _ := meta["annotations"].(map[string]any)
	for k, v := range annotations {
		value, _ := v.(string)
		switch {
		case k == "argocd.argoproj.io/sync-options" && (strings.Contains(value, "Replace=true") || strings.Contains(value, "Force=true")):
			return true
		case strings.HasPrefix(k, "argocd.argoproj.io/hook"), strings.HasPrefix(k, "helm.sh/hook"):
			return true
		}
	}
	return false
}

// libraryAccess gates a write under templates/: blueprints Argo never
// applies, so they carry no namespace and touch no object. The shared library
// is the platform repo's, written with the right to create templates
// cluster-wide, as its routes ask; a project's library is gated by the
// project's authoring right at its routes and again at the propose and revert
// routes, which the API weighs as the library routes do.
func libraryAccess(proj project.ProjectInfo, ch fileChange, before, after []object, want func(after []object) error) ([]Access, error) {
	for _, o := range slices.Concat(before, after) {
		if o.kind != model.KindTemplate {
			return nil, fmt.Errorf("%w: %s holds a %s; the template library holds only %s", model.ErrInvalid, ch.path, o.ref.Kind, model.KindTemplate.Kind)
		}
	}
	if want != nil {
		if err := want(after); err != nil {
			return nil, err
		}
	}
	if proj.Name != project.PlatformName {
		return nil, nil
	}
	return []Access{{Verb: verbCreate, Group: model.KindTemplate.Group, Resource: model.KindTemplate.Plural}}, nil
}

// access is verb on the object ref names.
func access(verb string, k model.Kind, ref model.ObjectRef) Access {
	a := Access{Verb: verb, Group: k.Group, Resource: k.Plural, Namespace: ref.Namespace, Name: ref.Name}
	if k.ClusterScoped {
		a.Namespace = ""
	}
	return a
}

// expected is the identity e's manifest claims: one object of e's resource
// under e's name. A namespace may carry its primary network, and each DRS
// file is one object of the DRS set.
func expected(e draft.Entry) func(after []object) error {
	res := e.Resource
	if res == "" {
		res = draft.ResourceVM
	}
	return func(after []object) error {
		refuse := fmt.Errorf("%w: the manifest must declare %s and nothing else", model.ErrInvalid, objectLabel(e))
		switch res {
		case draft.ResourceNamespace:
			return namespaceFile(after, e.Name, refuse)
		case draft.ResourceDRS:
			if len(after) != 1 || !slices.Contains(append(res.Kinds(), model.KindNS.Kind), after[0].ref.Kind) {
				return refuse
			}
			return nil
		}
		kinds := res.Kinds()
		if res == draft.ResourceVM {
			kinds = append(kinds, model.KindDV.Kind)
		}
		ns := model.ObjectNamespace(e.Namespace)
		// A library template's namespace is not where it lands: it is never applied.
		if len(after) != 1 || !slices.Contains(kinds, after[0].ref.Kind) || after[0].ref.Name != e.Name ||
			res != draft.ResourceTemplate && after[0].ref.Namespace != ns {
			return refuse
		}
		return nil
	}
}

// namespaceFile is a namespace's own file: the Namespace, and at most its
// primary network inside it.
func namespaceFile(after []object, name string, refuse error) error {
	namespaces, networks := 0, 0
	for _, o := range after {
		switch {
		case o.ref.Kind == model.KindNS.Kind && o.ref.Name == name:
			namespaces++
		case o.ref.Kind == model.KindUDN.Kind && o.ref.Namespace == name:
			networks++
		default:
			return refuse
		}
	}
	if namespaces != 1 || networks > 1 {
		return refuse
	}
	return nil
}

// object is one document of a manifest as Argo applies it. written is its
// identity as the document spells it; ref places a namespaced one that omits
// its namespace in its file's directory, as the declared index reads it.
type object struct {
	written model.ObjectRef
	ref     model.ObjectRef
	kind    model.Kind
	body    map[string]any
}

// argoObjects decodes content the way Argo's directory source does
// (gitops-engine's SplitYAML: apimachinery's YAML-or-JSON stream, each
// document converted to JSON) and refuses what Argo would apply differently
// from what dotvirt reads: a List, or any document with a top-level items
// list, which Argo unpacks into objects of their own; a file dotvirt's own
// parser splits or names otherwise; and a kind outside the managed table,
// for which no access review could be asked.
func argoObjects(path string, content []byte) ([]object, error) {
	var objs []object
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(content), 4096)
	for {
		var ext runtime.RawExtension
		err := dec.Decode(&ext)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("does not parse: %v", err)
		}
		raw := bytes.TrimSpace(ext.Raw)
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, fmt.Errorf("holds a document that is not an object")
		}
		o, err := objectOf(path, body)
		if err != nil {
			return nil, err
		}
		objs = append(objs, o)
	}
	heads, docs := manifest.Headers(content)
	if docs != len(objs) || len(heads) != len(objs) {
		return nil, fmt.Errorf("splits into documents differently for Argo and for the console")
	}
	for i, h := range heads {
		if h != objs[i].written {
			return nil, fmt.Errorf("names %s %s differently for Argo and for the console", h.Kind, h.Name)
		}
	}
	return objs, nil
}

// argoDeclares is each body Argo reads in content as kind namespace/name:
// decoded as argoObjects decodes, documents of any kind, a document's items
// unpacked one level as Argo unpacks them. A body counts by its identity
// alone, whatever else it holds: an item's own items are applied, not
// unpacked. A document without a namespace counts wherever its namespace
// falls: Argo places it in the Application's destination, which the file
// does not say.
func argoDeclares(content []byte, kind model.Kind, namespace, name string) ([]map[string]any, error) {
	var out []map[string]any
	match := func(body map[string]any) {
		apiVersion, _ := body["apiVersion"].(string)
		group, _, ok := strings.Cut(apiVersion, "/")
		if !ok {
			group = ""
		}
		meta, _ := body["metadata"].(map[string]any)
		n, _ := meta["name"].(string)
		ns, _ := meta["namespace"].(string)
		if group == kind.Group && body["kind"] == kind.Kind && n == name && (kind.ClusterScoped || ns == "" || ns == namespace) {
			out = append(out, body)
		}
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(content), 4096)
	for {
		var ext runtime.RawExtension
		err := dec.Decode(&ext)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("does not parse: %v", err)
		}
		raw := bytes.TrimSpace(ext.Raw)
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, fmt.Errorf("holds a document that is not an object")
		}
		match(body)
		items, _ := body["items"].([]any)
		for _, it := range items {
			if item, ok := it.(map[string]any); ok {
				match(item)
			}
		}
	}
}

// objectOf is one decoded document as an object of a managed kind.
func objectOf(path string, body map[string]any) (object, error) {
	if _, ok := body["items"]; ok {
		return object{}, fmt.Errorf("holds a document with a top-level items list, which Argo unpacks into objects of their own; declare each as its own document")
	}
	if key := foldedTwice(body); key != "" {
		return object{}, fmt.Errorf("holds a mapping with two keys spelled %q in different cases, which decoders read differently", key)
	}
	apiVersion, _ := body["apiVersion"].(string)
	kind, _ := body["kind"].(string)
	meta, _ := body["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	namespace, _ := meta["namespace"].(string)
	if strings.HasSuffix(kind, "List") {
		return object{}, fmt.Errorf("holds a %s, which Argo unpacks into objects of their own; declare each as its own document", kind)
	}
	if apiVersion == "" || kind == "" || name == "" {
		return object{}, fmt.Errorf("holds a document without apiVersion, kind or metadata.name")
	}
	if !apiVersionForm.MatchString(apiVersion) {
		return object{}, fmt.Errorf("declares %s %s under apiVersion %q, which is no group/version", kind, name, apiVersion)
	}
	group, _, ok := strings.Cut(apiVersion, "/")
	if !ok {
		group = ""
	}
	k, ok := managedKind(group, kind)
	if !ok {
		return object{}, fmt.Errorf("declares %s %s (%s), which the console does not manage", kind, name, apiVersion)
	}
	o := object{written: model.ObjectRef{Kind: kind, Namespace: namespace, Name: name}, kind: k, body: body}
	if annotations, _ := meta["annotations"].(map[string]any); annotations != nil {
		if options, _ := annotations["argocd.argoproj.io/sync-options"].(string); strings.Contains(options, "Validate=false") {
			return object{}, fmt.Errorf("has %s %s skip the apiserver's validation (Validate=false)", kind, name)
		}
	}
	o.ref = o.written
	switch {
	case k.ClusterScoped:
		o.ref.Namespace = ""
	case namespace == "":
		o.ref.Namespace = defaultNamespace(path)
	}
	return o, nil
}

// foldedTwice is a key of a mapping anywhere in v that the mapping holds
// twice under case folding, "" when none: Go's JSON decoding matches fields
// case-insensitively, the apiserver's does not, so the two would read
// different values.
func foldedTwice(v any) string {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k, child := range t {
			if slices.ContainsFunc(keys, func(seen string) bool { return strings.EqualFold(seen, k) }) {
				return k
			}
			keys = append(keys, k)
			if key := foldedTwice(child); key != "" {
				return key
			}
		}
	case []any:
		for _, child := range t {
			if key := foldedTwice(child); key != "" {
				return key
			}
		}
	}
	return ""
}

// apiVersionForm is an apiVersion as Kubernetes spells one: an optional DNS
// subdomain group, then a version (v1, v1beta1). It goes into a dry run's
// URL, so nothing else may.
var apiVersionForm = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?v[0-9]+((alpha|beta)[0-9]+)?$`)

// managedKind is the managed kind group serves under that name.
func managedKind(group, kind string) (model.Kind, bool) {
	if _, k, ok := model.LookupKind(kind); ok && k.Group == group {
		return k, true
	}
	if kind == model.KindDV.Kind && group == model.KindDV.Group {
		return model.KindDV, true
	}
	return model.Kind{}, false
}
