import { describe, expect, it } from 'vitest';
import type { Desktop, DesktopClaim, DesktopPod, DesktopPool, DesktopSize, Desktops } from './api';
import {
	activity,
	attention,
	desktopSize,
	glance,
	healthLines,
	homesSoon,
	idleStop,
	poolRules,
	queueOf,
	served,
	sessionsNow,
	sizeLine,
	sizeUnset,
	streamLines,
	unlinked,
	updatesWaiting,
	within,
} from './desktopdash';
import { rights } from './desktops';

const NOW = Date.parse('2026-11-30T12:00:00Z');
const ago = (min: number) => new Date(NOW - min * 60_000).toISOString();
const ahead = (days: number) => new Date(NOW + days * 86_400_000).toISOString();

const desktop = (name: string, over: Partial<Desktop> = {}): Desktop => ({
	namespace: 'web-prod',
	name,
	uid: `uid-${name}`,
	running: true,
	phase: 'Ready',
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
	name: 'design',
	class: 'office',
	seats: 2,
	keepWarm: 0,
	assignment: 'Personal',
	counts: { held: 2, inSession: 1, ready: 2, stopped: 0, warm: 0, free: 0, waiting: 2 },
	conditions: [{ type: 'Ready', status: 'True' }],
	desktops: [],
	...over,
});
const pull = (over: Partial<Desktops> = {}): Desktops => ({
	synced: true,
	classes: [],
	pools: [],
	desktops: [],
	claims: [],
	inGit: [],
	unlisted: [],
	...over,
});
const everything = (d: Desktops) => rights(d, new Set(['web-prod']));

describe('glance', () => {
	it('counts sessions from the desktops listed, else from the pools there', () => {
		const p = pool({
			desktops: [
				desktop('design-1', { session: 'busy', gpu: { 'nvidia.com/gpu': 1 } }),
				desktop('design-2', { session: 'free', lastActive: ago(45) }),
			],
		});
		const d = pull({
			pools: [p],
			desktops: [desktop('solo', { phase: 'Stopped', gpu: { 'nvidia.com/gpu': 2 } })],
		});
		const g = glance(d, everything(d), NOW);
		expect(g).toMatchObject({
			inSession: 1,
			running: 2,
			idleLong: 1,
			held: 2,
			seats: 2,
			waiting: 2,
			gpu: 1,
		});
		expect(g.full).toEqual(['design']);

		const hidden = pull({
			pools: [pool({ counts: { ...p.counts, inSession: 3 } })],
			unlisted: [
				{ namespace: 'web-prod', resource: 'vdiinstances' },
				{ namespace: 'web-prod', resource: 'vdiclaims' },
			],
		});
		const h = glance(hidden, everything(hidden), NOW);
		expect(h.inSession).toBe(3);
		// A kind the caller may not list counts nothing, not 0.
		expect(h.running).toBeNull();
		expect(h.gpu).toBeNull();
	});
});

describe('attention', () => {
	it('names a full pool with who waits, a failed desktop, a sync given up, homes and the portal', () => {
		const p = pool({ sourceFile: 'p.yaml', syncError: 'quota exceeded' });
		const d = pull({
			classes: [{ name: 'office', image: 'img', pod: {} }],
			pools: [p],
			desktops: [
				desktop('qa', {
					class: 'office',
					phase: 'Failed',
					conditions: [
						{
							type: 'PodReady',
							status: 'False',
							reason: 'ImageNeedsUnmet',
							message: 'unmet-needs: nestedSandboxes',
						},
					],
				}),
			],
			claims: [
				claim('carol', { pool: 'design', phase: 'Waiting', position: 2, created: ago(3) }),
				claim('bob', { pool: 'design', phase: 'Waiting', position: 1, created: ago(12) }),
				claim('erin', { pool: 'design', phase: 'Bound', desktop: 'design-1', releaseAt: ahead(2) }),
			],
		});
		const items = attention(d, NOW, ['batch-prod']);
		expect(items.map((i) => i.group)).toEqual(['failed', 'sync', 'full', 'homes', 'portal']);
		expect(items[0].act).toEqual({ kind: 'class', name: 'office' });
		expect(items[1].act).toEqual({
			kind: 'resync',
			ref: { resource: 'desktoppool', namespace: 'web-prod', name: 'design' },
		});
		expect(items[2].detail).toBe(
			'bob waits 12 min, carol waits 3 min. All 2 seats are held; 1 without a session.',
		);
		expect(items[2].act).toMatchObject({ kind: 'seats', add: 2 });
		expect(items[3].title).toBe('1 home is deleted in the next 7 days.');
		expect(items[4].act).toEqual({ kind: 'serve', namespace: 'batch-prod' });
	});

	it('leaves out a closed pool and one whose class is missing', () => {
		const d = pull({ pools: [pool({ closed: true })] });
		expect(attention(d, NOW).filter((i) => i.group === 'full')).toEqual([]);
	});
});

describe('the queue and the homes', () => {
	it('orders waiting claims by position, then age', () => {
		const p = pool();
		const q = queueOf(p, [
			claim('c', { pool: 'design', phase: 'Waiting', created: ago(1) }),
			claim('b', { pool: 'design', phase: 'Waiting', position: 2 }),
			claim('a', { pool: 'design', phase: 'Waiting', position: 1 }),
			claim('x', { pool: 'other', phase: 'Waiting', position: 1 }),
		]);
		expect(q.map((c) => c.name)).toEqual(['a', 'b', 'c']);
	});

	it('keeps the homes deleted within 7 days, soonest first', () => {
		const soon = homesSoon(
			[
				claim('late', { releaseAt: ahead(9) }),
				claim('b', { releaseAt: ahead(4) }),
				claim('a', { releaseAt: ahead(1) }),
				claim('never'),
			],
			NOW,
		);
		expect(soon.map((c) => c.name)).toEqual(['a', 'b']);
		expect(within(ahead(2), NOW)).toBe('in 2 days');
		expect(within(ago(1), NOW)).toBe('now');
	});
});

describe('sessions and the portal', () => {
	it('lists the sessions longest first, then the idle', () => {
		const d = pull({
			desktops: [
				desktop('new', { session: 'busy', sessionSince: ago(10), owner: 'epheo' }),
				desktop('old', { session: 'busy', sessionSince: ago(120), owner: 'alice' }),
				desktop('idle', { session: 'free', lastActive: ago(52), owner: 'gina' }),
				desktop('warm', { session: 'free' }),
				desktop('off', { phase: 'Stopped', owner: 'dan' }),
			],
		});
		expect(sessionsNow(d).map((s) => s.row.desktop.name)).toEqual(['old', 'new', 'idle']);
		expect(activity(d.desktops[2], NOW)).toBe('idle 52 min');
		expect(activity(d.desktops[0], NOW)).toBe('active');
		expect(activity(d.desktops[3], NOW)).toBe('no session yet');
	});

	it('says no session yet of a desktop whose lastActive dates its getting Ready', () => {
		const fresh = desktop('qa-desk2', { session: 'free', lastActive: ago(0), noSessionYet: true });
		expect(activity(fresh, NOW)).toBe('no session yet');
		const d = pull({ desktops: [{ ...fresh, owner: 'erin' }] });
		expect(sessionsNow(d).map((s) => activity(s.row.desktop, NOW))).toEqual(['no session yet']);
		expect(activity({ ...fresh, noSessionYet: false }, NOW)).toBe('idle 0 s');
	});

	it('tells the namespaces the portal links from the desktops alone', () => {
		const d = pull({
			pools: [pool({ namespace: 'batch-prod' })],
			desktops: [desktop('a', { links: ['https://door.example/desktops/web-prod/a'] })],
		});
		expect(served(d)).toEqual({ namespaces: ['web-prod'], hosts: ['door.example'] });
		expect(unlinked(d)).toEqual(['batch-prod']);
	});

	it('finds the updates a session holds back', () => {
		const d = pull({
			desktops: [
				desktop('held', {
					conditions: [{ type: 'UpdatePending', status: 'True', reason: 'SessionBusy' }],
				}),
				desktop('done', { conditions: [{ type: 'UpdatePending', status: 'False' }] }),
			],
		});
		expect(updatesWaiting(d).map((x) => x.name)).toEqual(['held']);
	});
});

describe('words', () => {
	it('says a pool its rules', () => {
		expect(poolRules(pool({ idleTimeout: '30m0s', releaseAfter: '720h0m0s' }))).toEqual([
			'Stopped after 30 min without a session',
			'Home kept 30 d unused',
		]);
		expect(
			poolRules(pool({ assignment: 'Shared', keepWarm: 1 }), {
				name: 'office',
				image: '',
				pod: {},
				idleTimeout: '15m0s',
			}),
		).toEqual(['Given back after 15 min without a session', '1 desktop kept warm']);
	});

	it('takes the idle stop from the desktop, its pool, then its class', () => {
		expect(idleStop(desktop('a', { idleTimeout: '0s' }), pool({ idleTimeout: '1h0m0s' }))).toBe(
			'never',
		);
		expect(idleStop(desktop('a'), pool({ idleTimeout: '1h0m0s' }))).toBe(
			'after 1 h without a session',
		);
		expect(idleStop(desktop('a'))).toBe('never: no rule sets one');
	});

	it('says a size, a stream and a health', () => {
		expect(sizeLine({ cpu: 4, memory: 8 * 2 ** 30, gpu: { 'nvidia.com/gpu': 1 } })).toBe(
			'4 CPU, 8.0 GiB, 1 nvidia.com/gpu',
		);
		expect(
			streamLines({
				encoder: 'libx264',
				gpu: false,
				bitrate: 7_000_000,
				width: 1920,
				height: 1080,
			}),
		).toEqual([
			{ label: 'Display', value: '1920x1080' },
			{ label: 'Encoder', value: 'libx264, on the CPU' },
			{ label: 'Bitrate', value: '7 Mbit/s' },
		]);
		const lines = healthLines(
			desktop('a', {
				session: 'busy',
				links: ['https://door/a'],
				conditions: [
					{ type: 'Ready', status: 'True' },
					{ type: 'UpdatePending', status: 'True', reason: 'SessionBusy' },
				],
			}),
		);
		expect(lines.map((l) => l.text)).toEqual([
			'Ready and streaming.',
			'An update waits for the session to end.',
			'Linked by the portal.',
		]);
	});

	it('says a stopped desktop is stopped, and keeps what would fail its start', () => {
		const noPod = { type: 'PodReady', status: 'False', reason: 'NoPod' };
		const summed = { type: 'Ready', status: 'False', reason: 'Aggregate' };
		const first = (over: Partial<Desktop>) => healthLines(desktop('a', over))[0];
		expect(first({ phase: 'Stopped', conditions: [noPod, summed] })).toEqual({
			tone: 'neutral',
			text: 'Stopped: it runs no pod.',
		});
		expect(first({ phase: 'Failed', conditions: [noPod, summed] }).tone).toBe('danger');
		expect(
			first({
				phase: 'Stopped',
				class: 'gone',
				conditions: [noPod, { ...summed, reason: 'ClassNotFound' }],
			}),
		).toEqual({ tone: 'danger', text: 'Not ready: class gone does not exist.' });
	});

	it("says a desktop's size as its desktop container sets it, never the bridge's", () => {
		const GiB = 2 ** 30;
		const pod = (requests: DesktopSize, limits: DesktopSize): DesktopPod => ({
			restarts: 0,
			requests,
			limits,
		});
		const office = desktop('a', { class: 'office' });
		const cls = { name: 'office', image: 'quay.io/x:1', pod: {} };
		const sized = pod(
			{ cpu: 2, memory: 4 * GiB, gpu: { 'nvidia.com/gpu': 1 } },
			{ memory: 4 * GiB, gpu: { 'nvidia.com/gpu': 1 } },
		);
		expect(desktopSize(office, sized, cls)).toBe(
			'Requests 2 CPU, 4.0 GiB, 1 nvidia.com/gpu; limits 4.0 GiB',
		);
		expect(desktopSize(office, pod({ cpu: 2 }, {}), cls)).toBe('Requests 2 CPU; no limit');
		expect(sizeUnset(office, sized)).toBe('');

		// A class with no resources: its pod holds the bridge's share alone.
		const bare = pod({}, {});
		expect(desktopSize(office, bare, cls)).toBe('Not set by its class');
		expect(sizeUnset(office, bare)).toBe('size not set by its class');
		expect(desktopSize(desktop('b'), bare)).toBe('Not set in its manifest');
		expect(sizeUnset(desktop('b'), bare)).toBe('size not set in its manifest');

		// No pod read: what it, else its class, asks; never a guess.
		expect(sizeUnset(office, undefined)).toBe('');
		expect(desktopSize(office, undefined, { ...cls, size: { cpu: 2, memory: 4 * GiB } })).toBe(
			'2 CPU, 4.0 GiB',
		);
		expect(desktopSize(office, undefined, cls)).toBe('Not set by its class');
		expect(desktopSize(office, undefined, undefined)).toBe("Its class's");
	});
});
