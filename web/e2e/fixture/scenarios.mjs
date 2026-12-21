import { createNetworks, createTemplates } from './create.mjs';

// Scenario states for the fixture API server. Each scenario is a full backend
// state the UI can be pointed at — including the corner-case states a live
// cluster is almost never in (standing sync failures, degraded planes, huge
// fleets). Shapes mirror src/lib/model.gen.ts; the UI is the contract's judge.

import { scaleScenario } from './scale.mjs';

const now = () => new Date();
const iso = (minsAgo) => new Date(now().getTime() - minsAgo * 60_000).toISOString();

/** @returns {import('../../src/lib/model.gen').VM} */
function vm(namespace, name, over = {}) {
	return {
		namespace,
		name,
		power: 'On',
		cpuCores: 2,
		memory: '4Gi',
		labels: { app: name },
		disks: [{ name: 'rootdisk', type: 'dataVolume', size: '20Gi' }],
		networks: [{ name: 'default', network: 'pod' }],
		sourceFile: `vms/${name}.yaml`,
		phase: 'Running',
		guestIP: '10.128.0.10',
		ips: ['10.128.0.10'],
		nodeName: 'worker-1',
		os: 'Fedora Linux 42',
		vcpus: 2,
		startedAt: iso(240),
		sync: 'Synced',
		health: 'Healthy',
		...over,
	};
}

const options = {
	instancetypes: [
		{ name: 'u1.small', cpu: 1, memory: '2Gi' },
		{ name: 'u1.medium', cpu: 2, memory: '4Gi' },
		{ name: 'u1.large', cpu: 4, memory: '8Gi' },
	],
	preferences: [{ name: 'fedora' }, { name: 'windows.11', minCPU: 2, minMemory: '4Gi' }],
	osImages: [
		{ name: 'fedora-42', namespace: 'dotvirt-images', ready: true },
		{ name: 'debian-13', namespace: 'dotvirt-images', ready: false },
	],
	networks: [{ name: 'lan-101', namespace: 'web-prod' }],
	storageClasses: [{ name: 'fast-ssd', default: true }, { name: 'bulk-hdd' }],
};

// The Storage section's fact sheet: one local (per-node capacity, RWO) and
// one shared class, so the summary shows both live-migration verdicts.
const storageClasses = [
	{
		name: 'bulk-hdd',
		provisioner: 'nfs.csi.k8s.io',
		reclaimPolicy: 'Delete',
		bindingMode: 'Immediate',
		expandable: true,
		created: iso(200 * 1440),
		snapshotClass: 'bulk-hdd-snap',
		profile: {
			accessModes: ['ReadWriteMany'],
			volumeMode: 'Filesystem',
			shared: true,
			cloneStrategy: 'copy',
			recognized: true,
		},
	},
	{
		name: 'fast-ssd',
		default: true,
		description: 'NVMe pool',
		provisioner: 'topolvm.io',
		reclaimPolicy: 'Delete',
		bindingMode: 'WaitForFirstConsumer',
		expandable: true,
		created: iso(200 * 1440),
		snapshotClass: 'fast-ssd',
		profile: {
			accessModes: ['ReadWriteOnce'],
			volumeMode: 'Block',
			cloneStrategy: 'snapshot',
			recognized: true,
		},
		free: 3.2e12,
		segments: [
			{ topology: 'worker-1', free: 1.1e12 },
			{ topology: 'worker-2', free: 2.1e12 },
		],
	},
];

const networks = {
	networks: [
		{
			name: 'web-net',
			kind: 'default',
			scope: 'project',
			namespace: 'web-prod',
			subnets: ['192.168.10.0/24'],
			attachRef: 'web-prod/web-net',
			backing: 'UserDefinedNetwork',
			topology: 'Layer2',
			sync: 'Synced',
		},
		{
			name: 'lan-101',
			kind: 'vlan',
			scope: 'shared',
			vlan: 101,
			uplink: 'physnet',
			attachRef: 'lan-101',
			backing: 'ClusterUserDefinedNetwork',
			topology: 'Localnet',
			namespaces: ['web-prod', 'db-prod'],
			sync: 'Synced',
		},
	],
	uplinks: [
		{ name: 'default', bridge: 'br-ex', builtin: true, nodeCount: 3 },
		{
			name: 'physnet',
			bridge: 'br-physnet',
			nodes: ['worker-1', 'worker-2'],
			nodeCount: 2,
			ports: ['eno2'],
			status: 'Available',
		},
	],
	physicalAdapters: [
		{
			name: 'eno1',
			node: 'worker-1',
			type: 'ethernet',
			state: 'up',
			mtu: 1500,
			role: 'cluster-uplink',
		},
		{ name: 'eno2', node: 'worker-1', type: 'ethernet', state: 'up', mtu: 9000, role: 'enslaved' },
	],
	nmstatePresent: true,
	canManage: true,
	caps: {
		uplink: true,
		namespace: true,
		egressIP: true,
		externalRoute: true,
		adminNetworkPolicy: true,
		platform: true,
	},
};

const policies = {
	policies: [
		{
			name: 'allow-web-to-db',
			kind: 'dfw',
			namespace: 'db-prod',
			backing: 'NetworkPolicy',
			target: 'app=db-1',
			rules: [{ direction: 'Ingress', action: 'Allow', peer: 'app=web-1', ports: 'TCP/5432' }],
			sync: 'Synced',
		},
		{
			name: 'deny-lateral',
			kind: 'admin',
			backing: 'AdminNetworkPolicy',
			priority: 10,
			target: 'all namespaces',
			rules: [{ direction: 'Ingress', action: 'Deny', peer: 'any', ports: '' }],
			sync: 'Synced',
		},
	],
};

const nodes = [
	{ name: 'worker-1', ready: true },
	{ name: 'worker-2', ready: true },
	{ name: 'worker-3', ready: true, unschedulable: true, maintenance: true },
];

function clusterSummary(vmCount) {
	return {
		updated: Math.floor(now().getTime() / 1000),
		cpu: { used: 9.5, allocated: vmCount * 2, total: 48, spark: [8, 9, 9.5, 10, 9.5] },
		memory: {
			used: 34e9,
			allocated: vmCount * 4e9,
			total: 192e9,
			spark: [30e9, 32e9, 34e9, 33e9, 34e9],
		},
		// Zero-of-zero on an empty scope: the ring must read "no data".
		storage: vmCount ? { used: 210e9, total: 2e12 } : { used: 0, total: 0 },
		// Lowercase keys, like the kubevirt_vmi_info-derived map; stopped is the
		// backend's snapshot overlay (VM objects without an instance).
		vms: { running: Math.max(vmCount - 1, 0), stopped: Math.min(vmCount, 1) },
		topCpu: [{ namespace: 'web-prod', name: 'web-1', value: 0.76 }], // cores in use
		topMemory: [{ namespace: 'db-prod', name: 'db-1', value: 3.1e9 }],
	};
}

const hostLoad = {
	updated: Math.floor(now().getTime() / 1000),
	workers: 3,
	mean: 31,
	nodes: [
		{ node: 'worker-1', pct: 52, mem: 61 },
		{ node: 'worker-2', pct: 28, mem: 40 },
		{ node: 'worker-3', pct: 13, mem: 22, unschedulable: true },
	],
};

const hostCapacity = {
	updated: Math.floor(now().getTime() / 1000),
	nodes: [
		{
			node: 'worker-1',
			cpuAllocatable: 16,
			vcpuAllocated: 10,
			memAllocatable: 64e9,
			memAllocated: 24e9,
		},
		{
			node: 'worker-2',
			cpuAllocatable: 16,
			vcpuAllocated: 6,
			memAllocatable: 64e9,
			memAllocated: 12e9,
		},
		{
			node: 'worker-3',
			cpuAllocatable: 16,
			vcpuAllocated: 2,
			memAllocatable: 64e9,
			memAllocated: 6e9,
		},
	],
};

function vmMetrics(range = '1h') {
	const times = Array.from(
		{ length: 30 },
		(_, i) => Math.floor(now().getTime() / 1000) - (29 - i) * 120,
	);
	const wave = (base, amp) => times.map((_, i) => base + amp * Math.sin(i / 4));
	return {
		range,
		charts: [
			{
				key: 'cpu',
				title: 'CPU usage',
				unit: '%',
				times,
				series: [{ name: 'usage', values: wave(35, 12) }],
			},
			{
				key: 'mem',
				title: 'Memory',
				unit: 'bytes',
				stacked: true,
				times,
				series: [
					{ name: 'used', values: wave(2.1e9, 4e8) },
					{ name: 'cached', values: wave(0.9e9, 2e8) },
				],
			},
			{
				key: 'net',
				title: 'Network throughput',
				unit: 'Bps',
				times,
				series: [
					{ name: 'rx', values: wave(3e6, 2e6) },
					{ name: 'tx', values: wave(1e6, 6e5) },
				],
			},
		],
	};
}

const vmUsage = {
	updated: Math.floor(now().getTime() / 1000),
	cpu: { used: 34, total: 100, spark: [28, 31, 34, 30, 34] },
	memory: { used: 2.4e9, total: 4.29e9, spark: [2.1e9, 2.3e9, 2.4e9] },
	storage: { used: 8.2e9, total: 21.5e9 },
};

// ── networking: the Networking section's catalog, rules and history ──────────
// One picture of the networking states the Map, the network page and the
// firewall show: project networks, shared overlays, VLAN networks, rules on
// both sides of a network, a range reused by isolated networks; drift adds an
// uplink failing on one host, scale an overlap that is a problem. Rule texts
// are what the server renders from the typed rules.

const netCatalog = {
	...networks,
	networks: [
		{
			name: 'web-net',
			kind: 'default',
			scope: 'project',
			namespace: 'web-prod',
			subnets: ['10.40.0.0/16'],
			attachRef: 'web-prod/web-net',
			backing: 'UserDefinedNetwork',
			topology: 'Layer3',
			sourceFile: 'networks/web-net.yaml',
			sync: 'Synced',
		},
		{
			name: 'internal-l2',
			kind: 'internal',
			scope: 'project',
			namespace: 'batch-prod',
			subnets: ['10.20.9.0/24'],
			attachRef: 'batch-prod/internal-l2',
			backing: 'UserDefinedNetwork',
			topology: 'Layer2',
			sourceFile: 'networks/internal-l2.yaml',
			sync: 'Synced',
		},
		{
			name: 'blue-secondary',
			kind: 'internal',
			scope: 'shared',
			subnets: ['10.222.1.0/24'],
			attachRef: 'blue-secondary',
			backing: 'ClusterUserDefinedNetwork',
			topology: 'Layer2',
			namespaces: ['web-prod', 'db-prod', 'batch-prod'],
			sourceFile: 'networks/blue-secondary.yaml',
			sync: 'Synced',
		},
		{
			name: 'green-secondary',
			kind: 'internal',
			scope: 'shared',
			subnets: ['10.222.2.0/24'],
			attachRef: 'green-secondary',
			backing: 'ClusterUserDefinedNetwork',
			topology: 'Layer2',
			namespaces: ['web-prod'],
			sourceFile: 'networks/green-secondary.yaml',
			sync: 'Synced',
		},
		{ ...networks.networks[1], sourceFile: 'networks/lan-101.yaml' },
		// The create sheet's networks: an overlapping pair in two namespaces
		// (isolated, so never an issue) and one with no range.
		...createNetworks,
		// A raw attachment in a tenant namespace: platform tier, never adoptable
		// into the project's repo.
		{
			name: 'legacy-l2',
			kind: 'internal',
			scope: 'project',
			namespace: 'web-prod',
			attachRef: 'web-prod/legacy-l2',
			backing: 'NetworkAttachmentDefinition',
			topology: 'layer2',
		},
		{
			name: 'dc-vlan-net',
			kind: 'vlan',
			scope: 'shared',
			vlan: 100,
			uplink: 'dc-vlan',
			attachRef: 'dc-vlan-net',
			backing: 'ClusterUserDefinedNetwork',
			topology: 'Localnet',
			namespaces: ['batch-prod', 'db-prod'],
			sourceFile: 'networks/dc-vlan-net.yaml',
			sync: 'Synced',
		},
	],
	uplinks: [
		{
			name: 'default',
			bridge: 'br-ex',
			builtin: true,
			nodes: ['worker-1', 'worker-2', 'worker-3'],
			nodeCount: 3,
		},
		{
			name: 'physnet',
			bridge: 'br-physnet',
			nodes: ['worker-1', 'worker-2'],
			nodeCount: 2,
			policy: 'uplink-physnet',
			sourceFile: 'uplinks/physnet.yaml',
			sync: 'Synced',
		},
		{
			name: 'dc-vlan',
			bridge: 'br-dc',
			nodes: ['worker-1', 'worker-2', 'worker-3'],
			nodeCount: 3,
			policy: 'uplink-dc-vlan',
			sourceFile: 'uplinks/dc-vlan.yaml',
			sync: 'Synced',
		},
	],
};

// The same catalog in trouble: the dc-vlan uplink failing on one host, and
// team-web's repo declaring the raw attachment only the platform may hold.
const netTrouble = {
	...netCatalog,
	networks: netCatalog.networks.map((n) =>
		n.name === 'legacy-l2' ? { ...n, sourceFile: 'networks/legacy-l2.yaml' } : n,
	),
	uplinks: netCatalog.uplinks.map((u) =>
		u.name === 'dc-vlan'
			? {
					...u,
					failures: [
						{
							node: 'worker-2',
							reason: 'FailedToConfigure',
							message:
								'error reconciling NodeNetworkConfigurationPolicy: VerificationError on br-dc',
						},
					],
				}
			: u,
	),
};

const netPolicies = {
	policies: [
		{
			name: 'deny-lateral',
			kind: 'admin',
			backing: 'AdminNetworkPolicy',
			priority: 10,
			target: 'all namespaces',
			applies: 'every namespace',
			rules: [
				{
					direction: 'Ingress',
					action: 'Deny',
					peer: 'ns any',
					text: 'Blocks all traffic from VMs in any namespace.',
				},
			],
			sourceFile: 'policies/deny-lateral.yaml',
			sync: 'Synced',
		},
		{
			name: 'allow-web-to-db',
			kind: 'dfw',
			namespace: 'db-prod',
			backing: 'NetworkPolicy',
			target: 'app=db-1',
			applies: 'VMs labeled app=db-1 in db-prod',
			isolation: 'Blocks other incoming traffic.',
			rules: [
				{
					direction: 'Ingress',
					action: 'Allow',
					peer: 'ns web-prod pods app=web-1',
					ports: 'TCP/5432',
					text: 'Accepts TCP 5432 from VMs labeled app=web-1 in web-prod.',
				},
			],
			sourceFile: 'policies/allow-web-to-db.yaml',
			sync: 'Synced',
		},
		{
			name: 'allow-https',
			kind: 'dfw',
			namespace: 'web-prod',
			backing: 'NetworkPolicy',
			target: 'all pods',
			applies: 'every VM in web-prod',
			isolation: 'Blocks other incoming traffic.',
			rules: [
				{
					direction: 'Ingress',
					action: 'Allow',
					peer: 'pods any',
					ports: 'TCP/443',
					text: 'Accepts TCP 443 from VMs in web-prod.',
				},
			],
			sourceFile: 'policies/allow-https.yaml',
			sync: 'Synced',
		},
		{
			name: 'default',
			kind: 'gateway',
			namespace: 'batch-prod',
			backing: 'EgressFirewall',
			applies: 'every VM in batch-prod',
			rules: [
				{
					direction: 'Egress',
					action: 'Allow',
					peer: 'mirror.example.com',
					ports: 'TCP/443',
					text: 'Can reach mirror.example.com on TCP 443.',
				},
				{
					direction: 'Egress',
					action: 'Deny',
					peer: '0.0.0.0/0',
					text: 'Cannot reach anything outside.',
				},
			],
			sourceFile: 'policies/egress.yaml',
			sync: 'Synced',
		},
		{
			name: 'web-egress',
			kind: 'egressip',
			backing: 'EgressIP',
			target: 'web-prod',
			applies: 'every VM in web-prod',
			namespaces: ['web-prod'],
			rules: [
				{
					direction: 'Egress',
					action: 'SNAT',
					peer: '192.0.2.10',
					text: 'Leaves with source IP 192.0.2.10.',
				},
			],
			sourceFile: 'egress/web-egress.yaml',
			sync: 'Synced',
		},
		{
			name: 'dmz-route',
			kind: 'route',
			backing: 'AdminPolicyBasedExternalRoute',
			target: 'batch-prod',
			applies: 'every VM in batch-prod',
			namespaces: ['batch-prod'],
			rules: [
				{
					direction: 'Egress',
					action: 'Route',
					peer: 'via 10.0.0.1',
					text: 'Leaves through 10.0.0.1.',
				},
			],
			sourceFile: 'egress/dmz-route.yaml',
			sync: 'Synced',
		},
	],
};

// The platform's own rules on a real cluster: each lets any namespace reach
// its own VMs, so every network matches it without being named (wildcard).
const PLATFORM_RULES = [
	[
		'openshift-gitops',
		'app.kubernetes.io/name=openshift-gitops-application-controller',
		'TCP/8082',
	],
	['openshift-monitoring', 'app.kubernetes.io/name=prometheus', 'TCP/9091'],
	['openshift-dns', 'dns.operator.openshift.io/daemonset-dns=default', 'UDP/53'],
	[
		'openshift-ingress',
		'ingresscontroller.operator.openshift.io/deployment-ingresscontroller=default',
		'TCP/443',
	],
	['openshift-console', 'app=console', 'TCP/8443'],
	['openshift-operators', 'name=gitops-operator', 'TCP/8443'],
];
const platformWildcards = PLATFORM_RULES.map(([ns, target, ports]) => {
	const rule = {
		direction: 'Ingress',
		action: 'Allow',
		peer: 'ns any',
		ports,
		text: `Accepts ${ports.replace('/', ' ')} from VMs in any namespace.`,
	};
	return {
		policy: {
			name: 'allow-from-any-namespace',
			kind: 'dfw',
			namespace: ns,
			backing: 'NetworkPolicy',
			target,
			applies: `VMs labeled ${target} in ${ns}`,
			rules: [rule],
		},
		rule,
		text: `VMs in any namespace can reach VMs labeled ${target} in ${ns} on ${ports.replace('/', ' ')}.`,
		wildcard: true,
	};
});

// Rules elsewhere that name a network's VMs as their other end, by network key.
const netReaches = {
	'web-prod/web-net': [
		{
			policy: netPolicies.policies[1],
			rule: netPolicies.policies[1].rules[0],
			text: 'VMs labeled app=web-1 in web-prod can reach VMs labeled app=db-1 in db-prod on TCP 5432.',
			conditional: true,
		},
		...platformWildcards,
	],
	// A network whose namespace has no rule of its own: only the platform's.
	'batch-prod/udn-tcp-frontend': platformWildcards,
};

// Which extra NICs the base VMs carry, by "namespace/name".
const netNICs = {
	'web-prod/web-1': [{ name: 'lan', network: 'lan-101' }],
	'web-prod/web-2': [{ name: 'blue', network: 'blue-secondary' }],
	'batch-prod/batch-1': [
		{ name: 'l2', network: 'batch-prod/internal-l2' },
		{ name: 'dc', network: 'dc-vlan-net' },
	],
};

// The scale scenario's networking, in the shapes the server renders: rule
// sentences, the failing uplink's host, the rules naming web-net's VMs.
function sentence(r) {
	const ports = r.ports ? r.ports.replaceAll('/', ' ') : '';
	const peer = (r.peer ?? '')
		.replace(/^ns any$/, 'VMs in any namespace')
		.replace(/^namespace (.+)$/, 'VMs in $1')
		.replace(/^([\w.-]+=[\w.-]+)$/, 'VMs labeled $1');
	if (r.action === 'SNAT') return `Leaves with source IP ${r.peer}.`;
	if (r.action === 'Route') return `Leaves through ${r.peer.replace(/^via /, '')}.`;
	if (r.direction === 'Ingress')
		return `${r.action === 'Deny' ? 'Blocks' : 'Accepts'} ${ports || 'all traffic'} from ${peer}.`;
	return `${r.action === 'Deny' ? 'Cannot reach' : 'Can reach'} ${peer}${ports ? ` on ${ports}` : ''}.`;
}

function appliesOf(p) {
	const t = p.target ?? '';
	if (t === 'all namespaces') return 'every namespace';
	if (t === 'all VMs' || t === 'all pods') return `every VM in ${p.namespace}`;
	if (t.startsWith('namespace ')) return `every VM in ${t.slice(10)}`;
	return `VMs labeled ${t} in ${p.namespace}`;
}

function withScaleNetworking(sc) {
	const policies = sc.policies.policies.map((p) => {
		const rules = (p.rules ?? []).map((r) =>
			p.name === 'deny-lateral' ? { ...r, peer: 'ns any' } : r,
		);
		return {
			...p,
			applies: appliesOf(p),
			isolation: p.kind === 'dfw' ? 'Blocks other incoming traffic.' : undefined,
			rules: rules.map((r) => ({ ...r, text: sentence(r) })),
		};
	});
	const uplinks = sc.networks.uplinks.map((u) =>
		u.name === 'dc-vlan'
			? {
					...u,
					failures: [{ node: 'host-41', reason: 'FailedToConfigure', message: 'bond0 not found' }],
				}
			: u,
	);
	const toDB = policies.find((p) => p.name === 'allow-web-to-db');
	return {
		...sc,
		networks: { ...sc.networks, uplinks },
		policies: { policies },
		networkReaches: {
			'web-prod/web-net': [
				{
					policy: toDB,
					rule: toDB.rules[0],
					text: 'VMs labeled app=web in web-prod can reach VMs labeled app=db-1 in db-prod on TCP 5432.',
					conditional: true,
				},
				...platformWildcards,
			],
		},
	};
}

// The scale scenario's network attachments, as the options catalog lists
// them: one per project network with an attach ref, one per namespace a
// shared network is published to.
function withScaleAttachments(sc) {
	const nads = sc.networks.networks.flatMap((n) =>
		n.scope === 'shared'
			? (n.namespaces ?? []).map((namespace) => ({ name: n.name, namespace }))
			: n.attachRef?.includes('/')
				? [{ name: n.name, namespace: n.namespace }]
				: [],
	);
	return { ...sc, options: { ...sc.options, networks: nads } };
}

function withNetworking(sc) {
	for (const p of sc.inventory.projects)
		for (const ns of p.namespaces)
			for (const v of ns.vms) {
				const extra = netNICs[`${v.namespace}/${v.name}`];
				if (extra) v.networks = [...(v.networks ?? []), ...extra];
			}
	return { ...sc, networks: netCatalog, policies: netPolicies, networkReaches: netReaches };
}

// ── base: a small healthy fleet ────────────────────────────────────────────────

let base = {
	name: 'base',
	user: { username: 'admin', groups: ['dotvirt-admins'] },
	inventory: {
		projects: [
			{
				name: 'team-web',
				repo: 'https://forge.example/dotvirt/team-web.git',
				gitOps: { sync: 'Synced', health: 'Healthy', operation: 'Succeeded', revision: 'ab12cd3' },
				namespaces: [
					{
						namespace: 'web-prod',
						canAuthor: true,
						vms: [
							vm('web-prod', 'web-1'),
							vm('web-prod', 'web-2', {
								power: 'Off',
								phase: 'Stopped',
								guestIP: undefined,
								ips: undefined,
								nodeName: undefined,
								startedAt: undefined,
								os: undefined,
							}),
						],
					},
				],
			},
			{
				name: 'team-db',
				repo: 'https://forge.example/dotvirt/team-db.git',
				gitOps: { sync: 'Synced', health: 'Healthy', operation: 'Succeeded', revision: '99fe210' },
				namespaces: [
					{
						namespace: 'db-prod',
						canAuthor: true,
						vms: [vm('db-prod', 'db-1', { instancetype: 'u1.large', vcpus: 4, memory: '8Gi' })],
					},
				],
			},
			{
				name: 'team-batch',
				repo: 'https://forge.example/dotvirt/team-batch.git',
				// Converged after a failed apply: operation history says Failed, but
				// sync is green - the UI must treat the record as history (#154).
				gitOps: {
					sync: 'Synced',
					health: 'Healthy',
					operation: 'Failed',
					syncError: 'one earlier apply was refused; since converged',
					revision: 'cc0011d',
				},
				namespaces: [
					{
						namespace: 'batch-prod',
						canAuthor: true,
						vms: [
							vm('batch-prod', 'batch-1', {
								nodeName: 'worker-2',
								guestIP: '10.128.0.30',
								ips: ['10.128.0.30'],
							}),
						],
					},
				],
			},
		],
		proposals: [
			{
				project: 'team-db',
				prNumber: 41,
				prURL: 'https://forge.example/dotvirt/team-db/pulls/41',
				title: 'db-1: raise memory to 12Gi',
				branch: 'dotvirt/proposed/admin/team-db-1a2b',
				by: 'admin',
				mine: true,
				checks: 'success',
				approvals: 0,
				requiredApprovals: 1,
			},
			{
				project: 'team-web',
				prNumber: 42,
				prURL: 'https://forge.example/dotvirt/team-web/pulls/42',
				title: 'web-1: exclude from the balancer',
				branch: 'dotvirt/proposed/bob/team-web-9f9f',
				by: 'bob',
				checks: 'pending',
				approvals: 0,
				requiredApprovals: 1,
			},
		],
		networksVersion: 1,
		tasksVersion: 1,
	},
	tasks: [
		{
			kind: 'op',
			verb: 'Restart',
			namespace: 'web-prod',
			name: 'web-1',
			project: 'team-web',
			by: 'admin',
			ok: true,
			at: iso(12),
		},
		{
			kind: 'merge',
			verb: 'Merged',
			project: 'team-web',
			prNumber: 40,
			prURL: 'https://forge.example/dotvirt/team-web/pulls/40',
			title: 'web-2: add data disk',
			by: 'admin',
			ok: true,
			at: iso(95),
		},
		{
			kind: 'merge',
			verb: 'Merged',
			project: 'team-web',
			prNumber: 39,
			prURL: 'https://forge.example/dotvirt/team-web/pulls/39',
			title: 'web-prod: open 8443 to web-1',
			by: 'bob',
			ok: true,
			at: iso(140),
		},
	],
	alarms: [
		{
			name: 'KubeVirtVMIExcessiveMigrations',
			severity: 'warning',
			namespace: 'web-prod',
			vm: 'web-1',
			count: 1,
		},
	],
	events: [
		{
			namespace: 'web-prod',
			name: 'web-1',
			type: 'Normal',
			reason: 'Started',
			message: 'VirtualMachineInstance started',
			object: 'VirtualMachineInstance',
			lastSeen: iso(240),
		},
		{
			namespace: 'web-prod',
			name: 'web-2',
			type: 'Warning',
			reason: 'FailedScheduling',
			message: '0/3 nodes carry enough free memory',
			count: 4,
			object: 'VirtualMachineInstance',
			lastSeen: iso(30),
		},
	],
	options,
	storageClasses,
	// The create sheet's additions (create.mjs): an overlapping pair of
	// networks and a library to deploy from.
	networks: { ...networks, networks: [...networks.networks, ...createNetworks] },
	policies,
	nodes,
	quotas: [
		{
			namespace: 'web-prod',
			name: 'compute',
			items: [
				{ resource: 'requests.cpu', used: 4, hard: 16, unit: 'cores' },
				{ resource: 'requests.memory', used: 8e9, hard: 64e9, unit: 'bytes' },
			],
		},
	],
	rebalancing: {
		configured: false,
		psiConfigured: false,
		live: { apiPresent: false, synced: true, deployed: false, available: false },
		canManage: true,
		canPSI: true,
	},
	permissions: {
		namespace: 'web-prod',
		capabilities: [
			{ id: 'view', label: 'View', allowed: true },
			{ id: 'console', label: 'Open console', allowed: true },
			{ id: 'restart', label: 'Restart', allowed: true },
		],
	},
	drafts: {},
	metrics: {
		clusterSummary: clusterSummary(3),
		hostLoad,
		hostCapacity,
		vmMetrics: vmMetrics(),
		vmUsage,
	},
};

base = withNetworking(base);

// ── storage (S3): disk lineage, snapshots and claims over base ──────────────────
// Kept as one block that patches base, so the other streams' edits to base do
// not collide with it. Disk counts per VM stay as they were except web-2's
// data disk (the merged "add data disk" change in history) and db-1's data
// disk on the local class beside a shared root.

const IMAGES_NS = 'dotvirt-images';
const img = (name) => `${IMAGES_NS}/${name}`;
const rootdisk = (vmName, size, image, over = {}) => ({
	name: 'rootdisk',
	type: 'dataVolume',
	size,
	claim: `${vmName}-rootdisk`,
	image: img(image),
	...over,
});
const cloudinit = { name: 'cloudinitdisk', type: 'cloudInitNoCloud' };

function patchDisks(scenario, disksByVM) {
	for (const p of scenario.inventory.projects)
		for (const n of p.namespaces)
			for (const v of n.vms) if (disksByVM[v.name]) v.disks = disksByVM[v.name];
}

patchDisks(base, {
	'web-1': [rootdisk('web-1', '30Gi', 'fedora-42'), cloudinit],
	'web-2': [
		rootdisk('web-2', '30Gi', 'fedora-42'),
		{ name: 'data', type: 'dataVolume', size: '50Gi', claim: 'web-2-data' },
		cloudinit,
	],
	'db-1': [
		rootdisk('db-1', '40Gi', 'centos-stream-9', { storageClass: 'bulk-hdd' }),
		{ name: 'data', type: 'dataVolume', size: '100Gi', claim: 'db-1-data' },
	],
	'batch-1': [rootdisk('batch-1', '20Gi', 'rhel-9.6'), cloudinit],
});

// ── imported disks over base ───────────────────────────────────────────────────
// db-1's data disk was downloaded from a pre-signed URL: the server sends its
// source without the query string and flags it redacted.
for (const p of base.inventory.projects)
	for (const n of p.namespaces)
		for (const v of n.vms)
			if (v.name === 'db-1')
				v.disks.find((d) => d.name === 'data').import = {
					kind: 'url',
					source: 'https://downloads.example.com/seed/pg-seed-2026.qcow2',
					redacted: true,
				};

options.osImages.push(
	{ name: 'centos-stream-9', namespace: IMAGES_NS, ready: true },
	{ name: 'rhel-9.6', namespace: IMAGES_NS, ready: true },
	{ name: 'windows-2025', namespace: IMAGES_NS, ready: true },
);

const libraryTemplate = (name, image) => ({
	name,
	library: 'platform',
	sourceFile: `templates/${name}.yaml`,
	instancetype: 'u1.medium',
	preference: 'fedora',
	image: img(image),
	yaml: `apiVersion: template.kubevirt.io/v1beta1\nkind: VirtualMachineTemplate\nmetadata:\n  name: ${name}\n`,
});
base.templates = {
	templates: [
		libraryTemplate('fedora-server', 'fedora-42'),
		libraryTemplate('fedora-minimal', 'fedora-42'),
		libraryTemplate('centos-stream-server', 'centos-stream-9'),
		libraryTemplate('rhel-9-server', 'rhel-9.6'),
		libraryTemplate('windows-2025-server', 'windows-2025'),
		// The create sheet's project library template (create.mjs).
		...createTemplates.templates,
	],
};

const vmSnapshot = (namespace, vmName, name, minsAgo, volumes, over = {}) => ({
	namespace,
	vm: vmName,
	name,
	created: iso(minsAgo),
	phase: 'Succeeded',
	readyToUse: true,
	indications: ['Online', 'GuestAgent'],
	volumes,
	...over,
});
const DAY = 1440;
base.storageSnapshots = [
	vmSnapshot('web-prod', 'web-1', 'before-release-41', 120, ['rootdisk']),
	vmSnapshot('web-prod', 'web-1', 'web-1-20261106', DAY + 60, ['rootdisk']),
	vmSnapshot('web-prod', 'web-1', 'before-php-8.4', 4 * DAY, ['rootdisk']),
	...Array.from({ length: 9 }, (_, i) =>
		vmSnapshot('web-prod', 'web-1', `web-1-daily-${i + 1}`, (5 + i) * DAY, ['rootdisk']),
	),
	vmSnapshot('web-prod', 'web-2', 'web-2-before-data', 9 * DAY, ['rootdisk']),
	vmSnapshot('db-prod', 'db-1', 'db-1-nightly', DAY, ['rootdisk', 'data']),
	vmSnapshot('db-prod', 'db-1', 'db-1-adhoc', 30, ['rootdisk', 'data'], {
		phase: 'Failed',
		readyToUse: false,
		error: 'VolumeSnapshot db-1-data failed: snapshot class not ready',
	}),
];

const claim = (namespace, name, storageClass, capacity, node) => ({
	namespace,
	name,
	storageClass,
	capacity,
	phase: 'Bound',
	...(node ? { node } : {}),
});
base.storageClaims = [
	claim('web-prod', 'web-1-rootdisk', 'fast-ssd', '30Gi', 'worker-1'),
	claim('web-prod', 'web-2-rootdisk', 'fast-ssd', '30Gi', 'worker-3'),
	claim('web-prod', 'web-2-data', 'fast-ssd', '50Gi', 'worker-3'),
	claim('db-prod', 'db-1-rootdisk', 'bulk-hdd', '40Gi'),
	claim('db-prod', 'db-1-data', 'fast-ssd', '100Gi', 'worker-1'),
	claim('batch-prod', 'batch-1-rootdisk', 'fast-ssd', '20Gi', 'worker-2'),
];

// dupnames: one VM name in two namespaces, as on a real cluster where two
// teams each made a "test". Storage rows must tell them apart.
const qaVM = (namespace, node) =>
	vm(namespace, 'test', {
		nodeName: node,
		disks: [rootdisk('test', '20Gi', 'fedora-42'), cloudinit],
	});
const dupnames = {
	...base,
	name: 'dupnames',
	inventory: {
		...base.inventory,
		projects: [
			...base.inventory.projects,
			{
				name: 'team-qa',
				repo: 'https://forge.example/dotvirt/team-qa.git',
				gitOps: { sync: 'Synced', health: 'Healthy', operation: 'Succeeded', revision: 'aa11bb2' },
				namespaces: [
					{ namespace: 'qa-a', canAuthor: true, vms: [qaVM('qa-a', 'worker-1')] },
					{ namespace: 'qa-b', canAuthor: true, vms: [qaVM('qa-b', 'worker-2')] },
				],
			},
		],
	},
	storageSnapshots: [
		...base.storageSnapshots,
		vmSnapshot('qa-a', 'test', 'test-before-upgrade', 90, ['rootdisk']),
		vmSnapshot('qa-b', 'test', 'test-nightly', 300, ['rootdisk']),
	],
	storageClaims: [
		...base.storageClaims,
		claim('qa-a', 'test-rootdisk', 'fast-ssd', '20Gi', 'worker-1'),
		claim('qa-b', 'test-rootdisk', 'fast-ssd', '20Gi', 'worker-2'),
	],
};

// noboot and noupload: a caller who may upload but not add boot images (so
// neither a download, always a boot image), and one who may do neither (GET
// /api/capabilities answers from these).
const noboot = {
	...base,
	name: 'noboot',
	capabilities: { default: { bootImageCreate: false, bootImageImport: false } },
};
const noupload = {
	...base,
	name: 'noupload',
	capabilities: {
		default: { bootImageCreate: false, dataVolumeCreate: false, bootImageImport: false },
	},
};
// uploadoff: no upload proxy known, so every namespace refuses uploads too;
// a boot image the cluster downloads needs none.
const uploadoff = {
	...base,
	name: 'uploadoff',
	capabilities: {
		default: { bootImageCreate: false, dataVolumeCreate: false },
		cluster: { imageUpload: false },
	},
};

// --- unfinished boot images ---
// Two boot images a user added in batch-prod that never became ready: a
// download the cluster cannot reach (CDI retries it, so its error says it
// failed) and one still downloading. GET /api/uploads answers their status
// from imageStatus; DELETE /api/images removes either. unfinished is base
// with them, nodelete the same for a caller who may not delete boot images;
// scale carries them too.
const UNFINISHED = [
	{
		name: 'noble-nightly',
		namespace: 'batch-prod',
		ready: false,
		removable: true,
		import: { kind: 'url', source: 'https://mirror.lab.example/noble/nightly.img' },
	},
	{
		name: 'fedora-43-beta',
		namespace: 'batch-prod',
		ready: false,
		removable: true,
		import: { kind: 'registry', source: 'quay.io/containerdisks/fedora:43' },
	},
];
const UNFINISHED_STATUS = {
	'batch-prod/noble-nightly': {
		phase: 'ImportInProgress',
		ready: false,
		progress: 'N/A',
		error:
			'Unable to connect to http data source: Get "https://mirror.lab.example/noble/nightly.img": dial tcp: lookup mirror.lab.example: no such host',
	},
	'batch-prod/fedora-43-beta': { phase: 'ImportInProgress', ready: false, progress: '63.5%' },
};
function withUnfinishedImages(s, over = {}) {
	return {
		...s,
		options: { ...s.options, osImages: [...s.options.osImages, ...UNFINISHED] },
		imageStatus: UNFINISHED_STATUS,
		...over,
	};
}
const unfinished = withUnfinishedImages(base, { name: 'unfinished' });
const nodelete = withUnfinishedImages(base, {
	name: 'nodelete',
	capabilities: { default: { bootImageDelete: false } },
});
// --- end unfinished boot images ---

// metricsoff: every metrics view answers with a reason and no numbers.
const metricsoff = { ...base, name: 'metricsoff', metricsUnavailable: 'forbidden' };

// ── empty: pristine install, nothing visible yet ───────────────────────────────

const empty = {
	...base,
	name: 'empty',
	storageSnapshots: [],
	storageClaims: [],
	inventory: { projects: [], networksVersion: 1, tasksVersion: 1 },
	tasks: [],
	alarms: [],
	events: [],
	quotas: [],
	metrics: { ...base.metrics, clusterSummary: clusterSummary(0) },
};

// ── degraded: forge unreachable, live plane down, optional planes absent ───────
// Drawn from real incidents: a flapping forge (503s on every clone), a stale SA
// token (live reads fail while git still renders), metrics/alerts not deployed.

const degraded = {
	...base,
	name: 'degraded',
	inventory: {
		projects: [
			{
				name: 'team-web',
				// A project whose namespaces are labeled but whose repo cannot be
				// read: the inventory carries the error instead of dropping the rows.
				error: 'clone https://forge.example/dotvirt/team-web.git: 503 Service Unavailable',
				namespaces: [],
			},
			{
				name: 'team-db',
				repo: 'https://forge.example/dotvirt/team-db.git',
				gitOps: {
					sync: 'Unknown',
					health: 'Unknown',
					syncError: 'comparison error: repository not accessible',
				},
				namespaces: [
					{
						namespace: 'db-prod',
						canAuthor: true,
						// Git-only rows: the live plane is down, so no phase/IP/node.
						vms: [
							vm('db-prod', 'db-1', {
								phase: undefined,
								guestIP: undefined,
								ips: undefined,
								nodeName: undefined,
								os: undefined,
								startedAt: undefined,
								vcpus: undefined,
								sync: 'Unknown',
								health: undefined,
							}),
						],
					},
				],
			},
		],
		warnings: ['live VM state unavailable: the cluster watch is failing; showing git state only'],
		networksVersion: 1,
		tasksVersion: 1,
	},
	tasks: [],
	events: [],
	networks: {
		...networks,
		nmstatePresent: false,
		uplinks: [],
		physicalAdapters: [],
		canManage: false,
		caps: {
			uplink: false,
			namespace: true,
			egressIP: false,
			externalRoute: false,
			adminNetworkPolicy: false,
			platform: false,
		},
	},
	// The optional planes answer 503 (down), not empty (fine): the UI must
	// degrade with a visible note, never a blank pane or a crash.
	alarms: null,
	metrics: null,
};

// storage (S3): the live snapshot and claim reads fail with the cluster.
degraded.storageSnapshots = null;
degraded.storageClaims = null;

// ── drift: every GitOps trouble state at once ──────────────────────────────────
// Standing sync failure (stays after the operation ends), Pending (declared,
// awaiting first sync), NotTracked (cluster-only, adoptable), a prune warning
// on the draft, and an adoptable legacy namespace.

const drift = {
	...base,
	name: 'drift',
	networks: netTrouble,
	inventory: {
		// The platform tier's standing problem: an uplink policy nmstate cannot
		// apply. It must reach the issues plane by name, with a link.
		platform: {
			sync: 'Synced',
			health: 'Degraded',
			operation: 'Succeeded',
			revision: 'c0ffee1',
			unhealthy: [
				{
					kind: 'NodeNetworkConfigurationPolicy',
					name: 'dc-vlan-bridge',
					health: 'Degraded',
					message: 'FailedToConfigure: 1/1 nodes failed to configure',
				},
			],
		},
		projects: [
			{
				name: 'team-web',
				repo: 'https://forge.example/dotvirt/team-web.git',
				// Where team-web's repo declares what its Application cannot keep.
				unnamespaced: [{ kind: 'NetworkPolicy', namespace: 'web-prod', name: 'allow-https' }],
				outOfProject: [{ kind: 'VirtualMachine', namespace: 'db-prod', name: 'web-9' }],
				platformKinds: [
					{ kind: 'NetworkAttachmentDefinition', namespace: 'web-prod', name: 'legacy-l2' },
				],
				gitOps: {
					sync: 'OutOfSync',
					health: 'Degraded',
					operation: 'Failed',
					syncError:
						'admission webhook "virt-api.kubevirt.io" denied the request: spec.template.spec.domain.memory: requests must not exceed limits',
					revision: 'ab12cd3',
				},
				namespaces: [
					{
						namespace: 'web-prod',
						canAuthor: true,
						vms: [
							vm('web-prod', 'web-1'),
							// The standing failure: OutOfSync WITH an apply error. The tree
							// badge and issues plane must surface it; a plain OutOfSync
							// (mid-sync) must not.
							vm('web-prod', 'web-3', {
								sync: 'OutOfSync',
								health: 'Degraded',
								syncError: 'admission webhook "virt-api.kubevirt.io" denied the request',
							}),
						],
					},
				],
			},
			{
				name: 'team-db',
				repo: 'https://forge.example/dotvirt/team-db.git',
				gitOps: { sync: 'Synced', health: 'Healthy', operation: 'Succeeded', revision: '99fe210' },
				namespaces: [
					{
						namespace: 'db-prod',
						canAuthor: true,
						vms: [
							vm('db-prod', 'db-1'),
							vm('db-prod', 'pinned-legacy', {
								scheduling: { custom: true },
								nodeName: 'worker-2',
							}),
							// Cluster-only in a HEALTHY project: the adopt banner must offer
							// the capture (a broken repo suppresses it; RepoBanner owns those).
							vm('db-prod', 'legacy-1', {
								sync: 'NotTracked',
								health: undefined,
								sourceFile: '',
							}),
							// Declared in git, no Application reports it yet: Pending, which
							// must NOT read as adoption failure or NotTracked.
							vm('db-prod', 'db-2', {
								sync: 'Pending',
								phase: undefined,
								guestIP: undefined,
								ips: undefined,
								nodeName: undefined,
								os: undefined,
								startedAt: undefined,
								health: undefined,
							}),
						],
					},
				],
			},
		],
		adoptable: [{ namespace: 'legacy-ns', vms: 2 }],
		proposals: [],
		networksVersion: 2,
		tasksVersion: 2,
	},
	drafts: {
		'team-web': {
			base: 'main',
			branch: 'dotvirt/proposed/admin/team-web',
			count: 1,
			items: [
				{
					kind: 'edit',
					namespace: 'web-prod',
					name: 'web-1',
					changes: [{ field: 'Memory', action: 'change', from: '4Gi', to: '8Gi', restart: true }],
					edit: { memory: '8Gi' },
				},
			],
			warning:
				'Merging will prune 2 objects the repo no longer declares (web-prod/old-vm, web-prod/old-net). Verify they are meant to go.',
			prune: [
				{ kind: 'VirtualMachine', namespace: 'web-prod', name: 'old-vm' },
				{ kind: 'NetworkAttachmentDefinition', namespace: 'web-prod', name: 'old-net' },
			],
		},
	},
	vmDrift: {
		'web-prod/web-1': {
			drift: true,
			changes: [{ field: 'CPU', action: 'change', from: '2 vCPU', to: '4 vCPU' }],
		},
	},
};

// ── large: a fleet big enough to expose rendering and update-storm issues ─────

function largeScenario() {
	const projects = [];
	for (let p = 0; p < 12; p++) {
		const nss = [];
		for (let n = 0; n < 2; n++) {
			const namespace = `tenant-${p}-ns-${n}`;
			const vms = [];
			for (let v = 0; v < 13; v++) {
				vms.push(
					vm(namespace, `vm-${p}-${n}-${v}`, {
						power: v % 5 === 0 ? 'Off' : 'On',
						phase: v % 5 === 0 ? 'Stopped' : 'Running',
						nodeName: `worker-${(v % 3) + 1}`,
						guestIP: `10.${p}.${n}.${v + 10}`,
						ips: [`10.${p}.${n}.${v + 10}`],
					}),
				);
			}
			nss.push({ namespace, canAuthor: true, vms });
		}
		projects.push({
			name: `tenant-${p}`,
			repo: `https://forge.example/dotvirt/tenant-${p}.git`,
			gitOps: { sync: 'Synced', health: 'Healthy', operation: 'Succeeded', revision: 'aaaa111' },
			namespaces: nss,
		});
	}
	return {
		...base,
		name: 'large',
		inventory: { projects, networksVersion: 1, tasksVersion: 1 },
		metrics: { ...base.metrics, clusterSummary: clusterSummary(312) },
	};
}

// SSO login-screen states: pending guides an admin to finish setup instead of
// offering a button that fails; ready offers the SSO path beside the token.
const sso = { ...base, name: 'sso', authMethods: { sso: true, ssoPending: true } };
const ssoready = { ...base, name: 'ssoready', authMethods: { sso: true, ssoPending: false } };
const oidc = {
	...base,
	name: 'oidc',
	authMethods: { sso: false, ssoPending: false, oidc: 'Kanidm' },
};
// A provider round trip that never leaves a session behind: the sign-in screen
// must stop redirecting instead of bouncing forever.
const oidcsessionless = { ...oidc, name: 'oidcsessionless', sessionless: true };

// Pull requests through each user's own forge account (pullRequests:
// Delegated). consent: the forge, the user already signed in there, grants at
// once; abandon: the user leaves its authorize page without answering.
const delegated = { ...base, name: 'delegated', forgeDelegated: { mode: 'consent' } };
const delegatedabandon = { ...base, name: 'delegatedabandon', forgeDelegated: { mode: 'abandon' } };
// A forge account without write on the project repos.
const delegatednowrite = {
	...base,
	name: 'delegatednowrite',
	forgeDelegated: { mode: 'consent', noWrite: true },
};
// A forge dotvirt cannot reach: no connect starts on its own.
const delegateddown = {
	...base,
	name: 'delegateddown',
	forgeDelegated: { mode: 'consent', down: true },
};
// A managed forge whose admin Secret the caller may read.
const forgeadmin = {
	...base,
	name: 'forgeadmin',
	capabilities: { ...base.capabilities, cluster: { forgeAdmin: true } },
};

// ── adminobjects: what the install asks a cluster admin to install ─────────────
// The operator guard as the console renders it, pinned and not installed yet,
// one policy edited by another admin. Only a caller holding the capability is
// offered it; the install flips each object to Installed.
const guardObject = (kind, name) => ({
	apiVersion: 'admissionregistration.k8s.io/v1',
	kind,
	metadata: { name },
});
const adminobjects = {
	...base,
	name: 'adminobjects',
	capabilities: { ...base.capabilities, cluster: { adminObjects: true } },
	adminObjects: {
		operator: 'system:serviceaccount:dotvirt-operator:dotvirt-operator-controller',
		namespace: 'dotvirt',
		argoNamespace: 'openshift-gitops',
		argoController: 'openshift-gitops-argocd-application-controller',
		images: ['registry.example/team/dotvirt:custom'],
		objects: [
			[
				'ValidatingAdmissionPolicy',
				'dotvirt-operator-secrets',
				"Bounds the operator's Secrets",
				'NotInstalled',
				'',
			],
			[
				'ValidatingAdmissionPolicy',
				'dotvirt-operator-deployments',
				"Bounds the operator's Deployments",
				'Outdated',
				'ValidatingAdmissionPolicy dotvirt-operator-deployments lacks the rule "the operator mounts no host path"',
			],
			[
				'ValidatingAdmissionPolicy',
				'dotvirt-operator-bindings',
				"Bounds the operator's RBAC bindings",
				'NotInstalled',
				'',
			],
			[
				'ValidatingAdmissionPolicyBinding',
				'dotvirt-operator-secrets',
				'Enforces dotvirt-operator-secrets',
				'Installed',
				'',
			],
		].map(([kind, name, purpose, state, detail]) => ({
			purpose,
			kind,
			name,
			state,
			detail,
			object: guardObject(kind, name),
		})),
	},
};
// An install whose forge credential is an admin's Secret: beside the guard,
// already in, the console offers the grant that lets the operator use it.
const credentialObject = (kind) => ({
	apiVersion: 'rbac.authorization.k8s.io/v1',
	kind,
	metadata: { name: 'dotvirt-forge-credential', namespace: 'dotvirt' },
});
const adminobjectscredential = {
	...adminobjects,
	name: 'adminobjectscredential',
	adminObjects: {
		...adminobjects.adminObjects,
		objects: [
			...adminobjects.adminObjects.objects.map((o) => ({ ...o, state: 'Installed', detail: '' })),
			{
				purpose: 'Lets the operator use the forge credential creds',
				kind: 'Role',
				name: 'dotvirt-forge-credential',
				namespace: 'dotvirt',
				state: 'NotInstalled',
				detail: 'Role dotvirt-forge-credential is missing',
				object: credentialObject('Role'),
			},
			{
				purpose: "Grants it to the operator's account",
				kind: 'RoleBinding',
				name: 'dotvirt-forge-credential',
				namespace: 'dotvirt',
				state: 'Outdated',
				detail:
					'RoleBinding dotvirt-forge-credential binds other accounts than dotvirt-operator:dotvirt-operator-controller',
				object: credentialObject('RoleBinding'),
			},
		],
	},
};
// A grant left after the credential went back to the operator's own: listed
// stale, to remove by hand, with nothing to apply.
const adminobjectsstale = {
	...adminobjects,
	name: 'adminobjectsstale',
	adminObjects: {
		...adminobjects.adminObjects,
		objects: [
			...adminobjects.adminObjects.objects.map((o) => ({ ...o, state: 'Installed', detail: '' })),
			...['Role', 'RoleBinding'].map((kind) => ({
				purpose: 'Left from an earlier forge credential: still grants the operator that Secret',
				kind,
				name: 'dotvirt-forge-credential',
				namespace: 'dotvirt',
				state: 'Stale',
				detail:
					'remove it: kubectl -n "$INSTALL_NS" delete role,rolebinding dotvirt-forge-credential',
			})),
		],
	},
};
// The same install, seen by a caller who may not install it.
const adminobjectscredentialdenied = {
	...adminobjectscredential,
	name: 'adminobjectscredentialdenied',
	capabilities: base.capabilities,
};
// The same install, seen by a caller who may not install it.
const adminobjectsdenied = {
	...adminobjects,
	name: 'adminobjectsdenied',
	capabilities: base.capabilities,
};

// ── residue: a labeled project with no repo (an old install's leftover) ────────
// The "no repo configured" dead-end Release resolves: the project label stands
// on namespaces nothing in git describes.
const residue = {
	...base,
	name: 'residue',
	inventory: {
		...base.inventory,
		projects: [
			...base.inventory.projects,
			{
				name: 'oldportal',
				repo: '',
				namespaces: [
					{
						namespace: 'oldportal-ns',
						canAuthor: true,
						vms: [vm('oldportal-ns', 'stray-1', { sync: 'NotTracked', sourceFile: undefined })],
					},
				],
			},
		],
	},
};

// ── refused: a project refused across namespaces (its repo is another's) ──────
// Its cause reads namespaces a caller may not see, so the server tells it only
// to who may list every namespace (refused, a platform admin) and anyone else
// one generic line (refusedtenant, seeing only the project's one namespace).

function withRefused(sc, error) {
	const ops = {
		name: 'team-ops',
		repo: '',
		error,
		namespaces: [{ namespace: 'ops-prod', canAuthor: true, vms: [] }],
	};
	return { ...sc, inventory: { ...sc.inventory, projects: [...sc.inventory.projects, ops] } };
}
const refused = {
	...withRefused(base, "this repo is also another project's: give each project its own repo"),
	name: 'refused',
};
const refusedtenant = {
	...tenantView(
		withRefused(base, "This project's repo settings need a platform admin."),
		'team-ops',
	),
	name: 'refusedtenant',
};

// A tenant's view (team-web only): what the server serves a caller without
// platform networking authority - project networks in its namespace, shared
// networks published there, its own rules, no fabric, no cluster rules.
function tenantView(sc, project) {
	const projects = sc.inventory.projects.filter((p) => p.name === project);
	const nss = projects.flatMap((p) => p.namespaces.map((n) => n.namespace));
	const mine = (n) =>
		n.scope === 'shared'
			? (n.namespaces ?? []).some((ns) => nss.includes(ns))
			: nss.includes(n.namespace);
	return {
		...sc,
		name: 'tenant',
		capabilities: { ...sc.capabilities, cluster: { ...sc.capabilities?.cluster, hosts: false } },
		inventory: {
			...sc.inventory,
			projects,
			proposals: (sc.inventory.proposals ?? []).filter((p) => p.project === project),
		},
		networks: {
			...sc.networks,
			networks: sc.networks.networks
				.filter(mine)
				.map((n) =>
					n.scope === 'shared'
						? { ...n, namespaces: n.namespaces.filter((x) => nss.includes(x)) }
						: n,
				),
			uplinks: [],
			physicalAdapters: [],
			canManage: false,
			caps: Object.fromEntries(Object.keys(sc.networks.caps).map((k) => [k, false])),
		},
		policies: { policies: sc.policies.policies.filter((p) => nss.includes(p.namespace)) },
		networkReaches: {},
	};
}

// ── access: the two closed authoring verdicts ──────────────────────────────────
// web-prod carries no verdict (the review failed this frame), db-prod an
// explicit no. Both offer nothing; only the first says the check failed.
function accessScenario() {
	const inv = structuredClone(base.inventory);
	for (const p of inv.projects)
		for (const n of p.namespaces) {
			if (n.namespace === 'web-prod') delete n.canAuthor;
			if (n.namespace === 'db-prod') n.canAuthor = false;
		}
	return { ...base, name: 'access', inventory: inv };
}

// ── caps: a caller the server refuses field by field ───────────────────────────
// Restart, console, snapshots and VM create and delete in every namespace;
// turning rebalancing off, uplinks and sync access cluster-wide. Each gated
// control hides or names its own denial; the rest stays offered.
const none = { create: false, update: false, delete: false };
const capsDenied = {
	...base,
	name: 'caps',
	rebalancing: {
		...base.rebalancing,
		configured: true,
		config: {
			mode: 'Predictive',
			threshold: 'AsymmetricLow',
			intervalSeconds: 60,
			softTainter: true,
			evictionNodeLimit: 2,
			evictionTotalLimit: 5,
		},
	},
	capabilities: {
		default: {
			restart: false,
			console: false,
			snapshotTake: false,
			vm: { create: false, update: true, delete: false },
			project: { syncAccess: false },
		},
		cluster: { drsDisable: false, grantAdmin: false, uplink: none },
	},
};

// --- hosts: hosts that need a person ---
// worker-2 is not ready and worker-1 runs above 90% memory: the Hosts root
// counts both, each with the host to open.
const hosttrouble = {
	...base,
	name: 'hosttrouble',
	nodes: base.nodes.map((n) => (n.name === 'worker-2' ? { ...n, ready: false } : n)),
	metrics: {
		...base.metrics,
		hostLoad: {
			...base.metrics.hostLoad,
			nodes: base.metrics.hostLoad.nodes.map((n) =>
				n.node === 'worker-1' ? { ...n, mem: 94 } : n,
			),
		},
	},
};
// --- end hosts ---

// --- draftsdown: the drafts read fails as a whole ---
const draftsdown = { ...base, name: 'draftsdown', draftsDown: true };
// --- end draftsdown ---

// --- withheld: cluster rules the caller may not read ---
// The server names them by tier and priority alone, with no file and no
// specific sync error: nothing on the page may point at the object.
const withheld = {
	...base,
	name: 'withheld',
	policies: {
		policies: base.policies.policies.map((p) =>
			p.kind === 'admin'
				? {
						...p,
						name: `cluster rule, priority ${p.priority ?? 0}`,
						withheld: true,
						sourceFile: undefined,
						syncError: undefined,
					}
				: p,
		),
	},
};
// --- end withheld ---

// What the server sends a caller who does not read all of project's repo: of
// its open PRs and merges, their own alone, so bob's are gone.
function narrowRepo(scenario, project) {
	return {
		inventory: {
			...scenario.inventory,
			proposals: scenario.inventory.proposals.filter((p) => p.project !== project || p.mine),
		},
		tasks: scenario.tasks.filter(
			(t) => t.kind !== 'merge' || t.project !== project || t.by === scenario.user.username,
		),
	};
}

// --- partialrepo: sees part of team-web ---
// web-prod is in view but not every namespace of team-web, so its repo opens
// only under web-prod: the whole repo's history, a past change's review and
// Undo are refused, as the server refuses them.
const partialrepo = {
	...base,
	name: 'partialrepo',
	...narrowRepo(base, 'team-web'),
	capabilities: { 'web-prod': { project: { repoRead: false } } },
};

// --- kindrepo: every namespace of team-web, but not every kind its repo holds ---
// No history of team-web opens, not even web-prod's, and its PRs and merges
// narrow as a partial viewer's do.
const kindrepo = {
	...base,
	name: 'kindrepo',
	...narrowRepo(base, 'team-web'),
	capabilities: { 'web-prod': { repoRead: false, project: { repoRead: false } } },
};

// --- forkpr: team-db's one open PR comes from a fork ---
// It has no branch in the repo: listed by its poster, reviewed in the forge.
// It sorts first, ahead of team-web's reviewable PR.
const forkpr = {
	...base,
	name: 'forkpr',
	inventory: {
		...base.inventory,
		proposals: [
			{
				project: 'team-db',
				prNumber: 43,
				prURL: 'https://forge.example/dotvirt/team-db/pulls/43',
				title: 'db-1: resize from a fork',
				by: 'mallory',
				approvals: 0,
				requiredApprovals: 1,
			},
			...base.inventory.proposals.filter((p) => p.project !== 'team-db'),
		],
	},
};

// --- pushedbranch: team-web's draft is pushed, its pull request not opened ---
// Where users open their own PRs: the link outlives a reload.
const pushedbranch = {
	...drift,
	name: 'pushedbranch',
	drafts: {
		'team-web': {
			...drift.drafts['team-web'],
			compareURL:
				'https://forge.example/dotvirt/team-web/compare/main...dotvirt/proposed/admin/team-web',
		},
	},
};

// --- seedoffer: the starter library offered to a project's repo ---
// team-web's offer is an open pull request; team-db's was refused by its
// forge and will be retried; team-batch's was withdrawn for good.
const seedoffer = {
	...base,
	name: 'seedoffer',
	templates: {
		...base.templates,
		seeds: [
			{
				library: 'team-web',
				prNumber: 7,
				prURL: 'https://forge.example/dotvirt/team-web/pulls/7',
			},
			{
				library: 'team-db',
				error: "the forge refused the console's account (403)",
				retries: true,
			},
			{
				library: 'team-batch',
				error:
					"someone else changed the offer's branch while its pull request was opened, so the console withdrew the offer; it is not made again",
			},
		],
	},
};

// --- platstager: stages to the platform, cannot read it ---
// The server lists only the caller's own platform PRs, serves the review of
// the ones that still match what dotvirt proposed, refuses the platform's
// history, and keeps their platform merges in the task feed.
const platstager = {
	...base,
	name: 'platstager',
	networks: { ...base.networks, caps: { ...base.networks.caps, platform: false } },
	inventory: {
		...base.inventory,
		platform: { sync: 'Synced', health: 'Healthy' },
		proposals: [
			...base.inventory.proposals,
			{
				project: 'platform',
				prNumber: 7,
				prURL: 'https://forge.example/dotvirt/platform/pulls/7',
				title: 'Add network dc-vlan-120',
				branch: 'dotvirt/proposed/admin/platform-7c7c',
				by: 'admin',
				mine: true,
				checks: 'success',
				approvals: 0,
				requiredApprovals: 1,
			},
			{
				project: 'platform',
				prNumber: 8,
				prURL: 'https://forge.example/dotvirt/platform/pulls/8',
				title: 'Add uplink storage-net',
				branch: 'dotvirt/proposed/admin/platform-8d8d',
				by: 'admin',
				mine: true,
				approvals: 0,
				requiredApprovals: 1,
			},
		],
	},
	tasks: [
		...base.tasks,
		{
			kind: 'merge',
			verb: 'Merged',
			project: 'platform',
			prNumber: 6,
			prURL: 'https://forge.example/dotvirt/platform/pulls/6',
			title: 'Add network dc-vlan-110',
			by: 'admin',
			ok: true,
			at: iso(30),
		},
	],
	proposalDenied: {
		'platform#8':
			'forbidden: pull request #8 changed outside the console since you proposed it; a platform administrator can review it',
	},
};
// --- end platstager ---

// A cluster without KubeVirt: storage and networking only. Its metrics carry
// no VM series: node totals stay, VM usage, requests and top VMs are gone.
const novms = {
	...base,
	inventory: {
		...base.inventory,
		projects: base.inventory.projects.map((p) => ({
			...p,
			namespaces: p.namespaces.map((n) => ({ ...n, vms: [] })),
		})),
	},
	modules: { vms: false },
	metrics: {
		...base.metrics,
		clusterSummary: {
			...clusterSummary(0),
			cpu: { used: 0, total: 48, spark: [] },
			memory: { used: 0, total: 192e9, spark: [] },
			vms: {},
			topCpu: [],
			topMemory: [],
		},
		hostCapacity: {
			...hostCapacity,
			nodes: hostCapacity.nodes.map(({ node, cpuAllocatable, memAllocatable }) => ({
				node,
				cpuAllocatable,
				memAllocatable,
			})),
		},
	},
};

// A cluster that serves no UserDefinedNetwork, as MicroShift: VMs, and no
// project network to create.
const nonetworks = { ...base, modules: { networks: false } };

// A cluster that cannot install rebalancing (MicroShift): no OLM, no
// MachineConfig. And one with OLM but no MachineConfig, so no PSI.
const noolm = { ...base, modules: { olm: false, machineConfig: false } };
const nomachineconfig = { ...base, modules: { machineConfig: false } };

// ── replicated storage: a placement with one of each state ─────────────────
const GIB = 1024 ** 3;
const copy = (node, state = 'in-sync', extra = {}) => ({
	node,
	pool: `nvme-${node}`,
	role: 'diskful',
	state,
	diskState: state === 'in-sync' ? 'UpToDate' : 'Inconsistent',
	...extra,
});
const witness = (node) => ({ node, role: 'tiebreaker', state: 'standby', diskState: 'Diskless' });
const volume = (name, namespace, claim, size, tier, replicas, extra = {}) => ({
	name,
	namespace,
	claim,
	sizeBytes: size * GIB,
	copies: replicas.filter((r) => r.role === 'diskful').length,
	tier,
	phase: 'Ready',
	replicas,
	...extra,
});
const pool = (node, tier, total, free) => ({
	name: `${tier}-${node}`,
	node,
	tier,
	totalBytes: total * GIB,
	freeBytes: free * GIB,
	placeableBytes: Math.floor(free * 0.9) * GIB,
	available: true,
});
const placement = {
	synced: true,
	pools: [
		pool('worker-1', 'nvme', 2000, 900),
		pool('worker-2', 'nvme', 2000, 500),
		pool('worker-3', 'nvme', 2000, 1400),
		pool('worker-1', 'hdd', 8000, 7000),
		pool('worker-3', 'hdd', 8000, 5000),
	],
	hosts: [
		{ name: 'worker-1' },
		{ name: 'worker-2' },
		{
			name: 'worker-3',
			blank: [{ path: '/dev/disk/by-id/wwn-0x5000', sizeBytes: 4000 * GIB, model: 'NVMe' }],
		},
	],
	volumes: [
		volume('pvc-web1', 'web-prod', 'web-1-rootdisk', 30, 'nvme', [
			copy('worker-1'),
			copy('worker-2'),
			witness('worker-3'),
		]),
		volume('pvc-web2a', 'web-prod', 'web-2-rootdisk', 30, 'nvme', [copy('worker-3')]),
		volume('pvc-web2b', 'web-prod', 'web-2-data', 200, 'hdd', [
			copy('worker-1'),
			copy('worker-3'),
			witness('worker-2'),
		]),
		volume('pvc-db1a', 'db-prod', 'db-1-rootdisk', 50, 'nvme', [
			copy('worker-1'),
			copy('worker-2'),
			copy('worker-3'),
		]),
		volume(
			'pvc-db1b',
			'db-prod',
			'db-1-data',
			500,
			'nvme',
			[copy('worker-1'), copy('worker-3', 'catching-up', { syncPercent: 64 }), witness('worker-2')],
			{ phase: 'Degraded' },
		),
		volume('pvc-batch', 'batch-prod', 'batch-1-rootdisk', 40, 'nvme', [
			copy('worker-1'),
			copy('worker-3'),
			witness('worker-2'),
		]),
		volume(
			'pvc-orphan',
			'db-prod',
			'ledger-export',
			250,
			'hdd',
			[copy('worker-1'), copy('worker-3'), witness('worker-2')],
			{
				phase: 'Degraded',
				splitBrain: true,
				splitSince: '2026-11-09T10:00:00Z',
				primary: 'worker-1',
			},
		),
	],
};
// r-drbd's classes: one copy on nvme, two on nvme or hdd, none asks three.
const rdrbdClass = (name, copies, tier) => ({
	name,
	provisioner: 'r-drbd.io',
	reclaimPolicy: 'Delete',
	bindingMode: 'WaitForFirstConsumer',
	expandable: true,
	created: iso(30 * 1440),
	snapshotClass: 'r-drbd',
	profile: {
		accessModes: [copies > 1 ? 'ReadWriteMany' : 'ReadWriteOnce'],
		volumeMode: 'Block',
		shared: copies > 1,
		cloneStrategy: 'snapshot',
		recognized: true,
	},
	replication: { copies, tier },
});
const replicated = {
	...base,
	name: 'replicated',
	storageClasses: [
		...storageClasses,
		rdrbdClass('r-drbd-local', 1, 'nvme'),
		rdrbdClass('r-drbd-replicated', 2, 'nvme'),
		rdrbdClass('bulk-replicated', 2, 'hdd'),
	],
	modules: { replicatedStorage: true },
	capabilities: { ...base.capabilities, cluster: { replication: true, replicationRepair: true } },
	replication: placement,
};
const replicatedsplit = {
	...replicated,
	name: 'replicatedsplit',
	replication: {
		...placement,
		volumes: placement.volumes.map((v) =>
			v.name === 'pvc-db1a' || v.name === 'pvc-db1b'
				? {
						...v,
						phase: 'Degraded',
						splitBrain: true,
						splitSince: '2026-11-09T10:00:00Z',
						primary: 'worker-1',
						replicas: v.replicas.map((r) =>
							r.state === 'catching-up' ? { ...r, state: 'in-sync', syncPercent: undefined } : r,
						),
					}
				: v,
		),
	},
};
// Two claims no VM holds, named alike in different namespaces.
const replicatedalike = {
	...replicated,
	name: 'replicatedalike',
	replication: {
		...placement,
		volumes: ['web-prod', 'db-prod'].map((ns) =>
			volume(`pvc-${ns}`, ns, 'data', 10, 'nvme', [
				copy('worker-1'),
				copy('worker-2'),
				witness('worker-3'),
			]),
		),
	},
};
const replicatedreadonly = {
	...replicated,
	name: 'replicatedreadonly',
	capabilities: { ...base.capabilities, cluster: { replication: true, replicationRepair: false } },
};
const replicatedtenant = {
	...replicated,
	name: 'replicatedtenant',
	capabilities: { ...base.capabilities, cluster: { replication: false } },
	protection: [
		{ namespace: 'web-prod', claim: 'web-1-rootdisk', copies: 2, inSync: 2, standing: 'protected' },
		{ namespace: 'web-prod', claim: 'web-2-rootdisk', copies: 1, inSync: 1, standing: 'local' },
		{
			namespace: 'db-prod',
			claim: 'db-1-data',
			copies: 2,
			inSync: 1,
			standing: 'catching-up',
			syncPercent: 64,
		},
		{
			namespace: 'db-prod',
			claim: 'ledger-export',
			copies: 2,
			inSync: 2,
			standing: 'needs-operator',
		},
	],
};

// ── Gateways: two of them, a route of each state ───────────────────────────
const listener = (name, port, protocol, hostname, attachedRoutes = 1) => ({
	name,
	port,
	protocol,
	...(hostname ? { hostname } : {}),
	attachedRoutes,
	ready: true,
});
const onPublic = (section, attached = true, reason, message) => ({
	namespace: 'edge',
	name: 'public',
	section,
	attached,
	...(reason ? { reason } : {}),
	...(message ? { message } : {}),
});
const webRoute = (namespace, name, parent, backends) => ({
	kind: 'HTTPRoute',
	namespace,
	name,
	hostnames: [`${name}.apps.example.com`],
	parents: [parent],
	backends,
});
const service = (namespace, name, port = 8080, weight = 1) => ({ namespace, name, port, weight });
const doors = {
	synced: true,
	gateways: [
		{
			namespace: 'edge',
			name: 'public',
			class: 'portail',
			addresses: ['192.0.2.10'],
			ready: true,
			listeners: [
				listener('https', 443, 'HTTPS', '*.apps.example.com', 3),
				listener('ssh', 2222, 'TCP'),
				listener('http', 80, 'HTTP'),
			],
			rateLimits: [{ listener: 'https', requestsPerSecond: 20, burst: 40 }],
		},
		{
			namespace: 'edge',
			name: 'internal',
			class: 'portail',
			addresses: ['10.20.0.5'],
			ready: true,
			listeners: [listener('https', 443, 'HTTPS', '*.int.example.com', 0)],
		},
	],
	routes: [
		webRoute('web-prod', 'shop', onPublic('https'), [
			service('web-prod', 'shop-a', 8080, 1),
			service('web-prod', 'shop-b', 8080, 3),
		]),
		webRoute('db-prod', 'api', onPublic('https'), [service('db-prod', 'api')]),
		webRoute(
			'batch-prod',
			'blog',
			onPublic('https', false, 'HostnameConflict', 'Taken by route web-prod/shop'),
			[service('batch-prod', 'blog')],
		),
		{
			kind: 'TCPRoute',
			namespace: 'web-prod',
			name: 'git-ssh',
			parents: [onPublic('ssh')],
			backends: [service('web-prod', 'git', 22)],
		},
	],
};
const fronted = {
	...base,
	name: 'fronted',
	modules: { routes: true },
	capabilities: { ...base.capabilities, cluster: { gateways: true } },
	gateways: doors,
};
const frontedtenant = {
	...fronted,
	name: 'frontedtenant',
	capabilities: { ...base.capabilities, cluster: { gateways: false } },
	tenantRoutes: [
		webRoute('web-prod', 'shop', onPublic('https'), [service('web-prod', 'shop-a')]),
		webRoute('web-prod', 'blog', onPublic('https', false, 'HostnameConflict'), [
			service('web-prod', 'blog'),
		]),
	],
};

// --- desktops ---
// web-prod: pool eng with a held, a stopped and a warm desktop; pool lab names
// a class that does not exist and leaves its counts out; carol's desktop is
// made one by one. db-prod holds one stopped desktop. In batch-prod the caller
// lists pools but not desktops; render is closed, with one claim waiting, and
// its seats read short of a release.
const desk = (namespace, name, over = {}) => ({
	namespace,
	name,
	uid: `uid-${name}`,
	class: 'office',
	running: true,
	phase: 'Ready',
	session: 'free',
	...over,
});
const poolReady = [{ type: 'Ready', status: 'True', reason: 'ClassFound' }];
const deskube = {
	synced: true,
	classes: [
		{ name: 'cad', image: 'quay.io/example/desktop-cad:2.1' },
		{ name: 'office', image: 'quay.io/example/desktop-office:1.4' },
	],
	pools: [
		{
			namespace: 'batch-prod',
			name: 'render',
			class: 'cad',
			seats: 3,
			keepWarm: 0,
			assignment: 'Shared',
			closed: true,
			subjects: [{ kind: 'User', name: 'frank' }],
			counts: { held: 1, inSession: 1, ready: 1, stopped: 0, warm: 0, free: 1, waiting: 1 },
			conditions: poolReady,
			desktops: [],
		},
		{
			namespace: 'web-prod',
			name: 'eng',
			class: 'office',
			seats: 4,
			keepWarm: 1,
			assignment: 'Personal',
			subjects: [{ kind: 'Group', name: 'engineers' }],
			idleTimeout: '1h0m0s',
			releaseAfter: '720h0m0s',
			counts: { held: 2, inSession: 1, ready: 2, stopped: 1, warm: 1, free: 1, waiting: 0 },
			conditions: poolReady,
			desktops: [
				// A held desktop is its claim's person's; a warm one no one's.
				desk('web-prod', 'eng-7hq2k', {
					pool: 'eng',
					pooled: true,
					owner: 'alice',
					session: 'busy',
					claim: 'eng-alice',
				}),
				desk('web-prod', 'eng-p4x9m', {
					pool: 'eng',
					pooled: true,
					owner: 'bob',
					running: false,
					phase: 'Stopped',
					session: undefined,
					claim: 'eng-bob',
				}),
				desk('web-prod', 'eng-w2c8d', { pool: 'eng', pooled: true }),
			],
		},
		{
			namespace: 'web-prod',
			name: 'lab',
			class: 'gpu-lab',
			seats: 2,
			keepWarm: 0,
			assignment: 'Shared',
			counts: { waiting: 1 },
			conditions: [
				{
					type: 'Ready',
					status: 'False',
					reason: 'ClassNotFound',
					message: 'VdiClass gpu-lab does not exist',
				},
			],
			desktops: [],
		},
	],
	desktops: [
		desk('db-prod', 'ops-desk', {
			class: 'cad',
			owner: 'dave',
			running: false,
			phase: 'Stopped',
			session: undefined,
		}),
		desk('web-prod', 'carol-dev', { owner: 'carol', claim: 'carol' }),
	],
	claims: [
		{
			namespace: 'batch-prod',
			name: 'render-frank',
			uid: 'uid-render-frank',
			user: 'frank',
			pool: 'render',
			running: true,
			phase: 'Bound',
		},
		{
			namespace: 'batch-prod',
			name: 'render-gina',
			uid: 'uid-render-gina',
			user: 'gina',
			pool: 'render',
			running: true,
			phase: 'Waiting',
			position: 1,
		},
		{
			namespace: 'web-prod',
			name: 'eng-alice',
			uid: 'uid-eng-alice',
			user: 'alice',
			pool: 'eng',
			desktop: 'eng-7hq2k',
			running: true,
			phase: 'Bound',
			lastUsed: iso(30),
		},
		{
			namespace: 'web-prod',
			name: 'eng-bob',
			uid: 'uid-eng-bob',
			user: 'bob',
			pool: 'eng',
			desktop: 'eng-p4x9m',
			running: false,
			phase: 'Bound',
			lastUsed: iso(26 * 60),
		},
		// carol starts and stops her desktop on a claim naming it.
		{
			namespace: 'web-prod',
			name: 'carol',
			uid: 'uid-carol',
			user: 'carol',
			desktop: 'carol-dev',
			running: true,
			phase: 'Bound',
		},
		{
			namespace: 'web-prod',
			name: 'lab-erin',
			uid: 'uid-lab-erin',
			user: 'erin',
			pool: 'lab',
			running: true,
			phase: 'Waiting',
			position: 1,
			message: 'VdiClass gpu-lab does not exist',
		},
	],
	unlisted: [{ namespace: 'batch-prod', resource: 'vdiinstances' }],
};
// Whom team-web grants in the platform repo, and the cluster's users and
// groups, which this caller may search.
const deskPeople = {
	default: {
		project: [
			{ kind: 'Group', name: 'designers', roles: ['edit'], members: 4 },
			{ kind: 'Group', name: 'web-admins', roles: ['admin'], members: 2 },
			{ kind: 'User', name: 'alice', roles: ['admin'] },
			{ kind: 'User', name: 'dana', roles: ['edit'] },
		],
		users: true,
		groups: true,
	},
};
const clusterPeople = [
	{ kind: 'User', name: 'alice', fullName: 'Alice Martin' },
	{ kind: 'User', name: 'carla', fullName: 'Carla Diaz' },
	{ kind: 'User', name: 'carol', fullName: 'Carol Chen' },
	{ kind: 'User', name: 'dana', fullName: 'Dana Ruiz' },
	{ kind: 'User', name: 'oscar', fullName: 'Oscar Carver' },
	{ kind: 'Group', name: 'cad-team', members: 3 },
	{ kind: 'Group', name: 'designers', members: 4 },
	{ kind: 'Group', name: 'ops', members: 1 },
];
const desktops = {
	...base,
	name: 'desktops',
	modules: { desktops: true },
	inventory: { ...base.inventory, desktopsVersion: 1 },
	desktops: deskube,
	people: deskPeople,
	clusterPeople,
};
// carol-dev, of class office which sets no size, got Ready and was never
// used: its pod holds the web bridge's share alone, never its size.
const desktopsunsized = {
	...desktops,
	name: 'desktopsunsized',
	desktops: {
		...deskube,
		desktops: deskube.desktops.map((d) =>
			d.name === 'carol-dev' ? { ...d, lastActive: iso(0), noSessionYet: true } : d,
		),
	},
	deskUsage: {
		'web-prod/carol-dev': {
			updated: Math.floor(now().getTime() / 1000),
			pod: { node: 'worker-1', started: iso(1), restarts: 0, requests: {}, limits: {} },
			cpu: { used: 0.02 },
			memory: { used: 81 * 2 ** 20 },
		},
	},
};
// A project persona: pools and claims where it may list them, never desktops
// nor classes; in db-prod it may list nothing.
const unlisted = (namespace, ...resources) =>
	resources.map((resource) => ({ namespace, resource }));
const desktopsviewer = {
	...desktops,
	name: 'desktopsviewer',
	// Another watermark: switching from desktops reads as a move.
	inventory: { ...base.inventory, desktopsVersion: 2 },
	desktops: {
		...deskube,
		classes: [],
		pools: deskube.pools.map((p) => ({ ...p, desktops: [] })),
		desktops: [],
		claims: deskube.claims.filter((c) => c.namespace !== 'db-prod'),
		unlisted: [
			...unlisted('', 'vdiclasses'),
			...unlisted('batch-prod', 'vdiinstances'),
			...unlisted('db-prod', 'vdiclaims', 'vdiinstances', 'vdipools'),
			...unlisted('web-prod', 'vdiinstances'),
		],
	},
};
// A caller who may list no DeskuBe kind: an answer that never syncs and no
// watermark, as on a cluster without DeskuBe.
const desktopsunread = {
	...base,
	name: 'desktopsunread',
	modules: { desktops: true },
	desktops: { synced: false, classes: [], pools: [], desktops: [], claims: [], unlisted: [] },
};
// A caller who reads the desktops and may act on none of eng's.
const desktopsrefused = {
	...desktops,
	name: 'desktopsrefused',
	desktopCapabilities: {
		'web-prod/eng': { restart: false, power: false, release: false },
	},
};
// bob deleted his claim eng-bob and someone made another under that name,
// carol-dev was deleted and made again, which the console has not heard of:
// the same names, other UIDs. And dan took the warm eng-w2c8d, under its UID.
const desktopsreclaimed = {
	...desktops,
	name: 'desktopsreclaimed',
	desktops: {
		...deskube,
		pools: deskube.pools.map((p) => ({
			...p,
			desktops: p.desktops.map((d) => (d.name === 'eng-w2c8d' ? { ...d, owner: 'dan' } : d)),
		})),
		desktops: deskube.desktops.map((d) =>
			d.name === 'carol-dev' ? { ...d, uid: 'uid-carol-dev-anew' } : d,
		),
		claims: deskube.claims.map((c) =>
			c.name === 'eng-bob' ? { ...c, uid: 'uid-eng-bob-anew' } : c,
		),
	},
};
// team-batch before it has a repo: the answer covers none of batch-prod.
const desktopsnorepo = {
	...desktops,
	name: 'desktopsnorepo',
	inventory: {
		...base.inventory,
		desktopsVersion: 3,
		projects: base.inventory.projects.map((p) =>
			p.name === 'team-batch' ? { ...p, repo: '' } : p,
		),
	},
	desktops: {
		...deskube,
		pools: deskube.pools.filter((p) => p.namespace !== 'batch-prod'),
		claims: deskube.claims.filter((c) => c.namespace !== 'batch-prod'),
		unlisted: deskube.unlisted.filter((u) => u.namespace !== 'batch-prod'),
	},
};
// The console lost its watch on a kind: what it shows of it may be out of date.
const stale = (name, ...kinds) => ({ ...desktops, name, desktops: { ...deskube, stale: kinds } });
const desktopsstale = stale('desktopsstale', 'vdiinstances');
const desktopsclaimsstale = stale('desktopsclaimsstale', 'vdiclaims');
const desktopspoolsstale = stale('desktopspoolsstale', 'vdipools');
const desktopsnovms = {
	...novms,
	name: 'desktopsnovms',
	modules: { vms: false, desktops: true },
	inventory: { ...novms.inventory, desktopsVersion: 1 },
	desktops: deskube,
};

// The caller may turn desktops on in web-prod and not in db-prod; batch-prod
// has them on in git.
const desktopsgrants = {
	...desktops,
	name: 'desktopsgrants',
	capabilities: {
		'web-prod': { project: { desktops: ['web-prod'] } },
		'batch-prod': { project: { desktopsOn: ['batch-prod'] } },
	},
};
// web-prod has no admin grant in git for its desktop grants to follow.
const desktopsungranted = {
	...desktopsgrants,
	name: 'desktopsungranted',
	capabilities: {
		...desktopsgrants.capabilities,
		'web-prod': { project: { syncAccess: true, desktopsUngranted: ['web-prod'] } },
	},
};
// This caller may not list db-prod's role bindings: whether desktops are on
// there is not its to see.
const desktopsunseen = {
	...desktopsgrants,
	name: 'desktopsunseen',
	capabilities: {
		...desktopsgrants.capabilities,
		'db-prod': { project: { desktopsUnseen: ['db-prod'] } },
	},
};
// batch-prod has desktops on in git, its namespace not labeled for the
// portal: turning desktops on, which this caller may, stages the label.
const desktopsunserved = {
	...desktopsgrants,
	name: 'desktopsunserved',
	capabilities: {
		...desktopsgrants.capabilities,
		'batch-prod': {
			project: {
				desktopsOn: ['batch-prod'],
				desktopsUnserved: ['batch-prod'],
				desktops: ['batch-prod'],
			},
		},
	},
};

// What the Desktops overview and pages read: design is full with bob and
// carol waiting, gina's home goes in 2 days and her update waits for her
// session; qa-desk's image needs what class office does not set; eng-gpu's
// sync failed; brave streams on a GPU; render-1 got Ready 20 min ago and was
// never used; batch-prod is on and not served.
const GiB = 2 ** 30;
const ahead = (days) => new Date(now().getTime() + days * 86_400_000).toISOString();
const linked = (ns, name) => [`https://desktops.example/desktops/${ns}/${name}`];
const dashDesk = (namespace, name, over) =>
	desk(namespace, name, { links: linked(namespace, name), ...over });
const dashClaim = (namespace, name, over) => ({
	namespace,
	name,
	uid: `uid-${name}`,
	user: name.split('-').pop(),
	running: true,
	phase: 'Bound',
	...over,
});
const dash = {
	synced: true,
	classes: [
		{
			name: 'gpu',
			image: 'quay.io/example/desktop-gpu:1',
			size: { cpu: 4, memory: 8 * GiB, gpu: { 'nvidia.com/gpu': 1 } },
			pod: { cpu: 4.055, memory: 8 * GiB + 48 * 2 ** 20, gpu: { 'nvidia.com/gpu': 1 } },
		},
		{
			name: 'office',
			image: 'quay.io/example/desktop-office:1.4',
			idleTimeout: '30m0s',
			size: { cpu: 2, memory: 4 * GiB },
			pod: { cpu: 2.055, memory: 4 * GiB + 48 * 2 ** 20 },
			sourceFile: 'desktopclasses/office.yaml',
		},
	],
	pools: [
		{
			namespace: 'web-prod',
			name: 'design',
			class: 'office',
			seats: 2,
			keepWarm: 0,
			assignment: 'Personal',
			releaseAfter: '720h0m0s',
			subjects: [{ kind: 'Group', name: 'designers' }],
			counts: { held: 2, inSession: 1, ready: 2, stopped: 0, warm: 0, free: 0, waiting: 2 },
			conditions: poolReady,
			sourceFile: 'web-prod/desktoppools/design.yaml',
			sync: 'Synced',
			desktops: [
				dashDesk('web-prod', 'design-1', {
					pool: 'design',
					pooled: true,
					owner: 'alice',
					claim: 'design-alice',
					session: 'busy',
					sessionSince: iso(125),
					stream: { encoder: 'libx264', gpu: false, bitrate: 7e6, width: 1920, height: 1080 },
				}),
				dashDesk('web-prod', 'design-2', {
					pool: 'design',
					pooled: true,
					owner: 'gina',
					claim: 'design-gina',
					lastActive: iso(52),
					conditions: [
						{ type: 'Ready', status: 'True', reason: 'Aggregate' },
						{ type: 'UpdatePending', status: 'True', reason: 'SessionBusy' },
					],
				}),
			],
		},
		{
			namespace: 'web-prod',
			name: 'eng-gpu',
			class: 'gpu',
			seats: 2,
			keepWarm: 0,
			assignment: 'Personal',
			counts: { held: 1, inSession: 0, ready: 1, stopped: 0, warm: 0, free: 1, waiting: 0 },
			conditions: poolReady,
			sourceFile: 'web-prod/desktoppools/eng-gpu.yaml',
			sync: 'OutOfSync',
			syncError: 'admission webhook denied the request: seats over quota',
			desktops: [
				dashDesk('web-prod', 'eng-gpu-1', {
					class: 'gpu',
					pool: 'eng-gpu',
					pooled: true,
					owner: 'dave',
					claim: 'eng-gpu-dave',
					lastActive: iso(10),
					gpu: { 'nvidia.com/gpu': 1 },
				}),
			],
		},
	],
	desktops: [
		dashDesk('web-prod', 'brave', {
			class: 'gpu',
			owner: 'epheo',
			session: 'busy',
			sessionSince: iso(10),
			gpu: { 'nvidia.com/gpu': 1 },
			stream: {
				encoder: 'h264_nvenc',
				gpu: true,
				bitrate: 12e6,
				width: 2560,
				height: 1440,
				fps: 60,
			},
			sourceFile: 'web-prod/desktops/brave.yaml',
			sync: 'Synced',
			claim: 'brave-epheo',
		}),
		desk('web-prod', 'qa-desk', {
			owner: 'erin',
			phase: 'Failed',
			session: undefined,
			unmetNeeds: ['nestedSandboxes'],
			conditions: [
				{
					type: 'PodReady',
					status: 'False',
					reason: 'ImageNeedsUnmet',
					message: 'unmet-needs: nestedSandboxes',
				},
			],
			sourceFile: 'web-prod/desktops/qa-desk.yaml',
			sync: 'Synced',
		}),
		desk('batch-prod', 'render-1', {
			class: 'gpu',
			owner: 'frank',
			lastActive: iso(20),
			noSessionYet: true,
		}),
	],
	claims: [
		dashClaim('web-prod', 'design-alice', { pool: 'design', desktop: 'design-1' }),
		dashClaim('web-prod', 'design-gina', {
			pool: 'design',
			desktop: 'design-2',
			releaseAt: ahead(2.5),
		}),
		dashClaim('web-prod', 'design-bob', {
			pool: 'design',
			phase: 'Waiting',
			position: 1,
			created: iso(12),
		}),
		dashClaim('web-prod', 'design-carol', {
			pool: 'design',
			phase: 'Waiting',
			position: 2,
			created: iso(3),
		}),
		dashClaim('web-prod', 'eng-gpu-dave', { pool: 'eng-gpu', desktop: 'eng-gpu-1' }),
		dashClaim('web-prod', 'brave-epheo', { desktop: 'brave' }),
	],
	unlisted: [],
};
const desktopsdash = {
	...desktopsunserved,
	name: 'desktopsdash',
	desktops: dash,
	metrics: {
		...desktopsunserved.metrics,
		hostCapacity: {
			...hostCapacity,
			nodes: hostCapacity.nodes.map((n, i) => ({
				...n,
				cpuRequested: 8,
				memRequested: 32e9,
				...(i === 0 ? { extended: { nvidia_com_gpu: { allocatable: 12, requested: 9 } } } : {}),
			})),
		},
	},
	deskUsage: {
		'web-prod/brave': {
			updated: Math.floor(now().getTime() / 1000),
			pod: {
				node: 'worker-1',
				started: iso(12),
				restarts: 0,
				requests: { cpu: 4, memory: 8 * GiB, gpu: { 'nvidia.com/gpu': 1 } },
				limits: { cpu: 4, memory: 8 * GiB },
			},
			cpu: { used: 1.3, total: 4 },
			memory: { used: 3.1 * GiB, total: 8 * GiB },
			home: { used: 12 * GiB, total: 50 * GiB },
		},
	},
	deskEvents: {
		'web-prod/brave': [
			{
				namespace: 'web-prod',
				name: 'brave-6d4f8b9c7-x2k4p',
				type: 'Normal',
				reason: 'Started',
				message: 'Started container desktop',
				object: 'Pod',
				lastSeen: iso(12),
			},
		],
	},
	deskHomes: {
		'web-prod/design': {
			updated: Math.floor(now().getTime() / 1000),
			homes: {
				'design-1': { used: 12 * GiB, total: 50 * GiB },
				'design-2': { used: 31 * GiB, total: 50 * GiB },
			},
		},
	},
};

// What git declares beside what runs: eng and carol-dev in git and synced,
// render in git and refused, lab, ops-desk and the class cad not in git, and
// eng-old a desktop eng let go of, still carrying its labels.
const gitOf = (path, sync = 'Synced', more = {}) => ({
	sourceFile: path,
	sync,
	health: 'Healthy',
	...more,
});
const deskubeGit = {
	...deskube,
	classes: deskube.classes.map((c) =>
		c.name === 'office' ? { ...c, ...gitOf('desktop-classes/office.yaml') } : c,
	),
	pools: deskube.pools.map((p) =>
		p.name === 'eng'
			? { ...p, ...gitOf('web-prod/desktop-pools/eng.yaml') }
			: p.name === 'render'
				? {
						...p,
						...gitOf('batch-prod/desktop-pools/render.yaml', 'OutOfSync', {
							syncError:
								'admission webhook "vdipool.desku.be" denied the request: seats below held',
						}),
					}
				: p,
	),
	desktops: [
		...deskube.desktops.map((d) =>
			d.name === 'carol-dev' ? { ...d, ...gitOf('web-prod/desktops/carol-dev.yaml') } : d,
		),
		desk('web-prod', 'eng-old', {
			pooled: true,
			owner: 'zoe',
			running: false,
			phase: 'Stopped',
			session: undefined,
		}),
	],
};
const desktopsgit = { ...desktops, name: 'desktopsgit', desktops: deskubeGit };
// What git declares, managed: eng holds two seats; lab, in git, holds none;
// dana-dev, made one by one and off in git, has no claim yet. A door serves
// carol-dev, two serve dana-dev.
const desktopsmanage = {
	...desktopsgit,
	name: 'desktopsmanage',
	desktops: {
		...deskubeGit,
		pools: deskubeGit.pools.map((p) =>
			p.name === 'lab' ? { ...p, ...gitOf('web-prod/desktop-pools/lab.yaml') } : p,
		),
		desktops: [
			...deskubeGit.desktops.map((d) =>
				d.name === 'carol-dev'
					? { ...d, links: ['https://desktops.example/desktops/web-prod/carol-dev'] }
					: d,
			),
			desk('web-prod', 'dana-dev', {
				owner: 'dana',
				running: false,
				phase: 'Stopped',
				session: undefined,
				links: [
					'https://desktops.example/desktops/web-prod/dana-dev',
					'https://lab.example/desktops/web-prod/dana-dev',
				],
				...gitOf('web-prod/desktops/dana-dev.yaml'),
			}),
		],
	},
};
// A project viewer: it reads them all and may adopt none, nor is told a
// class's file.
const desktopsgitviewer = {
	...desktopsgit,
	name: 'desktopsgitviewer',
	desktops: {
		...deskubeGit,
		classes: deskubeGit.classes.map((c) => ({ ...c, sourceFile: undefined })),
	},
	capabilities: {
		default: {
			desktopPool: { create: false, update: false, delete: false },
			desktop: { create: false, update: false, delete: false },
		},
		cluster: { desktopClass: { create: false, update: false, delete: false } },
	},
};
// A project admin on an install whose Argo CD applies no desktop as the
// project's own account yet.
const desktopsgitheld = {
	...desktopsgit,
	name: 'desktopsgitheld',
	capabilities: {
		default: {
			desktopPool: { create: false, update: false, delete: false },
			desktop: { create: false, update: false, delete: false },
			desktopsHeld: true,
		},
	},
};
// A caller who writes pools and desktops in web-prod and may bind no one
// there: a new owner or new subjects ask what it lacks.
const desktopsunbound = { ...desktopsgit, name: 'desktopsunbound', desktopsUnbound: ['web-prod'] };
// A cluster that keeps no user or group objects: whom the project grants is
// still read from git, and any other name is typed.
const desktopspeoplefree = {
	...desktopsgit,
	name: 'desktopspeoplefree',
	people: { default: { ...deskPeople.default, users: false, groups: false } },
};
// Images that need a class field nothing they are made of sets: carol-dev's
// class office, and brave-dev, made of an image alone.
const needsUnmet = (fields) => ({
	type: 'PodReady',
	status: 'False',
	reason: 'ImageNeedsUnmet',
	message: `the image needs ${fields}, which its class does not set`,
});
const desktopsneeds = {
	...desktopsgit,
	name: 'desktopsneeds',
	desktops: {
		...deskubeGit,
		desktops: [
			...deskubeGit.desktops.map((d) =>
				d.name === 'carol-dev' ? { ...d, conditions: [needsUnmet('nestedSandboxes')] } : d,
			),
			desk('web-prod', 'brave-dev', {
				class: undefined,
				image: 'quay.io/example/desktop-brave:1',
				owner: 'dana',
				...gitOf('web-prod/desktops/brave-dev.yaml'),
				conditions: [needsUnmet('nestedSandboxes')],
			}),
		],
	},
};
// The same, to a project viewer.
const desktopsneedsviewer = {
	...desktopsgitviewer,
	name: 'desktopsneedsviewer',
	desktops: { ...desktopsneeds.desktops, classes: desktopsgitviewer.desktops.classes },
};
// No class yet, to a class author.
const desktopsnoclass = {
	...desktopsgit,
	name: 'desktopsnoclass',
	desktops: { ...deskubeGit, classes: [] },
};
// A project admin who may not list the classes, cluster-scoped as they are.
const desktopsclassesunread = {
	...desktopsgit,
	name: 'desktopsclassesunread',
	desktops: {
		...deskubeGit,
		classes: [],
		unlisted: [...deskubeGit.unlisted, { namespace: '', resource: 'vdiclasses' }],
	},
	capabilities: { cluster: { desktopClass: { create: false, update: false, delete: false } } },
};
// No class yet, to a project admin who may not add one.
const desktopsnoclasstenant = {
	...desktopsnoclass,
	name: 'desktopsnoclasstenant',
	capabilities: { cluster: { desktopClass: { create: false, update: false, delete: false } } },
};
// A cluster admin on an install whose desktops guard is out of date, so
// Argo CD applies no desktop as the project's own account.
const desktopsguardstale = {
	...desktopsgitheld,
	name: 'desktopsguardstale',
	capabilities: { ...desktopsgitheld.capabilities, cluster: { adminObjects: true } },
	adminObjects: {
		operator: 'system:serviceaccount:dotvirt-operator:dotvirt-operator-controller',
		namespace: 'dotvirt',
		argoNamespace: 'openshift-gitops',
		argoController: 'openshift-gitops-argocd-application-controller',
		images: [],
		desktopsGuard: 'Outdated',
		objects: [
			{
				purpose: "Bounds Argo CD's application controllers",
				kind: 'ValidatingAdmissionPolicy',
				name: 'dotvirt-argo-desktops',
				state: 'Outdated',
				detail: 'ValidatingAdmissionPolicy dotvirt-argo-desktops was rendered by another version',
				object: guardObject('ValidatingAdmissionPolicy', 'dotvirt-argo-desktops'),
			},
			{
				purpose: 'Enforces dotvirt-argo-desktops',
				kind: 'ValidatingAdmissionPolicyBinding',
				name: 'dotvirt-argo-desktops',
				state: 'Installed',
				object: guardObject('ValidatingAdmissionPolicyBinding', 'dotvirt-argo-desktops'),
			},
		],
	},
};

// de, a desktop git declares in web-prod that Argo CD could not create, and
// design, a pool it has not applied yet.
const forbidden =
	'vdiinstances.vdi.desku.be is forbidden: User "system:serviceaccount:openshift-gitops:dotvirt-p-team-web" cannot create resource "vdiinstances" in API group "vdi.desku.be" in the namespace "web-prod"';
const inGit = (over = {}) => [
	{
		resource: 'vdiinstances',
		namespace: 'web-prod',
		name: 'de',
		sourceFile: 'web-prod/desktops/de.yaml',
		sync: 'OutOfSync',
		health: 'Missing',
		syncError: forbidden,
		syncStalled: true,
		...over,
	},
	{
		resource: 'vdipools',
		namespace: 'web-prod',
		name: 'design',
		sourceFile: 'web-prod/desktop-pools/design.yaml',
	},
];
// A platform admin, where desktops are not on in web-prod: it may turn them
// on, and Argo CD gave up on de, which they hold back.
const desktopsoff = {
	...desktopsgit,
	name: 'desktopsoff',
	desktopsOff: ['web-prod'],
	capabilities: {
		'web-prod': {
			desktopPool: { create: false, update: false, delete: false },
			desktop: { create: false, update: false, delete: false },
			desktopsOff: true,
			project: { desktops: ['web-prod'] },
		},
	},
	desktops: { ...deskubeGit, inGit: inGit() },
};
// The same, once the caller proposed turning desktops on in web-prod: its
// own platform PR #79 carries the grant.
const desktopsoffproposed = {
	...desktopsoff,
	name: 'desktopsoffproposed',
	inventory: {
		...desktopsoff.inventory,
		proposals: [
			...(desktopsoff.inventory.proposals ?? []),
			{
				project: 'platform',
				prNumber: 79,
				prURL: 'https://forge.example/dotvirt/platform/pulls/79',
				title: 'Turn desktops on in web-prod',
				branch: 'dotvirt/proposed/admin/platform-7c7c',
				by: 'admin',
				mine: true,
			},
		],
	},
	proposalItems: {
		'platform#79': [
			{
				kind: 'create',
				resource: 'rolebinding',
				namespace: 'web-prod',
				name: 'web-prod-desktops',
				changes: [],
			},
		],
	},
	capabilities: { ...desktopsoff.capabilities, cluster: { platformRead: true } },
};
// A project admin where desktops are off in web-prod: told so, as it may
// list its role bindings, and who turns them on.
const desktopsoffadmin = {
	...desktopsoff,
	name: 'desktopsoffadmin',
	capabilities: {
		'web-prod': { ...desktopsoff.capabilities['web-prod'], project: {} },
	},
};
// Desktops on in web-prod since, and Argo CD gave up on de before: a resync
// applies it.
const desktopsstalled = {
	...desktopsgit,
	name: 'desktopsstalled',
	desktops: { ...deskubeGit, inGit: inGit() },
};
// de once it runs, as hetznet reported it: its pod crash loops, while
// UnpairPending and UpdatePending read False because all is well.
const desktopscrash = {
	...desktopsgit,
	name: 'desktopscrash',
	desktops: {
		...deskubeGit,
		desktops: [
			...deskubeGit.desktops,
			desk('web-prod', 'de', {
				class: undefined,
				image: 'quay.io/example/desktop:3',
				running: true,
				phase: 'Failed',
				session: undefined,
				...gitOf('web-prod/desktops/de.yaml'),
				conditions: [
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
				],
			}),
		],
	},
};
// The same, to a project viewer, who may resync nothing, and reads only that
// Argo CD failed: its reason can say whether desktops are on.
const desktopsstalledviewer = {
	...desktopsgitviewer,
	name: 'desktopsstalledviewer',
	desktops: {
		...desktopsgitviewer.desktops,
		inGit: inGit({ syncError: 'Argo CD could not apply it; a project admin can read why' }),
	},
};

// Desktops made one by one in git, each powered otherwise: carol-dev on, on
// her running claim; erin-dev off in git, her claim running on top; frank-dev
// on in git and stopped on his claim, which DeskuBe records; gina-dev on in
// git, stopped by DeskuBe with no claim holding it; hal-dev the same, with no
// owner yet.
const declared = (name, owner, over = {}) =>
	desk('web-prod', name, {
		owner,
		claim: owner,
		...gitOf(`web-prod/desktops/${name}.yaml`),
		...over,
	});
const ownClaim = (owner, desktop, over = {}) => ({
	namespace: 'web-prod',
	name: owner,
	uid: `uid-${owner}`,
	user: owner,
	desktop,
	running: true,
	phase: 'Bound',
	...over,
});
const stoppedDesk = { running: true, phase: 'Stopped', session: undefined };
const deskubePower = {
	...deskubeGit,
	desktops: [
		...deskubeGit.desktops,
		declared('erin-dev', 'erin', { running: false, phase: 'Stopped', session: undefined }),
		declared('frank-dev', 'frank', { ...stoppedDesk, idleStopped: iso(45) }),
		declared('gina-dev', 'gina', { ...stoppedDesk, claim: undefined, idleStopped: iso(180) }),
		declared('hal-dev', undefined, { ...stoppedDesk, idleStopped: iso(60) }),
	],
	claims: [
		...deskubeGit.claims,
		ownClaim('erin', 'erin-dev', {
			message: 'VdiInstance erin-dev is powered off by its spec.running: an admin turns it on',
		}),
		ownClaim('frank', 'frank-dev', { running: false, lastUsed: iso(45) }),
	],
};
const desktopspower = { ...desktops, name: 'desktopspower', desktops: deskubePower };
// A project viewer: it may change no desktop in git, nor start or stop
// another's.
const desktopspowerviewer = {
	...desktopspower,
	name: 'desktopspowerviewer',
	capabilities: { default: { desktop: { create: false, update: false, delete: false } } },
	desktopCapabilities: Object.fromEntries(
		['carol-dev', 'erin-dev', 'frank-dev', 'gina-dev'].map((d) => [
			`web-prod/${d}`,
			{ power: false, restart: false },
		]),
	),
};
// frank deleted his claim on frank-dev and made another under its name.
const desktopspowerreclaimed = {
	...desktopspower,
	name: 'desktopspowerreclaimed',
	desktops: {
		...deskubePower,
		claims: deskubePower.claims.map((c) =>
			c.name === 'frank' ? { ...c, uid: 'uid-frank-anew' } : c,
		),
	},
};

// --- publishing ---
// The install publishes under apps.example.com. team-web may be turned on and
// its web-edge namespace, on a VM Network of its own, is not reached; this
// caller may not for team-db; team-batch is on in git.
const publishing = {
	...base,
	name: 'publishing',
	modules: { routes: true, publishDomain: 'apps.example.com' },
	inventory: {
		...base.inventory,
		projects: base.inventory.projects.map((p) =>
			p.name === 'team-web'
				? {
						...p,
						namespaces: [...p.namespaces, { namespace: 'web-edge', canAuthor: true, vms: [] }],
					}
				: p,
		),
	},
	capabilities: {
		'web-prod': {
			project: {
				publishing: true,
				publishingReach: ['web-prod'],
				publishNamespace: 'team-web-publish',
			},
		},
		'batch-prod': {
			project: {
				publishingOn: true,
				publishingReach: ['batch-prod'],
				publishNamespace: 'team-batch-publish',
			},
		},
	},
};
// team-db is on a VM Network: the caller could, but it waits.
const publishingwaits = {
	...publishing,
	name: 'publishingwaits',
	capabilities: { ...publishing.capabilities, 'db-prod': { project: { publishingWaits: true } } },
};
// team-db has no publish namespace: it waits on one, which the caller may
// create.
const publishingunhoused = {
	...publishing,
	name: 'publishingunhoused',
	capabilities: {
		...publishing.capabilities,
		'db-prod': {
			project: {
				publishingUnhoused: true,
				publishNamespaceCreate: true,
				publishNamespace: 'team-db-publish',
			},
		},
	},
};
// A user's own project holds team-db-publish: it must go first.
const publishingheld = {
	...publishing,
	name: 'publishingheld',
	capabilities: {
		...publishing.capabilities,
		'db-prod': {
			project: {
				publishingUnhoused: true,
				publishNameHeld: true,
				publishNameRequested: true,
				publishNamespace: 'team-db-publish',
			},
		},
	},
};
// team-web has a VM Network its namespaces share: a new namespace joins it
// unless told otherwise.
const projectnetwork = {
	...base,
	name: 'projectnetwork',
	capabilities: { 'web-prod': { project: { newNamespace: true, projectNetwork: true } } },
};
// A provider's dress: its name, logo, stylesheet and links back to its app.
const branded = {
	...base,
	name: 'branded',
	branding: {
		info: {
			productName: 'Uniwatt Cloud',
			theme: true,
			logo: true,
			links: [
				{ label: 'Account', url: 'https://c.example/account' },
				{ label: 'Billing', url: 'https://c.example/billing', icon: 'billing.svg' },
				// The fixture's own origin: the console itself.
				{
					label: 'Console',
					url: `http://localhost:${process.env.FIXTURE_PORT ?? 4173}/`,
					icon: 'console.svg',
				},
			],
		},
		theme: ':root { --branded-marker: 1; }',
		logo: '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"/>',
		icons: {
			'billing.svg': '<svg xmlns="http://www.w3.org/2000/svg" width="22" height="22"/>',
			'console.svg': '<svg xmlns="http://www.w3.org/2000/svg" width="22" height="22"/>',
		},
	},
};
// Each of team-db's namespaces has a VM Network of its own: not offered.
const publishingapart = {
	...publishing,
	name: 'publishingapart',
	capabilities: { ...publishing.capabilities, 'db-prod': { project: { publishingApart: true } } },
};

// web-prod's quotas forbid fast-ssd, the cluster default; db-prod's forbid
// bulk-hdd, the shared class; batch-prod's forbid every class.
const classquota = {
	...base,
	name: 'classquota',
	classQuotas: {
		'web-prod': ['fast-ssd'],
		'db-prod': ['bulk-hdd'],
		'batch-prod': ['fast-ssd', 'bulk-hdd'],
	},
};
// On r-drbd, web-prod's quotas forbid the nvme two-copy class.
const replicatedquota = {
	...replicated,
	name: 'replicatedquota',
	classQuotas: { 'web-prod': ['r-drbd-replicated'] },
};

export const scenarios = {
	desktops,
	desktopsunsized,
	desktopsviewer,
	desktopsunread,
	desktopsrefused,
	desktopsreclaimed,
	desktopsnorepo,
	desktopsstale,
	desktopsclaimsstale,
	desktopspoolsstale,
	desktopsnovms,
	desktopsgrants,
	desktopsungranted,
	desktopsunseen,
	desktopsunserved,
	desktopsdash,
	desktopsgit,
	desktopsmanage,
	desktopsgitviewer,
	desktopsgitheld,
	desktopsunbound,
	desktopspeoplefree,
	desktopsneeds,
	desktopsneedsviewer,
	desktopsnoclass,
	desktopsclassesunread,
	desktopsnoclasstenant,
	desktopsguardstale,
	desktopsoff,
	desktopsoffproposed,
	desktopsoffadmin,
	desktopscrash,
	desktopsstalled,
	desktopsstalledviewer,
	desktopspower,
	desktopspowerviewer,
	desktopspowerreclaimed,
	classquota,
	replicatedquota,
	publishing,
	publishingwaits,
	publishingunhoused,
	publishingheld,
	publishingapart,
	projectnetwork,
	branded,
	fronted,
	frontedtenant,
	replicated,
	replicatedalike,
	replicatedsplit,
	replicatedreadonly,
	replicatedtenant,
	novms,
	nonetworks,
	noolm,
	nomachineconfig,
	residue,
	refused,
	refusedtenant,
	sso,
	oidcsessionless,
	delegated,
	delegatedabandon,
	delegatednowrite,
	delegateddown,
	ssoready,
	oidc,
	forgeadmin,
	adminobjects,
	adminobjectsdenied,
	adminobjectscredential,
	adminobjectscredentialdenied,
	adminobjectsstale,
	base,
	empty,
	degraded,
	drift,
	large: largeScenario(),
	access: accessScenario(),
	// A full platform at the boards' numbers (2,846 VMs, 131 networks, 3,412
	// disks); see scale.mjs.
	scale: withUnfinishedImages(withScaleAttachments(withScaleNetworking(scaleScenario(base)))),
	dupnames,
	tenant: tenantView(base, 'team-web'),
	noboot,
	noupload,
	uploadoff,
	unfinished,
	nodelete,
	metricsoff,
	caps: capsDenied,
	hosttrouble,
	withheld,
	draftsdown,
	platstager,
	partialrepo,
	kindrepo,
	forkpr,
	pushedbranch,
	seedoffer,
};
