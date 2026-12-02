// The Desktops section's read model over GET /api/desktops: desktops joined to
// the claims holding them, what the caller may list, the tree's grouping, and
// how a pool or desktop stands.
import type {
	Desktop,
	DesktopClaim,
	DesktopClass,
	DesktopCondition,
	DesktopInGit,
	DesktopKind,
	DesktopPool,
	DesktopPoolCounts,
	Desktops,
	Project,
	ProjectCaps,
} from '#lib/api.js';
import type { Tone } from '#lib/status.js';

const key = (namespace: string, name: string) => `${namespace}/${name}`;

// A desktop with the claim holding it, when the caller may list claims.
export interface DesktopRow {
	desktop: Desktop;
	claim?: DesktopClaim;
}

// joinClaims pairs each desktop with the claim the server named on it: only a
// Bound claim names its desktop, so a claim still waiting holds none.
export function joinClaims(desktops: readonly Desktop[], claims: readonly DesktopClaim[]) {
	const byName = new Map(claims.map((c) => [key(c.namespace, c.name), c]));
	return desktops.map((d): DesktopRow => ({
		desktop: d,
		claim: d.claim ? byName.get(key(d.namespace, d.claim)) : undefined,
	}));
}

// Who has the desktop: its claim's person, else its declared owner.
export const person = (r: DesktopRow): string => r.claim?.user || r.desktop.owner || '';

// The claim an act on the desktop addresses: one of its pool, or on a desktop
// made one by one its owner's, the one claim DeskuBe binds there. A desktop
// its pool let go of has none.
export function actingClaim(r: DesktopRow): DesktopClaim | undefined {
	const { desktop: d, claim: c } = r;
	if (!c || d.pool) return c;
	return !d.pooled && !c.pool && !!d.owner && c.user === d.owner ? c : undefined;
}

// How a desktop made one by one stands in power, as DeskuBe weighs it: what
// git declares, then its owner's claim on top, then, with no claim holding
// it, DeskuBe's own stop. next is what turns a stopped one on: git, the
// claim, its owner claiming it, or with no owner git turning it off and on.
// claims: whether the caller lists the claims there; where it does not, no
// claim read says nothing.
export interface Power {
	on: boolean;
	why: string;
	next?: 'git' | 'claim' | 'owner' | 'cycle';
}

export function powerOf(d: Desktop, claim: DesktopClaim | undefined, claims: boolean): Power {
	const declared = (on: boolean) =>
		d.sourceFile ? `${on ? 'On' : 'Off'} in git` : `Declared ${on ? 'on' : 'off'}`;
	if (!d.running) {
		const also = claim && !claim.running ? `, and stopped on ${claim.user}'s claim` : '';
		return { on: false, why: `${declared(false)}${also}.`, next: 'git' };
	}
	if (claim)
		return claim.running
			? { on: true, why: `${declared(true)}, and on ${claim.user}'s claim.` }
			: {
					on: false,
					why: `${declared(true)}, and stopped on ${claim.user}'s claim.`,
					next: 'claim',
				};
	if (!d.idleStopped) return { on: true, why: `${declared(true)}.` };
	const held = claims ? ' with no claim holding it' : '';
	return {
		on: false,
		why: `${declared(true)}, and DeskuBe stopped it${held}.`,
		next: d.owner ? 'owner' : 'cycle',
	};
}

// Every desktop the caller may see: the pools' and the others.
export const allDesktops = (d: Desktops): Desktop[] =>
	[...d.pools.flatMap((p) => p.desktops), ...d.desktops].sort(
		(a, b) => a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name),
	);

// What the caller may list. In each namespace it covers, the answer names
// every kind the caller may not list there, and the classes at "".
export interface Rights {
	lists(namespace: string, resource: string): boolean;
	// Whether some namespace among namespaces (all those covered by default)
	// lists resource.
	anywhere(resource: string, namespaces?: Iterable<string>): boolean;
	// Whether every namespace covered lists resource: only then does none
	// shown mean none in the caller's projects.
	everywhere(resource: string): boolean;
	classes: boolean;
}

export function rights(d: Desktops, covered: ReadonlySet<string>): Rights {
	const not = new Set(d.unlisted.map((u) => key(u.namespace, u.resource)));
	const lists = (ns: string, r: string) => covered.has(ns) && !not.has(key(ns, r));
	return {
		lists,
		anywhere: (r, nss = covered) => [...nss].some((ns) => lists(ns, r)),
		everywhere: (r) => covered.size > 0 && [...covered].every((ns) => lists(ns, r)),
		classes: !not.has(key('', 'vdiclasses')),
	};
}

// DeskuBe leaves a count of 0 out of a pool's status.
export const count = (p: DesktopPool, k: keyof DesktopPoolCounts): number => p.counts?.[k] ?? 0;

// An unset assignment is DeskuBe's default.
export const assignment = (p: DesktopPool): string => p.assignment || 'Personal';

// The pool's seats in parts that never overlap: Held counts the stopped and
// those in session, Ready the warm. They add up to held + warm + free.
export function seatParts(p: DesktopPool) {
	const held = count(p, 'held');
	const inSession = count(p, 'inSession');
	const stopped = count(p, 'stopped');
	return {
		inSession,
		idle: Math.max(0, held - inSession - stopped),
		stopped,
		warm: count(p, 'warm'),
		free: count(p, 'free'),
	};
}

// A Go duration for people: 30m0s reads 30 min, 720h0m0s 30 d. One it cannot
// read stays as written.
export function duration(d: string): string {
	const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/.exec(d);
	if (!m || !d) return d;
	const [h, min, s] = m.slice(1).map((v) => Number(v ?? 0));
	if (h >= 24 && h % 24 === 0 && !min && !s) return `${h / 24} d`;
	const parts = [h && `${h} h`, min && `${min} min`, s && `${s} s`].filter(Boolean);
	return parts.length ? parts.join(' ') : '0 s';
}

export interface State {
	tone: Tone;
	label: string;
	// The class it names, which does not exist.
	missingClass?: string;
	// What DeskuBe said of one not ready for another reason.
	message?: string;
	// What DeskuBe says its image needs that its class, or its own manifest
	// without a class, does not set.
	imageNeeds?: string;
	// Said beside the label: a restart asked for and not rolled out yet.
	note?: string;
}

// DeskuBe's reason on PodReady when the image needs a class field left unset,
// its message naming the fields.
const IMAGE_NEEDS_UNMET = 'ImageNeedsUnmet';

// DeskuBe's reasons, on Ready and PodReady, and on a claim waiting for its
// desktop, when a ResourceQuota holds it back: no room left, or a resource
// the quota asks that its pod leaves unset. DeskuBe tries again by itself.
export const QUOTA_EXCEEDED = 'QuotaExceeded';
const QUOTA_UNMET = 'QuotaUnmet';

export const readyOf = (conditions?: DesktopCondition[]) =>
	conditions?.find((c) => c.type === 'Ready');

// The parts DeskuBe's Ready aggregates, whose False is a failure, in the
// order one causes the next: no pod, no address, no stream. UnpairPending and
// UpdatePending read False when all is well, and SeccompFiltered says how the
// desktop runs: none of them is why it fails.
const READY_PARTS = ['PodReady', 'NetworkReady', 'StreamingReady'];
// Ready's reason when it only sums up its parts.
const AGGREGATE = ['Aggregate', 'Unknown'];

// failingCondition reports whether c says the desktop fails: Ready, or a part
// of it, False.
export const failingCondition = (c: DesktopCondition): boolean =>
	c.status === 'False' && (c.type === 'Ready' || READY_PARTS.includes(c.type));

// failure is the condition that says why a desktop fails: the part Ready
// names by its own reason, with that part's message, or Ready itself; where
// Ready only sums its parts up, the first part that is False.
export function failure(conditions?: DesktopCondition[]): DesktopCondition | undefined {
	const parts = READY_PARTS.flatMap(
		(t) => conditions?.filter((c) => c.type === t && c.status === 'False') ?? [],
	);
	const ready = readyOf(conditions);
	if (ready?.status === 'False' && ready.reason && !AGGREGATE.includes(ready.reason))
		return parts.find((c) => c.reason === ready.reason) ?? ready;
	return parts[0];
}

// Why a condition is False, in words.
export const why = (c: DesktopCondition, cls?: string): string =>
	c.reason === 'ClassNotFound' && cls ? `class ${cls} does not exist` : c.message || c.reason || '';

// poolState reads the pool's Ready condition: its class is the only thing
// DeskuBe waits on today. Closed is a choice, said apart.
export function poolState(p: DesktopPool): State {
	const ready = readyOf(p.conditions);
	if (ready?.status === 'False' && ready.reason === 'ClassNotFound')
		return { tone: 'danger', label: 'Class missing', missingClass: p.class };
	if (ready?.status === 'False') return { tone: 'warn', label: 'Not ready', message: why(ready) };
	if (ready?.status !== 'True') return { tone: 'neutral', label: 'Not read yet' };
	return { tone: 'ok', label: 'Ready' };
}

// desktopState is the desktop's phase, unless its class is missing: then a
// stopped one does not start, and a running one keeps its pod until stopped.
// A restart asked for is said beside it, never in its place: a DeskuBe that
// rolls none out, or a pass that ends before the pod, would hide the phase
// for good.
export function desktopState(d: Desktop): State {
	const note = d.restarting ? 'restart requested' : undefined;
	const ready = readyOf(d.conditions);
	if (ready?.status === 'False' && ready.reason === 'ClassNotFound')
		return { tone: 'danger', label: 'Class missing', missingClass: d.class, note };
	// Its pod starts and its stream stays black, whatever the phase says.
	const needs = d.conditions?.find(
		(c) => c.type === 'PodReady' && c.status === 'False' && c.reason === IMAGE_NEEDS_UNMET,
	);
	if (needs) return { tone: 'danger', label: d.phase || 'Not ready', imageNeeds: why(needs), note };
	const quota = d.conditions?.find(
		(c) =>
			c.status === 'False' &&
			(c.type === 'Ready' || c.type === 'PodReady') &&
			(c.reason === QUOTA_EXCEEDED || c.reason === QUOTA_UNMET),
	);
	if (quota)
		return {
			tone: 'warn',
			label: quota.reason === QUOTA_EXCEEDED ? 'Waiting for room' : 'Held by its quota',
			message: why(quota),
			note,
		};
	const failing = d.phase === 'Failed' ? failure(d.conditions) : undefined;
	return {
		tone: desktopTone(d.phase),
		label: d.phase || 'Not read yet',
		message: failing && why(failing),
		note,
	};
}

// The state in one line, its note beside its label.
export const stateLine = (s: Pick<State, 'label' | 'note'>): string =>
	s.note ? `${s.label} (${s.note})` : s.label;

function desktopTone(phase?: string): Tone {
	if (phase === 'Ready') return 'ok';
	if (phase === 'Failed') return 'danger';
	if (!phase || phase === 'Stopped') return 'neutral';
	return 'info'; // Provisioning, Starting, Stopping
}

// restartHeld is why the desktop is not restarted, '' when it may be. Without
// its class DeskuBe rolls out no restart: one asked would wait for the class
// and end whatever session runs when it comes. Only a phase that shows its pod
// has a session a restart ends, and a restart never starts a stopped desktop.
// A restart already asked for holds nothing: DeskuBe rolls out the latest
// request, once.
export function restartHeld(d: Pick<Desktop, 'phase' | 'class' | 'conditions'>): string {
	const ready = readyOf(d.conditions);
	if (ready?.status === 'False' && ready.reason === 'ClassNotFound')
		return `Class ${d.class} does not exist: DeskuBe rolls out no restart until it does.`;
	if (d.phase === 'Ready' || d.phase === 'Starting') return '';
	const now = d.phase
		? `this one is ${d.phase.toLowerCase()}`
		: 'DeskuBe has not reported this one yet';
	return `Only a starting or ready desktop restarts: ${now}.`;
}

// Why a desktop git has on is off, DeskuBe's idle stop holding it with no
// claim, and who starts it: only its owner's claim does, which the door makes
// when they start it there.
export const idleStopLine = (owner?: string): string =>
	owner
		? `Stopped while idle: ${owner} starts it from the portal.`
		: 'Stopped while idle; it starts once its owner opens it.';

// One Open per door serving a desktop, usually one; several are told apart
// by their host.
export const openLabel = (url: string, links: readonly string[]): string =>
	links.length > 1 ? `Open on ${new URL(url).host}` : 'Open';

export const sessionLabel = (s?: string): string =>
	s === 'busy' ? 'In session' : s === 'free' ? 'No session' : '-';

// Each namespaced kind, and who may let the caller read it: DeskuBe's viewer
// roles join view, which a project admin grants.
const KINDS: Record<string, { name: string; who: string }> = {
	vdipools: { name: 'Pools', who: 'a project admin' },
	vdiinstances: { name: 'Desktops', who: 'a project admin' },
	vdiclaims: { name: 'Claims', who: 'a project admin' },
};

// unlistedLines says which kinds the caller may not list, one line per kind:
// "here" on a page about one namespace, the namespaces elsewhere. A line is
// about the caller's rights: it never says such an object exists.
export function unlistedLines(
	unlisted: readonly DesktopKind[],
	namespaces: ReadonlySet<string> | null,
	here = false,
): string[] {
	const by = new Map<string, string[]>();
	for (const u of unlisted) {
		if (!u.namespace || (namespaces && !namespaces.has(u.namespace))) continue;
		by.set(u.resource, [...(by.get(u.resource) ?? []), u.namespace]);
	}
	const where = (nss: string[]) =>
		here ? 'here' : nss.length > 3 ? `in ${nss.length} namespaces` : `in ${nss.join(', ')}`;
	return Object.keys(KINDS)
		.filter((r) => by.has(r))
		.map(
			(r) =>
				`${KINDS[r].name} ${where(by.get(r)!)} are not shown to you: ${KINDS[r].who} can let you read them.`,
		);
}

// A pool or a desktop git declares and the cluster does not run.
export const IN_GIT = 'In git, not running';

export const inGitNoun = (r: Pick<DesktopInGit, 'resource'>) =>
	r.resource === 'vdipools' ? 'pool' : 'desktop';

// What applies a pool or a desktop git declares and the cluster does not
// run, in the order it waits on them: desktops turned on there (off: what
// the caller is told of it), Argo CD asked to try the revision it gave up on,
// the apply Argo CD refused, else Argo CD itself.
export type InGitStep =
	{ step: 'off' } | { step: 'resync' } | { step: 'failed'; error: string } | { step: 'pending' };

export function inGitStep(r: DesktopInGit, off: boolean): InGitStep {
	if (off) return { step: 'off' };
	if (r.syncStalled) return { step: 'resync' };
	if (r.syncError) return { step: 'failed', error: r.syncError };
	return { step: 'pending' };
}

export interface DesktopsNamespace {
	namespace: string;
	pools: DesktopPool[];
	// Made one by one: a pool-made desktop is a row of its pool, never its own.
	desktops: Desktop[];
	// What git declares there and the cluster does not run.
	inGit: DesktopInGit[];
	unlisted: string[];
	// null where the caller may not list desktops: a 0 there would read as none.
	count: number | null;
	missingClass: boolean;
}

export interface DesktopsProject {
	project: string;
	namespaces: DesktopsNamespace[];
	count: number | null;
	missingClass: boolean;
}

// byProject groups what the caller may see under the projects, in their order,
// keeping only the namespaces that hold a pool or a desktop, running or in
// git: a kind the caller may not list says nothing of what a namespace holds.
export function byProject(
	d: Desktops,
	projects: readonly Project[],
	may: Rights,
): DesktopsProject[] {
	const pick = <T extends { namespace: string }>(rows: readonly T[]) => {
		const m = new Map<string, T[]>();
		for (const r of rows) {
			const list = m.get(r.namespace);
			if (list) list.push(r);
			else m.set(r.namespace, [r]);
		}
		return (ns: string) => m.get(ns) ?? [];
	};
	const poolsIn = pick(d.pools);
	const desktopsIn = pick(d.desktops);
	const inGitIn = pick(d.inGit);
	const unlistedIn = pick(d.unlisted);
	const out: DesktopsProject[] = [];
	for (const p of projects) {
		const namespaces: DesktopsNamespace[] = [];
		for (const { namespace } of p.namespaces) {
			const pools = poolsIn(namespace);
			// Besides those made one by one, the desktops of pools not shown.
			const loose = desktopsIn(namespace);
			const inGit = inGitIn(namespace);
			if (!pools.length && !loose.length && !inGit.length) continue;
			namespaces.push({
				namespace,
				pools,
				desktops: loose.filter((x) => !x.pool),
				inGit,
				unlisted: unlistedIn(namespace).map((u) => u.resource),
				count: may.lists(namespace, 'vdiinstances')
					? pools.reduce((n, x) => n + x.desktops.length, 0) + loose.length
					: null,
				missingClass: pools.some((x) => poolState(x).missingClass),
			});
		}
		const counted = namespaces.filter((x) => x.count !== null);
		if (namespaces.length)
			out.push({
				project: p.name,
				namespaces,
				count: counted.length ? counted.reduce((n, x) => n + x.count!, 0) : null,
				missingClass: namespaces.some((x) => x.missingClass),
			});
	}
	return out;
}

// The draft identity of what a repo may declare: a pool, a desktop made one
// by one, or a class, in the platform repo.
export const poolRef = (p: Pick<DesktopPool, 'namespace' | 'name'>) => ({
	resource: 'desktoppool',
	namespace: p.namespace,
	name: p.name,
});
export const desktopRef = (d: Pick<Desktop, 'namespace' | 'name'>) => ({
	resource: 'desktop',
	namespace: d.namespace,
	name: d.name,
});
export const classRef = (c: Pick<DesktopClass, 'name'>) => ({
	resource: 'desktopclass',
	namespace: 'cluster',
	name: c.name,
});

// The project holding each namespace.
export const projectOf = (projects: readonly Project[]): Map<string, string> =>
	new Map(projects.flatMap((p) => p.namespaces.map((n) => [n.namespace, p.name] as const)));

// How desktops stand in one project namespace, as its Configure tab says it:
// on, on but not served by DeskuBe's portal until the platform repo labels
// the namespace, not the caller's to see, or off.
export type DesktopsStanding = 'on' | 'unserved' | 'unseen' | 'off';

export function desktopsStanding(
	c: Pick<ProjectCaps, 'desktopsOn' | 'desktopsUnserved' | 'desktopsUnseen'> | undefined,
	namespace: string,
): DesktopsStanding {
	if (c?.desktopsUnseen?.includes(namespace)) return 'unseen';
	if (!c?.desktopsOn?.includes(namespace)) return 'off';
	return c.desktopsUnserved?.includes(namespace) ? 'unserved' : 'on';
}

export const UNSERVED = 'Not served by the portal until the platform repo labels its namespace.';
