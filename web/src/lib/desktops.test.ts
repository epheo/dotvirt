import { describe, expect, it } from 'vitest';
import type {
	Desktop,
	DesktopClaim,
	DesktopCondition,
	DesktopInGit,
	DesktopPool,
	Desktops,
	Project,
} from './api';
import {
	actingClaim,
	byProject,
	count,
	desktopState,
	desktopsStanding,
	duration,
	failingCondition,
	failure,
	inGitNoun,
	inGitStep,
	idleStopLine,
	joinClaims,
	openLabel,
	person,
	poolState,
	powerOf,
	restartHeld,
	rights,
	seatParts,
	stateLine,
	unlistedLines,
} from './desktops';

const desktop = (name: string, over: Partial<Desktop> = {}): Desktop => ({
	namespace: 'web-prod',
	name,
	uid: `uid-${name}`,
	running: true,
	...over,
});
const claim = (name: string, over: Partial<DesktopClaim> = {}): DesktopClaim => ({
	namespace: 'web-prod',
	name,
	uid: `uid-${name}`,
	user: name,
	running: true,
	...over,
});
const pool = (over: Partial<DesktopPool> = {}): DesktopPool => ({
	namespace: 'web-prod',
	name: 'eng',
	class: 'office',
	seats: 4,
	keepWarm: 1,
	assignment: 'Personal',
	counts: { held: 0, inSession: 0, ready: 0, stopped: 0, warm: 0, free: 0, waiting: 0 },
	desktops: [],
	...over,
});

describe('joinClaims', () => {
	it('pairs a pool desktop with the claim the server named on it', () => {
		const alice = claim('eng-alice', { user: 'alice', pool: 'eng', phase: 'Bound' });
		const rows = joinClaims(
			[desktop('eng-1', { pool: 'eng', claim: 'eng-alice' }), desktop('eng-2', { pool: 'eng' })],
			[alice, claim('eng-bob', { pool: 'eng', phase: 'Waiting' })],
		);
		expect(rows.map((r) => r.claim)).toEqual([alice, undefined]);
		expect(rows.map(person)).toEqual(['alice', '']);
	});
	it('never pairs a claim of the same name in another namespace', () => {
		const [row] = joinClaims(
			[desktop('eng-1', { claim: 'eng-alice' })],
			[claim('eng-alice', { namespace: 'db-prod' })],
		);
		expect(row.claim).toBeUndefined();
	});
	it('names the owner when the claims are not shown', () => {
		const [row] = joinClaims([desktop('carol-dev', { owner: 'carol', claim: 'gone' })], []);
		expect(row.claim).toBeUndefined();
		expect(person(row)).toBe('carol');
	});
});

describe('pools', () => {
	it('reads a count DeskuBe left out as 0', () => {
		const p = pool({ counts: { waiting: 2 } as DesktopPool['counts'] });
		expect(count(p, 'waiting')).toBe(2);
		expect(count(p, 'held')).toBe(0);
	});
	it('names the missing class; closed is no state of Ready', () => {
		const missing = pool({
			class: 'gpu',
			conditions: [{ type: 'Ready', status: 'False', reason: 'ClassNotFound' }],
		});
		expect(poolState(missing)).toMatchObject({ tone: 'danger', missingClass: 'gpu' });
		const closed = pool({
			closed: true,
			conditions: [{ type: 'Ready', status: 'True', reason: 'ClassFound' }],
		});
		expect(poolState(closed)).toEqual({ tone: 'ok', label: 'Ready' });
		expect(poolState(pool()).label).toBe('Not read yet');
	});
	it('splits the seats into parts that never overlap', () => {
		const p = pool({
			seats: 6,
			counts: { held: 4, inSession: 1, ready: 3, stopped: 1, warm: 1, free: 1, waiting: 2 },
		});
		const parts = seatParts(p);
		expect(parts).toEqual({ inSession: 1, idle: 2, stopped: 1, warm: 1, free: 1 });
		expect(Object.values(parts).reduce((n, v) => n + v, 0)).toBe(4 + 1 + 1);
		// Counts read mid-update never make a part negative.
		expect(
			seatParts(pool({ counts: { held: 1, inSession: 1, stopped: 1 } as DesktopPool['counts'] }))
				.idle,
		).toBe(0);
	});
	it('says a duration for people', () => {
		expect(duration('30m0s')).toBe('30 min');
		expect(duration('12h0m0s')).toBe('12 h');
		expect(duration('1h30m0s')).toBe('1 h 30 min');
		expect(duration('720h0m0s')).toBe('30 d');
		expect(duration('0s')).toBe('0 s');
		expect(duration('1.5s')).toBe('1.5s');
	});
});

describe('quota', () => {
	it('says a desktop a quota holds back waits, in DeskuBe words, whatever its phase', () => {
		const held = (reason: string) =>
			desktopState(
				desktop('a', {
					phase: 'Starting',
					conditions: [
						{ type: 'Ready', status: 'False', reason: 'Aggregate' },
						{ type: 'PodReady', status: 'False', reason, message: 'CPU in team-a-dev' },
					],
				}),
			);
		expect(held('QuotaExceeded')).toMatchObject({
			tone: 'warn',
			label: 'Waiting for room',
			message: 'CPU in team-a-dev',
		});
		expect(held('QuotaUnmet')).toMatchObject({ tone: 'warn', label: 'Held by its quota' });
		expect(held('ImagePullBackOff')).toMatchObject({ tone: 'info', label: 'Starting' });
	});
});

describe('restart', () => {
	const noClass = [{ type: 'Ready', status: 'False', reason: 'ClassNotFound' }];
	it('is said beside the phase, never in its place', () => {
		const asked = desktopState(desktop('a', { phase: 'Ready', restarting: true }));
		expect(asked).toMatchObject({ tone: 'ok', label: 'Ready', note: 'restart requested' });
		expect(stateLine(asked)).toBe('Ready (restart requested)');
		expect(stateLine(desktopState(desktop('a', { phase: 'Ready' })))).toBe('Ready');
		// A failure DeskuBe reports, and a missing class, stay the state.
		const failed = desktop('a', {
			phase: 'Failed',
			restarting: true,
			conditions: [{ type: 'PodReady', status: 'False', message: 'image pull failed' }],
		});
		expect(desktopState(failed)).toMatchObject({
			tone: 'danger',
			label: 'Failed',
			message: 'image pull failed',
			note: 'restart requested',
		});
		const missing = desktop('a', { class: 'gpu', restarting: true, conditions: noClass });
		expect(desktopState(missing)).toMatchObject({
			label: 'Class missing',
			note: 'restart requested',
		});
	});
	it("says what the image needs, in any phase, apart from DeskuBe's other failures", () => {
		const needs = {
			type: 'PodReady',
			status: 'False',
			reason: 'ImageNeedsUnmet',
			message: 'the image needs nestedSandboxes',
		};
		for (const phase of ['Ready', 'Failed'])
			expect(desktopState(desktop('a', { phase, conditions: [needs] }))).toEqual({
				tone: 'danger',
				label: phase,
				imageNeeds: 'the image needs nestedSandboxes',
				note: undefined,
			});
		expect(desktopState(desktop('a', { conditions: [{ ...needs, message: '' }] })).imageNeeds).toBe(
			'ImageNeedsUnmet',
		);
	});
	it('is offered on a phase that shows a pod and a class that exists, asked before or not', () => {
		expect(restartHeld({ phase: 'Ready' })).toBe('');
		expect(restartHeld({ phase: 'Starting' })).toBe('');
		expect(restartHeld({ phase: 'Stopped' })).toBe(
			'Only a starting or ready desktop restarts: this one is stopped.',
		);
		for (const phase of ['Stopping', 'Provisioning', 'Failed'])
			expect(restartHeld({ phase })).toBe(
				`Only a starting or ready desktop restarts: this one is ${phase.toLowerCase()}.`,
			);
		expect(restartHeld({})).toBe(
			'Only a starting or ready desktop restarts: DeskuBe has not reported this one yet.',
		);
		expect(restartHeld({ phase: 'Ready', class: 'gpu', conditions: noClass })).toBe(
			'Class gpu does not exist: DeskuBe rolls out no restart until it does.',
		);
	});
});

describe('why a desktop fails', () => {
	// default/de on hetznet, as DeskuBe reported it: its pod crash loops,
	// while UnpairPending and UpdatePending read False because all is well.
	const hetznet: DesktopCondition[] = [
		{ type: 'UnpairPending', status: 'False', reason: 'NoFormerClients' },
		{ type: 'SeccompFiltered', status: 'True', reason: 'RuntimeDefault' },
		{ type: 'UpdatePending', status: 'False', reason: 'UpToDate' },
		{
			type: 'PodReady',
			status: 'False',
			reason: 'CrashLoopBackOff',
			message:
				'back-off 5m0s restarting failed container=desktop pod=de-74d5989bf5-69vfd_default(75429a32-4dd2-49d6-b716-1659023f724b)',
		},
		{ type: 'NetworkReady', status: 'True', reason: 'Address' },
		{ type: 'StreamingReady', status: 'False', reason: 'PodNotReady' },
		{ type: 'Ready', status: 'False', reason: 'Aggregate' },
	];

	it('names the part that fails, never a condition whose False is well', () => {
		const st = desktopState(
			desktop('de', { namespace: 'default', phase: 'Failed', conditions: hetznet }),
		);
		expect(st).toMatchObject({ tone: 'danger', label: 'Failed', message: hetznet[3].message });
		expect(hetznet.filter(failingCondition).map((c) => c.type)).toEqual([
			'PodReady',
			'StreamingReady',
			'Ready',
		]);
	});

	it("takes Ready's own reason, with the message of the part it names", () => {
		const refused = { type: 'PodReady', status: 'False', reason: 'Seccomp', message: 'refused' };
		expect(
			failure([
				{ type: 'NetworkReady', status: 'False', reason: 'Address', message: 'no node' },
				refused,
				{ type: 'Ready', status: 'False', reason: 'Seccomp' },
			]),
		).toBe(refused);
		const home = { type: 'Ready', status: 'False', reason: 'HomeRefused' };
		expect(failure([...hetznet.slice(0, 3), home])).toBe(home);
	});

	it('says nothing where only a condition whose False is well is False', () => {
		const well = hetznet.filter((c) => !READY_TYPES.includes(c.type));
		expect(failure(well)).toBeUndefined();
		expect(desktopState(desktop('de', { phase: 'Failed', conditions: well })).message).toBe(
			undefined,
		);
	});
});

const READY_TYPES = ['PodReady', 'NetworkReady', 'StreamingReady', 'Ready'];

describe('unlisted kinds', () => {
	const unlisted = [
		{ namespace: '', resource: 'vdiclasses' },
		{ namespace: 'batch-prod', resource: 'vdiinstances' },
		{ namespace: 'db-prod', resource: 'vdiclaims' },
		{ namespace: 'db-prod', resource: 'vdiinstances' },
	];
	it('says each kind once, where it is not shown, and who may let the caller read it', () => {
		expect(unlistedLines(unlisted, null)).toEqual([
			'Desktops in batch-prod, db-prod are not shown to you: a project admin can let you read them.',
			'Claims in db-prod are not shown to you: a project admin can let you read them.',
		]);
		expect(unlistedLines(unlisted, new Set(['batch-prod']), true)).toEqual([
			'Desktops here are not shown to you: a project admin can let you read them.',
		]);
	});
	it('lists only what the answer covers and does not name', () => {
		const data = { unlisted } as Desktops;
		const may = rights(data, new Set(['web-prod', 'db-prod', 'batch-prod']));
		expect(may.lists('web-prod', 'vdiinstances')).toBe(true);
		expect(may.lists('db-prod', 'vdiinstances')).toBe(false);
		expect(may.lists('db-prod', 'vdipools')).toBe(true);
		// A namespace the answer does not cover is listed nowhere.
		expect(may.lists('qa', 'vdipools')).toBe(false);
		expect(may.classes).toBe(false);
		expect(may.anywhere('vdiinstances', ['db-prod', 'batch-prod'])).toBe(false);
		expect(may.anywhere('vdiinstances')).toBe(true);
		// None shown is none in the caller's projects only where every one lists it.
		expect(may.everywhere('vdiinstances')).toBe(false);
		expect(may.everywhere('vdipools')).toBe(true);
		expect(rights(data, new Set()).everywhere('vdipools')).toBe(false);
	});
	it('lists no namespace for a kind not listed alone, and counts none it cannot', () => {
		const data: Desktops = {
			synced: true,
			classes: [],
			pools: [pool(), pool({ namespace: 'batch-prod', name: 'render' })],
			desktops: [desktop('ops', { namespace: 'db-prod' })],
			claims: [],
			inGit: [],
			unlisted: [
				{ namespace: 'batch-prod', resource: 'vdiinstances' },
				{ namespace: 'qa', resource: 'vdiclaims' },
				{ namespace: 'qa', resource: 'vdiinstances' },
				{ namespace: 'qa', resource: 'vdipools' },
			],
		};
		const namespaces = ['web-prod', 'db-prod', 'batch-prod', 'qa'];
		const projects: Project[] = [
			{ name: 'team', namespaces: namespaces.map((namespace) => ({ namespace, vms: [] })) },
		];
		const [team] = byProject(data, projects, rights(data, new Set(namespaces)));
		expect(team.namespaces.map((n) => [n.namespace, n.count])).toEqual([
			['web-prod', 0],
			['db-prod', 1],
			['batch-prod', null],
		]);
		expect(team.count).toBe(1);
	});
});

describe('in git, not running', () => {
	const de: DesktopInGit = {
		resource: 'vdiinstances',
		namespace: 'qa',
		name: 'de',
		sourceFile: 'qa/desktops/de.yaml',
		sync: 'OutOfSync',
		health: 'Missing',
		syncError: 'vdiinstances.vdi.desku.be is forbidden',
	};

	it('keeps a namespace that holds only what git declares, and counts none of it', () => {
		const data: Desktops = {
			synced: true,
			classes: [],
			pools: [],
			desktops: [],
			claims: [],
			inGit: [de],
			unlisted: [],
		};
		const projects: Project[] = [{ name: 'team', namespaces: [{ namespace: 'qa', vms: [] }] }];
		const [team] = byProject(data, projects, rights(data, new Set(['qa'])));
		expect(team.namespaces).toEqual([
			expect.objectContaining({ namespace: 'qa', inGit: [de], count: 0 }),
		]);
	});

	it('waits on desktops turned on, then on a resync of what Argo CD gave up on', () => {
		expect(inGitStep({ ...de, syncStalled: true }, true)).toEqual({ step: 'off' });
		expect(inGitStep({ ...de, syncStalled: true }, false)).toEqual({ step: 'resync' });
		expect(inGitStep(de, false)).toEqual({ step: 'failed', error: de.syncError });
		expect(inGitStep({ ...de, sync: undefined, syncError: undefined }, false)).toEqual({
			step: 'pending',
		});
		expect(inGitNoun(de)).toBe('desktop');
		expect(inGitNoun({ resource: 'vdipools' })).toBe('pool');
	});
});

describe('power of a desktop made one by one', () => {
	const carols = claim('carol', { user: 'carol', desktop: 'carol-dev', phase: 'Bound' });
	const carol = (over: Partial<Desktop> = {}) =>
		desktop('carol-dev', {
			owner: 'carol',
			sourceFile: 'web-prod/desktops/carol-dev.yaml',
			...over,
		});

	it("acts on a pool's claim, or on its owner's claim alone", () => {
		const pooled = claim('eng-bob', { user: 'bob', pool: 'eng', phase: 'Bound' });
		expect(actingClaim({ desktop: desktop('eng-1', { pool: 'eng' }), claim: pooled })).toBe(pooled);
		expect(actingClaim({ desktop: carol(), claim: carols })).toBe(carols);
		expect(actingClaim({ desktop: carol({ owner: 'dan' }), claim: carols })).toBeUndefined();
		expect(actingClaim({ desktop: carol(), claim: { ...carols, pool: 'eng' } })).toBeUndefined();
		expect(actingClaim({ desktop: carol({ pooled: true }), claim: carols })).toBeUndefined();
		expect(actingClaim({ desktop: carol() })).toBeUndefined();
	});

	it('reads git, then the claim, then the stop DeskuBe keeps, each with its next step', () => {
		expect(powerOf(carol({ running: false }), carols, true)).toEqual({
			on: false,
			why: 'Off in git.',
			next: 'git',
		});
		// Off in git, a claim stopped too says so: both turn it on.
		expect(powerOf(carol({ running: false }), { ...carols, running: false }, true).why).toBe(
			"Off in git, and stopped on carol's claim.",
		);
		expect(powerOf(carol(), carols, true)).toEqual({
			on: true,
			why: "On in git, and on carol's claim.",
		});
		expect(powerOf(carol(), { ...carols, running: false }, true)).toEqual({
			on: false,
			why: "On in git, and stopped on carol's claim.",
			next: 'claim',
		});
		expect(powerOf(carol(), undefined, true)).toEqual({ on: true, why: 'On in git.' });
		const idle = carol({ idleStopped: '2026-11-28T11:00:00Z' });
		expect(powerOf(idle, undefined, true)).toEqual({
			on: false,
			why: 'On in git, and DeskuBe stopped it with no claim holding it.',
			next: 'owner',
		});
		// Claims not shown: no claim read says nothing of one holding it.
		expect(powerOf(idle, undefined, false).why).toBe('On in git, and DeskuBe stopped it.');
		expect(powerOf({ ...idle, owner: undefined }, undefined, true).next).toBe('cycle');
		expect(powerOf(carol({ sourceFile: undefined, running: false }), undefined, true).why).toBe(
			'Declared off.',
		);
	});
});

// One Open per door serving a desktop: one reads Open, several their hosts.
describe('openLabel', () => {
	it('names the door by its host where several serve it', () => {
		const one = ['https://desktops.example/desktops/web-prod/carol-dev'];
		expect(openLabel(one[0], one)).toBe('Open');
		const two = [...one, 'https://lab.example:8443/desktops/web-prod/carol-dev'];
		expect(two.map((u) => openLabel(u, two))).toEqual([
			'Open on desktops.example',
			'Open on lab.example:8443',
		]);
	});
});

// A desktop DeskuBe stopped while idle says who starts it: its owner, from
// the door, or with none yet, its owner once one opens it.
describe('idleStopLine', () => {
	it('names its owner, or the one it will have', () => {
		expect(idleStopLine('gina')).toBe('Stopped while idle: gina starts it from the portal.');
		expect(idleStopLine()).toBe('Stopped while idle; it starts once its owner opens it.');
	});
});

// Desktops on are read from the desktop grant alone; the portal label only
// says whether the portal serves them yet.
describe('desktopsStanding', () => {
	it('reads on from the grant, and unserved beside it', () => {
		const c = {
			desktopsOn: ['web-prod', 'batch-prod'],
			desktopsUnserved: ['batch-prod', 'db-prod'],
			desktopsUnseen: ['ops-prod'],
		};
		expect(desktopsStanding(c, 'web-prod')).toBe('on');
		expect(desktopsStanding(c, 'batch-prod')).toBe('unserved');
		expect(desktopsStanding(c, 'db-prod')).toBe('off');
		expect(desktopsStanding(c, 'ops-prod')).toBe('unseen');
		expect(desktopsStanding(undefined, 'web-prod')).toBe('off');
	});
});
