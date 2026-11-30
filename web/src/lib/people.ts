// The people picker's choices: whom the project grants, the cluster's users
// and groups a search found, and a typed name for a kind no search finds.
// A choice is a User or a Group by name, as a pool's subjects and a
// desktop's owner are.
import type { DesktopSubject, People, Person } from '#lib/api.js';

export type PersonKind = 'User' | 'Group';

export const personKey = (p: { kind: string; name: string }) => `${p.kind}/${p.name}`;

const holds = (p: Person, q: string) =>
	p.name.toLowerCase().includes(q) || !!p.fullName?.toLowerCase().includes(q);

// Whom the project grants of kinds, not chosen yet, matching q by name or
// full name.
export function projectChoices(
	project: readonly Person[],
	kinds: readonly PersonKind[],
	chosen: readonly DesktopSubject[],
	q: string,
): Person[] {
	const taken = new Set(chosen.map(personKey));
	const needle = q.trim().toLowerCase();
	return project.filter(
		(p) =>
			kinds.includes(p.kind as PersonKind) &&
			!taken.has(personKey(p)) &&
			(!needle || holds(p, needle)),
	);
}

// What a cluster search found, less who is chosen or already listed above.
export function clusterChoices(
	found: readonly Person[],
	chosen: readonly DesktopSubject[],
	listed: readonly Person[],
): Person[] {
	const taken = new Set([...chosen, ...listed].map(personKey));
	return found.filter((p) => !taken.has(personKey(p)));
}

// The kinds a search finds: those the cluster serves and the caller may list.
export function searchedKinds(kinds: readonly PersonKind[], people: People | null): PersonKind[] {
	if (!people) return [];
	return kinds.filter((k) => (k === 'User' ? people.users : people.groups));
}

// The kinds typed by name instead, which nothing checks: all of them when
// whom the project grants could not be read, none while it is read.
export function typedKinds(
	kinds: readonly PersonKind[],
	people: People | null,
	failed: boolean,
): PersonKind[] {
	if (failed) return [...kinds];
	if (!people) return [];
	const searched = searchedKinds(kinds, people);
	return kinds.filter((k) => !searched.includes(k));
}

// The typed name q as a choice of each typed kind, unless chosen already.
export function typedChoices(
	q: string,
	typed: readonly PersonKind[],
	chosen: readonly DesktopSubject[],
): DesktopSubject[] {
	const name = q.trim();
	if (!name) return [];
	const taken = new Set(chosen.map(personKey));
	return typed.map((kind) => ({ kind, name })).filter((s) => !taken.has(personKey(s)));
}

// chosen with p added: a picker of one replaces its choice.
export function choose(
	chosen: readonly DesktopSubject[],
	p: { kind: string; name: string },
	multiple: boolean,
): DesktopSubject[] {
	const s = { kind: p.kind, name: p.name };
	if (!multiple) return [s];
	return chosen.some((c) => personKey(c) === personKey(s)) ? [...chosen] : [...chosen, s];
}

// A group's member count, where it was read.
export const memberCount = (p: Pick<Person, 'members'>): string =>
	p.members === undefined ? '' : p.members === 1 ? '1 member' : `${p.members} members`;

// What a choice says beside its name: a user's full name, a group's members,
// and the widest role the project grants it.
export function personFacts(p: Partial<Person>): string[] {
	return [p.kind === 'User' ? p.fullName : '', memberCount(p), p.roles?.[0]].filter(
		(s): s is string => !!s,
	);
}
