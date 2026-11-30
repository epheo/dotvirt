package changeset

import (
	"bytes"
	"cmp"
	"slices"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/epheo/dotvirt/internal/git"
	"github.com/epheo/dotvirt/internal/model"
	"github.com/epheo/dotvirt/internal/netgen"
	"github.com/epheo/dotvirt/internal/project"
)

// Grant is one RoleBinding the platform repo declares in a namespace: the
// role it binds, and to whom.
type Grant struct {
	Namespace string
	Name      string
	Role      string
	Subjects  []netgen.Subject
}

// Grants are the RoleBindings commitProj, the platform repo, declares on its
// base branch in each of namespaces, by namespace then name: the admin grant,
// the persona grants and the ones following it alike. Read from git alone,
// and parsed once per head.
func (c *Coordinator) Grants(commitProj project.ProjectInfo, namespaces []string) ([]Grant, error) {
	read, err := c.read(commitProj)
	if err != nil {
		return nil, err
	}
	all, err := git.Memoized(read, "grants", c.baseBranch, func() (map[string][]Grant, error) {
		idx, err := indexDeclared(read, c.baseBranch)
		if err != nil {
			return nil, err
		}
		files := map[string]bool{}
		for ref, path := range idx.Files {
			if ref.Kind == model.KindRB.Kind && ref.Namespace != "" {
				files[path] = true
			}
		}
		out := map[string][]Grant{}
		for path := range files {
			content, err := read.FileOnBranch(c.baseBranch, path)
			if err != nil {
				return nil, err
			}
			for _, g := range declaredGrants(content) {
				// The file the index keeps for a binding two files declare.
				if idx.Files[model.ObjectRef{Kind: model.KindRB.Kind, Namespace: g.Namespace, Name: g.Name}] == path {
					out[g.Namespace] = append(out[g.Namespace], g)
				}
			}
		}
		for _, gs := range out {
			slices.SortFunc(gs, func(a, b Grant) int { return cmp.Compare(a.Name, b.Name) })
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	var out []Grant
	for _, ns := range namespaces {
		out = append(out, all[ns]...)
	}
	return out, nil
}

// declaredGrants are the namespaced RoleBindings content declares, up to a
// document that does not parse.
func declaredGrants(content []byte) []Grant {
	var out []Grant
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(content), 4096)
	for {
		var rb struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			RoleRef struct {
				Name string `json:"name"`
			} `json:"roleRef"`
			Subjects []netgen.Subject `json:"subjects"`
		}
		if err := dec.Decode(&rb); err != nil {
			return out
		}
		if rb.Kind == model.KindRB.Kind && rb.Metadata.Namespace != "" {
			out = append(out, Grant{Namespace: rb.Metadata.Namespace, Name: rb.Metadata.Name, Role: rb.RoleRef.Name, Subjects: rb.Subjects})
		}
	}
}
