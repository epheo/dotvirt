import { describe, expect, it } from 'vitest';
import type { People, Person } from './api';
import {
	choose,
	clusterChoices,
	memberCount,
	personFacts,
	projectChoices,
	searchedKinds,
	typedChoices,
	typedKinds,
} from './people';

const designers: Person = { kind: 'Group', name: 'designers', roles: ['edit'], members: 4 };
const alice: Person = { kind: 'User', name: 'alice', fullName: 'Alice Martin', roles: ['admin'] };
const bob: Person = { kind: 'User', name: 'bob' };
const project = [designers, alice, bob];
const people = (users: boolean, groups: boolean): People => ({ project, users, groups });

describe('projectChoices', () => {
	it('offers whom the project grants of the kinds taken, not chosen yet', () => {
		expect(projectChoices(project, ['Group', 'User'], [], '')).toEqual(project);
		expect(projectChoices(project, ['User'], [], '')).toEqual([alice, bob]);
		expect(
			projectChoices(project, ['Group', 'User'], [{ kind: 'User', name: 'alice' }], ''),
		).toEqual([designers, bob]);
	});

	it('narrows by name or full name, in any case', () => {
		expect(projectChoices(project, ['Group', 'User'], [], 'DES')).toEqual([designers]);
		expect(projectChoices(project, ['User'], [], 'martin')).toEqual([alice]);
		expect(projectChoices(project, ['User'], [], ' bo ')).toEqual([bob]);
	});

	it('tells a user from a group of the same name', () => {
		const sameName: Person = { kind: 'User', name: 'designers' };
		expect(
			projectChoices(
				[designers, sameName],
				['Group', 'User'],
				[{ kind: 'Group', name: 'designers' }],
				'',
			),
		).toEqual([sameName]);
	});
});

describe('clusterChoices', () => {
	it('leaves out who is chosen or already listed from the project', () => {
		const carol: Person = { kind: 'User', name: 'carol' };
		expect(clusterChoices([alice, bob, carol], [{ kind: 'User', name: 'bob' }], [alice])).toEqual([
			carol,
		]);
	});
});

describe('searched and typed kinds', () => {
	it('searches the kinds the cluster serves and the caller may list', () => {
		expect(searchedKinds(['Group', 'User'], people(true, false))).toEqual(['User']);
		expect(typedKinds(['Group', 'User'], people(true, false), false)).toEqual(['Group']);
		expect(typedKinds(['User'], people(true, true), false)).toEqual([]);
	});

	it('types every kind where nothing searches, and none while reading', () => {
		expect(typedKinds(['Group', 'User'], people(false, false), false)).toEqual(['Group', 'User']);
		expect(typedKinds(['Group', 'User'], null, false)).toEqual([]);
		expect(searchedKinds(['Group', 'User'], null)).toEqual([]);
	});

	it('types every kind once the read failed', () => {
		expect(typedKinds(['Group', 'User'], null, true)).toEqual(['Group', 'User']);
	});
});

describe('typedChoices', () => {
	it('offers the typed name as each typed kind, unless chosen', () => {
		expect(typedChoices(' qa ', ['Group', 'User'], [{ kind: 'User', name: 'qa' }])).toEqual([
			{ kind: 'Group', name: 'qa' },
		]);
		expect(typedChoices('  ', ['Group'], [])).toEqual([]);
	});
});

describe('choose', () => {
	it('adds once to many, and replaces the one', () => {
		const chosen = [{ kind: 'Group', name: 'designers' }];
		expect(choose(chosen, alice, true)).toEqual([...chosen, { kind: 'User', name: 'alice' }]);
		expect(choose(chosen, designers, true)).toEqual(chosen);
		expect(choose([{ kind: 'User', name: 'bob' }], alice, false)).toEqual([
			{ kind: 'User', name: 'alice' },
		]);
	});
});

describe('personFacts', () => {
	it("says a user's full name, a group's members and the widest role", () => {
		expect(personFacts(alice)).toEqual(['Alice Martin', 'admin']);
		expect(personFacts(designers)).toEqual(['4 members', 'edit']);
		expect(personFacts(bob)).toEqual([]);
		expect(memberCount({ members: 1 })).toBe('1 member');
		expect(memberCount({ members: 0 })).toBe('0 members');
		expect(memberCount({})).toBe('');
	});
});
