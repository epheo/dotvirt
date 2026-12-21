// Every gated control's verdict, one function per action, each reading the
// capability field its server gate asks (GET /api/capabilities), so labels and
// reasons are said one way everywhere. A gate offers the control or names in
// one line why not: still checking, the check failed, or the server's no.
import type { ClusterCaps, DesktopCaps, NamespaceCaps, ObjectCaps } from '#lib/api.js';
import { notInGit } from '#lib/authoring.js';
import { CHECKING, caps, type Gate } from '#lib/state/caps.svelte.js';
import { PLATFORM_PROJECT } from '#lib/state/drafts.svelte.js';

export type { Gate };
export type Verb = keyof ObjectCaps;

const WORD: Record<Verb, string> = { create: 'create', update: 'change', delete: 'delete' };

const ns = (namespace: string, pick: (n: NamespaceCaps) => boolean, what: string) =>
	caps.nsGate(namespace, pick, `You may not ${what} in ${namespace}.`);
const proj = (namespace: string, pick: (n: NamespaceCaps) => boolean, what: string) =>
	caps.nsGate(namespace, pick, `You may not ${what}.`);
const cluster = (pick: (c: ClusterCaps) => boolean, what: string) =>
	caps.clusterGate(pick, `You may not ${what}.`);

// VMs, in their namespace.
export const vmGate = {
	create: (n: string) => ns(n, (c) => c.vm.create, 'create VMs'),
	update: (n: string) => ns(n, (c) => c.vm.update, 'change VMs'),
	delete: (n: string) => ns(n, (c) => c.vm.delete, 'delete VMs'),
	restart: (n: string) => ns(n, (c) => c.restart, 'restart VMs'),
	pause: (n: string) => ns(n, (c) => c.pause, 'pause VMs'),
	unpause: (n: string) => ns(n, (c) => c.unpause, 'unpause VMs'),
	migrate: (n: string) => ns(n, (c) => c.migrate, 'live-migrate VMs'),
	console: (n: string) => ns(n, (c) => c.console, 'open VM consoles'),
	clone: (n: string) => ns(n, (c) => c.clone, 'clone VMs'),
	snapshotTake: (n: string) => ns(n, (c) => c.snapshotTake, 'take snapshots'),
	snapshotRestore: (n: string) => ns(n, (c) => c.snapshotRestore, 'restore snapshots'),
	snapshotDelete: (n: string) => ns(n, (c) => c.snapshotDelete, 'delete snapshots'),
	resync: (n: string) => ns(n, (c) => c.resync, 'resync VMs'),
};

// Boot images, in their namespace: a file uploaded from the browser, or a
// source the cluster downloads from a registry or a URL.
export const imageGate = {
	upload: (n: string) => ns(n, (c) => c.bootImageCreate, 'add boot images'),
	import: (n: string) => ns(n, (c) => c.bootImageImport, 'add boot images'),
	delete: (n: string) => ns(n, (c) => c.bootImageDelete, 'delete boot images'),
};

// An edit to a VM needs git to hold it, then the right to change VMs there.
export function vmEditGate(vm: {
	namespace: string;
	sourceFile?: string;
	adoptBlock?: string;
}): Gate {
	return vm.sourceFile ? vmGate.update(vm.namespace) : { ok: false, why: notInGit(vm) };
}

// The project a namespace belongs to.
export const projectGate = {
	templateEdit: (n: string) =>
		proj(n, (c) => c.project.templateEdit, "change this project's templates"),
	newNamespace: (n: string) =>
		proj(n, (c) => c.project.newNamespace, 'add a namespace to this project'),
	adopt: (n: string) => proj(n, (c) => c.project.adopt, 'attach a repo to this project'),
	release: (n: string) => proj(n, (c) => c.project.release, 'release this project'),
	grantAdmin: (n: string) => proj(n, (c) => c.project.grantAdmin, 'name owners for this project'),
	syncAccess: (n: string) => proj(n, (c) => c.project.syncAccess, 'grant sync access'),
};

// Publishing: a project's Gateway, staged by a platform admin.
export const publishGate = {
	on: (n: string) => proj(n, (c) => c.project.publishing, 'turn publishing on for this project'),
	namespace: (n: string) =>
		proj(n, (c) => !!c.project.publishNamespaceCreate, "create this project's publish namespace"),
};

// Desktops: DeskuBe's grants in one project namespace, staged by a platform
// admin. n is any namespace of the project, whose answer covers them all.
export const desktopsGate = {
	on: (n: string, namespace: string) =>
		proj(n, (c) => !!c.project.desktops?.includes(namespace), `turn desktops on in ${namespace}`),
};

// templateGate is writing one template library: the shared one ('platform'),
// or the project's that namespace belongs to.
export function templateGate(library: string, namespace: string): Gate {
	return library === 'platform' ? clusterGate.sharedLibrary() : projectGate.templateEdit(namespace);
}

// A VM saved as a template lands in its project's library or the shared one.
export function templateSaveGate(namespace: string): Gate {
	const own = projectGate.templateEdit(namespace);
	return own.ok || clusterGate.sharedLibrary().ok ? { ok: true, why: '' } : own;
}

// A project's verdicts ride each of its namespaces' answers; any one speaks for it.
export const projectNS = (p: { namespaces: { namespace: string }[] }) =>
	p.namespaces[0]?.namespace ?? '';

// repoGate is attaching a repo to a repoless project, or re-creating a lost
// one: both read ProjectCaps.Adopt, the route's own check. Naming owners also
// needs ProjectCaps.GrantAdmin (ownersGate).
export function repoGate(p: { repo?: string; namespaces: { namespace: string }[] }): Gate {
	const n = projectNS(p);
	return p.repo
		? proj(n, (c) => c.project.adopt, "recover this project's repo")
		: projectGate.adopt(n);
}

// repoReadGate is reading project's whole repo: its history, a past change's
// review and Undo. Asked of namespace, one the caller sees there; the
// platform's is its readers'.
export function repoReadGate(project: string, namespace: string): Gate {
	return project === PLATFORM_PROJECT
		? clusterGate.platformRead()
		: proj(namespace, (c) => c.project.repoRead, `read all of ${project}`);
}

// One namespace's history in its project's repo.
export const namespaceHistoryGate = (namespace: string) =>
	ns(namespace, (c) => c.repoRead, 'read the history');

// Namespaced network objects, by draft resource. A network attachment git
// still declares is its own kind on the network routes.
const NS_OBJECT: Record<string, { pick: (c: NamespaceCaps) => ObjectCaps; noun: string }> = {
	network: { pick: (c) => c.network, noun: 'project networks' },
	networkattachment: { pick: (c) => c.networkAttachment, noun: 'network attachments' },
	networkpolicy: { pick: (c) => c.networkPolicy, noun: 'project rules' },
	egressfirewall: { pick: (c) => c.egressFirewall, noun: 'outbound rules' },
	desktoppool: { pick: (c) => c.desktopPool, noun: 'desktop pools' },
	desktop: { pick: (c) => c.desktop, noun: 'desktops' },
};
// Cluster-scoped objects, by draft resource.
const CLUSTER_OBJECT: Record<string, { pick: (c: ClusterCaps) => ObjectCaps; noun: string }> = {
	network: { pick: (c) => c.network, noun: 'shared networks' },
	uplink: { pick: (c) => c.uplink, noun: 'uplinks' },
	egressip: { pick: (c) => c.egressIP, noun: 'fixed outbound IPs' },
	externalroute: { pick: (c) => c.externalRoute, noun: 'external routes' },
	adminnetworkpolicy: { pick: (c) => c.adminNetworkPolicy, noun: 'cluster rules' },
	baselineadminnetworkpolicy: {
		pick: (c) => c.baselineAdminNetworkPolicy,
		noun: 'the baseline cluster rule',
	},
	desktopclass: { pick: (c) => c.desktopClass, noun: 'desktop classes' },
};

export const CLUSTER_NS = 'cluster';

// objectGate is a git-declared object's create, change or delete, by its
// draft identity (namespace 'cluster' when cluster-scoped).
export function objectGate(ref: { resource: string; namespace: string }, verb: Verb): Gate {
	if (ref.namespace === CLUSTER_NS) {
		const k = CLUSTER_OBJECT[ref.resource];
		return k
			? cluster((c) => k.pick(c)[verb], `${WORD[verb]} ${k.noun}`)
			: { ok: false, why: `You may not ${WORD[verb]} this.` };
	}
	const k = NS_OBJECT[ref.resource];
	return k
		? ns(ref.namespace, (c) => k.pick(c)[verb], `${WORD[verb]} ${k.noun}`)
		: { ok: false, why: `You may not ${WORD[verb]} this in ${ref.namespace}.` };
}

export const clusterObjectGate = (resource: string, verb: Verb) =>
	objectGate({ resource, namespace: CLUSTER_NS }, verb);

// Adopting stages the declaring file, a create, or an edit when git already
// describes the object otherwise: either right opens it.
export function objectAdoptGate(ref: { resource: string; namespace: string }): Gate {
	const create = objectGate(ref, 'create');
	return create.ok ? create : objectGate(ref, 'update').ok ? { ok: true, why: '' } : create;
}

// No tenant repo declares a pool or a desktop until Argo CD applies it as its
// project's own account: the caller who could author one is told so, never
// told they may not.
export const DESKTOPS_HELD =
	"Argo CD does not apply desktops as their project's own account yet: a cluster admin turns sync impersonation on and installs the operator guard.";

// No pool or desktop goes into git where desktops are not on: the project's
// account could not apply it. Told where the server tells it, with who acts.
export const DESKTOPS_OFF_FIX = "a platform admin turns them on from the project's Configure tab.";
export const desktopsOffWhy = (namespace: string) =>
	`Desktops are off in ${namespace}: ${DESKTOPS_OFF_FIX}`;
// The platform repo could not say whether they are on: nothing is offered,
// and nothing is said to be refused.
const desktopsUnknownWhy = (namespace: string) =>
	`Whether desktops are on in ${namespace} could not be read. Try again in a moment.`;
// What holds a new pool or desktop back from namespace, for its form's
// submit, gate being the create's there. Where desktops are off the form's
// notice carries the fix, so the submit asks only for another place.
export function desktopPlaceHeld(namespace: string, gate: Gate): string {
	if (!namespace) return 'Pick a project and namespace';
	if (gate.ok) return '';
	return caps.ns(namespace)?.desktopsOff ? 'Pick a namespace where desktops are on' : gate.why;
}
// A namespace a new pool or desktop cannot be placed in, as far as answers
// already read say: a list of places reads none of its own.
export const desktopsOffPlace = (namespace: string) =>
	caps.known(namespace)?.desktopsOff ? 'desktops off' : '';

// A pool's or a desktop's verdict on one of the object routes' writes, adopt
// by default, said apart where only the sync account's setup, or desktops
// being off there, holds it back.
export function desktopGitGate(
	ref: { resource: string; namespace: string },
	verb: Verb | 'adopt' = 'adopt',
): Gate {
	const g = verb === 'adopt' ? objectAdoptGate(ref) : objectGate(ref, verb);
	if (g.ok || ref.namespace === CLUSTER_NS) return g;
	const c = caps.ns(ref.namespace);
	if (c?.desktopsHeld) return { ok: false, why: DESKTOPS_HELD };
	if (c?.desktopsUnknown) return { ok: false, why: desktopsUnknownWhy(ref.namespace) };
	return c?.desktopsOff ? { ok: false, why: desktopsOffWhy(ref.namespace) } : g;
}

// Where among namespaces the caller may make a new pool or desktop made one
// by one: the first that opens it, else why none does. Still checking any
// says nothing yet; held anywhere is said apart, as adopting says it, and so
// is desktops being off in every one.
export function desktopCreateGate(
	resource: 'desktoppool' | 'desktop',
	namespaces: Iterable<string>,
): Gate & { namespace: string; off: string[] } {
	const whys: string[] = [];
	const off: string[] = [];
	for (const namespace of namespaces) {
		const g = desktopGitGate({ resource, namespace }, 'create');
		if (g.ok) return { ...g, namespace, off: [] };
		whys.push(g.why);
		if (g.why === desktopsOffWhy(namespace)) off.push(namespace);
	}
	const why = whys.includes(CHECKING)
		? CHECKING
		: whys.includes(DESKTOPS_HELD)
			? DESKTOPS_HELD
			: off.length === whys.length && off.length
				? `Desktops are off in ${off.join(', ')}: ${DESKTOPS_OFF_FIX}`
				: (whys[0] ?? '');
	return { ok: false, why, namespace: '', off };
}

// The platform tier and the cluster-wide actions.
export const clusterGate = {
	hosts: () => cluster((c) => c.hosts, 'list hosts'),
	gateways: () => cluster((c) => c.gateways, 'read every Gateway'),
	replication: () => cluster((c) => c.replication, "read replicated storage's placement"),
	replicationRepair: () => cluster((c) => c.replicationRepair, 'repair replicated storage'),
	platform: () => cluster((c) => c.platform, 'change the platform'),
	platformRead: () => cluster((c) => c.platformRead, "read the platform's changes"),
	namespaceCreate: () => cluster((c) => c.namespaceCreate, 'create projects or namespaces'),
	vmNetwork: () => cluster((c) => c.vmNetwork, 'give a namespace a VM network'),
	projectNetwork: () => cluster((c) => c.projectNetwork, 'give a project a VM Network'),
	grantAdmin: () => cluster((c) => c.grantAdmin, 'grant project access'),
	sharedLibrary: () => cluster((c) => c.sharedLibrary, 'change the shared template library'),
	rebalanceOn: () => cluster((c) => c.drsEnable, 'turn on rebalancing'),
	rebalancePSI: () => cluster((c) => c.drsPSI, 'turn on host pressure readings'),
	rebalanceOff: () => cluster((c) => c.drsDisable, 'turn off rebalancing'),
	oauthClient: () => cluster((c) => c.oauthClient, 'finish single sign-on'),
	adminObjects: () => cluster((c) => c.adminObjects, 'install what the install needs'),
	forgeAdmin: () => cluster((c) => c.forgeAdmin, "read the forge's admin password"),
};

// A desktop's acts, as the server and DeskuBe's admission weigh them: its
// restart, and those on the claim holding it, of its pool or on a desktop
// made one by one its owner's, the caller's own claim asking less. All three
// read one answer, for the desktop and the claim by name, as RBAC may grant
// either by name.
type DesktopAct = {
	namespace: string;
	name: string;
	pool: string;
	claim?: { name: string };
	own: boolean;
};

const desk = (t: DesktopAct, pick: (d: DesktopCaps) => boolean, what: string) =>
	caps.desktopGate(t.namespace, t.name, t.claim?.name ?? '', pick, `You may not ${what}.`);

export const desktopGate = {
	restart: (t: DesktopAct) => desk(t, (c) => c.restart, `restart ${t.name}`),
	power: (t: DesktopAct) =>
		desk(
			t,
			(c) => c.power,
			t.pool
				? t.own
					? `start or stop your desktop of pool ${t.pool}`
					: `start or stop others' desktops of pool ${t.pool}`
				: t.own
					? `start or stop your desktop ${t.name}`
					: `start or stop others' desktops in ${t.namespace}`,
		),
	release: (t: DesktopAct) =>
		desk(
			t,
			(c) => c.release,
			t.own
				? `give back your desktop of pool ${t.pool}`
				: `give back others' desktops of pool ${t.pool}`,
		),
};

// A host's maintenance verbs: the host's own read carries the server's answer
// (NodeInfo.canCordon, the node-patch check its routes run).
export function hostGate(info: { canCordon: boolean }): Gate {
	return info.canCordon
		? { ok: true, why: '' }
		: { ok: false, why: 'You may not cordon or drain hosts.' };
}
