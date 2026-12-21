// Typed client for the dotvirt backend API.
//
// Types come from model.gen.ts (tygo output of internal/model - regenerate with
// `make types`). The overlays below shadow the star re-export only where the
// generated shape is too loose (string where the wire carries a closed union)
// or wrong (Go []*float64 marshals null, not undefined). Request types with no
// internal/model counterpart (decoded server-side into the backend's own
// spec types) stay hand-written.
//
// Every request is identity-scoped: a signed session cookie (set by login) is
// sent with each fetch + on the WebSocket handshake, and the backend resolves the
// caller's projects from the cluster. credentials:'same-origin' ensures the cookie
// rides cross-origin in dev (Vite proxy) and same-origin in production.

import type * as gen from './model.gen';
import { serverReason } from '#lib/format.js';

export type * from './model.gen';
export type { Event as VMEvent, Node as NodeTarget } from './model.gen';

// --- Narrowing overlays (locally declared exports win over the star re-export) ---

export type Power = 'On' | 'Off' | 'Unknown';
export type SyncStatus = 'Synced' | 'OutOfSync' | 'NotTracked' | 'Pending' | 'Unknown';
export type RebalanceMode = 'Predictive' | 'Automatic';

export interface PlacementGroup extends Omit<gen.PlacementGroup, 'mode'> {
	mode: 'together' | 'apart';
}
export interface VMScheduling extends Omit<gen.VMScheduling, 'groups'> {
	groups?: PlacementGroup[];
}
export interface VM extends Omit<gen.VM, 'power' | 'sync' | 'scheduling'> {
	power: Power;
	sync: SyncStatus;
	scheduling?: VMScheduling;
}
// The "namespace/name" identity every VM-keyed map, route and selection uses.
export const vmKey = (vm: { namespace: string; name: string }) => `${vm.namespace}/${vm.name}`;
// A VM's identity alone, for state that outlives a frame and must resolve live.
export type VMRef = { namespace: string; name: string };
export const vmRef = (vm: VMRef): VMRef => ({ namespace: vm.namespace, name: vm.name });

export interface ProjectSync extends Omit<gen.ProjectSync, 'sync'> {
	sync?: SyncStatus;
}
export interface ProjectNamespace extends Omit<gen.ProjectNamespace, 'vms'> {
	vms: VM[];
}
export interface Project extends Omit<gen.Project, 'namespaces' | 'gitOps'> {
	namespaces: ProjectNamespace[];
	gitOps?: ProjectSync;
}
export interface Inventory extends Omit<gen.Inventory, 'projects' | 'platform'> {
	projects: Project[];
	platform?: ProjectSync;
}

export interface Change extends Omit<gen.Change, 'action'> {
	action: 'change' | 'add' | 'remove';
}
export interface DraftItem extends Omit<gen.DraftItem, 'kind' | 'changes'> {
	kind: 'edit' | 'create' | 'delete';
	changes: Change[];
}
export interface CommitDetail extends Omit<gen.CommitDetail, 'items'> {
	items: DraftItem[];
}
export interface ObjectChange extends Omit<gen.ObjectChange, 'item'> {
	item?: DraftItem;
}
export interface ProposalDetail extends Omit<gen.ProposalDetail, 'items'> {
	items: DraftItem[];
}
export interface DraftView extends Omit<gen.DraftView, 'items'> {
	items: DraftItem[];
}
export interface TaskEntry extends Omit<gen.TaskEntry, 'kind'> {
	kind: 'op' | 'merge';
}
export interface DriftResult extends Omit<gen.DriftResult, 'changes'> {
	changes: Change[];
}

// Go []*float64 marshals a nil as JSON null; the generated type says undefined.
export interface MetricSeries extends Omit<gen.MetricSeries, 'values'> {
	values: (number | null)[]; // aligned to the chart's times; null = gap
}
export interface MetricChart extends Omit<gen.MetricChart, 'series'> {
	series: MetricSeries[];
}
export interface VMMetrics extends Omit<gen.VMMetrics, 'charts'> {
	charts: MetricChart[];
}

export interface EditRequest extends Omit<gen.VMEdit, 'power' | 'sizing' | 'addGroups'> {
	sourceFile: string;
	power?: Power;
	// Which representation owns CPU/memory. The two are mutually exclusive in
	// KubeVirt, so the backend strips the other when this is set.
	sizing?: 'instancetype' | 'custom';
	addGroups?: PlacementGroup[]; // upsert placement groups
}

// --- Request types with no internal/model counterpart ---

export interface User {
	username: string;
	groups: string[];
	// Pull requests go through the user's own forge account: the console reads
	// the connection. Absent on every other install.
	forgeDelegated?: boolean;
}

// The sign-in paths besides a pasted token. oidc names the issuer its button
// signs in with; sso is OpenShift's, and the two never come together.
export interface AuthMethods {
	sso: boolean;
	ssoPending: boolean;
	oidc?: string;
}

// The session's own forge account, for pull requests opened as the user.
// asked: a connect already started this session, so the console starts no
// other on its own. reachable: the forge answers, so a connect can complete.
export interface ForgeSession {
	delegated: boolean;
	connected: boolean;
	login?: string;
	asked: boolean;
	reachable?: boolean;
}

export interface CreateVMRequest {
	name: string;
	namespace: string;
	instancetype: string;
	preference: string;
	osImage: { name: string; namespace: string };
	diskSize?: string;
	storageClass?: string; // root disk class; empty = cluster default
	running: boolean;
	cloudInit?: { user?: string; password?: string; sshKey?: string; extraUserData?: string };
	extraDisks?: { name: string; size: string; storageClass?: string }[];
	networks?: { name: string }[]; // secondary networks (UDN/localnet)
	primaryNetwork?: boolean; // attach the primary (pod-network) NIC; omitted/true = yes
	labels?: Record<string, string>;
}

export interface NetworkCreate {
	name: string;
	scope?: string; // 'project' (namespace UDN, tenant) | 'shared'/'vlan' (CUDN, platform-routed by kind)
	namespace?: string; // project scope
	subnets?: string[];
	vlan?: number; // vlan scope
	physicalNetwork?: string; // vlan scope: the uplink's physical-network name
	namespaces?: string[]; // shared/vlan scope: namespaces the CUDN publishes to
}
export interface UplinkCreate {
	name: string; // physical-network name
	nic: string; // physical port to enslave
	bridge?: string; // OVS bridge; default br-<name>
	nodeSelector?: Record<string, string>; // node labels; omit = all workers, or {kubernetes.io/hostname: <node>}
}
// EgressFirewall - a namespace's outbound rules. One per namespace (named
// "default" server-side); rules are first-match.
export interface EgressFirewallRule {
	action: 'Allow' | 'Deny';
	cidr?: string; // set exactly one of cidr / dnsName
	dnsName?: string;
	ports?: PolicyPort[];
}
export interface EgressFirewallCreate {
	namespace: string;
	rules: EgressFirewallRule[];
}
// The cluster edge: fixed outbound IPs and external routes, cluster-scoped and
// platform-routed.
export interface EgressIPCreate {
	name: string;
	egressIPs: string[]; // the source-NAT pool
	namespaces: string[]; // projects it pins egress for
}
export interface ExternalRouteCreate {
	name: string;
	namespaces: string[]; // projects whose egress is steered
	nextHops: string[]; // static external next-hop IPs
}
// Project rules - a NetworkPolicy protecting a Group (a label selector) inside
// one namespace, allowing ingress only from the named peer Groups.
export interface PolicyPort {
	protocol: 'TCP' | 'UDP' | 'SCTP';
	port: number;
}
export interface PolicyRule {
	from?: Record<string, string>[]; // peer Groups (podSelector matchLabels)
	ports?: PolicyPort[];
}
export interface NetworkPolicyCreate {
	name: string;
	namespace: string;
	appliedTo?: Record<string, string>; // the Group this protects; empty = whole namespace
	ingress?: PolicyRule[];
}
// Cluster rules - AdminNetworkPolicy (priority + Pass) or the
// BaselineAdminNetworkPolicy default (Allow/Deny only). Platform-tier, admin-only.
export interface AdminPolicyRule {
	action: 'Allow' | 'Deny' | 'Pass';
	peers: Record<string, string>[]; // peer Groups (namespaceSelector matchLabels; {} = all)
	ports?: PolicyPort[];
}
export interface AdminNetworkPolicyCreate {
	name: string;
	baseline?: boolean; // a BaselineAdminNetworkPolicy (the singleton "default")
	priority?: number; // 0..1000, lower = higher precedence (ANP only)
	subject?: Record<string, string>; // namespaceSelector matchLabels; empty = all namespaces
	ingress?: AdminPolicyRule[];
	egress?: AdminPolicyRule[];
}
export interface NamespaceCreate {
	name: string;
	project: string; // the project the namespace joins (its repo)
	vmNetwork?: { name: string; subnet?: string }; // optional primary (Layer2) UDN; subnet required server-side (primary = IPAM)
	projectNetwork?: boolean; // joins its project's VM Network instead
}
export interface ProjectCreate {
	name: string; // project name -> tenant repo + dotvirt.io/project label
	namespace?: string; // first namespace; defaults to name
	owners?: string[]; // usernames granted namespace-admin on the first namespace
	vmNetwork?: { name: string; subnet?: string }; // optional primary (Layer2) UDN on that namespace
	projectNetwork?: { name: string; subnet: string }; // the project's VM Network, spanning its namespaces
}

export interface RebalanceRequest {
	mode: RebalanceMode;
	threshold?: string;
	intervalSeconds?: number;
	softTainter?: boolean;
	evictionNodeLimit?: number;
	evictionTotalLimit?: number;
	installPSI?: boolean; // also stage the worker PSI MachineConfig (reboots workers on merge)
}

// --- Rebalancing vocabulary (mirrored from the backend's validator) ---

export const REBALANCE_THRESHOLDS = [
	{ value: 'AsymmetricLow', label: 'Conservative', detail: 'move only off clearly hot nodes' },
	{ value: 'Low', label: 'Moderate', detail: '10% deviation from average' },
	{ value: 'Medium', label: 'Eager', detail: '20% deviation from average' },
	{ value: 'High', label: 'Aggressive', detail: '30% deviation from average' },
] as const;
export const REBALANCE_BOUNDS = {
	intervalSeconds: { min: 10, max: 86400 },
	evictionNodeLimit: { min: 1, max: 100 },
	evictionTotalLimit: { min: 1, max: 1000 },
} as const;

export function rebalanceThresholdLabel(value: string): string {
	return REBALANCE_THRESHOLDS.find((t) => t.value === value)?.label ?? value;
}

// The Performance views' range tiers (real-time/day/week/month).
export const METRIC_RANGES = [
	{ key: '1h', label: 'Real-time' },
	{ key: '1d', label: 'Day' },
	{ key: '1w', label: 'Week' },
	{ key: '1mo', label: 'Month' },
] as const;

// Unauthorized is thrown when a call returns 401, so a caller can suppress its
// own error rendering; the sign-out itself is handled centrally (below).
export class Unauthorized extends Error {
	constructor() {
		super('unauthorized');
		this.name = 'Unauthorized';
	}
}

// The one-click way forward a refusal names beside its sentence: connect the
// git account the write goes to the forge as, or ask for write on the repo.
export type NextStep = '' | 'forge-connect' | 'forge-write';
const NEXT_STEPS: readonly NextStep[] = ['forge-connect', 'forge-write'];

// HttpError carries the status of a non-2xx answer, for callers that treat
// one status as an answer rather than a failure (a 403 that means "not yours").
export class HttpError extends Error {
	constructor(
		message: string,
		readonly status: number,
		// The request that failed: in detail, for logs and tests, never in the
		// message people read.
		readonly path = '',
		readonly next: NextStep = '',
	) {
		super(message);
		this.name = 'HttpError';
	}

	get detail(): string {
		return `${this.path}: ${this.status} ${this.message}`;
	}
}

// What a failed answer says to people: the server's own sentence without its
// kind ("temporarily unavailable: ..."), or the status when it sent none (or a
// proxy's HTML error page).
async function failure(path: string, res: Response): Promise<HttpError> {
	const html = (res.headers.get('Content-Type') ?? '').includes('text/html');
	const text = html ? '' : serverReason(await res.text());
	const named = res.headers.get('Dotvirt-Next') as NextStep | null;
	const next = named && NEXT_STEPS.includes(named) ? named : '';
	return new HttpError(text || `${res.status} ${res.statusText}`.trim(), res.status, path, next);
}

// The one signed-out sink: every 401 funnels through req(), so the page
// registers a single handler here instead of each fetching component
// remembering to report it. The WebSocket paths (streamInventory, VNC) don't
// go through req and take their own onUnauthorized callback.
let unauthorizedSink: (() => void) | undefined;
export function onUnauthorized(fn: () => void) {
	unauthorizedSink = fn;
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
	const res = await fetch(path, { credentials: 'same-origin', ...init });
	if (res.status === 401) {
		unauthorizedSink?.();
		throw new Unauthorized();
	}
	if (!res.ok) throw await failure(path, res);
	// No content, by status or by length: a 2xx without a body is still a yes.
	if (res.status === 204 || res.headers.get('Content-Length') === '0') return undefined as T;
	return res.json() as Promise<T>;
}

function get<T>(path: string): Promise<T> {
	return req<T>(path);
}

function send<T>(method: 'POST' | 'PUT', path: string, body: unknown): Promise<T> {
	return req<T>(path, {
		method,
		headers: { 'Content-Type': 'application/json' },
		body: JSON.stringify(body),
	});
}

function post<T>(path: string, body: unknown): Promise<T> {
	return send<T>('POST', path, body);
}

function put<T>(path: string, body: unknown): Promise<T> {
	return send<T>('PUT', path, body);
}

function del<T = void>(path: string): Promise<T> {
	return req<T>(path, { method: 'DELETE' });
}

const enc = encodeURIComponent;

// vmPath is the one spelling of a VM route's prefix; actions.ts builds its
// manifest/screenshot URLs from it too.
export const vmPath = (namespace: string, name: string) =>
	`/api/vms/${enc(namespace)}/${enc(name)}`;

// qs builds a query-string suffix, omitting empty values; '' when nothing set.
function qs(params: Record<string, string | undefined>): string {
	const q = new URLSearchParams();
	for (const [k, v] of Object.entries(params)) if (v) q.set(k, v);
	const out = q.toString();
	return out ? `?${out}` : '';
}

// A container-scope read's query params (the project/namespace/node levels).
type ScopeQuery = { project?: string; namespace?: string; node?: string };

// scopeQS is qs over a scope read's levels; extra appends params (e.g. range).
function scopeQS(scope: ScopeQuery, extra?: Record<string, string>): string {
	return qs({ project: scope.project, namespace: scope.namespace, node: scope.node, ...extra });
}

// Every create route, by the request body it takes. ?dryRun=true on any of
// them renders what staging would write and stages nothing.
const createRoutes = {
	vm: '/api/vms',
	template: '/api/templates/deploy',
	network: '/api/networks',
	uplink: '/api/uplinks',
	egressFirewall: '/api/egressfirewalls',
	egressIP: '/api/egressips',
	externalRoute: '/api/externalroutes',
	networkPolicy: '/api/networkpolicies',
	adminNetworkPolicy: '/api/adminnetworkpolicies',
	namespace: '/api/namespaces',
	project: '/api/projects',
	desktopPool: '/api/desktoppools',
	desktop: '/api/desktops',
	desktopClass: '/api/desktopclasses',
} as const;
export type CreateBodies = {
	vm: CreateVMRequest;
	template: gen.DeployTemplateRequest;
	network: NetworkCreate;
	uplink: UplinkCreate;
	egressFirewall: EgressFirewallCreate;
	egressIP: EgressIPCreate;
	externalRoute: ExternalRouteCreate;
	networkPolicy: NetworkPolicyCreate;
	adminNetworkPolicy: AdminNetworkPolicyCreate;
	namespace: NamespaceCreate;
	project: ProjectCreate;
	desktopPool: gen.DesktopPoolCreate;
	desktop: gen.DesktopCreate;
	desktopClass: gen.DesktopClassCreate;
};
export type CreateKind = keyof CreateBodies;

export const api = {
	// Auth
	login: (token: string) => post<User>('/api/login', { token }),
	logout: () => post<void>('/api/logout', {}),
	me: () => get<User>('/api/me'),

	tasks: () => get<TaskEntry[]>('/api/tasks'),
	options: () => get<gen.Options>('/api/options'),
	// With a namespace, the classes its ResourceQuotas forbid come back marked.
	storageClasses: (namespace?: string) =>
		get<gen.StorageClassInfo[]>(`/api/storage/classes${qs({ namespace })}`),
	// Every VM snapshot and disk claim in the caller's managed namespaces: live
	// reads under the caller's token, fetched when the Storage section opens.
	storageSnapshots: () => get<gen.Snapshot[]>('/api/storage/snapshots'),
	storageClaims: () => get<gen.Claim[]>('/api/storage/claims'),
	// Every Gateway: answers only a caller who may list them across namespaces.
	gateways: () => get<gen.Gateways>('/api/networking/gateways'),
	// The routes the caller may list, without the controllers' messages.
	routes: () => get<gen.Route[]>('/api/networking/routes'),
	// DeskuBe's live state in the caller's projects, each kind where it may list it.
	desktops: () => get<gen.Desktops>('/api/desktops'),
	// The acts on a desktop, on the claim holding it, under the caller's token:
	// a claim of its pool, or on one made one by one its owner's, which is
	// never released. claim and uid are the claim the caller saw: the server
	// refuses any other, a later claim under that name included.
	desktopAct: (
		act: 'start' | 'stop' | 'release',
		namespace: string,
		name: string,
		claim: string,
		uid: string,
	) => post<void>(`/api/desktops/${enc(namespace)}/${enc(name)}/${act}`, { claim, uid }),
	// Asks DeskuBe to restart a desktop, under the caller's token. uid and owner
	// are the desktop the caller saw and the person it was for ('' when warm):
	// the server refuses another desktop under that name, or one that changed
	// hands since.
	desktopRestart: (namespace: string, name: string, uid: string, owner: string) =>
		post<void>(`/api/desktops/${enc(namespace)}/${enc(name)}/restart`, { uid, owner }),
	// A desktop's pod, its use now and its home, and its Events; a pool's
	// homes. Read as the caller when its page opens, never by the overview.
	desktopUsage: (namespace: string, name: string) =>
		get<gen.DesktopUsage>(`/api/desktops/${enc(namespace)}/${enc(name)}/usage`),
	desktopEvents: (namespace: string, name: string) =>
		get<gen.Event[]>(`/api/desktops/${enc(namespace)}/${enc(name)}/events`),
	desktopHomes: (namespace: string, pool: string) =>
		get<gen.DesktopHomes>(`/api/desktoppools/${enc(namespace)}/${enc(pool)}/homes`),
	// The classes a new pool or desktop in namespace may name: its form's alone.
	classCapabilities: (namespace: string) =>
		get<gen.Capabilities>(`/api/capabilities${qs({ classes: namespace })}`),
	// The acts on one desktop in namespace, and on claim, the claim holding it.
	desktopCapabilities: (namespace: string, desktop: string, claim = '') =>
		get<gen.Capabilities>(`/api/capabilities${qs({ desktops: namespace, desktop, claim })}`),
	// Whom namespace's project grants in git, and which kinds the cluster
	// search finds: no cluster read beyond cached reviews.
	people: (namespace: string) => get<gen.People>(`/api/people${qs({ namespace })}`),
	// The cluster's users and groups of kinds whose name holds q, read under
	// the caller's own token.
	peopleSearch: (q: string, kinds: string[]) => {
		const p = new URLSearchParams({ q });
		for (const k of kinds) p.append('kind', k);
		return get<gen.PeopleFound>(`/api/people/search?${p}`);
	},
	// Where every copy lives: answers only a caller who may list r-drbd's kinds.
	replication: () => get<gen.Replication>('/api/storage/replication'),
	// The standing of the caller's replicated disks, with no host named.
	protection: () => get<gen.DiskProtection[]>('/api/storage/protection'),
	// since is the split the caller decided on: the server refuses a later one.
	resolveSplitBrain: (volume: string, survivor: string, since: string) =>
		post<void>(`/api/storage/replication/volumes/${enc(volume)}/resolve`, { survivor, since }),
	evictHost: (node: string, dryRun = false) =>
		post<gen.ReplicationEvict>(
			`/api/storage/replication/hosts/${enc(node)}/evict${dryRun ? '?dryRun=true' : ''}`,
			{},
		),
	// The caller's verdict on each gated action; ask with a namespace for its
	// actions and project. Asked on demand, never per frame.
	capabilities: (namespace?: string) =>
		get<gen.Capabilities>(
			`/api/capabilities${namespace ? `?namespace=${encodeURIComponent(namespace)}` : ''}`,
		),
	networks: () => get<gen.NetworkInventory>('/api/networks'),
	policies: () => get<gen.PolicyInventory>('/api/policies'),
	networkRules: (key: string) => get<gen.NetworkRules>(`/api/networks/rules?network=${enc(key)}`),
	networkTraffic: (key: string, limit = 5) =>
		get<gen.NetworkTraffic>(`/api/metrics/network?network=${enc(key)}&limit=${limit}`),
	vmPolicy: (namespace: string, name: string) =>
		get<gen.EffectivePolicy>(`${vmPath(namespace, name)}/policy`),
	namespacePolicy: (namespace: string) =>
		get<gen.EffectivePolicy>(`/api/namespaces/${enc(namespace)}/policy`),
	trace: (req: gen.TraceRequest) => post<gen.TraceResult>('/api/networking/trace', req),
	// Which sign-in paths exist (shown on the login screen before any session).
	authMethods: () => get<AuthMethods>('/api/auth/methods'),
	forgeSession: () => get<ForgeSession>('/api/forge/session'),
	forgeDisconnect: () => post<void>('/api/forge/disconnect', {}),
	// Applies the OAuthClient under the CALLER's token; RBAC is the gate.
	finishSSO: () => req<void>('/api/auth/oauthclient', { method: 'POST' }),
	// What the install asks a cluster admin to install, and the install,
	// both under the CALLER's token; the server applies only what an install
	// may ask for.
	adminObjects: () => get<gen.AdminObjects>('/api/admin-objects'),
	installAdminObjects: () => req<gen.AdminObjects>('/api/admin-objects', { method: 'POST' }),
	// A managed forge's admin sign-in, read under the CALLER's token on their
	// click only: the answer goes to the clipboard and is kept nowhere.
	forgeAdminPassword: () =>
		req<gen.ForgeAdminCredential>('/api/forge/admin-password', { method: 'POST' }),

	// Commit history, one commit's review, and its revert (a forward commit
	// opened as a PR).
	history: (project: string, namespace?: string) =>
		get<gen.Commit[]>(
			`/api/projects/${enc(project)}/history${namespace ? `?namespace=${enc(namespace)}` : ''}`,
		),
	commit: (project: string, hash: string) =>
		get<CommitDetail>(`/api/projects/${enc(project)}/history/${hash}`),
	// What merging a revert of hash prunes beyond its own restores, read live:
	// the set Undo asks a yes for.
	revertPrune: (project: string, hash: string) =>
		get<gen.PruneSet>(`/api/projects/${enc(project)}/history/${hash}/prune`),
	// acked as propose's: a revert's merge prunes like any other.
	revert: (project: string, hash: string, acked?: Pick<DraftView, 'prune' | 'pruneHidden'>) =>
		post<gen.ProposeResult>(`/api/projects/${enc(project)}/revert`, {
			hash,
			prune: acked?.prune,
			pruneHidden: acked?.pruneHidden,
		}),
	// What merging one open PR would change, from its mirrored head branch.
	proposal: (project: string, number: number) =>
		get<ProposalDetail>(`/api/projects/${enc(project)}/proposals/${number}`),
	// The merged changes to one VM's manifest, newest first, and the object-level
	// undo: stage the manifest as one of those commits held it.
	vmHistory: (namespace: string, name: string) =>
		get<gen.Commit[]>(`${vmPath(namespace, name)}/history`),
	restoreVersion: (namespace: string, name: string, hash: string) =>
		post<DraftView>(`${vmPath(namespace, name)}/restore`, { hash }),
	// One object's own change in one commit of its history, a VM's without a
	// resource: its document alone, so whoever reads the history reads it.
	objectChange: (o: { resource?: string; namespace: string; name: string }, hash: string) =>
		get<ObjectChange>(
			`${o.resource ? `/api/objects/${enc(o.resource)}/${enc(o.namespace)}/${enc(o.name)}` : vmPath(o.namespace, o.name)}/history/${hash}`,
		),

	// Staging - the backend resolves the project from the VM's namespace, so these
	// per-VM routes need no project param.
	stageEdit: (namespace: string, name: string, req: EditRequest) =>
		post<DraftView>(`${vmPath(namespace, name)}/edit`, req),
	// What staging an edit would list, restart flags included; stages nothing.
	previewEdit: (namespace: string, name: string, edit: Omit<EditRequest, 'sourceFile'>) =>
		post<Change[]>(`${vmPath(namespace, name)}/edit/preview`, edit),
	stageCreate: (req: CreateVMRequest) => post<DraftView>(createRoutes.vm, req),
	createNetwork: (req: NetworkCreate) => post<DraftView>(createRoutes.network, req),
	createUplink: (req: UplinkCreate) => post<DraftView>(createRoutes.uplink, req),
	createEgressFirewall: (req: EgressFirewallCreate) =>
		post<DraftView>(createRoutes.egressFirewall, req),
	createEgressIP: (req: EgressIPCreate) => post<DraftView>(createRoutes.egressIP, req),
	createExternalRoute: (req: ExternalRouteCreate) =>
		post<DraftView>(createRoutes.externalRoute, req),
	createNetworkPolicy: (req: NetworkPolicyCreate) =>
		post<DraftView>(createRoutes.networkPolicy, req),
	createAdminNetworkPolicy: (req: AdminNetworkPolicyCreate) =>
		post<DraftView>(createRoutes.adminNetworkPolicy, req),
	createNamespace: (req: NamespaceCreate) => post<DraftView>(createRoutes.namespace, req),
	createProject: (req: ProjectCreate) => post<DraftView>(createRoutes.project, req),
	createDesktopPool: (req: gen.DesktopPoolCreate) => post<DraftView>(createRoutes.desktopPool, req),
	createDesktop: (req: gen.DesktopCreate) => post<DraftView>(createRoutes.desktop, req),
	createDesktopClass: (req: gen.DesktopClassCreate) =>
		post<DraftView>(createRoutes.desktopClass, req),
	// The files a create would stage, rendered by its own route and staged
	// nowhere: the create sheet's Show YAML.
	previewCreate: <K extends CreateKind>(kind: K, body: CreateBodies[K]) =>
		post<gen.StagePreview>(`${createRoutes[kind]}?dryRun=true`, body),

	// Rebalancing (platform tier): read the merged git/live view; enable/reconfigure and
	// disable stage into the platform draft like every other cluster-scoped kind.
	rebalancing: () => get<gen.DRSView>('/api/drs'),
	enableRebalancing: (r: RebalanceRequest) => post<DraftView>('/api/drs', r),
	disableRebalancing: () => req<DraftView>('/api/drs', { method: 'DELETE' }),
	stageDelete: (namespace: string, name: string) =>
		post<DraftView>(`${vmPath(namespace, name)}/delete`, {}),
	// A git-declared network-family object by its draft identity (namespace
	// 'cluster' for a cluster-scoped one): read back as the spec its create form
	// accepts, or stage its removal. Creates of a declared object stage an edit.
	objectSpec: (resource: string, namespace: string, name: string) =>
		get<gen.ObjectSpec>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}`),
	deleteObject: (resource: string, namespace: string, name: string) =>
		req<DraftView>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}`, {
			method: 'DELETE',
		}),
	// Adoption beyond VMs: one running object git does not describe, or every
	// cluster-scoped one the platform repo lacks.
	adoptObject: (resource: string, namespace: string, name: string) =>
		post<DraftView>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}/adopt`, {}),
	adoptPlatform: () => post<DraftView>('/api/platform/adopt', {}),
	// Replace a declared object's manifest verbatim: the edit for what its form
	// has no field for. baseBlob is the version the editor loaded
	// (ObjectSpec.baseBlob); the server refuses the edit once git moved past it.
	updateObjectManifest: (
		resource: string,
		namespace: string,
		name: string,
		yaml: string,
		baseBlob?: string,
	) =>
		put<DraftView>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}`, {
			yaml,
			baseBlob,
		}),
	// A pool's, desktop's or class's edit form, laid over the version git
	// holds (baseBlob, as the form read it): what the form does not render
	// stays as it is.
	updateObjectForm: (
		resource: string,
		namespace: string,
		name: string,
		spec: gen.DesktopPoolCreate | gen.DesktopCreate | gen.DesktopClassCreate,
		baseBlob?: string,
	) =>
		put<DraftView>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}`, {
			spec,
			baseBlob,
		}),
	// What deleting a pool, a desktop made one by one or a class takes, for
	// its confirm.
	objectRemoval: (resource: string, namespace: string, name: string) =>
		get<gen.DesktopRemoval>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}/removal`),
	// Turns a desktop made one by one on or off in git: its spec.running,
	// staged as a VM's power is.
	desktopRunning: (namespace: string, name: string, running: boolean) =>
		post<DraftView>(`/api/objects/desktop/${enc(namespace)}/${enc(name)}/running`, { running }),
	// Closes a pool in git, or reopens it: its spec.closed, the drain before
	// it is deleted.
	poolClosed: (namespace: string, name: string, closed: boolean) =>
		post<DraftView>(`/api/objects/desktoppool/${enc(namespace)}/${enc(name)}/closed`, { closed }),
	// Syncs a pool or a desktop made one by one alone from git, as a VM's
	// resync does: what applies it once Argo CD gave up on its revision.
	resyncObject: (resource: string, namespace: string, name: string) =>
		post<{ application: string; revision: string }>(
			`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}/resync`,
			{},
		),
	// The VM page's history and restore, for every other declared object.
	objectHistory: (resource: string, namespace: string, name: string) =>
		get<gen.Commit[]>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}/history`),
	restoreObjectVersion: (resource: string, namespace: string, name: string, hash: string) =>
		post<DraftView>(`/api/objects/${enc(resource)}/${enc(namespace)}/${enc(name)}/restore`, {
			hash,
		}),
	// project: cluster-scoped entries resolve by project.
	unstage: (namespace: string, name: string, resource?: string, project?: string) =>
		del(`/api/draft/${enc(namespace)}/${enc(name)}${qs({ resource, project })}`),

	// Whole-draft ops are scoped to a project (?project=), since they aren't tied
	// to one VM namespace.
	// Every draft of the caller's holding an entry or a warning, and every one
	// that could not be read; projects the caller may not see never appear.
	drafts: () =>
		get<{ drafts: { project: string; draft: DraftView }[]; failed: gen.ProjectError[] }>(
			'/api/drafts',
		),
	discardDraft: (project: string) => del(`/api/draft?project=${enc(project)}`),
	// acked is the prune the review showed and the user said yes to; the server
	// refuses a merge that would now delete beyond it.
	propose: (
		project: string,
		title: string,
		message: string,
		acked?: Pick<DraftView, 'prune' | 'pruneHidden'>,
	) =>
		post<gen.ProposeResult>(`/api/draft/propose?project=${enc(project)}`, {
			title,
			message,
			prune: acked?.prune,
			pruneHidden: acked?.pruneHidden,
		}),

	// Drift + reconcile for one VM (project resolved from the namespace).
	drift: (namespace: string, name: string) => get<DriftResult>(`${vmPath(namespace, name)}/drift`),
	events: (namespace: string, name: string) =>
		get<gen.Event[]>(`${vmPath(namespace, name)}/events`),
	allEvents: () => get<gen.Event[]>('/api/events'),
	permissions: (namespace: string) =>
		get<gen.Permissions>(`/api/permissions?namespace=${enc(namespace)}`),
	metrics: (namespace: string, name: string, range: string) =>
		get<VMMetrics>(`${vmPath(namespace, name)}/metrics?range=${enc(range)}`),
	vmUsage: (namespace: string, name: string) =>
		get<gen.VMUsage>(`${vmPath(namespace, name)}/usage`),
	clusterSummary: (scope: ScopeQuery = {}) =>
		get<gen.ClusterSummary>(`/api/metrics/cluster${scopeQS(scope)}`),
	hostLoad: () => get<gen.HostLoad>('/api/metrics/hosts'),
	scopeMetrics: (scope: ScopeQuery, range: string) =>
		get<VMMetrics>(`/api/metrics/scope${scopeQS(scope, { range })}`),
	alarms: () => get<gen.Alert[]>('/api/alarms'),
	modules: () => get<gen.Modules>('/api/modules'),
	// Read before sign-in: the login screen wears the provider's dress too.
	branding: () => get<gen.Branding>('/api/branding'),
	// Node maintenance (cluster-scoped; the user's token is the gate).
	nodes: () => get<gen.Node[]>('/api/nodes'),
	// The same roster off the server's node cache, minutes old at most: for a
	// view that polls, never a LIST per viewer per tick.
	nodeStates: () => get<gen.Node[]>('/api/nodes?snapshot'),
	capacity: () => get<gen.HostCapacity>('/api/metrics/capacity'),
	nodeInfo: (node: string) => get<gen.NodeInfo>(`/api/nodes/${enc(node)}`),
	setNodeCordon: (node: string, unschedulable: boolean) =>
		post<void>(`/api/nodes/${enc(node)}/cordon`, { unschedulable }),
	setNodeMaintenance: (node: string, enter: boolean) =>
		post<void>(`/api/nodes/${enc(node)}/maintenance`, { enter }),
	evacuateNode: (node: string) => post<gen.Evacuation>(`/api/nodes/${enc(node)}/evacuate`, {}),

	// Image upload: create the target DataVolume + mint a token; the browser
	// then streams the file straight to the proxy (uploadUrl from uploadToken).
	createUpload: (req: {
		namespace: string;
		name: string;
		size: string;
		storageClass?: string;
		bootImage?: boolean; // also register it as a boot image (a DataSource over it)
	}) => post<gen.UploadTarget>('/api/uploads', req),
	// A boot image the cluster downloads from a registry or a URL; its progress
	// reads through uploadStatus.
	createImport: (req: {
		namespace: string;
		name: string;
		size: string;
		storageClass?: string;
		kind: 'url' | 'registry';
		source: string;
	}) => post<gen.UploadTarget>('/api/imports', req),
	uploadStatus: (namespace: string, name: string) =>
		get<gen.UploadStatus>(`/api/uploads/${enc(namespace)}/${enc(name)}`),
	uploadToken: (namespace: string, name: string) =>
		post<gen.UploadToken>(`/api/uploads/${enc(namespace)}/${enc(name)}/token`, {}),
	// Removes a boot image that never finished: its DataSource and its disk.
	// The server refuses a ready one, or one whose disk is not its own.
	deleteImage: (namespace: string, name: string) =>
		del<gen.BootImageRemoval>(`/api/images/${enc(namespace)}/${enc(name)}`),
	quotas: (scope: ScopeQuery) => get<gen.NamespaceQuota[]>(`/api/quotas${scopeQS(scope)}`),
	adopt: (namespace: string, name: string) =>
		post<DraftView>(`${vmPath(namespace, name)}/adopt`, {}),
	// Bulk: stage every untracked (NotTracked) VM in a namespace into one draft.
	adoptNamespace: (namespace: string) =>
		post<DraftView>(`/api/namespaces/${enc(namespace)}/adopt`, {}),
	// Wire a repo to an existing labeled-but-repoless project (the "no repo" dead-end).
	adoptProject: (project: string, owners?: string[]) =>
		post<DraftView>(`/api/projects/${enc(project)}/adopt`, owners?.length ? { owners } : {}),
	// What adoptProject would do to the project's repo, staging nothing.
	planAdoptProject: (project: string) =>
		post<gen.RepoPlan>(`/api/projects/${enc(project)}/adopt?dryRun=true`, {}),
	// Dissolve a repoless project: declared tenancy stages a platform rewrite,
	// label residue is stripped imperatively under the caller's token.
	releaseProject: (project: string) =>
		post<gen.ReleaseResult>(`/api/projects/${enc(project)}/release`, {}),
	// Grant the project's sync account its namespaces' admin binding, in the
	// platform repo, so ArgoCD may sync the project as that account.
	syncAccess: (project: string) => post<DraftView>(`/api/projects/${enc(project)}/sync-access`, {}),
	// Stage what the project's publishing lacks: its Gateway and certificate,
	// and the route grant of each namespace it reaches, in the platform repo.
	publishing: (project: string) => post<DraftView>(`/api/projects/${enc(project)}/publishing`, {}),
	// Stage the project's publish namespace, which the cluster lacks.
	publishNamespace: (project: string) =>
		post<DraftView>(`/api/projects/${enc(project)}/publish-namespace`, {}),
	// Stage what turning desktops on in one of the project's namespaces lacks:
	// DeskuBe's grants there, in the platform repo.
	desktopsOn: (project: string, namespace: string) =>
		post<DraftView>(`/api/projects/${enc(project)}/namespaces/${enc(namespace)}/desktops`, {}),

	// The template library. Deploy renders server-side
	// and stages the VM into the draft; save derives a template from a VM's git
	// manifest ("Clone to Template") - both land as PR-gated changes.
	templates: () => get<gen.TemplateList>('/api/templates'),
	deployTemplate: (req: gen.DeployTemplateRequest) => post<DraftView>(createRoutes.template, req),
	saveTemplate: (req: gen.SaveTemplateRequest) => post<DraftView>('/api/templates', req),
	updateTemplate: (req: gen.UpdateTemplateRequest) => put<DraftView>('/api/templates', req),
	resync: (namespace: string, name: string) =>
		post<{ application: string; revision: string }>(`${vmPath(namespace, name)}/resync`, {}),

	// Clone (imperative create; the target VM lands NotTracked until adopted).
	clones: (namespace: string, name: string) =>
		get<gen.Clone[]>(`${vmPath(namespace, name)}/clones`),
	createClone: (namespace: string, name: string, target: string) =>
		post<{ name: string; target: string }>(`${vmPath(namespace, name)}/clone`, {
			target,
		}),

	// Snapshots (imperative, RBAC-gated; not git-managed).
	snapshots: (namespace: string, name: string) =>
		get<gen.Snapshot[]>(`${vmPath(namespace, name)}/snapshots`),
	takeSnapshot: (namespace: string, name: string, snapName?: string) =>
		post<{ name: string }>(`${vmPath(namespace, name)}/snapshots`, {
			name: snapName ?? '',
		}),
	restoreSnapshot: (namespace: string, name: string, snap: string) =>
		post<void>(`${vmPath(namespace, name)}/snapshots/${enc(snap)}/restore`, {}),
	deleteSnapshot: (namespace: string, name: string, snap: string) =>
		del(`${vmPath(namespace, name)}/snapshots/${enc(snap)}`),

	// Imperative runtime ops (RBAC-gated; don't touch the git-managed spec).
	restart: (namespace: string, name: string) =>
		post<void>(`${vmPath(namespace, name)}/restart`, {}),
	// node pins the migration to that host; omitted = the scheduler's choice.
	migrate: (namespace: string, name: string, node?: string) =>
		post<void>(`${vmPath(namespace, name)}/migrate`, node ? { node } : {}),
	pause: (namespace: string, name: string) => post<void>(`${vmPath(namespace, name)}/pause`, {}),
	unpause: (namespace: string, name: string) =>
		post<void>(`${vmPath(namespace, name)}/unpause`, {}),
};

// Reconnect backoff for streamInventory: 0.5s doubling to a 16s cap.
// retry is the 1-based attempt count since the last successful open.
export function retryDelay(retry: number): number {
	return 500 * 2 ** (Math.min(Math.max(retry, 1), 6) - 1);
}

// transient is a read failure worth asking again unprompted: a server error,
// a rate limit, or no answer at all. A refusal stands until something moves.
export const transient = (e: unknown) =>
	!(e instanceof HttpError) || e.status >= 500 || e.status === 429;

// The wait before re-asking a read that failed transiently, failures being
// the 1-based count in a row: 15s doubling to 60s, spread by 30% so clients
// an outage knocked over together come back apart.
export const READ_RETRY_MS = 15_000;
export const READ_RETRY_MAX_MS = 60_000;
export function readRetryDelay(failures: number): number {
	const base = Math.min(READ_RETRY_MS * 2 ** (Math.max(failures, 1) - 1), READ_RETRY_MAX_MS);
	return Math.round(base * (0.7 + Math.random() * 0.6));
}

// withRetry re-runs fn on failure with backoff (1s doubling, `retries` more
// tries) before rejecting with the last error. For the once-per-session
// catalog pulls, whose only fetch would otherwise leave the whole session on
// placeholders after a transient boot error. A 401 is never retried: it
// signs out centrally. signal is the owner's lifetime: once it aborts, no
// further try runs and the last error rejects at once.
export async function withRetry<T>(
	fn: () => Promise<T>,
	{ retries = 5, signal }: { retries?: number; signal?: AbortSignal } = {},
): Promise<T> {
	for (let attempt = 0; ; attempt++) {
		try {
			return await fn();
		} catch (e) {
			if (attempt >= retries || e instanceof Unauthorized || signal?.aborted) throw e;
			await new Promise<void>((wake) => {
				const t = setTimeout(wake, 2 ** attempt * 1000);
				signal?.addEventListener(
					'abort',
					() => {
						clearTimeout(t);
						wake();
					},
					{ once: true },
				);
			});
			if (signal?.aborted) throw e;
		}
	}
}

// The live stream's health: 'reconnecting' while backoff retries run,
// 'down' once they reach the cap (the server has stopped answering).
export type StreamStatus = 'connecting' | 'live' | 'reconnecting' | 'down';

/**
 * streamInventory subscribes to the caller's live inventory over WebSocket. The
 * session cookie rides the handshake (same-origin), so the server pushes only the
 * caller's tree. Calls onInventory on each push, auto-reconnects with backoff
 * (reporting each transition to onStatus), and invokes onUnauthorized if the
 * handshake is rejected (expired session). close ends the subscription;
 * retryNow skips the backoff wait, pending or next.
 */
export function streamInventory(
	onInventory: (inv: Inventory) => void,
	onUnauthorized?: () => void,
	onStatus?: (s: StreamStatus) => void,
): { close: () => void; retryNow: () => void } {
	let ws: WebSocket | null = null;
	let closed = false;
	let retry = 0;
	let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
	let everOpen = false;
	// retryNow asked while an attempt (socket or session probe) was in flight:
	// if that attempt fails, the next one starts without the backoff wait.
	let skipWait = false;

	const url = () => {
		const proto = location.protocol === 'https:' ? 'wss' : 'ws';
		return `${proto}://${location.host}/api/inventory/stream`;
	};

	const connect = () => {
		reconnectTimer = undefined;
		if (closed) return;
		everOpen = false;
		ws = new WebSocket(url());
		ws.onopen = () => {
			everOpen = true;
			retry = 0;
			skipWait = false;
			onStatus?.('live');
		};
		ws.onmessage = (e) => {
			try {
				onInventory(JSON.parse(e.data) as Inventory);
			} catch {
				/* ignore malformed frame */
			}
		};
		const scheduleReconnect = () => {
			if (closed) return;
			retry = Math.min(retry + 1, 6);
			onStatus?.(retry >= 6 ? 'down' : 'reconnecting');
			reconnectTimer = setTimeout(connect, skipWait ? 0 : retryDelay(retry));
			skipWait = false;
		};
		ws.onclose = () => {
			if (closed) return;
			if (everOpen) {
				scheduleReconnect();
				return;
			}
			// A close before the socket ever opened can't expose the handshake status
			// (the WS API hides it). It's EITHER an expired session (401 on upgrade) OR
			// a transient failure (backend restart, blip). Don't assume 401 - probe the
			// session: only sign out if it's genuinely gone, otherwise reconnect. This
			// stops every deploy/blip from bouncing valid users to login.
			api
				.me()
				.then(() => {
					if (closed) return; // torn down while probing -> do nothing
					scheduleReconnect(); // session still valid -> it was transient
				})
				.catch((e) => {
					if (closed) return; // torn down while probing -> don't sign out a dead subscription
					if (e instanceof Unauthorized) onUnauthorized?.();
					else scheduleReconnect();
				});
		};
		ws.onerror = () => ws?.close();
	};

	onStatus?.('connecting');
	connect();

	return {
		close: () => {
			closed = true;
			clearTimeout(reconnectTimer);
			ws?.close();
		},
		retryNow: () => {
			if (closed) return;
			if (reconnectTimer === undefined) {
				skipWait = true;
				return;
			}
			clearTimeout(reconnectTimer);
			connect();
		},
	};
}
