// Hermetic fixture backend: serves the built SPA plus a scripted /api that
// replays scenario states (scenarios.mjs), including the WS inventory stream.
// The UI runs against it exactly as against the Go backend, with no cluster,
// forge, or Argo — so CI can hold the app in corner-case states on demand.
//
//   node e2e/fixture/server.mjs        (expects ../build from `npm run build`)
//   FIXTURE_SCENARIO=scale node e2e/fixture/server.mjs   (start in another scenario)
//
// Control plane (no auth, test-only):
//   POST /__fixture/scenario/{name}    switch state; resets session drafts
//   POST /__fixture/ws-drop            close every live inventory socket
//   POST /__fixture/ws-refuse/{n}      destroy the next n WS handshakes pre-open
//   POST /__fixture/login-status/{s}   next POST /api/login answers status s
//   POST /__fixture/logout-status/{s}  next POST /api/logout answers status s
//   POST /__fixture/fail/{plane}/{n}   the next n calls of a plane answer 503 (events, logout, drift)
//   POST /__fixture/proxy-down/{0|1}   the upload proxy drops connections, as one the browser cannot reach or trust
//   POST /__fixture/desktops-rollout   DeskuBe rolls out every desktop restart asked for
//   POST /__fixture/vm/{ns}/{name}     merge the JSON body into a VM, as the reflector sees it move: one frame
//   POST /__fixture/inventory          merge the JSON body into the frame's top level (a watermark moves): one frame
//   POST /__fixture/project/{name}     merge the JSON body into a project row (a merge moves its head): one frame
//   POST /__fixture/namespace/{ns}     merge the JSON body into a project namespace (its verdicts, its VMs): one frame
//   POST /__fixture/caps/{ns}          merge the JSON body into the namespace's capabilities; the tasks watermark moves: one frame
//   GET  /__fixture/scenario           current scenario name
//   GET  /__fixture/provider-starts    sign-in provider starts since the scenario switch
//   GET  /__fixture/forge-connects     forge connects started since the scenario switch

import { createReadStream, existsSync, readFileSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { dirname, extname, join, normalize } from 'node:path';
import { fileURLToPath } from 'node:url';
import { WebSocketServer } from 'ws';
import { scenarios } from './scenarios.mjs';
import { handleCreate } from './create.mjs';

const buildDir = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'build');
if (!existsSync(join(buildDir, 'index.html'))) {
	console.error(`fixture: no SPA build at ${buildDir} — run \`npm run build\` first`);
	process.exit(1);
}

const port = Number(process.env.FIXTURE_PORT ?? 4173);
const COOKIE = 'dv_fixture=1';

// The merged change history serves, as a full hash: the API refuses anything shorter.
const MERGE_HASH = 'ab12cd34ef' + '0'.repeat(30);
const INITIAL_HASH = '99fe210aaa99fe210aaa99fe210aaa99fe210aaa';
const initialCommit = () => ({
	hash: INITIAL_HASH,
	shortHash: INITIAL_HASH.slice(0, 8),
	message: 'initial import',
	title: 'initial import',
	author: 'admin',
	when: new Date(Date.now() - 9e7).toISOString(),
});

const mergeCommit = (project) => ({
	hash: MERGE_HASH,
	shortHash: MERGE_HASH.slice(0, 8),
	message: `Merge pull request 'web-2: add data disk' (#40) from dotvirt/proposed/admin/${project} into main`,
	title: 'web-2: add data disk',
	author: 'admin',
	when: new Date(Date.now() - 6e6).toISOString(),
	merge: true,
	prNumber: 40,
	prURL: `https://forge.example/dotvirt/${project}/pulls/40`,
});
const WEB2_BASE =
	'kind: VirtualMachine\nmetadata:\n  name: web-2\n  namespace: web-prod\nspec:\n  disks:\n  - name: root\n';
const web2DataDisk = () => ({
	kind: 'edit',
	namespace: 'web-prod',
	name: 'web-2',
	changes: [{ field: 'Disk', action: 'add', to: 'data (50Gi)' }],
	yaml: WEB2_BASE + '  - name: data\n    size: 50Gi\n',
	baseYAML: WEB2_BASE,
});

// web-2's own change in each commit of its history, as the server cuts it
// from the files the commit touched: its document alone.
function web2Change(hash) {
	if (hash === MERGE_HASH) return { item: web2DataDisk() };
	if (hash === INITIAL_HASH)
		return {
			item: {
				kind: 'create',
				namespace: 'web-prod',
				name: 'web-2',
				changes: [{ field: 'Create VM', action: 'add', to: 'web-prod/web-2' }],
				yaml: WEB2_BASE,
			},
		};
	return null;
}

// ── networking: rules, traffic and history derived from the scenario ──────────

// The namespaces a network's VMs live in, by its route key.
function networkNamespaces(s, key) {
	const n = (s.networks?.networks ?? []).find(
		(x) => x.attachRef === key || (x.scope === 'shared' && x.name === key),
	);
	if (!n) return null;
	return n.scope === 'shared' ? (n.namespaces ?? []) : [n.namespace];
}

// What binds some namespaces, in the evaluator's order.
function bindingsFor(s, nss) {
	const rank = { admin: 0, dfw: 1, baseline: 2, gateway: 3, egressip: 4, route: 5 };
	const on = (p) =>
		p.namespace
			? nss.includes(p.namespace)
			: p.kind === 'admin' ||
				p.kind === 'baseline' ||
				(p.namespaces ?? []).some((n) => nss.includes(n));
	return (s.policies?.policies ?? [])
		.filter(on)
		.sort((a, b) => rank[a.kind] - rank[b.kind] || (a.priority ?? 0) - (b.priority ?? 0))
		.map((policy) => ({
			policy,
			conditional:
				policy.kind === 'dfw' && policy.target !== 'all pods' && policy.target !== 'all VMs',
		}));
}

// One workload's effective policy: pod selectors resolve against app=<vm>.
function effectiveFor(s, ns, vm) {
	const b = bindingsFor(s, [ns])
		.filter(
			(x) =>
				x.policy.kind !== 'dfw' ||
				x.policy.target === 'all pods' ||
				x.policy.target === 'all VMs' ||
				x.policy.target === `app=${vm}`,
		)
		.map((x) => ({ ...x, conditional: false }));
	const of = (...kinds) => b.filter((x) => kinds.includes(x.policy.kind));
	return {
		namespace: ns,
		vm,
		labels: { app: vm },
		eastWest: of('admin', 'dfw', 'baseline'),
		gateway: of('gateway'),
		snat: of('egressip'),
		routes: of('route'),
	};
}

// A stable traffic figure per VM name, so screenshots do not move.
function trafficOf(name) {
	let h = 7;
	for (const c of name) h = (h * 31 + c.charCodeAt(0)) % 997;
	return (40 + (h % 160)) * 1e6;
}

// A merge that changed only another object of the object's file.
const NEIGHBOUR_HASH = 'c41c41c41c' + '0'.repeat(30);

const networkCommits = (project, name) => [
	{
		hash: 'c42c42c42c' + '0'.repeat(30),
		shortHash: 'c42c42c4',
		message: `Merge pull request 'Attach two VMs to ${name}' (#42)`,
		title: `Attach two VMs to ${name}`,
		author: 'admin',
		when: new Date(Date.now() - 3 * 864e5).toISOString(),
		merge: true,
		prNumber: 42,
		prURL: `https://forge.example/dotvirt/${project}/pulls/42`,
	},
	{
		hash: NEIGHBOUR_HASH,
		shortHash: NEIGHBOUR_HASH.slice(0, 8),
		message: "Merge pull request 'Widen canary-net' (#41)",
		title: 'Widen canary-net',
		author: 'carol',
		when: new Date(Date.now() - 5 * 864e5).toISOString(),
		merge: true,
		prNumber: 41,
		prURL: `https://forge.example/dotvirt/${project}/pulls/41`,
	},
	{
		hash: 'c39c39c39c' + '0'.repeat(30),
		shortHash: 'c39c39c3',
		message: `Merge pull request 'Move ${name} to a /16' (#39)`,
		title: `Move ${name} to a /16`,
		author: 'admin',
		when: new Date(Date.now() - 8 * 864e5).toISOString(),
		merge: true,
		prNumber: 39,
		prURL: `https://forge.example/dotvirt/${project}/pulls/39`,
	},
];

// An object's own change in each of networkCommits: the older one widened its
// subnet, the newer one moved its file and left the document as it was, and
// the neighbour's left it untouched.
function networkChange(resource, ns, name, hash) {
	const udn = (subnet) =>
		`apiVersion: k8s.ovn.org/v1\nkind: UserDefinedNetwork\nmetadata:\n  name: ${name}\n  namespace: ${ns}\nspec:\n  layer2:\n    subnets: [${subnet}]\n`;
	if (hash === NEIGHBOUR_HASH) return {};
	if (hash.startsWith('c42c42c42c'))
		return { from: `${ns}/${name}.yaml`, to: `${ns}/networks/${name}.yaml` };
	if (hash.startsWith('c39c39c39c'))
		return {
			item: {
				kind: 'edit',
				resource,
				namespace: ns,
				name,
				changes: [{ field: 'Edit network', action: 'change', to: name }],
				yaml: udn('10.0.0.0/16'),
				baseYAML: udn('10.0.0.0/24'),
			},
		};
	return null;
}

// readsWholeRepo is whether the caller reads all of the repo declaring ns.
function readsWholeRepo(s, ns) {
	const p = ns === 'cluster' ? null : projectOf(ns);
	return p ? namespaceCaps(s, p, ns).project.repoRead : clusterCaps(s).platformRead;
}

// Files declaring an object beside others: each read of one of them answers
// a reader of the whole repo with the file, anyone else with its own document.
// was is the file as networkCommits' oldest held it.
const allowHTTPS = (port) =>
	`apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: allow-https\n  namespace: web-prod\nspec:\n  podSelector: {}\n  ingress:\n  - ports:\n    - port: ${port}\n`;
const OWN_DOCUMENTS = {
	'vms/web-prod/web-2': {
		file: 'vms/web-2.yaml',
		own: web2DataDisk().yaml,
		rest: 'kind: VirtualMachine\nmetadata:\n  name: web-2-canary\n  namespace: web-canary\n',
	},
	'objects/desktoppool/web-prod/eng': {
		file: 'web-prod/desktop-pools/eng.yaml',
		own: 'apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: eng\n  namespace: web-prod\nspec:\n  className: office\n  seats: 4\n  subjects:\n  - kind: Group\n    name: engineers\n',
		rest: '',
		spec: {
			namespace: 'web-prod',
			name: 'eng',
			class: 'office',
			seats: 4,
			subjects: [{ kind: 'Group', name: 'engineers' }],
		},
	},
	'objects/desktoppool/web-prod/design': {
		file: 'web-prod/desktoppools/design.yaml',
		own: 'apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: design\n  namespace: web-prod\nspec:\n  className: office\n  seats: 2\n  releaseAfter: 720h\n',
		rest: '',
		spec: {
			namespace: 'web-prod',
			name: 'design',
			class: 'office',
			seats: 2,
			releaseAfter: '720h',
			subjects: [{ kind: 'Group', name: 'designers' }],
		},
	},
	'objects/desktoppool/web-prod/lab': {
		file: 'web-prod/desktop-pools/lab.yaml',
		own: 'apiVersion: vdi.desku.be/v1alpha1\nkind: VdiPool\nmetadata:\n  name: lab\n  namespace: web-prod\nspec:\n  className: gpu-lab\n  seats: 2\n  assignment: Shared\n',
		rest: '',
		spec: {
			namespace: 'web-prod',
			name: 'lab',
			class: 'gpu-lab',
			seats: 2,
			assignment: 'Shared',
		},
	},
	'objects/desktopclass/cluster/office': {
		file: 'desktop-classes/office.yaml',
		own: 'apiVersion: vdi.desku.be/v1alpha1\nkind: VdiClass\nmetadata:\n  name: office\nspec:\n  image: quay.io/example/desktop-office:1.4\n',
		rest: '',
		spec: { name: 'office', image: 'quay.io/example/desktop-office:1.4' },
	},
	'objects/desktop/web-prod/brave-dev': {
		file: 'web-prod/desktops/brave-dev.yaml',
		own: 'apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: brave-dev\n  namespace: web-prod\nspec:\n  image: quay.io/example/desktop-brave:1\n  owner: dana\n  running: true\n',
		rest: '',
		spec: {
			namespace: 'web-prod',
			name: 'brave-dev',
			owner: 'dana',
			image: 'quay.io/example/desktop-brave:1',
			running: true,
		},
	},
	'objects/desktop/web-prod/carol-dev': {
		file: 'web-prod/desktops/carol-dev.yaml',
		own: 'apiVersion: vdi.desku.be/v1alpha1\nkind: VdiInstance\nmetadata:\n  name: carol-dev\n  namespace: web-prod\nspec:\n  className: office\n  owner: carol\n  running: true\n',
		rest: '',
		spec: {
			namespace: 'web-prod',
			name: 'carol-dev',
			owner: 'carol',
			class: 'office',
			running: true,
		},
	},
	'objects/networkpolicy/web-prod/allow-https': {
		file: 'policies/allow-https.yaml',
		own: allowHTTPS(443),
		rest: '# web-canary keeps its own 8443 rule\n',
		was: { own: allowHTTPS(8443), rest: '# web-canary opened 8443 here first\n' },
	},
};

// The object routes' DeskuBe kinds, whose form edits a document in place,
// and how the draft names a whole edit of each.
const DESKTOP_RESOURCES = new Set(['desktoppool', 'desktop', 'desktopclass']);
const EDIT_LABEL = {
	desktoppool: 'Edit desktop pool',
	desktop: 'Edit desktop',
	desktopclass: 'Edit desktop class',
};

function ownDocument(s, key, ns) {
	const d = OWN_DOCUMENTS[key];
	if (!d) return null;
	const whole = d.rest && readsWholeRepo(s, ns);
	return { file: d.file, content: whole ? `${d.rest}---\n${d.own}` : d.own };
}

// A whole-file edit or a restore of one of OWN_DOCUMENTS, staged as the draft
// shows it: the file on either side to a reader of the whole repo, the
// object's own document alone to anyone else.
function stageOwnDocument(res, s, resource, ns, name, item) {
	const doc = ownDocument(s, `objects/${resource}/${ns}/${name}`, ns);
	if (!doc) return sendText(res, 404, `not found: ${ns}/${name} not on main`);
	return stage(res, ns, name, { kind: 'edit', resource, baseYAML: doc.content, ...item });
}

// A history narrower than its repo (an object's, a namespace's), as the server
// answers it: whole to a reader of the whole repo, else only the commits that
// changed what the caller reads, each by its hash, author and date alone.
function narrowHistory(s, ns, commits) {
	if (readsWholeRepo(s, ns)) return commits;
	return commits
		.filter((c) => c.hash !== NEIGHBOUR_HASH)
		.map(({ hash, shortHash, author, when, merge }) => ({
			hash,
			shortHash,
			message: '',
			title: '',
			author,
			when,
			merge,
			withheld: true,
		}));
}

const state = {
	scenario: scenarios[process.env.FIXTURE_SCENARIO ?? 'base'],
	// Per-project items staged through this session's POSTs, merged over the
	// scenario's own drafts so staging flows work end to end.
	staged: new Map(),
	loginStatus: 0, // one-shot override for POST /api/login
	wsRefuse: 0, // destroy the next n WS handshakes before the socket opens
	sockets: new Set(),
	uploads: new Map(), // "ns/name" -> DataVolume phase, or an import's phases, for the status poll
	fail: new Map(), // plane -> reads left to fail, so a test sees the error and the retry
	proxyDown: false, // the upload proxy drops every connection
	forge: freshForge(0), // the session's delegated forge connection
};

// freshForge is a session with no forge connection, keeping the count of
// connects the scenario has seen.
function freshForge(connects) {
	return { connected: false, login: '', asked: false, connects, pendingReturn: '/' };
}

// failing spends one injected failure of a plane, if any are left.
function failing(plane) {
	const n = state.fail.get(plane) ?? 0;
	if (n > 0) state.fail.set(plane, n - 1);
	return n > 0;
}

const MIME = {
	'.html': 'text/html; charset=utf-8',
	'.js': 'text/javascript',
	'.css': 'text/css',
	'.json': 'application/json',
	'.svg': 'image/svg+xml',
	'.png': 'image/png',
	'.ico': 'image/x-icon',
	'.woff2': 'font/woff2',
};

// The managed forge's admin password the forgeadmin scenario may read.
const FORGE_ADMIN_PASSWORD = 'fixture-forge-admin-pw';

function sendJSON(res, status, body) {
	const data = JSON.stringify(body);
	res.writeHead(status, { 'Content-Type': 'application/json' });
	res.end(data);
}

// userOf is the scenario's user as the sign-in answers carry it.
function userOf(s) {
	return s.forgeDelegated ? { ...s.user, forgeDelegated: true } : s.user;
}

function redirect(res, to) {
	res.writeHead(302, { Location: to });
	res.end();
}

function sendText(res, status, text) {
	res.writeHead(status, { 'Content-Type': 'text/plain; charset=utf-8' });
	res.end(text);
}

// forgeRefused refuses a write that goes to the forge as the user
// (pullRequests: Delegated) as the coordinator does: without a connection it
// offers the connect; without write on the repo it names what to ask for.
function forgeRefused(s, res, project) {
	if (!s.forgeDelegated) return false;
	const refuse = (next, text) => {
		res.writeHead(403, { 'Content-Type': 'text/plain; charset=utf-8', 'Dotvirt-Next': next });
		res.end(`forbidden: ${text}`);
		return true;
	};
	if (!state.forge.connected)
		return refuse(
			'forge-connect',
			'your git account is not connected to this console session: this change goes to the forge as you; connect your git account, then try again (nothing was pushed)',
		);
	if (s.forgeDelegated.noWrite)
		return refuse(
			'forge-write',
			`your git account cannot write to this project's repo in the forge: ask the owners of dotvirt/${project} in the forge to give ${state.forge.login} write access, then try again (nothing was pushed)`,
		);
	return false;
}

function authed(req) {
	return (req.headers.cookie ?? '').includes(COOKIE);
}

function readBody(req) {
	return new Promise((resolve) => {
		let data = '';
		req.on('data', (c) => (data += c));
		req.on('end', () => {
			try {
				resolve(data ? JSON.parse(data) : {});
			} catch {
				resolve(null);
			}
		});
	});
}

// A frame as the server sends it: a scenario's authors may change VMs too,
// unless it says otherwise (canAuthorVMs).
function inventoryFrame() {
	const inv = state.scenario.inventory;
	for (const p of inv?.projects ?? [])
		for (const n of p.namespaces ?? [])
			if ('canAuthor' in n && !('canAuthorVMs' in n)) n.canAuthorVMs = n.canAuthor;
	return JSON.stringify(inv);
}

function broadcastInventory() {
	const frame = inventoryFrame();
	for (const ws of state.sockets) ws.send(frame);
}

// ── drafts: scenario baseline + runtime staged items ───────────────────────────

function draftFor(project) {
	const fixed = state.scenario.drafts?.[project];
	const staged = state.staged.get(project) ?? [];
	const items = [...(fixed?.items ?? []), ...staged];
	return {
		base: 'main',
		branch: items.length ? `dotvirt/proposed/admin/${project}` : '',
		...fixed,
		count: items.length,
		items,
		...proposeDefaults(items),
	};
}

// changeset.valueTitle: one VM edit of plain values reads "web-1: 4 vCPU, 8 GiB memory".
function valueTitle(items) {
	const it = items.length === 1 && items[0].kind === 'edit' ? items[0] : null;
	const cs = it?.changes ?? [];
	if (!it || (it.resource && it.resource !== 'vm') || !cs.length || cs.length > 3) return null;
	const parts = [];
	for (const c of cs) {
		if (c.action !== 'change' || !c.to) return null;
		if (c.field === 'CPU' || c.field === 'Instance type')
			parts.push(/^\d+$/.test(c.to) ? `${c.to} vCPU` : c.to);
		else if (c.field === 'Memory') parts.push(`${c.to.replace(/(Ki|Mi|Gi|Ti)$/, ' $1B')} memory`);
		else if (c.field === 'Power') parts.push(`power ${c.to.toLowerCase()}`);
		else return null;
	}
	return `${it.name}: ${parts.join(', ')}`;
}

// The backend's untitled-propose defaults, shown in the form as suggestions.
// A JS twin of changeset.defaultTitle / prBody, close enough for the UI.
function proposeDefaults(items) {
	if (!items.length) return {};
	const verbs = { edit: 'Update', create: 'Create', delete: 'Delete' };
	const kinds = new Set(items.map((it) => it.kind));
	const names = items.map((it) => it.name).join(', ');
	const defaultTitle =
		valueTitle(items) ??
		(kinds.size === 1 ? `${verbs[items[0].kind]} ${names}` : `${items.length} changes: ${names}`);
	const lines = items.flatMap((it) => [
		'',
		`**${it.kind} ${it.namespace}/${it.name}**`,
		...(it.changes ?? []).map((c) =>
			c.action === 'add'
				? `- ${c.field}: + ${c.to}`
				: c.action === 'remove'
					? `- ${c.field}: - ${c.from}`
					: `- ${c.field}: ${c.from ?? ''} -> ${c.to}`,
		),
	]);
	return {
		defaultTitle,
		defaultBody: ['## Changes', ...lines, '', '---', 'Proposed from dotvirt by admin.'].join('\n'),
	};
}

function projectOf(namespace) {
	for (const p of state.scenario.inventory.projects) {
		if (p.namespaces.some((n) => n.namespace === namespace)) return p;
	}
	return null;
}

function stage(res, namespace, name, item) {
	const p = projectOf(namespace);
	if (!p) return sendText(res, 404, 'namespace not found in any visible project');
	if (!p.repo) return sendText(res, 503, 'project has no usable repo');
	stageInto(p.name, { namespace, name, ...item });
	sendJSON(res, 200, draftFor(p.name));
}

// One entry per object, replaced on every stage, like the backend's draft store.
function stageInto(project, item) {
	const same = (i) =>
		(i.resource ?? '') === (item.resource ?? '') &&
		i.namespace === item.namespace &&
		i.name === item.name;
	const items = (state.staged.get(project) ?? []).filter((i) => !same(i));
	items.push(item);
	state.staged.set(project, items);
}

// Human-readable change rows from a VMEdit body, with the backend's labels and
// restart flags (manifest.ChangesForEdit), against the VM as git declares it.
function editChanges(body, vm) {
	const changes = [];
	const change = (field, from, to, restart = false) => {
		if (String(from ?? '') !== String(to))
			changes.push({
				field,
				action: 'change',
				from: from === undefined ? undefined : String(from),
				to: String(to),
				restart,
			});
	};
	if (body.power) change('Power', vm?.power, body.power);
	if (body.cpuCores) change('CPU', vm?.cpuCores, body.cpuCores, true);
	if (body.memory) change('Memory', vm?.memory, body.memory, true);
	if (body.instancetype) change('Instance type', vm?.instancetype, body.instancetype, true);
	for (const d of body.addDisks ?? [])
		changes.push({ field: 'Disk', action: 'add', to: `${d.name} (${d.size})`, restart: true });
	for (const d of body.removeDisks ?? [])
		changes.push({ field: 'Disk', action: 'remove', from: d, restart: true });
	return changes;
}

// changeset.stageEdit's contract: incoming fields lay over the staged edit
// (labels by key, lists by name), a field back at git's value drops out, and
// an empty result unstages the VM.
function overlayEdit(staged, incoming, vm) {
	const out = { ...staged, ...incoming };
	const byName = (a = [], b = [], key = (x) => x.name ?? x) => [
		...a.filter((x) => !b.some((y) => key(y) === key(x))),
		...b,
	];
	if (staged.setLabels || incoming.setLabels)
		out.setLabels = { ...staged.setLabels, ...incoming.setLabels };
	for (const k of [
		'removeLabels',
		'addDisks',
		'removeDisks',
		'addNetworks',
		'removeNetworks',
		'addGroups',
		'removeGroups',
		'migrateVolumes',
	])
		if (staged[k] || incoming[k]) out[k] = byName(staged[k], incoming[k]);
	for (const k of [
		'power',
		'cpuCores',
		'memory',
		'instancetype',
		'preference',
		'evictionStrategy',
		'drsExclude',
	])
		if (out[k] !== undefined && vm && String(out[k]) === String(vm[k] ?? '')) delete out[k];
	for (const [k, v] of Object.entries(vm?.labels ?? {}))
		if (out.setLabels?.[k] === v) delete out.setLabels[k];
	for (const k of Object.keys(out))
		if (out[k] === undefined || (typeof out[k] === 'object' && !Object.keys(out[k]).length))
			delete out[k];
	return out;
}

function findVM(ns, name) {
	for (const p of state.scenario.inventory.projects)
		for (const n of p.namespaces) {
			const vm = n.vms.find((v) => v.namespace === ns && v.name === name);
			if (vm) return vm;
		}
	return undefined;
}

// ── the /api surface ───────────────────────────────────────────────────────────

async function handleAPI(req, res, url) {
	const path = url.pathname;
	const s = state.scenario;

	if (path === '/api/healthz') return sendJSON(res, 200, { status: 'ok' });

	// A provider's branding, read before sign-in.
	if (path === '/api/branding') return sendJSON(res, 200, s.branding?.info ?? {});
	if (path === '/api/branding/theme.css' && s.branding?.theme) {
		res.writeHead(200, { 'Content-Type': 'text/css; charset=utf-8' });
		return res.end(s.branding.theme);
	}
	if (path === '/api/branding/logo' && s.branding?.logo) {
		res.writeHead(200, { 'Content-Type': 'image/svg+xml' });
		return res.end(s.branding.logo);
	}
	// Only an icon a link names, as branding.Settings.ServeIcon.
	if (path.startsWith('/api/branding/icon/')) {
		const name = decodeURIComponent(path.slice('/api/branding/icon/'.length));
		const named = (s.branding?.info?.links ?? []).some((l) => l.icon === name);
		if (!named || !s.branding?.icons?.[name]) return sendText(res, 404, 'not found');
		res.writeHead(200, { 'Content-Type': 'image/svg+xml' });
		return res.end(s.branding.icons[name]);
	}

	// A provider whose user is already signed in there: the start URL comes
	// straight back to the callback, which lands on ?return= with a session, as
	// the Go callback does (SafeReturn, simplified). sessionless: a provider
	// round trip whose session the browser never keeps.
	if (
		(path === '/api/auth/oidc' && s.authMethods?.oidc) ||
		(path === '/api/auth/openshift' && s.authMethods?.sso && !s.authMethods?.ssoPending)
	) {
		state.providerStarts = (state.providerStarts ?? 0) + 1;
		const ret = url.searchParams.get('return') ?? '/';
		const to = ret.startsWith('/') && !ret.startsWith('//') && !ret.startsWith('/api') ? ret : '/';
		const headers = { Location: to };
		if (!s.sessionless) headers['Set-Cookie'] = `${COOKIE}; Path=/; HttpOnly`;
		res.writeHead(302, headers);
		return res.end();
	}

	if (path === '/api/login' && req.method === 'POST') {
		if (state.loginStatus) {
			const st = state.loginStatus;
			state.loginStatus = 0;
			return sendText(res, st, 'backend unavailable');
		}
		const body = await readBody(req);
		if (!body?.token || body.token === 'bad-token') return sendText(res, 401, 'invalid token');
		res.writeHead(200, {
			'Content-Type': 'application/json',
			'Set-Cookie': `${COOKIE}; Path=/; HttpOnly`,
		});
		return res.end(JSON.stringify(userOf(s)));
	}
	if (path === '/api/auth/methods')
		return sendJSON(res, 200, s.authMethods ?? { sso: false, ssoPending: false });
	// A delegated forge connect, as the Go flow: page loads that land on a page
	// whatever the session (the root without one), the return path carried
	// across the forge round trip, the session marked asked on every start.
	if (path === '/api/forge/connect' || path === '/api/forge/callback') {
		if (!authed(req) || !s.forgeDelegated) return redirect(res, '/');
		if (path === '/api/forge/connect') {
			state.forge.asked = true;
			state.forge.connects++;
			const ret = url.searchParams.get('return') ?? '/';
			state.forge.pendingReturn =
				ret.startsWith('/') && !ret.startsWith('//') && !ret.startsWith('/api') ? ret : '/';
			return redirect(
				res,
				s.forgeDelegated.mode === 'consent'
					? '/api/forge/callback?code=fixture-code&state=fixture-state'
					: '/__fixture/forge/authorize',
			);
		}
		if (url.searchParams.get('code')) {
			state.forge.connected = true;
			state.forge.login = 'admin-forge';
		}
		return redirect(res, state.forge.pendingReturn ?? '/');
	}
	if (path === '/api/logout') {
		if (failing('logout')) return sendText(res, 503, 'sign-out failed: fixture failure hook');
		if (state.logoutStatus) {
			const st = state.logoutStatus;
			state.logoutStatus = 0;
			return sendText(res, st, 'no session');
		}
		// A sign-out forgets the session's forge connection.
		state.forge = freshForge(state.forge.connects);
		res.writeHead(204, { 'Set-Cookie': 'dv_fixture=; Path=/; Max-Age=0' });
		return res.end();
	}
	if (path === '/api/me') {
		return authed(req) ? sendJSON(res, 200, userOf(s)) : sendText(res, 401, 'no session');
	}
	if (!authed(req)) return sendText(res, 401, 'no session');

	if (path === '/api/forge/session') {
		const { connected, login, asked } = state.forge;
		return sendJSON(res, 200, {
			delegated: !!s.forgeDelegated,
			connected,
			...(connected ? { login } : {}),
			asked,
			reachable: !s.forgeDelegated?.down,
		});
	}
	if (path === '/api/forge/disconnect' && req.method === 'POST' && s.forgeDelegated) {
		state.forge.connected = false;
		state.forge.login = '';
		res.writeHead(204);
		return res.end();
	}

	// The create routes and their dry runs (create.mjs).
	const createCtx = {
		state,
		sendJSON,
		sendText,
		readBody,
		projectOf,
		stageInto,
		draftFor,
		nsCaps: (ns) => namespaceCaps(s, projectOf(ns), ns),
		clusterCaps: () => clusterCaps(s),
	};
	if (await handleCreate(req, res, url, createCtx)) return;

	// Mirrors the Go route: the read is the caller's, its answer never cached.
	if (path === '/api/forge/admin-password' && req.method === 'POST') {
		if (!clusterCaps(s).forgeAdmin)
			return sendText(res, 403, "forbidden: you may not read the forge's admin password");
		res.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
		return res.end(JSON.stringify({ username: 'dotvirt-bot', password: FORGE_ADMIN_PASSWORD }));
	}
	// Mirrors the Go routes: both behind the capability the banner checks first.
	if (path === '/api/admin-objects' && (req.method === 'GET' || req.method === 'POST')) {
		if (!clusterCaps(s).adminObjects)
			return sendText(
				res,
				403,
				'forbidden: installing what the install needs takes a cluster admin',
			);
		// Install applies the render; a stale object stays, to remove by hand.
		if (req.method === 'POST') {
			s.adminObjects.objects = s.adminObjects.objects.map((o) =>
				o.state === 'Stale' ? o : { ...o, state: 'Installed', detail: '' },
			);
			if (s.adminObjects.desktopsGuard) s.adminObjects.desktopsGuard = 'Installed';
		}
		return sendJSON(res, 200, s.adminObjects);
	}
	if (path === '/api/inventory') return sendJSON(res, 200, s.inventory);
	if (path === '/api/options') return sendJSON(res, 200, s.options);
	if (path === '/api/storage/classes') {
		// Asked for a namespace, the classes its quotas forbid come back marked.
		const ns = url.searchParams.get('namespace');
		const shut = new Set((ns && s.classQuotas?.[ns]) || []);
		const classes = s.storageClasses ?? [];
		return sendJSON(
			res,
			200,
			classes.map((c) => (shut.has(c.name) ? { ...c, forbidden: true } : c)),
		);
	}
	if (req.method === 'POST') {
		const repair = await handleRepair(req, res, path, url, s);
		if (repair) return;
		if (await handleDesktopAct(req, res, path, s)) return;
	}
	if (path === '/api/networking/gateways') return sendJSON(res, 200, s.gateways);
	if (path === '/api/networking/routes') return sendJSON(res, 200, s.tenantRoutes ?? []);
	if (path === '/api/desktops') {
		const none = { synced: true, classes: [], pools: [], desktops: [], claims: [], unlisted: [] };
		return sendJSON(res, 200, { inGit: [], ...(s.desktops ?? none) });
	}
	// A desktop's pod, usage and Events, a pool's homes: the scenario's, else
	// what a server without cluster monitoring answers.
	let dm = path.match(/^\/api\/desktops\/([^/]+)\/([^/]+)\/(usage|events)$/);
	if (dm && req.method === 'GET') {
		const [, ns, name, what] = dm;
		if (!findDesktop(s, ns, name)) return sendText(res, 404, `not found: desktop ${ns}/${name}`);
		const updated = Math.floor(Date.now() / 1000);
		if (what === 'events') return sendJSON(res, 200, s.deskEvents?.[`${ns}/${name}`] ?? []);
		return sendJSON(
			res,
			200,
			s.deskUsage?.[`${ns}/${name}`] ?? { updated, unavailable: 'unconfigured' },
		);
	}
	dm = path.match(/^\/api\/desktoppools\/([^/]+)\/([^/]+)\/homes$/);
	if (dm && req.method === 'GET') {
		const [, ns, name] = dm;
		if (!s.desktops?.pools.some((p) => p.namespace === ns && p.name === name))
			return sendText(res, 404, `not found: desktop pool ${ns}/${name}`);
		const updated = Math.floor(Date.now() / 1000);
		return sendJSON(
			res,
			200,
			s.deskHomes?.[`${ns}/${name}`] ?? { updated, homes: {}, unavailable: 'unconfigured' },
		);
	}
	if (path === '/api/people' || path === '/api/people/search') return handlePeople(res, url, s);
	if (path === '/api/storage/replication') return sendJSON(res, 200, s.replication);
	if (path === '/api/storage/protection') return sendJSON(res, 200, s.protection ?? []);
	if (path === '/api/networks') return sendJSON(res, 200, s.networks);
	if (path === '/api/policies') return sendJSON(res, 200, s.policies);
	if (path === '/api/tasks') return sendJSON(res, 200, s.tasks);
	if (path === '/api/events') {
		if (failing('events')) return sendText(res, 503, 'events read failed: fixture failure hook');
		return sendJSON(res, 200, s.events);
	}
	if (path === '/api/nodes') {
		if (!clusterCaps(s).hosts) return sendText(res, 403, 'forbidden: not authorized to list nodes');
		return sendJSON(res, 200, s.nodes);
	}
	if (path === '/api/quotas') return sendJSON(res, 200, s.quotas ?? []);
	if (path === '/api/templates') return sendJSON(res, 200, s.templates ?? { templates: [] });
	if (path === '/api/drs') return sendJSON(res, 200, s.rebalancing);
	if (path === '/api/modules') {
		return sendJSON(res, 200, {
			vms: true,
			desktops: false,
			networks: true,
			rebalancing: true,
			routes: false,
			replicatedStorage: false,
			olm: true,
			machineConfig: true,
			...s.modules,
		});
	}
	if (path === '/api/alarms') {
		return s.alarms ? sendJSON(res, 200, s.alarms) : sendText(res, 503, 'alerts feed unavailable');
	}
	if (path === '/api/permissions') {
		return sendJSON(res, 200, { ...s.permissions, namespace: url.searchParams.get('namespace') });
	}
	if (path.startsWith('/api/metrics/') && s.metricsUnavailable) {
		const why = metricsWithout(s.metricsUnavailable);
		if (path === '/api/metrics/cluster') return sendJSON(res, 200, why.cluster);
		if (path === '/api/metrics/hosts') return sendJSON(res, 200, why.hosts);
		if (path === '/api/metrics/capacity') return sendJSON(res, 200, why.capacity);
		if (path === '/api/metrics/scope') return sendJSON(res, 200, why.charts);
		if (path === '/api/metrics/network') return sendJSON(res, 200, why.network);
	}
	if (path.startsWith('/api/metrics/')) {
		if (!s.metrics) return sendText(res, 503, 'metrics not configured');
		if (path === '/api/metrics/cluster') return sendJSON(res, 200, s.metrics.clusterSummary);
		if (path === '/api/metrics/hosts') return sendJSON(res, 200, s.metrics.hostLoad);
		if (path === '/api/metrics/capacity') return sendJSON(res, 200, s.metrics.hostCapacity);
		if (path === '/api/metrics/scope') return sendJSON(res, 200, s.metrics.vmMetrics);
	}

	await handleStorage(req, res, url);
	if (res.headersSent) return;

	if (path === '/api/drafts' && req.method === 'GET') {
		if (state.scenario.draftsDown) return sendText(res, 503, 'drafts unavailable: forge down');
		// The visible projects, and the platform tier for its authors; a lane
		// shows when it holds an entry or warns.
		const names = (state.scenario.inventory?.projects ?? []).map((p) => p.name);
		if (clusterCaps(state.scenario).platform) names.push('platform');
		const drafts = names
			.map((project) => ({ project, draft: draftFor(project) }))
			.filter(({ draft }) => draft.count > 0 || draft.warning);
		return sendJSON(res, 200, { drafts, failed: [] });
	}
	if (path === '/api/draft' && req.method === 'DELETE') {
		state.staged.delete(url.searchParams.get('project'));
		res.writeHead(204);
		return res.end();
	}
	if (path === '/api/draft/propose' && req.method === 'POST') {
		const project = url.searchParams.get('project');
		const body = await readBody(req);
		// A blank title is not an error: the backend fills the default. The error
		// path needs a deterministic trigger, so a literal sentinel title fails.
		if (body?.title === '!fail') return sendText(res, 400, 'propose refused: fixture failure hook');
		if (!draftFor(project).count) return sendText(res, 400, 'nothing staged');
		if (forgeRefused(s, res, project)) return;
		state.staged.delete(project);
		return sendJSON(res, 200, {
			branch: `dotvirt/proposed/admin/${project}`,
			pushed: true,
			prNumber: 77,
			prURL: `https://forge.example/dotvirt/${project}/pulls/77`,
		});
	}

	let m;
	if (path === '/api/networks/rules') {
		const key = url.searchParams.get('network') ?? '';
		const nss = networkNamespaces(s, key);
		if (!nss) return sendText(res, 404, `not found: network "${key}"`);
		return sendJSON(res, 200, {
			network: key,
			namespaces: nss,
			applies: bindingsFor(s, nss),
			reaches: s.networkReaches?.[key] ?? [],
		});
	}
	if (path === '/api/metrics/network') {
		if (!s.metrics) return sendText(res, 503, 'metrics not configured');
		const key = url.searchParams.get('network') ?? '';
		const limit = Number(url.searchParams.get('limit') ?? 5);
		const net = (s.networks?.networks ?? []).find(
			(x) => x.attachRef === key || (x.scope === 'shared' && x.name === key),
		);
		// A VM is on the network when a NIC names it: by attach ref, or a
		// shared network by its bare name; the pod network takes pod NICs.
		// A pod NIC rides its namespace's primary network when it has one.
		const on = (v, n) => {
			const pod = !n.network || n.network === 'pod';
			if (key === 'Pod network') return pod;
			if (!net) return false;
			if (pod) return net.kind === 'default' && net.namespace === v.namespace;
			return (
				n.network === net.attachRef ||
				(net.scope === 'shared' && n.network.split('/').pop() === net.name)
			);
		};
		const vms = s.inventory.projects
			.flatMap((p) => p.namespaces)
			.flatMap((n) => n.vms)
			.filter((v) => v.phase === 'Running' && (v.networks ?? []).some((n) => on(v, n)));
		return sendJSON(res, 200, {
			network: key,
			window: '1h',
			vms: vms
				.map((v) => ({ namespace: v.namespace, name: v.name, bitsPerSecond: trafficOf(v.name) }))
				.sort((a, b) => b.bitsPerSecond - a.bitsPerSecond)
				.slice(0, limit),
		});
	}
	// The edit's read-back. A rule's form cannot hold its spec, so the manifest
	// editor opens; a desktop kind's form reads the spec its document holds.
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)$/);
	if (m && req.method === 'GET') {
		const [, resource, ns, name] = m;
		const doc = ownDocument(s, `objects/${resource}/${ns}/${name}`, ns);
		if (!doc) return sendText(res, 404, `not found: ${ns}/${name} not on main`);
		const spec = OWN_DOCUMENTS[`objects/${resource}/${ns}/${name}`].spec;
		return sendJSON(res, 200, {
			resource,
			namespace: ns,
			name,
			sourceFile: doc.file,
			manifest: doc.content,
			baseBlob: 'f00d',
			...(DESKTOP_RESOURCES.has(resource)
				? { spec }
				: { reason: 'the form holds one port per rule' }),
		});
	}
	// A desktop kind's edit form, staged as a whole edit of its document; a
	// class into the platform draft.
	if (m && req.method === 'PUT' && DESKTOP_RESOURCES.has(m[1])) {
		const [, resource, ns, name] = m;
		const body = await readBody(req);
		if (!body?.spec) return sendText(res, 400, 'invalid request: yaml is required');
		const item = {
			kind: 'edit',
			resource,
			changes: [
				{
					field: EDIT_LABEL[resource],
					action: 'change',
					to: ns === 'cluster' ? name : `${ns}/${name}`,
				},
			],
		};
		if (ns !== 'cluster') return stage(res, ns, name, item);
		stageInto('platform', { namespace: ns, name, ...item });
		return sendJSON(res, 200, draftFor('platform'));
	}
	if (m && req.method === 'PUT') {
		const [, resource, ns, name] = m;
		const body = await readBody(req);
		return stageOwnDocument(res, s, resource, ns, name, {
			changes: [{ field: 'Edit project rule', action: 'change', to: `${ns}/${name}` }],
			yaml: body?.yaml ?? '',
		});
	}
	// A pool's, a desktop's or a class's removal, staged as the server stages
	// it; a pool's desktop refused.
	if (m && req.method === 'DELETE' && DESKTOP_RESOURCES.has(m[1])) {
		const [, resource, ns, name] = m;
		if (resource === 'desktop' && findDesktop(s, ns, name)?.pooled)
			return sendText(
				res,
				400,
				`invalid request: ${ns}/${name} is a pool's desktop: DeskuBe makes it, and giving it back deletes it`,
			);
		const item = {
			kind: 'delete',
			resource,
			changes: [
				{ field: 'lifecycle', action: 'remove', from: ns === 'cluster' ? name : `${ns}/${name}` },
			],
		};
		if (ns !== 'cluster') return stage(res, ns, name, item);
		stageInto('platform', { namespace: ns, name, ...item });
		return sendJSON(res, 200, draftFor('platform'));
	}
	// What deleting a pool, a desktop or a class takes, read off the
	// scenario's desktops as the server reads its snapshot.
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/removal$/);
	if (m && req.method === 'GET') {
		const [, resource, ns, name] = m;
		const d = s.desktops ?? { pools: [], desktops: [], unlisted: [] };
		const file = OWN_DOCUMENTS[`objects/${resource}/${ns}/${name}`]?.file;
		if (resource === 'desktoppool') {
			const pool = d.pools.find((p) => p.namespace === ns && p.name === name);
			return sendJSON(res, 200, {
				sourceFile: file ?? pool?.sourceFile,
				counted: !!pool,
				held: pool?.counts?.held ?? 0,
				closed: !!pool?.closed,
			});
		}
		if (resource === 'desktop') {
			const desk = findDesktop(s, ns, name);
			return sendJSON(res, 200, { sourceFile: file ?? desk?.sourceFile, owner: desk?.owner });
		}
		const all = [...d.pools.flatMap((p) => p.desktops), ...d.desktops];
		const use = (x) => ({ namespace: x.namespace, name: x.name, pool: x.pool });
		return sendJSON(res, 200, {
			sourceFile: file,
			known: true,
			desktops: all.filter((x) => x.class === name).map(use),
			pools: d.pools.filter((p) => p.class === name).map((p) => use({ ...p, pool: undefined })),
			unlisted: (d.unlisted ?? []).some(
				(u) => u.resource === 'vdiinstances' || u.resource === 'vdipools',
			),
		});
	}
	// A pool closed in git, or reopened: its spec.closed staged as an edit,
	// or unstaged once it is what git declares.
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/closed$/);
	if (m && req.method === 'POST') {
		const [, resource, ns, name] = m;
		if (resource !== 'desktoppool')
			return sendText(res, 400, 'invalid request: only a pool is closed or reopened in git');
		const body = await readBody(req);
		const p = projectOf(ns);
		if (!p || !namespaceCaps(s, p, ns).desktopPool.update)
			return sendText(res, 403, `forbidden: you may not update vdipools in ${ns}`);
		const pool = s.desktops?.pools.find((x) => x.namespace === ns && x.name === name);
		const word = (on) => (on ? 'Yes' : 'No');
		if (!!body?.closed !== !!pool?.closed)
			return stage(res, ns, name, {
				kind: 'edit',
				resource,
				changes: [
					{ field: 'Closed', action: 'change', from: word(pool?.closed), to: word(body?.closed) },
				],
			});
		const rest = (state.staged.get(p.name) ?? []).filter(
			(i) => !(i.resource === resource && i.namespace === ns && i.name === name),
		);
		state.staged.set(p.name, rest);
		return sendJSON(res, 200, draftFor(p.name));
	}
	// A desktop made one by one turned on or off in git: its spec.running
	// staged as an edit, named as its power, or unstaged once it is what git
	// declares. Refused as the server refuses it.
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/running$/);
	if (m && req.method === 'POST') {
		const [, resource, ns, name] = m;
		if (resource !== 'desktop')
			return sendText(
				res,
				400,
				'invalid request: only a desktop made one by one is turned on or off in git',
			);
		const body = await readBody(req);
		if (typeof body?.running !== 'boolean')
			return sendText(res, 400, 'invalid request: running is required');
		const p = projectOf(ns);
		if (!p || !namespaceCaps(s, p, ns).desktop.update)
			return sendText(res, 403, `forbidden: you may not update vdiinstances in ${ns}`);
		const desk = findDesktop(s, ns, name);
		if (desk?.pooled)
			return sendText(
				res,
				400,
				`invalid request: ${ns}/${name} is a pool's desktop: the claim holding it starts and stops it`,
			);
		if (!desk?.sourceFile) return sendText(res, 404, `not found: ${ns}/${name} not on main`);
		const word = (on) => (on ? 'On' : 'Off');
		if (body.running !== desk.running)
			return stage(res, ns, name, {
				kind: 'edit',
				resource: 'desktop',
				changes: [
					{ field: 'Power', action: 'change', from: word(desk.running), to: word(body.running) },
				],
			});
		const rest = (state.staged.get(p.name) ?? []).filter(
			(i) => !(i.resource === 'desktop' && i.namespace === ns && i.name === name),
		);
		state.staged.set(p.name, rest);
		return sendJSON(res, 200, draftFor(p.name));
	}
	// A pool or a desktop git declares synced alone, as a VM's resync is: by
	// who may change it, where desktops are on. Argo CD then tries again.
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/resync$/);
	if (m && req.method === 'POST') {
		const [, resource, ns, name] = m;
		const kind = { desktoppool: 'desktopPool', desktop: 'desktop' }[resource];
		if (!kind)
			return sendText(
				res,
				400,
				'invalid request: only a pool or a desktop made one by one is synced here; a VM is synced from its own page',
			);
		const p = projectOf(ns);
		if (!p || !namespaceCaps(s, p, ns)[kind].update)
			return sendText(res, 403, `forbidden: not authorized to update ${resource}s in ${ns}`);
		if (s.desktopsOff?.includes(ns))
			return sendText(
				res,
				400,
				`invalid request: desktops are not on for ${ns}: a platform admin turns them on from the project's Configure tab`,
			);
		const row =
			s.desktops?.inGit?.find((r) => r.namespace === ns && r.name === name) ??
			[...(s.desktops?.pools ?? []), ...(s.desktops?.desktops ?? [])].find(
				(r) => r.namespace === ns && r.name === name && r.syncError,
			);
		if (!row) return sendText(res, 404, `not found: ${ns}/${name} not on main`);
		row.syncStalled = false;
		s.inventory.desktopsVersion = (s.inventory.desktopsVersion ?? 0) + 1;
		broadcastInventory();
		return sendJSON(res, 200, { application: `dotvirt-${p.name}`, revision: 'main' });
	}
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/restore$/);
	if (m && req.method === 'POST') {
		const [, resource, ns, name] = m;
		const body = await readBody(req);
		const was = OWN_DOCUMENTS[`objects/${resource}/${ns}/${name}`]?.was;
		if (!was || !body?.hash?.startsWith('c39c39c39c'))
			return sendText(res, 404, 'not found: commit');
		return stageOwnDocument(res, s, resource, ns, name, {
			changes: [{ field: 'Restore', action: 'change', to: `version ${body.hash.slice(0, 8)}` }],
			yaml: readsWholeRepo(s, ns) ? `${was.rest}---\n${was.own}` : was.own,
		});
	}
	// One running object adopted: a create of its manifest, into the platform
	// draft for a cluster-scoped one. A pool's desktop is refused as the
	// server refuses it.
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/adopt$/);
	if (m && req.method === 'POST') {
		const [, resource, ns, name] = m;
		if (resource === 'desktop' && findDesktop(s, ns, name)?.pooled)
			return sendText(res, 400, `invalid request: ${ns}/${name} is a pool's desktop`);
		const item = {
			kind: 'create',
			resource,
			changes: [{ field: 'manifest', action: 'add', to: 'captured from cluster' }],
		};
		if (ns !== 'cluster') return stage(res, ns, name, item);
		stageInto('platform', { namespace: ns, name, ...item });
		return sendJSON(res, 200, draftFor('platform'));
	}
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/history$/);
	if (m) {
		const project = m[2] === 'cluster' ? 'platform' : (projectOf(m[2])?.name ?? 'platform');
		return sendJSON(res, 200, narrowHistory(s, m[2], networkCommits(project, m[3])));
	}
	m = path.match(/^\/api\/objects\/([^/]+)\/([^/]+)\/([^/]+)\/history\/([0-9a-f]{40})$/);
	if (m) {
		const change = networkChange(m[1], m[2], m[3], m[4]);
		return change ? sendJSON(res, 200, change) : sendText(res, 404, 'not found: commit');
	}
	m = path.match(/^\/api\/vms\/([^/]+)\/([^/]+)\/history\/([0-9a-f]{40})$/);
	if (m) {
		const change = m[1] === 'web-prod' && m[2] === 'web-2' && web2Change(m[3]);
		return change ? sendJSON(res, 200, change) : sendText(res, 404, 'not found: commit');
	}
	// Attach or recover a project's repo: the dry run answers what happens to
	// it. A repo the scenario gives is lost, unless it names another host.
	m = path.match(/^\/api\/projects\/([^/]+)\/adopt$/);
	if (m && req.method === 'POST') {
		const from = s.inventory.projects.find((p) => p.name === m[1])?.repo;
		const action = from && !from.startsWith('https://forge.example/') ? 'rehome' : 'create';
		if (url.searchParams.get('dryRun') === 'true')
			return sendJSON(res, 200, { action, repo: `https://forge.example/dotvirt/${m[1]}`, from });
		stageInto('platform', {
			kind: 'edit',
			resource: 'namespace',
			namespace: 'cluster',
			name: m[1],
			changes: [{ field: 'manifest', action: 'modify', to: 'repo annotation' }],
		});
		return sendJSON(res, 200, draftFor('platform'));
	}
	m = path.match(/^\/api\/projects\/([^/]+)\/release$/);
	if (m && req.method === 'POST') {
		const inv = state.scenario.inventory;
		const p = inv.projects.find((x) => x.name === m[1]);
		if (!p) return sendText(res, 404, 'project not found');
		if (p.repo) return sendText(res, 409, 'project has a repo configured');
		const released = p.namespaces.map((n) => n.namespace);
		inv.projects = inv.projects.filter((x) => x !== p);
		inv.adoptable = [
			...(inv.adoptable ?? []),
			...p.namespaces
				.filter((n) => n.vms.length > 0)
				.map((n) => ({ namespace: n.namespace, vms: n.vms.length })),
		];
		broadcastInventory();
		return sendJSON(res, 200, { released });
	}

	// Each namespace's admin grant gains the project's sync account, staged in
	// the platform draft; refused on the capability the UI gates it by.
	m = path.match(/^\/api\/projects\/([^/]+)\/sync-access$/);
	if (m && req.method === 'POST') {
		const p = state.scenario.inventory.projects.find((x) => x.name === m[1]);
		if (!p) return sendText(res, 404, 'project not found');
		if (!clusterCaps(s).grantAdmin)
			return sendText(res, 403, 'not authorized to create namespaces');
		for (const n of p.namespaces)
			stageInto('platform', {
				kind: 'edit',
				resource: 'rolebinding',
				namespace: n.namespace,
				name: 'admin',
				changes: [{ field: 'Subjects', action: 'add', to: `dotvirt-sync-${p.name}` }],
			});
		return sendJSON(res, 200, draftFor('platform'));
	}

	// A project's publish namespace, staged in the platform draft; refused on
	// the capability the UI gates it by.
	m = path.match(/^\/api\/projects\/([^/]+)\/publish-namespace$/);
	if (m && req.method === 'POST') {
		const p = state.scenario.inventory.projects.find((x) => x.name === m[1]);
		if (!p?.namespaces.length) return sendText(res, 404, 'project not found');
		const caps = namespaceCaps(s, p, p.namespaces[0].namespace).project;
		if (!caps.publishNamespaceCreate) return sendText(res, 403, 'you may not create namespaces');
		stageInto('platform', {
			kind: 'create',
			resource: 'namespace',
			namespace: caps.publishNamespace,
			name: caps.publishNamespace,
			changes: [],
		});
		return sendJSON(res, 200, draftFor('platform'));
	}

	// Publishing for a project: its Gateway, certificate and its admins' read
	// of them in its publish namespace, and each reached namespace's route
	// grant, staged in the platform draft; refused on the capability the UI
	// gates it by.
	m = path.match(/^\/api\/projects\/([^/]+)\/publishing$/);
	if (m && req.method === 'POST') {
		const p = state.scenario.inventory.projects.find((x) => x.name === m[1]);
		if (!p?.namespaces.length) return sendText(res, 404, 'project not found');
		const first = p.namespaces[0].namespace;
		const caps = namespaceCaps(s, p, first).project;
		const home = `${p.name}-publish`;
		if (!caps.publishing) return sendText(res, 403, `you may not create gateways in ${home}`);
		for (const name of ['publish', 'publish-tls'])
			stageInto('platform', {
				kind: 'create',
				resource: 'publishing',
				namespace: home,
				name,
				changes: [],
			});
		stageInto('platform', {
			kind: 'create',
			resource: 'rolebinding',
			namespace: home,
			name: 'publish-view',
			changes: [],
		});
		for (const namespace of caps.publishingReach ?? [first])
			stageInto('platform', {
				kind: 'create',
				resource: 'rolebinding',
				namespace,
				name: `${namespace}-routes`,
				changes: [],
			});
		return sendJSON(res, 200, draftFor('platform'));
	}

	// Desktops in one project namespace: DeskuBe's pool and desktop writes,
	// staged in the platform draft; refused on the capability the UI gates it
	// by.
	m = path.match(/^\/api\/projects\/([^/]+)\/namespaces\/([^/]+)\/desktops$/);
	if (m && req.method === 'POST') {
		const p = state.scenario.inventory.projects.find((x) => x.name === m[1]);
		if (!p?.namespaces.length) return sendText(res, 404, 'project not found');
		const caps = namespaceCaps(s, p, p.namespaces[0].namespace).project;
		if (!caps.desktops?.includes(m[2]))
			return sendText(res, 403, `you may not bind dotvirt-tenant-desktops in ${m[2]}`);
		stageInto('platform', {
			kind: 'create',
			resource: 'rolebinding',
			namespace: m[2],
			name: `${m[2]}-desktops`,
			changes: [],
		});
		return sendJSON(res, 200, draftFor('platform'));
	}

	m = path.match(/^\/api\/projects\/([^/]+)\/(history(\/|$)|revert$|proposals\/(\d+)$)/);
	if (m && m[1] === 'platform' && !m[4] && !clusterCaps(s).platformRead)
		return sendText(res, 403, 'forbidden: not authorized to read the platform repo');
	// A tenant repo's reads answer as the server's gateRepo does: the whole
	// repo on ProjectCaps.repoRead, one namespace on its own repoRead. The
	// caller's own PR opens either way (ownProposal).
	const repoProject = m && s.inventory.projects.find((p) => p.name === m[1]);
	const ownPR = (n) =>
		(s.inventory.proposals ?? []).some((p) => p.project === m[1] && p.prNumber === n && p.mine);
	if (repoProject && !(m[4] && ownPR(Number(m[4])))) {
		const ns = path.endsWith('/history') ? url.searchParams.get('namespace') : null;
		const c = namespaceCaps(s, repoProject, ns ?? repoProject.namespaces[0]?.namespace);
		if (!(ns ? c.repoRead : c.project.repoRead))
			return sendText(res, 403, `forbidden: this needs every namespace of ${m[1]} in your view`);
	}
	m = path.match(/^\/api\/projects\/([^/]+)\/history$/);
	if (m) {
		// ?namespace= narrows to the commits under that directory: the merge
		// touched web-prod only, the import touched everything.
		const ns = url.searchParams.get('namespace');
		const commits =
			ns && ns !== 'web-prod' ? [initialCommit()] : [mergeCommit(m[1]), initialCommit()];
		return sendJSON(res, 200, ns ? narrowHistory(s, ns, commits) : commits);
	}
	// What reverting it would let Argo delete beyond its own restores: nothing
	// here, so Undo asks no yes.
	m = path.match(/^\/api\/projects\/([^/]+)\/history\/([0-9a-f]{40})\/prune$/);
	if (m) {
		if (m[2] !== MERGE_HASH) return sendText(res, 404, 'not found: commit');
		return sendJSON(res, 200, {});
	}
	// One past change under review: the same items a staged draft renders.
	m = path.match(/^\/api\/projects\/([^/]+)\/history\/([0-9a-f]{40})$/);
	if (m) {
		if (m[2] !== MERGE_HASH) return sendText(res, 404, 'not found: commit');
		return sendJSON(res, 200, {
			commit: mergeCommit(m[1]),
			items: [web2DataDisk()],
		});
	}
	// One open PR under review: the diff its head carries, as draft items.
	m = path.match(/^\/api\/projects\/([^/]+)\/proposals\/(\d+)$/);
	if (m) {
		const pr = (s.inventory.proposals ?? []).find(
			(p) => p.project === m[1] && p.prNumber === Number(m[2]),
		);
		if (!pr) return sendText(res, 404, `not found: pull request #${m[2]}`);
		if (!pr.branch)
			return sendText(
				res,
				400,
				`pull request #${m[2]} has no branch in this repository; review it in the forge`,
			);
		const denied = s.proposalDenied?.[`${m[1]}#${m[2]}`];
		if (denied) return sendText(res, 403, denied);
		const scenarioItems = s.proposalItems?.[`${m[1]}#${m[2]}`];
		if (scenarioItems) return sendJSON(res, 200, { proposal: pr, items: scenarioItems });
		const items = {
			41: {
				kind: 'edit',
				namespace: 'db-prod',
				name: 'db-1',
				changes: [{ field: 'Memory', action: 'change', from: '8Gi', to: '12Gi' }],
				yaml: 'kind: VirtualMachine\nmetadata:\n  name: db-1\nspec:\n  memory: 12Gi\n',
				baseYAML: 'kind: VirtualMachine\nmetadata:\n  name: db-1\nspec:\n  memory: 8Gi\n',
			},
			7: {
				kind: 'create',
				namespace: 'cluster',
				name: 'dc-vlan-120',
				resource: 'network',
				changes: [{ field: 'VLAN', action: 'add', to: '120' }],
				yaml: 'kind: ClusterUserDefinedNetwork\nmetadata:\n  name: dc-vlan-120\n',
			},
			42: {
				kind: 'edit',
				namespace: 'web-prod',
				name: 'web-1',
				changes: [{ field: 'Balancer', action: 'change', from: 'Automatic', to: 'Excluded' }],
				yaml: 'kind: VirtualMachine\nmetadata:\n  name: web-1\n  annotations:\n    descheduler.alpha.kubernetes.io/prefer-no-eviction: "true"\n',
				baseYAML: 'kind: VirtualMachine\nmetadata:\n  name: web-1\n',
			},
		}[pr.prNumber];
		return sendJSON(res, 200, { proposal: pr, items: items ? [items] : [] });
	}
	m = path.match(/^\/api\/projects\/([^/]+)\/revert$/);
	if (m && req.method === 'POST') {
		const body = await readBody(req);
		if (body?.hash !== MERGE_HASH)
			return sendText(res, 400, 'commit hash must be the full 40-character hash');
		if (forgeRefused(s, res, m[1])) return;
		return sendJSON(res, 200, {
			branch: `dotvirt/proposed/revert/admin/${m[1]}-${MERGE_HASH.slice(0, 8)}`,
			pushed: true,
			prNumber: 78,
			prURL: `https://forge.example/dotvirt/${m[1]}/pulls/78`,
		});
	}

	m = path.match(/^\/api\/vms\/([^/]+)\/([^/]+)\/edit\/preview$/);
	if (m && req.method === 'POST') {
		const body = await readBody(req);
		return sendJSON(res, 200, editChanges(body ?? {}, findVM(m[1], m[2])));
	}

	m = path.match(/^\/api\/vms\/([^/]+)\/([^/]+)(?:\/([a-z]+))?$/);
	if (m) {
		const [, ns, name, sub] = m;
		if (req.method === 'POST') {
			if (sub === 'edit') {
				const body = await readBody(req);
				if (!body?.sourceFile) return sendText(res, 400, 'sourceFile is required');
				// The server lists every bad field, one per line; 99 vCPU is the
				// deterministic trigger.
				if (body.cpuCores === 99)
					return sendText(
						res,
						400,
						'invalid: CPU count 99 is more than any host offers\ninvalid: memory "99Ti" is not available\n',
					);
				const { sourceFile: _, ...incoming } = body;
				const vm = findVM(ns, name);
				const proj = projectOf(ns);
				const prev =
					proj && state.staged.get(proj.name)?.find((i) => i.namespace === ns && i.name === name);
				if (prev && (prev.kind !== 'edit' || !prev.edit))
					return sendText(res, 409, `${ns}/${name} has a staged ${prev.kind} waiting`);
				const edit = overlayEdit(prev?.edit ?? {}, incoming, vm);
				if (proj && !Object.keys(edit).length) {
					const rest = (state.staged.get(proj.name) ?? []).filter((i) => i !== prev);
					state.staged.set(proj.name, rest);
					return sendJSON(res, 200, draftFor(proj.name));
				}
				const changes = editChanges(edit, vm);
				return stage(res, ns, name, {
					kind: 'edit',
					changes: changes.length ? changes : [{ field: 'manifest', action: 'change' }],
					edit,
				});
			}
			if (sub === 'delete') return stage(res, ns, name, { kind: 'delete', changes: [] });
			if (sub === 'restore') {
				const body = await readBody(req);
				if (body?.hash !== MERGE_HASH && body?.hash !== INITIAL_HASH)
					return sendText(res, 400, 'commit hash must be the full 40-character hash');
				return stage(res, ns, name, {
					kind: 'edit',
					changes: [
						{ field: 'Restore', action: 'change', to: `version ${body.hash.slice(0, 8)}` },
						{ field: 'Disk', action: 'remove', from: 'data (50Gi)' },
					],
				});
			}
			if (sub === 'adopt') {
				return stage(res, ns, name, {
					kind: 'create',
					changes: [{ field: 'manifest', action: 'add', to: 'captured from cluster' }],
				});
			}
			// Imperative runtime verbs: restart / pause / unpause / migrate ...
			res.writeHead(204);
			return res.end();
		}
		if (sub === 'manifest') {
			const doc = ownDocument(s, `vms/${ns}/${name}`, ns);
			if (!doc) return sendText(res, 404, `not found: VM ${ns}/${name} is not in git`);
			res.writeHead(200, {
				'Content-Type': 'application/yaml',
				'Content-Disposition': `attachment; filename="${doc.file.split('/').pop()}"`,
			});
			return res.end(doc.content);
		}
		if (sub === 'drift') {
			if (failing('drift')) return sendText(res, 503, 'live cluster state still loading');
			return sendJSON(res, 200, s.vmDrift?.[`${ns}/${name}`] ?? { drift: false, changes: [] });
		}
		if (sub === 'history') {
			return sendJSON(
				res,
				200,
				narrowHistory(
					s,
					ns,
					ns === 'web-prod' && name === 'web-2' ? [mergeCommit('team-web'), initialCommit()] : [],
				),
			);
		}
		if (sub === 'events') {
			if (failing('events')) return sendText(res, 503, 'events read failed: fixture failure hook');
			return sendJSON(
				res,
				200,
				(s.events ?? []).filter((e) => e.name === name),
			);
		}
		if (s.metricsUnavailable && (sub === 'usage' || sub === 'metrics')) {
			const why = metricsWithout(s.metricsUnavailable);
			return sendJSON(res, 200, sub === 'usage' ? why.usage : why.charts);
		}
		if (sub === 'usage') return sendJSON(res, 200, s.metrics?.vmUsage ?? {});
		if (sub === 'metrics') {
			if (!s.metrics) return sendText(res, 503, 'metrics not configured');
			return sendJSON(res, 200, s.metrics.vmMetrics);
		}
		if (sub === 'clones') return sendJSON(res, 200, []);
		if (sub === 'policy') return sendJSON(res, 200, effectiveFor(s, ns, name));
	}

	m = path.match(/^\/api\/namespaces\/([^/]+)\/policy$/);
	if (m)
		return sendJSON(res, 200, { ...effectiveFor(s, m[1], ''), vm: undefined, labels: undefined });

	// --- hosts: the maintenance verbs ---
	// Cordon and maintenance flip the scenario's node, so the next read (the
	// host's own, the list) says what changed; evacuate counts the running VMs
	// placed there as requested.
	m = path.match(/^\/api\/nodes\/([^/]+)\/(cordon|maintenance|evacuate)$/);
	if (m && req.method === 'POST') {
		const n = s.nodes.find((x) => x.name === m[1]);
		if (!n) return sendText(res, 404, `node ${m[1]} not found`);
		if (m[2] === 'evacuate') {
			const here = s.inventory.projects
				.flatMap((p) => p.namespaces.flatMap((ns) => ns.vms))
				.filter((v) => v.nodeName === n.name && v.phase === 'Running');
			return sendJSON(res, 200, { requested: here.length, failures: [] });
		}
		const body = await readBody(req);
		if (m[2] === 'cordon') n.unschedulable = !!body?.unschedulable;
		else {
			n.maintenance = !!body?.enter;
			n.unschedulable = !!body?.enter;
		}
		res.writeHead(204);
		return res.end();
	}
	// --- end hosts ---

	m = path.match(/^\/api\/nodes\/([^/]+)$/);
	if (m) {
		const n = s.nodes.find((x) => x.name === m[1]);
		return sendJSON(res, 200, {
			name: m[1],
			unschedulable: !!n?.unschedulable,
			maintenance: !!n?.maintenance,
			canCordon: true,
		});
	}

	return sendText(res, 503, `fixture: no handler for ${req.method} ${path}`);
}

// ── storage (S3): snapshots, claims, uploads ───────────────────────────────────
// Answers the storage routes; a request it leaves unanswered goes on to the
// rest of the API. A scenario's null listing answers 503, like an unreachable
// cluster read.

// The replication repairs write the scenario's clone, so a switch forgets them.
function evictPlan(s, node) {
	const moving = [];
	const skipped = [];
	for (const v of s.replication.volumes) {
		if (!v.replicas.some((r) => r.node === node)) continue;
		let reason = '';
		if (v.copies <= 1)
			reason = 'One copy: it cannot move. Recreate it on replicated storage first.';
		else if (v.splitBrain) reason = 'Its copies disagree: resolve that first.';
		else if (v.replicas.some((r) => r.state === 'catching-up'))
			reason = 'A copy is still catching up.';
		if (reason) skipped.push({ volume: v.name, reason });
		else moving.push(v.name);
	}
	return { moving, skipped };
}

async function handleRepair(req, res, path, url, s) {
	let m = path.match(/^\/api\/storage\/replication\/volumes\/([^/]+)\/resolve$/);
	if (m) {
		const body = await readBody(req);
		const volume = s.replication.volumes.find((v) => v.name === m[1]);
		if (volume) volume.resolving = body.survivor;
		sendText(res, 204, '');
		return true;
	}
	m = path.match(/^\/api\/storage\/replication\/hosts\/([^/]+)\/evict$/);
	if (m) {
		const plan = evictPlan(s, m[1]);
		if (url.searchParams.get('dryRun') !== 'true')
			for (const v of s.replication.volumes) if (plan.moving.includes(v.name)) v.evicting = [m[1]];
		sendJSON(res, 200, plan);
		return true;
	}
	return false;
}

// Whom a namespace's project grants (GET /api/people), and the cluster's
// users and groups (GET /api/people/search), as the Go routes answer them:
// the scenario's people says what the project grants and which kinds the
// caller may search; a search refuses any other kind, and finds by name or
// full name, the exact name first, then one starting with what was typed,
// at most 20.
function handlePeople(res, url, s) {
	const none = { project: [], users: false, groups: false };
	const people = (ns) => s.people?.[ns] ?? s.people?.default ?? none;
	if (url.pathname === '/api/people') {
		const ns = url.searchParams.get('namespace');
		if (!ns) return sendText(res, 400, 'invalid request: name the namespace');
		if (!projectOf(ns)) return sendText(res, 404, 'namespace not found in any visible project');
		return sendJSON(res, 200, people(ns));
	}
	const q = (url.searchParams.get('q') ?? '').trim().toLowerCase();
	if (!q) return sendText(res, 400, 'invalid request: type part of a name');
	const kinds = url.searchParams.getAll('kind');
	const asked = kinds.length ? kinds : ['User', 'Group'];
	const may = people('');
	for (const k of asked)
		if (!(k === 'User' ? may.users : may.groups))
			return sendText(res, 403, `forbidden: you may not list ${k.toLowerCase()}s`);
	const rank = (p) => {
		const name = p.name.toLowerCase();
		if (name === q) return 0;
		if (name.startsWith(q)) return 1;
		return name.includes(q) || p.fullName?.toLowerCase().includes(q) ? 2 : -1;
	};
	const hits = (s.clusterPeople ?? [])
		.filter((p) => asked.includes(p.kind) && rank(p) >= 0)
		.sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
	return sendJSON(res, 200, { found: hits.slice(0, 20), more: hits.length > 20 || undefined });
}

// A desktop act (POST /api/desktops/{namespace}/{name}/{act}), refused as the
// server refuses it: while a watch it reads is down, on another desktop or
// claim than the one the caller saw (by name and UID), on a claim not
// holding it (of its pool, or on one made one by one its owner's), on a
// desktop for another person than the caller saw, with no pod to restart or
// no class, a release of a desktop made one by one, and on the field the UI
// gates it by. What it changes reaches the page as DeskuBe's write does: on
// the pull the frame's watermark starts. A restart stays requested until
// POST /__fixture/desktops-rollout.
async function handleDesktopAct(req, res, path, s) {
	const m = path.match(/^\/api\/desktops\/([^/]+)\/([^/]+)\/(start|stop|release|restart)$/);
	if (!m) return false;
	const [, ns, name, act] = m;
	const body = (await readBody(req)) ?? {};
	const refuse = (code, why) => (sendText(res, code, why), true);
	const d = s.desktops;
	const desk = findDesktop(s, ns, name);
	if (!desk) return refuse(404, `not found: desktop ${ns}/${name}`);
	const stale = new Set(d.stale);
	if (stale.has('vdiinstances') || (act !== 'restart' && stale.has('vdiclaims')))
		return refuse(503, `temporarily unavailable: the console's watch on ${name} is down`);
	if (act === 'restart') {
		if (desk.uid !== body.uid)
			return refuse(409, `conflict: desktop ${name} is not the one you saw: look at it again`);
		if ((desk.owner ?? '') !== (body.owner ?? ''))
			return refuse(
				409,
				`conflict: desktop ${name} changed hands since you saw it: look at it again`,
			);
		if (desk.conditions?.some((c) => c.reason === 'ClassNotFound'))
			return refuse(409, `conflict: class ${desk.class} of ${name} does not exist`);
		if (desk.phase !== 'Ready' && desk.phase !== 'Starting')
			return refuse(409, `conflict: ${name} has no pod to restart`);
		if (!desktopCaps(s, ns, name, '').restart)
			return refuse(403, `forbidden: you may not restart ${name}`);
		desk.restarting = true;
		return desktopActed(res, s, 'Restart', ns, name);
	}
	if (!desk.pool && act === 'release')
		return refuse(
			400,
			`invalid request: only a pool's desktop is given back: deleting the claim on ${name} would free no seat, keep its home, and leave it as running or stopped as it is`,
		);
	const claim = holder(s, desk);
	if (!claim || claim.name !== body.claim || claim.uid !== body.uid)
		return refuse(409, `conflict: claim ${body.claim} no longer holds ${name}: look at it again`);
	const caps = desktopCaps(s, ns, name, claim.name);
	if (!(act === 'release' ? caps.release : caps.power))
		return refuse(403, `forbidden: you may not ${act} ${claim.user}'s desktop`);
	const pool = d.pools.find((p) => p.namespace === ns && p.desktops.includes(desk));
	if (act === 'release') {
		pool.desktops = pool.desktops.filter((x) => x !== desk);
		d.claims = d.claims.filter((c) => c !== claim);
	} else if (desk.pool) {
		claim.running = act === 'start';
		Object.assign(
			desk,
			claim.running
				? { running: true, phase: 'Ready', session: 'free' }
				: { running: false, phase: 'Stopped', session: undefined },
		);
	} else {
		// Git's spec.running stays: the claim stops on top of it, and DeskuBe
		// records the stop on the desktop.
		claim.running = act === 'start';
		Object.assign(
			desk,
			claim.running && desk.running
				? { phase: 'Ready', session: 'free' }
				: { phase: 'Stopped', session: undefined },
			{ idleStopped: claim.running ? undefined : new Date().toISOString() },
		);
	}
	return desktopActed(res, s, act[0].toUpperCase() + act.slice(1), ns, name);
}

// desktopActed records an act that went through in the feed, moves the
// desktops' and the feed's watermarks, and answers it.
function desktopActed(res, s, verb, ns, name) {
	const by = s.user?.username;
	const op = { kind: 'op', verb, namespace: ns, name, desktop: true, by, ok: true };
	s.tasks = [
		{ ...op, project: projectOf(ns)?.name, at: new Date().toISOString() },
		...(s.tasks ?? []),
	];
	s.inventory.desktopsVersion = (s.inventory.desktopsVersion ?? 0) + 1;
	s.inventory.tasksVersion = (s.inventory.tasksVersion ?? 0) + 1;
	broadcastInventory();
	sendText(res, 204, '');
	return true;
}

// The claim holding desk as DeskuBe binds one: of its pool, or on a desktop
// made one by one its owner's.
function holder(s, desk) {
	const c = s.desktops?.claims.find((x) => x.namespace === desk.namespace && x.name === desk.claim);
	return c && (desk.pool || (!desk.pooled && !c.pool && c.user === desk.owner)) ? c : undefined;
}

// The desktop namespace/name, a pool's or one made one by one.
function findDesktop(s, ns, name) {
	const d = s.desktops;
	return [...(d?.pools ?? []).flatMap((p) => p.desktops), ...(d?.desktops ?? [])].find(
		(x) => x.namespace === ns && x.name === name,
	);
}

// The acts on one desktop, and on claim holding it (GET /api/capabilities?
// desktops=&desktop=&claim=), as the server weighs them: none where the
// caller may not list the desktops, the claim's none where it may not list
// the claims or names none, and every other allowed unless the scenario's
// desktopCapabilities narrows one, by "namespace/pool" or "namespace/desktop".
function desktopCaps(s, ns, desktop, claim) {
	const not = new Set(
		(s.desktops?.unlisted ?? []).filter((u) => u.namespace === ns).map((u) => u.resource),
	);
	const desktops = !not.has('vdiinstances');
	const weighed = desktops && !not.has('vdiclaims') && claim ? claim : '';
	const pool = findDesktop(s, ns, desktop)?.pool;
	return {
		namespace: ns,
		desktop,
		claim: weighed || undefined,
		restart: desktops,
		power: !!weighed,
		release: !!weighed && !!pool,
		...(pool && s.desktopCapabilities?.[`${ns}/${pool}`]),
		...s.desktopCapabilities?.[`${ns}/${desktop}`],
	};
}

const newestFirst = (a, b) => (b.created ?? '').localeCompare(a.created ?? '');

// The caller's verdicts (GET /api/capabilities): everything allowed, unless
// the scenario's `capabilities` narrows a namespace (by name, or `default`).
// A namespace the frame denies authoring denies every staged change; one the
// frame carries no verdict for answers 503, a review that did not complete.
const allowAll = { create: true, update: true, delete: true };
const denyAll = { create: false, update: false, delete: false };
function namespaceCaps(s, project, ns) {
	const author = project.namespaces.find((n) => n.namespace === ns)?.canAuthor !== false;
	const objects = author ? allowAll : denyAll;
	const override = s.capabilities?.[ns] ?? s.capabilities?.default;
	return {
		namespace: ns,
		vm: objects,
		resync: true,
		restart: true,
		migrate: true,
		pause: true,
		unpause: true,
		console: true,
		snapshotTake: true,
		snapshotRestore: true,
		snapshotDelete: true,
		clone: true,
		dataVolumeCreate: true,
		bootImageCreate: true,
		bootImageImport: true,
		bootImageDelete: true,
		network: objects,
		networkAttachment: objects,
		networkPolicy: objects,
		egressFirewall: objects,
		desktopPool: objects,
		desktop: objects,
		repoRead: true,
		...override,
		project: {
			name: project.name,
			repoRead: true,
			templateEdit: author,
			newNamespace: true,
			adopt: author,
			grantAdmin: author,
			release: !project.repo,
			syncAccess: author && !!project.repo,
			publishing: false,
			...override?.project,
		},
	};
}
// A metrics view the server could not fill: 200 with the reason and no
// numbers, as the server answers since metrics tenancy (alarms keep their 503).
function metricsWithout(reason) {
	const none = { used: 0, total: 0 };
	return {
		cluster: {
			updated: 0,
			cpu: none,
			memory: none,
			storage: none,
			topCpu: [],
			topMemory: [],
			unavailable: reason,
		},
		hosts: { updated: 0, workers: 0, mean: 0, nodes: [], unavailable: reason },
		capacity: { updated: 0, nodes: [], unavailable: reason },
		charts: { range: '1h', charts: [], unavailable: reason },
		usage: {
			updated: 0,
			cpu: { used: 0 },
			memory: { used: 0 },
			storage: { used: 0 },
			unavailable: reason,
		},
		network: { network: '', window: '1h', vms: [], unavailable: reason },
	};
}

// The cluster verdicts follow the scenario's /api/networks signals, which the
// server derives from the same checks, so a scenario narrows both at once.
function clusterCaps(s) {
	const n = s.networks ?? {};
	const c = n.caps ?? {};
	const objects = (on) => (on ? allowAll : denyAll);
	return {
		platform: !!n.canManage,
		platformRead: !!c.platform,
		network: objects(n.canManage),
		uplink: objects(c.uplink),
		egressIP: objects(c.egressIP),
		externalRoute: objects(c.externalRoute),
		adminNetworkPolicy: objects(c.adminNetworkPolicy),
		baselineAdminNetworkPolicy: objects(c.adminNetworkPolicy),
		desktopClass: objects(n.canManage),
		namespaceCreate: !!c.namespace,
		vmNetwork: !!c.namespace,
		projectNetwork: !!c.namespace,
		grantAdmin: !!c.namespace,
		sharedLibrary: !!n.canManage,
		drsEnable: !!s.rebalancing?.canManage,
		drsPSI: !!s.rebalancing?.canPSI,
		drsDisable: !!s.rebalancing?.canManage,
		oauthClient: !!n.canManage,
		adminObjects: false,
		forgeAdmin: false,
		imageUpload: true,
		uploadProxy: `http://localhost:${port}/__fixture/proxy`,
		hosts: true,
		...s.capabilities?.cluster,
	};
}

async function handleStorage(req, res, url) {
	const path = url.pathname;
	const s = state.scenario;
	const listing = (v) =>
		v === null ? sendText(res, 503, 'cluster read failed') : sendJSON(res, 200, v ?? []);
	if (path === '/api/storage/snapshots') return listing(s.storageSnapshots);
	if (path === '/api/capabilities') {
		const deskNs = url.searchParams.get('desktops');
		if (deskNs) {
			const name = url.searchParams.get('desktop');
			const claim = url.searchParams.get('claim') ?? '';
			if (!projectOf(deskNs))
				return sendText(res, 404, 'namespace not found in any visible project');
			if (!name) return sendText(res, 400, 'invalid request: name the desktop');
			const desk = findDesktop(s, deskNs, name);
			if (!desk) return sendText(res, 404, `not found: desktop ${deskNs}/${name}`);
			const caps = desktopCaps(s, deskNs, name, claim);
			if (caps.claim && holder(s, desk)?.name !== claim)
				return sendText(res, 404, `not found: claim ${claim} does not hold ${name}`);
			return sendJSON(res, 200, { desktops: caps });
		}
		const ns = url.searchParams.get('namespace');
		if (!ns) return sendJSON(res, 200, { cluster: clusterCaps(s) });
		const p = projectOf(ns);
		if (!p) return sendText(res, 404, 'namespace not found in any visible project');
		if (p.repo && !('canAuthor' in p.namespaces.find((n) => n.namespace === ns)))
			return sendText(res, 503, 'access review failed');
		return sendJSON(res, 200, { namespace: namespaceCaps(s, p, ns) });
	}
	if (path === '/api/storage/claims') return listing(s.storageClaims);

	let m = path.match(/^\/api\/vms\/([^/]+)\/([^/]+)\/snapshots$/);
	if (m) {
		const [, ns, vmName] = m;
		if (req.method === 'GET')
			return sendJSON(
				res,
				200,
				(s.storageSnapshots ?? [])
					.filter((x) => x.namespace === ns && x.vm === vmName)
					.sort(newestFirst),
			);
		if (req.method === 'POST') {
			const body = await readBody(req);
			const name =
				body?.name || `${vmName}-${new Date().toISOString().replace(/\D/g, '').slice(0, 14)}`;
			const vmObj = findVM(ns, vmName);
			s.storageSnapshots = [
				{
					namespace: ns,
					vm: vmName,
					name,
					created: new Date().toISOString(),
					phase: 'Succeeded',
					readyToUse: true,
					volumes: (vmObj?.disks ?? [])
						.filter((d) => d.type === 'dataVolume' || d.type === 'pvc')
						.map((d) => d.name),
				},
				...(s.storageSnapshots ?? []),
			];
			return sendJSON(res, 200, { name });
		}
	}
	m = path.match(/^\/api\/vms\/([^/]+)\/([^/]+)\/snapshots\/([^/]+)(\/restore)?$/);
	if (m) {
		const [, ns, , snapName, restore] = m;
		if (restore && req.method === 'POST') {
			res.writeHead(204);
			return res.end();
		}
		if (!restore && req.method === 'DELETE') {
			s.storageSnapshots = (s.storageSnapshots ?? []).filter(
				(x) => !(x.namespace === ns && x.name === snapName),
			);
			res.writeHead(204);
			return res.end();
		}
	}

	if (path === '/api/uploads' && req.method === 'POST') {
		const body = await readBody(req);
		if (!body?.namespace || !body?.name || !body?.size)
			return sendText(res, 400, 'namespace, name and size are required');
		if (!projectOf(body.namespace))
			return sendText(res, 404, 'namespace not found in any visible project');
		state.uploads.set(`${body.namespace}/${body.name}`, 'UploadReady');
		// A boot image joins the catalog New VM reads.
		if (body.bootImage)
			s.options = {
				...s.options,
				osImages: [
					...s.options.osImages,
					{ name: body.name, namespace: body.namespace, ready: true, removable: true },
				],
			};
		return sendJSON(res, 200, {
			namespace: body.namespace,
			name: body.name,
			...(body.bootImage ? { image: `${body.namespace}/${body.name}` } : {}),
		});
	}
	// ── imports: a boot image the cluster downloads ──
	// Answers as the server does: the same checks before anything is made, a
	// DataSource naming the source without its query string, then CDI's
	// import phases one status poll at a time. A source naming "unreachable"
	// never lands: the importer fails and retries, as CDI does.
	if (path === '/api/imports' && req.method === 'POST') {
		const body = await readBody(req);
		if (!body?.namespace || !body?.name || !body?.size)
			return sendText(res, 400, 'namespace, name and size are required');
		const src = String(body.source ?? '');
		const bad =
			!src || /\s/.test(src)
				? 'is required and may not contain spaces'
				: body.kind === 'url'
					? !/^https?:\/\/[^/?#@]+/i.test(src) && 'must be an http or https URL'
					: body.kind === 'registry'
						? /:\/\//.test(src.replace(/^docker:\/\//i, '')) && 'must be an image reference'
						: 'kind must be "url" or "registry"';
		if (bad) return sendText(res, 400, `invalid: the source ${bad}`);
		if (!projectOf(body.namespace))
			return sendText(res, 404, 'namespace not found in any visible project');
		const key = `${body.namespace}/${body.name}`;
		if (state.uploads.has(key))
			return sendText(res, 409, `datavolumes "${body.name}" already exists`);
		const unreachable = src.includes('unreachable');
		// A source naming "corrupt" downloads, then fails for good.
		const corrupt = src.includes('corrupt');
		state.uploads.set(key, {
			phases: unreachable
				? ['ImportScheduled', 'ImportInProgress']
				: corrupt
					? ['ImportScheduled', 'ImportInProgress', 'Failed']
					: ['ImportScheduled', 'ImportInProgress', 'ImportInProgress', 'Succeeded'],
			at: 0,
			error: unreachable
				? `Unable to connect to http data source: Get "${src.split('?')[0]}": dial tcp: lookup unreachable.example: no such host`
				: corrupt
					? 'Unable to process data: qemu-img: Could not open the image: not in a known disk format'
					: '',
		});
		const shown = src.replace(/^docker:\/\//i, '').split(/[?#]/)[0];
		s.options = {
			...s.options,
			osImages: [
				...s.options.osImages,
				{
					name: body.name,
					namespace: body.namespace,
					ready: !unreachable && !corrupt,
					removable: true,
					import: { kind: body.kind, source: shown },
				},
			],
		};
		return sendJSON(res, 200, {
			namespace: body.namespace,
			name: body.name,
			image: `${body.namespace}/${body.name}`,
		});
	}

	// ── boot image delete: one that never finished ──
	// Refuses as the server does: a caller without the right, one it cannot
	// find, one dotvirt did not add, a ready one. Else the catalog and the
	// status read drop it.
	m = path.match(/^\/api\/images\/([^/]+)\/([^/]+)$/);
	if (m && req.method === 'DELETE') {
		const [ns, name] = [decodeURIComponent(m[1]), decodeURIComponent(m[2])];
		const p = projectOf(ns);
		if (!p) return sendText(res, 404, 'namespace not found in any visible project');
		if (!namespaceCaps(s, p, ns).bootImageDelete)
			return sendText(res, 403, `forbidden: you may not delete boot images in ${ns}`);
		const img = s.options.osImages.find((i) => i.namespace === ns && i.name === name);
		if (!img) return sendText(res, 404, `datasources.cdi.kubevirt.io "${name}" not found`);
		if (!img.removable)
			return sendText(
				res,
				409,
				`conflict: ${name} is not a boot image the console added (it points at another disk); nothing was removed`,
			);
		if (img.ready)
			return sendText(
				res,
				409,
				`conflict: ${name} is ready, and only an unfinished boot image is deleted here; nothing was removed`,
			);
		const key = `${ns}/${name}`;
		s.options = { ...s.options, osImages: s.options.osImages.filter((i) => i !== img) };
		state.uploads.delete(key);
		if (s.imageStatus?.[key]) s.imageStatus = { ...s.imageStatus, [key]: undefined };
		return sendJSON(res, 200, {});
	}

	m = path.match(/^\/api\/uploads\/([^/]+)\/([^/]+)(\/token)?$/);
	if (m) {
		const key = `${m[1]}/${m[2]}`;
		const entry = state.uploads.get(key);
		// A scenario's own unfinished boot images answer one fixed status.
		if (!entry && !m[3] && s.imageStatus?.[key]) return sendJSON(res, 200, s.imageStatus[key]);
		if (!entry) return sendText(res, 404, 'not found: upload');
		if (typeof entry === 'object' && !m[3]) {
			const phase = entry.phases[Math.min(entry.at++, entry.phases.length - 1)];
			return sendJSON(res, 200, {
				phase,
				ready: false,
				progress: phase === 'ImportInProgress' ? '42.0%' : phase === 'Succeeded' ? '100.0%' : 'N/A',
				...(entry.error && phase !== 'ImportScheduled' ? { error: entry.error } : {}),
			});
		}
		const phase = entry;
		if (m[3] && req.method === 'POST')
			return sendJSON(res, 200, {
				token: 'fixture-upload-token',
				uploadUrl: `http://localhost:${port}/__fixture/upload/${encodeURIComponent(key)}`,
			});
		if (!m[3])
			return sendJSON(res, 200, { phase, ready: phase === 'UploadReady', progress: '100.0%' });
	}
	return undefined;
}

// ── control plane ──────────────────────────────────────────────────────────────

function handleControl(req, res, url) {
	const path = url.pathname;
	if (path === '/__fixture/scenario' && req.method === 'GET') {
		return sendJSON(res, 200, { scenario: state.scenario.name });
	}
	if (path === '/__fixture/provider-starts' && req.method === 'GET') {
		return sendJSON(res, 200, { starts: state.providerStarts ?? 0 });
	}
	if (path === '/__fixture/forge-connects' && req.method === 'GET') {
		return sendJSON(res, 200, { connects: state.forge.connects });
	}
	// The forge's authorize page, which the user leaves unanswered.
	if (path === '/__fixture/forge/authorize' && req.method === 'GET') {
		res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
		return res.end('<!doctype html><title>Forge</title><h1>Authorize the console?</h1>');
	}
	let m = path.match(/^\/__fixture\/scenario\/([a-z]+)$/);
	if (m && req.method === 'POST') {
		const next = scenarios[m[1]];
		if (!next) return sendText(res, 404, `no scenario ${m[1]}`);
		// Deep clone: endpoints that mutate scenario state (release) must never
		// pollute the shared definitions across tests.
		state.scenario = structuredClone(next);
		state.staged.clear();
		state.fail.clear();
		state.uploads.clear();
		state.proxyDown = false;
		state.providerStarts = 0;
		state.forge = freshForge(0);
		broadcastInventory();
		return sendJSON(res, 200, { scenario: next.name });
	}
	if (path === '/__fixture/ws-drop' && req.method === 'POST') {
		for (const ws of state.sockets) ws.terminate();
		return sendJSON(res, 200, { dropped: true });
	}
	// DeskuBe rolls out every restart asked for: each desktop's status.restart
	// meets its request.
	if (path === '/__fixture/desktops-rollout' && req.method === 'POST') {
		const s = state.scenario;
		for (const desk of [
			...(s.desktops?.pools ?? []).flatMap((p) => p.desktops),
			...(s.desktops?.desktops ?? []),
		])
			delete desk.restarting;
		s.inventory.desktopsVersion = (s.inventory.desktopsVersion ?? 0) + 1;
		broadcastInventory();
		return sendJSON(res, 200, { rolledOut: true });
	}
	m = path.match(/^\/__fixture\/vm\/([^/]+)\/([^/]+)$/);
	if (m && req.method === 'POST') {
		const vm = findVM(m[1], m[2]);
		if (!vm) return sendText(res, 404, 'vm not found');
		return void readBody(req).then((fields) => {
			Object.assign(vm, fields);
			broadcastInventory();
			sendJSON(res, 200, vm);
		});
	}
	if (path === '/__fixture/inventory' && req.method === 'POST') {
		return void readBody(req).then((fields) => {
			Object.assign(state.scenario.inventory, fields);
			broadcastInventory();
			sendJSON(res, 200, { ok: true });
		});
	}
	m = path.match(/^\/__fixture\/project\/([^/]+)$/);
	if (m && req.method === 'POST') {
		const p = state.scenario.inventory.projects.find((x) => x.name === m[1]);
		if (!p) return sendText(res, 404, 'project not found');
		return void readBody(req).then((fields) => {
			Object.assign(p, fields);
			broadcastInventory();
			sendJSON(res, 200, { name: p.name });
		});
	}
	m = path.match(/^\/__fixture\/namespace\/([^/]+)$/);
	if (m && req.method === 'POST') {
		const n = state.scenario.inventory.projects
			.flatMap((p) => p.namespaces)
			.find((x) => x.namespace === m[1]);
		if (!n) return sendText(res, 404, 'namespace not found');
		return void readBody(req).then((fields) => {
			Object.assign(n, fields);
			broadcastInventory();
			sendJSON(res, 200, n);
		});
	}
	m = path.match(/^\/__fixture\/caps\/([^/]+)$/);
	if (m && req.method === 'POST') {
		const s = state.scenario;
		return void readBody(req).then((fields) => {
			s.capabilities = { ...s.capabilities, [m[1]]: { ...s.capabilities?.[m[1]], ...fields } };
			s.inventory.tasksVersion = (s.inventory.tasksVersion ?? 0) + 1;
			broadcastInventory();
			sendJSON(res, 200, s.capabilities[m[1]]);
		});
	}
	m = path.match(/^\/__fixture\/ws-refuse\/(\d+)$/);
	if (m && req.method === 'POST') {
		state.wsRefuse = Number(m[1]);
		return sendJSON(res, 200, { refuse: state.wsRefuse });
	}
	// The upload proxy's health, which the browser asks before an upload. Down,
	// it drops the connection: the browser's fetch fails as on an untrusted
	// certificate.
	if (path === '/__fixture/proxy/healthz' && req.method === 'GET') {
		if (state.proxyDown) return req.socket.destroy();
		return sendText(res, 200, 'OK');
	}
	m = path.match(/^\/__fixture\/proxy-down\/([01])$/);
	if (m && req.method === 'POST') {
		state.proxyDown = m[1] === '1';
		return sendJSON(res, 200, { down: state.proxyDown });
	}
	// The upload proxy the browser streams an image to: the bytes are dropped,
	// the upload then reads as imported.
	m = path.match(/^\/__fixture\/upload\/(.+)$/);
	if (m && req.method === 'POST') {
		const key = decodeURIComponent(m[1]);
		req.resume();
		req.on('end', () => {
			if (state.uploads.has(key)) state.uploads.set(key, 'Succeeded');
			res.writeHead(200);
			res.end();
		});
		return;
	}
	m = path.match(/^\/__fixture\/fail\/([a-z]+)\/(\d+)$/);
	if (m && req.method === 'POST') {
		state.fail.set(m[1], Number(m[2]));
		return sendJSON(res, 200, { plane: m[1], fail: Number(m[2]) });
	}
	m = path.match(/^\/__fixture\/logout-status\/(\d+)$/);
	if (m && req.method === 'POST') {
		state.logoutStatus = Number(m[1]);
		return sendJSON(res, 200, { logoutStatus: state.logoutStatus });
	}
	m = path.match(/^\/__fixture\/login-status\/(\d+)$/);
	if (m && req.method === 'POST') {
		state.loginStatus = Number(m[1]);
		return sendJSON(res, 200, { loginStatus: state.loginStatus });
	}
	return sendText(res, 404, 'unknown fixture control');
}

// ── static SPA + dispatch ──────────────────────────────────────────────────────

function serveStatic(req, res, url) {
	const clean = normalize(url.pathname).replace(/^(\.\.[/\\])+/, '');
	const file = join(buildDir, clean);
	if (!existsSync(file) || statSync(file).isDirectory()) return serveShell(res);
	res.writeHead(200, { 'Content-Type': MIME[extname(file)] ?? 'application/octet-stream' });
	createReadStream(file).pipe(res);
}

// The shell dressed as dotvirt's server dresses it (branding.Settings.Shell):
// the title, the logo as the icon, the stylesheet after the console's own,
// and the branding block.
function serveShell(res) {
	const info = state.scenario.branding?.info ?? {};
	const esc = (v) => v.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
	const block = JSON.stringify(info).replace(/</g, '\\u003c').replace(/>/g, '\\u003e');
	const head =
		`<title>${esc(info.productName || 'dotvirt')}</title>` +
		(info.logo ? '<link rel="icon" href="/api/branding/logo">' : '') +
		(info.theme ? '<link rel="stylesheet" href="/api/branding/theme.css">' : '') +
		`<script type="application/json" id="dotvirt-branding">${block}</script>`;
	const index = readFileSync(join(buildDir, 'index.html'), 'utf8');
	res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-cache' });
	res.end(index.replace('</head>', head + '</head>'));
}

const server = createServer((req, res) => {
	const url = new URL(req.url, `http://localhost:${port}`);
	if (url.pathname.startsWith('/__fixture/')) return handleControl(req, res, url);
	if (url.pathname.startsWith('/api/')) {
		handleAPI(req, res, url).catch((e) => {
			console.error(e);
			sendText(res, 500, 'fixture: the handler failed, see its log');
		});
		return;
	}
	serveStatic(req, res, url);
});

const wss = new WebSocketServer({ noServer: true });
server.on('upgrade', (req, socket, head) => {
	const url = new URL(req.url, `http://localhost:${port}`);
	if (url.pathname !== '/api/inventory/stream') return socket.destroy();
	if (state.wsRefuse > 0) {
		// Simulate a backend deploy/blip: the handshake dies before the socket
		// ever opens, the client's session-probe path decides reconnect vs logout.
		state.wsRefuse--;
		return socket.destroy();
	}
	if (!(req.headers.cookie ?? '').includes(COOKIE)) {
		socket.write('HTTP/1.1 401 Unauthorized\r\n\r\n');
		return socket.destroy();
	}
	wss.handleUpgrade(req, socket, head, (ws) => {
		state.sockets.add(ws);
		ws.on('close', () => state.sockets.delete(ws));
		ws.send(inventoryFrame());
	});
});

server.listen(port, () =>
	console.log(`fixture: ${state.scenario.name} on http://localhost:${port}`),
);
