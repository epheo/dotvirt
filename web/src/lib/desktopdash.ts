// The Desktops overview's and pages' reading of GET /api/desktops: what needs
// a person, how seats and sessions stand, and each rule in words. Each counts
// only what the caller may list: a kind it may not list says nothing of what
// runs there, so its number is null, never 0.
import type {
	Desktop,
	DesktopClaim,
	DesktopClass,
	DesktopCondition,
	DesktopPod,
	DesktopPool,
	DesktopSize,
	DesktopStream,
	Desktops,
} from '#lib/api.js';
import {
	allDesktops,
	assignment,
	count,
	desktopRef,
	desktopState,
	duration,
	failure,
	joinClaims,
	person,
	poolRef,
	poolState,
	readyOf,
	seatParts,
	why,
	type DesktopRow,
	type Rights,
} from '#lib/desktops.js';
import { bytes, plural } from '#lib/format.js';
import type { ObjectRef } from '#lib/objects.js';
import type { Tone } from '#lib/status.js';

const MINUTE = 60_000;
const DAY = 86_400_000;
// A desktop running this long without a session holds a seat for nothing.
const IDLE_LONG = 30 * MINUTE;
// How far ahead the homes a pool deletes are told.
const HOMES_AHEAD = 7 * DAY;

const at = (iso?: string): number => (iso ? new Date(iso).getTime() : NaN);
const key = (namespace: string, name: string) => `${namespace}/${name}`;

// A desktop whose phase shows its pod holds what its pod requests.
const hasPod = (d: Desktop) => d.phase === 'Ready' || d.phase === 'Starting';

// The GPUs, or shares of one, a desktop's pod requests.
export const gpuOf = (d: Pick<Desktop, 'gpu'>): number =>
	Object.values(d.gpu ?? {}).reduce((n, v) => n + v, 0);

const busy = (d: Desktop) => d.session === 'busy';

// A pool with people waiting and no seat to give: all held, none warm.
export const isFull = (p: DesktopPool): boolean =>
	count(p, 'waiting') > 0 &&
	count(p, 'free') === 0 &&
	count(p, 'warm') === 0 &&
	!p.closed &&
	poolState(p).tone === 'ok';

// The claims waiting for a seat of p, in the order they get one.
export function queueOf(p: DesktopPool, claims: readonly DesktopClaim[]): DesktopClaim[] {
	const place = (c: DesktopClaim) => c.position || Number.MAX_SAFE_INTEGER;
	return claims
		.filter((c) => c.namespace === p.namespace && c.pool === p.name && c.phase === 'Waiting')
		.sort((a, b) => place(a) - place(b) || at(a.created) - at(b.created));
}

export interface Glance {
	// null where the caller lists no desktop, or no pool: a 0 would read as none.
	inSession: number | null;
	running: number | null;
	idleLong: number | null;
	held: number | null;
	seats: number;
	warm: number;
	pools: number;
	waiting: number | null;
	full: string[];
	gpu: number | null;
}

// glance is the overview's first row. A session counts from the desktops
// where the caller lists them, else from the pools' own counts there.
export function glance(d: Desktops, may: Rights, now: number): Glance {
	const desks = allDesktops(d);
	const listsDesktops = may.anywhere('vdiinstances');
	const listsPools = may.anywhere('vdipools');
	const pooled = d.pools
		.filter((p) => !may.lists(p.namespace, 'vdiinstances'))
		.reduce((n, p) => n + count(p, 'inSession'), 0);
	const ready = desks.filter((x) => x.phase === 'Ready');
	return {
		inSession: listsDesktops || listsPools ? desks.filter(busy).length + pooled : null,
		running: listsDesktops ? ready.length : null,
		idleLong: listsDesktops
			? ready.filter((x) => !busy(x) && now - at(x.lastActive) > IDLE_LONG).length
			: null,
		held: listsPools ? d.pools.reduce((n, p) => n + count(p, 'held'), 0) : null,
		seats: d.pools.reduce((n, p) => n + p.seats, 0),
		warm: d.pools.reduce((n, p) => n + count(p, 'warm'), 0),
		pools: d.pools.length,
		waiting: listsPools ? d.pools.reduce((n, p) => n + count(p, 'waiting'), 0) : null,
		full: d.pools.filter(isFull).map((p) => p.name),
		gpu: listsDesktops ? desks.filter(hasPod).reduce((n, x) => n + gpuOf(x), 0) : null,
	};
}

// The one click that addresses an item, through a route the console has.
export type AttentionAct =
	| { kind: 'seats'; pool: DesktopPool; add: number }
	| { kind: 'class'; name: string }
	| { kind: 'classPage'; name: string }
	| { kind: 'resync'; ref: ObjectRef }
	| { kind: 'homes' }
	| { kind: 'serve'; namespace: string }
	| { kind: 'pool'; pool: DesktopPool }
	| { kind: 'desktop'; desktop: Desktop };

export interface Attention {
	key: string;
	group: 'full' | 'failed' | 'sync' | 'homes' | 'portal';
	tone: 'warn' | 'danger';
	title: string;
	detail: string;
	act: AttentionAct;
}

// waits says who waits for p's next seat and for how long, where the caller
// lists the claims.
function waits(p: DesktopPool, claims: readonly DesktopClaim[], now: number): string {
	const q = queueOf(p, claims);
	const shown = q.slice(0, 3).map((c) => `${c.user} waits ${duration(span(now - at(c.created)))}`);
	if (q.length > 3) shown.push(`${q.length - 3} more`);
	return shown.length ? `${shown.join(', ')}. ` : '';
}

// A span in milliseconds as a Go duration, which duration reads.
const span = (ms: number): string => {
	const m = Math.max(0, Math.floor(ms / MINUTE));
	return m >= 60 ? `${Math.floor(m / 60)}h${m % 60}m0s` : `${m}m0s`;
};

// Where a desktop's image needs are set: its class, else its own manifest.
const where = (x: Desktop) => (x.class ? `class ${x.class}` : 'its manifest');

// attention lists what needs a person, most urgent first: a failed desktop,
// a sync Argo CD gave up on, a full pool with people waiting, homes about to
// go, and namespaces the portal does not serve. unserved are those the caller
// is told of.
export function attention(d: Desktops, now: number, unserved: readonly string[] = []): Attention[] {
	const out: Attention[] = [];
	const classes = new Set(d.classes.map((c) => c.name));
	for (const x of allDesktops(d)) {
		const st = desktopState(x);
		if (st.tone !== 'danger') continue;
		const base = {
			key: `failed:${key(x.namespace, x.name)}`,
			group: 'failed',
			tone: 'danger',
		} as const;
		if (st.missingClass)
			out.push({
				...base,
				title: `${x.name}: class ${st.missingClass} does not exist.`,
				detail: 'It does not start until the class exists.',
				act: { kind: 'desktop', desktop: x },
			});
		else if (st.imageNeeds)
			out.push({
				...base,
				title: `${x.name} failed.`,
				detail: x.unmetNeeds?.length
					? `Its image needs ${x.unmetNeeds.join(', ')}, which ${where(x)} does not set.`
					: `Its image needs what ${where(x)} does not set: ${st.imageNeeds}`,
				act:
					x.class && classes.has(x.class)
						? { kind: 'class', name: x.class }
						: { kind: 'desktop', desktop: x },
			});
		else
			out.push({
				...base,
				title: `${x.name} failed.`,
				detail: st.message || 'DeskuBe gives no reason.',
				act: { kind: 'desktop', desktop: x },
			});
	}
	for (const p of d.pools) {
		const st = poolState(p);
		if (st.missingClass)
			out.push({
				key: `failed:pool:${key(p.namespace, p.name)}`,
				group: 'failed',
				tone: 'danger',
				title: `${p.name}: class ${st.missingClass} does not exist.`,
				detail: 'It makes no desktop and its claims wait.',
				act: { kind: 'pool', pool: p },
			});
	}
	// Argo CD resyncs a pool or a desktop from here; a class, from its page.
	const synced = (
		ref: ObjectRef,
		name: string,
		git: { syncError?: string; syncStalled?: boolean },
		act: AttentionAct = { kind: 'resync', ref },
	) => {
		if (!git.syncError && !git.syncStalled) return;
		out.push({
			key: `sync:${ref.resource}:${key(ref.namespace, ref.name)}`,
			group: 'sync',
			tone: 'danger',
			title: `${name}: sync failed.`,
			detail: git.syncError || 'Argo CD gave up on the revision declaring it.',
			act,
		});
	};
	for (const c of d.classes)
		synced({ resource: 'desktopclass', namespace: 'cluster', name: c.name }, `Class ${c.name}`, c, {
			kind: 'classPage',
			name: c.name,
		});
	for (const p of d.pools) synced(poolRef(p), p.name, p);
	for (const x of d.desktops) if (!x.pooled) synced(desktopRef(x), x.name, x);
	for (const r of d.inGit)
		synced(
			{
				resource: r.resource === 'vdipools' ? 'desktoppool' : 'desktop',
				namespace: r.namespace,
				name: r.name,
			},
			r.name,
			r,
		);
	for (const p of d.pools.filter(isFull)) {
		const idle = seatParts(p).idle;
		out.push({
			key: `full:${key(p.namespace, p.name)}`,
			group: 'full',
			tone: 'warn',
			title: `${p.name} is full.`,
			detail: `${waits(p, d.claims, now)}All ${plural(p.seats, 'seat')} are held${idle ? `; ${idle} without a session` : ''}.`,
			act: { kind: 'seats', pool: p, add: count(p, 'waiting') },
		});
	}
	const soon = homesSoon(d.claims, now);
	if (soon.length)
		out.push({
			key: 'homes',
			group: 'homes',
			tone: 'warn',
			title: `${plural(soon.length, 'home is', 'homes are')} deleted in the next 7 days.`,
			detail: "Desktops of personal pools unused past their pool's release after.",
			act: { kind: 'homes' },
		});
	for (const ns of unserved)
		out.push({
			key: `portal:${ns}`,
			group: 'portal',
			tone: 'warn',
			title: `${ns} is not served by the portal.`,
			detail: 'Desktops on there run, but no portal links them.',
			act: { kind: 'serve', namespace: ns },
		});
	return out;
}

// The claims whose pool deletes their desktop and home within HOMES_AHEAD,
// soonest first.
export function homesSoon(claims: readonly DesktopClaim[], now: number): DesktopClaim[] {
	return claims
		.filter((c) => {
			const t = at(c.releaseAt);
			return t - now <= HOMES_AHEAD;
		})
		.sort((a, b) => at(a.releaseAt) - at(b.releaseAt));
}

// In how long, in words: "in 2 days", "in 5 h", "now".
export function within(iso: string | undefined, now: number): string {
	const ms = at(iso) - now;
	if (Number.isNaN(ms)) return '';
	if (ms <= 0) return 'now';
	if (ms >= DAY) return `in ${plural(Math.floor(ms / DAY), 'day')}`;
	if (ms >= 60 * MINUTE) return `in ${Math.floor(ms / (60 * MINUTE))} h`;
	return `in ${Math.max(1, Math.floor(ms / MINUTE))} min`;
}

export interface SessionRow {
	row: DesktopRow;
	who: string;
	busy: boolean;
}

// sessionsNow is every desktop a client streams from, longest first, then
// those running for a person without one, idle longest first.
export function sessionsNow(d: Desktops): SessionRow[] {
	const rows = joinClaims(allDesktops(d), d.claims)
		.map((row) => ({ row, who: person(row), busy: busy(row.desktop) }))
		.filter((s) => s.busy || (s.row.desktop.phase === 'Ready' && s.who));
	const when = (s: SessionRow) =>
		at(s.busy ? s.row.desktop.sessionSince : s.row.desktop.lastActive);
	return rows.sort((a, b) => Number(b.busy) - Number(a.busy) || (when(a) || 0) - (when(b) || 0));
}

// The desktops whose update waits for their session to end.
export const updatesWaiting = (d: Desktops): Desktop[] =>
	allDesktops(d).filter((x) =>
		x.conditions?.some(
			(c) => c.type === 'UpdatePending' && c.status === 'True' && c.reason === 'SessionBusy',
		),
	);

// What the portal serves, as the desktops' own links tell it: the namespaces
// it links a desktop in, and the doors' hosts.
export function served(d: Desktops): { namespaces: string[]; hosts: string[] } {
	const nss = new Set<string>();
	const hosts = new Set<string>();
	for (const x of allDesktops(d))
		for (const l of x.links ?? []) {
			nss.add(x.namespace);
			hosts.add(new URL(l).host);
		}
	return { namespaces: [...nss].sort(), hosts: [...hosts].sort() };
}

// The namespaces holding a pool or a desktop shown, none of which the portal
// links: those whose label state is worth asking.
export function unlinked(d: Desktops): string[] {
	const linked = new Set(served(d).namespaces);
	const held = new Set([...d.pools, ...allDesktops(d)].map((x) => x.namespace));
	return [...held].filter((ns) => !linked.has(ns)).sort();
}

// idle reads a Go duration as a stop rule: "never" for 0s.
const idleRule = (dur: string) =>
	dur === '0s' ? 'never' : `after ${duration(dur)} without a session`;

// A pool's rules in words, as its row and its page say them.
export function poolRules(p: DesktopPool, cls?: DesktopClass): string[] {
	const personal = assignment(p) === 'Personal';
	const idle = p.idleTimeout || cls?.idleTimeout;
	const out: string[] = [];
	if (idle && idle !== '0s') out.push(`${personal ? 'Stopped' : 'Given back'} ${idleRule(idle)}`);
	if (personal)
		out.push(
			p.releaseAfter && p.releaseAfter !== '0s'
				? `Home kept ${duration(p.releaseAfter)} unused`
				: 'Home kept until given back',
		);
	if (p.closed) out.push('Closed to new claims');
	else if (p.keepWarm) out.push(`${plural(p.keepWarm, 'desktop')} kept warm`);
	return out;
}

// When a desktop stops on its own: its own rule, else its pool's, else its
// class's.
export function idleStop(d: Desktop, pool?: DesktopPool, cls?: DesktopClass): string {
	const rule = d.idleTimeout || pool?.idleTimeout || cls?.idleTimeout;
	return rule ? idleRule(rule) : 'never: no rule sets one';
}

// A size in words: "4 CPU, 8.0 GiB, 1 nvidia.com/gpu".
export function sizeLine(s?: DesktopSize): string {
	if (!s) return '';
	const parts = [
		s.cpu ? `${+s.cpu.toFixed(2)} CPU` : '',
		s.memory ? bytes(s.memory) : '',
		...Object.entries(s.gpu ?? {}).map(([n, v]) => `${v} ${n}`),
	];
	return parts.filter(Boolean).join(', ');
}

const unsetBy = (d: Pick<Desktop, 'class'>) => (d.class ? 'by its class' : 'in its manifest');

// A desktop's size in words: its desktop container's requests and limits
// while its pod runs, else what it or its class asks. Never its pod's sum:
// the web bridge beside it asks a share of its own.
export function desktopSize(d: Desktop, pod?: DesktopPod, cls?: DesktopClass): string {
	if (pod) {
		const req = sizeLine(pod.requests);
		// A GPU's limit is its request, said once.
		const lim = sizeLine({ cpu: pod.limits.cpu, memory: pod.limits.memory });
		if (req) return `Requests ${req}; ${lim ? `limits ${lim}` : 'no limit'}`;
		if (lim) return `Limits ${lim}`;
	} else {
		const asked = sizeLine(d.size ?? cls?.size);
		if (asked) return asked;
		if (d.class && !cls) return "Its class's";
	}
	return `Not set ${unsetBy(d)}`;
}

// What a CPU or memory meter says in place of its total when the desktop
// container of pod sets neither; empty when it sets one, or no pod is read.
export function sizeUnset(d: Pick<Desktop, 'class'>, pod?: DesktopPod): string {
	const { requests: r, limits: l } = pod ?? {};
	if (!r || !l || r.cpu || r.memory || l.cpu || l.memory) return '';
	return `size not set ${unsetBy(d)}`;
}

// The stream as people read it.
export function streamLines(s: DesktopStream): { label: string; value: string }[] {
	const out: { label: string; value: string }[] = [];
	if (s.width && s.height)
		out.push({
			label: 'Display',
			value: `${s.width}x${s.height}${s.fps ? ` at ${s.fps} fps, as the client asked` : ''}`,
		});
	if (s.encoder)
		out.push({
			label: 'Encoder',
			value: `${s.encoder}, on the ${s.gpu ? 'GPU' : 'CPU'}`,
		});
	if (s.bitrate)
		out.push({
			label: 'Bitrate',
			value:
				s.bitrate >= 1e6
					? `${+(s.bitrate / 1e6).toFixed(1)} Mbit/s`
					: `${Math.round(s.bitrate / 1e3)} kbit/s`,
		});
	return out;
}

export interface HealthLine {
	tone: Tone;
	text: string;
}

const isTrue = (cs: DesktopCondition[] | undefined, type: string) =>
	cs?.find((c) => c.type === type && c.status === 'True');
const isFalse = (cs: DesktopCondition[] | undefined, type: string) =>
	cs?.find((c) => c.type === type && c.status === 'False');

// A desktop's conditions in plain words, what is wrong first.
export function healthLines(d: Desktop): HealthLine[] {
	const cs = d.conditions;
	const out: HealthLine[] = [];
	const ready = readyOf(cs);
	if (d.unmetNeeds?.length)
		out.push({ tone: 'danger', text: `Its image needs ${d.unmetNeeds.join(', ')} set true.` });
	if (ready?.status === 'True')
		out.push({ tone: 'ok', text: busy(d) ? 'Ready and streaming.' : 'Ready.' });
	else if (ready?.status === 'False') {
		const f = failure(cs) ?? ready;
		// A stopped desktop has no pod because it is stopped.
		if (d.phase === 'Stopped' && f.reason === 'NoPod')
			out.push({ tone: 'neutral', text: 'Stopped: it runs no pod.' });
		else out.push({ tone: 'danger', text: `Not ready: ${why(f, d.class)}.` });
	} else if (ready) out.push({ tone: 'neutral', text: 'DeskuBe cannot tell whether it is ready.' });
	const update = isTrue(cs, 'UpdatePending');
	if (update)
		out.push({
			tone: 'info',
			text: `An update waits${update.reason === 'SessionBusy' ? ' for the session to end' : ''}${update.message ? `: ${update.message}` : '.'}`,
		});
	if (isTrue(cs, 'UnpairPending'))
		out.push({
			tone: 'warn',
			text: 'Removing clients its owner did not pair: it takes no client meanwhile.',
		});
	if (isFalse(cs, 'BridgeClient'))
		out.push({ tone: 'info', text: "The browser bridge's pairing is not recorded yet." });
	if (d.links?.length) out.push({ tone: 'ok', text: 'Linked by the portal.' });
	return out;
}

// How a person's session stands: in one since when, or idle since when.
export function activity(d: Desktop, now: number): string {
	if (busy(d)) return 'active';
	if (d.noSessionYet || !d.lastActive) return 'no session yet';
	return `idle ${duration(span(now - at(d.lastActive)))}`;
}
