package model

// People is GET /api/people?namespace=: who a pool's or a desktop's form
// offers, picked rather than typed.
type People struct {
	// Project are the users and groups the role bindings of the project's
	// namespaces bind, as the cluster holds them, each namespace's told only
	// to a caller who may list its role bindings, as kubectl would show them.
	Project []Person `json:"project"`
	// Unseen are the project's namespaces shown to the caller whose grants
	// it may not list. One hidden from it is never named.
	Unseen []string `json:"unseen,omitempty"`
	// Users and Groups: the cluster serves that kind (OpenShift's
	// user.openshift.io) and the caller may list it, so a search finds it.
	// Elsewhere a name is typed, and nothing checks it.
	Users  bool `json:"users"`
	Groups bool `json:"groups"`
}

// Person is one User or Group.
type Person struct {
	Kind string `json:"kind"` // User | Group
	Name string `json:"name"`
	// FullName is a user's, where the cluster keeps one.
	FullName string `json:"fullName,omitempty"`
	// Roles are those the project grants it, the widest first: a ClusterRole
	// by its name, a namespace's own Role as Role/<name>.
	Roles []string `json:"roles,omitempty"`
	// Members is a group's member count, where the caller may list groups.
	Members *int `json:"members,omitempty"`
}

// PeopleFound is GET /api/people/search?q=&kind=: the users and groups whose
// name holds q, at most PeopleCap of them, More saying others match too.
type PeopleFound struct {
	Found []Person `json:"found"`
	More  bool     `json:"more,omitempty"`
}

// PeopleCap is the most a search answers.
const PeopleCap = 20
