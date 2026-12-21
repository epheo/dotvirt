import { afterEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({
	api: { capabilities: vi.fn(), desktopCapabilities: vi.fn() },
	Unauthorized: class extends Error {},
}));
vi.mock('#lib/api.js', async (actual) => ({ ...(await actual<object>()), ...api }));

import { ACCESS_UNKNOWN } from './authoring';
import {
	clusterGate,
	DESKTOPS_HELD,
	desktopCreateGate,
	desktopsOffWhy,
	desktopGate,
	desktopGitGate,
	desktopsGate,
	hostGate,
	imageGate,
	namespaceHistoryGate,
	objectGate,
	projectGate,
	repoGate,
	repoReadGate,
	templateSaveGate,
	vmEditGate,
	vmGate,
} from './gates';
import { CHECKING, caps } from './state/caps.svelte';

// Every control reads the field its server gate asks, and says why not in one
// line: git does not hold the VM, the check failed, or the server's no.

const flush = () => new Promise((r) => setTimeout(r, 0));
const own = (v: boolean) => ({ create: v, update: v, delete: v });

afterEach(() => {
	caps.reset();
	api.api.capabilities.mockReset();
	api.api.desktopCapabilities.mockReset();
});

async function answer(body: unknown) {
	api.api.capabilities.mockResolvedValue(body);
	caps.invalidate();
	void caps.cluster;
	caps.ns('web');
	await flush();
}

describe('imageGate', () => {
	it('offers deleting a boot image on its own field', async () => {
		await answer({
			namespace: { namespace: 'web', bootImageImport: true, bootImageDelete: false },
		});
		expect(imageGate.import('web').ok).toBe(true);
		expect(imageGate.delete('web').why).toBe('You may not delete boot images in web.');
		await answer({ namespace: { namespace: 'web', bootImageDelete: true } });
		expect(imageGate.delete('web').ok).toBe(true);
	});
});

describe('desktopsGate', () => {
	it('offers turning desktops on in the namespaces its project answer lists', async () => {
		await answer({
			namespace: { namespace: 'web', project: { name: 'shop', desktops: ['web'] } },
		});
		expect(desktopsGate.on('web', 'web').ok).toBe(true);
		expect(desktopsGate.on('web', 'db').why).toBe('You may not turn desktops on in db.');
	});
});

describe('desktopGitGate', () => {
	const pool = { resource: 'desktoppool', namespace: 'web' };
	const cls = { resource: 'desktopclass', namespace: 'cluster' };

	it("adopts a pool on its own field and a class on the cluster's", async () => {
		await answer({
			cluster: { desktopClass: { create: true, update: false, delete: false } },
			namespace: { namespace: 'web', desktopPool: own(false), desktop: own(true) },
		});
		expect(desktopGitGate(pool).why).toBe('You may not create desktop pools in web.');
		expect(desktopGitGate({ resource: 'desktop', namespace: 'web' }).ok).toBe(true);
		expect(desktopGitGate(cls).ok).toBe(true);
		expect(desktopGitGate(cls, 'update').why).toBe('You may not change desktop classes.');
	});

	it('says what holds a caller who could author one back, never that they may not', async () => {
		await answer({
			namespace: { namespace: 'web', desktopPool: own(false), desktopsHeld: true },
		});
		expect(desktopGitGate(pool)).toEqual({ ok: false, why: DESKTOPS_HELD });
		expect(desktopGitGate(pool, 'update')).toEqual({ ok: false, why: DESKTOPS_HELD });
	});

	it('says the platform repo could not be read, never that the caller may not', async () => {
		await answer({
			namespace: { namespace: 'web', desktopPool: own(false), desktopsUnknown: true },
		});
		expect(desktopGitGate(pool, 'create')).toEqual({
			ok: false,
			why: 'Whether desktops are on in web could not be read. Try again in a moment.',
		});
	});

	it('says desktops are off where they are, and who turns them on', async () => {
		await answer({
			namespace: { namespace: 'web', desktopPool: own(false), desktopsOff: true },
		});
		const why =
			"Desktops are off in web: a platform admin turns them on from the project's Configure tab.";
		expect(desktopsOffWhy('web')).toBe(why);
		expect(desktopGitGate(pool, 'create')).toEqual({ ok: false, why });
	});
});

describe('desktopCreateGate', () => {
	it('lands a new pool or desktop in the first namespace that takes one', async () => {
		api.api.capabilities.mockImplementation(async (ns: string) => ({
			namespace: { namespace: ns, desktopPool: own(ns === 'db'), desktop: own(false) },
		}));
		desktopCreateGate('desktoppool', ['web', 'db']);
		await flush();
		expect(desktopCreateGate('desktoppool', ['web', 'db'])).toEqual({
			ok: true,
			why: '',
			namespace: 'db',
			off: [],
		});
		expect(desktopCreateGate('desktop', ['web', 'db']).why).toBe(
			'You may not create desktops in web.',
		);
	});

	it('says nothing while any namespace is checking, and held over a no', async () => {
		expect(desktopCreateGate('desktoppool', ['web']).why).toBe(CHECKING);
		api.api.capabilities.mockImplementation(async (ns: string) => ({
			namespace: { namespace: ns, desktopPool: own(false), desktopsHeld: ns === 'db' },
		}));
		caps.invalidate();
		desktopCreateGate('desktoppool', ['web', 'db']);
		await flush();
		expect(desktopCreateGate('desktoppool', ['web', 'db']).why).toBe(DESKTOPS_HELD);
		expect(desktopCreateGate('desktoppool', []).ok).toBe(false);
	});

	it('names every namespace desktops are off in, where they are off in each', async () => {
		api.api.capabilities.mockImplementation(async (ns: string) => ({
			namespace: { namespace: ns, desktopPool: own(false), desktopsOff: true },
		}));
		caps.invalidate();
		desktopCreateGate('desktoppool', ['web', 'db']);
		await flush();
		expect(desktopCreateGate('desktoppool', ['web', 'db'])).toEqual({
			ok: false,
			why: "Desktops are off in web, db: a platform admin turns them on from the project's Configure tab.",
			namespace: '',
			off: ['web', 'db'],
		});
	});
});

describe('repoReadGate', () => {
	it("reads a tenant project's whole repo apart from one namespace's history", async () => {
		await answer({
			cluster: { platformRead: false },
			namespace: { namespace: 'web', repoRead: true, project: { name: 'team', repoRead: false } },
		});
		expect(namespaceHistoryGate('web').ok).toBe(true);
		expect(repoReadGate('team', 'web').why).toBe('You may not read all of team.');
		expect(repoReadGate('platform', 'web').why).toBe("You may not read the platform's changes.");
		await answer({
			cluster: { platformRead: true },
			namespace: { namespace: 'web', repoRead: false, project: { name: 'team', repoRead: true } },
		});
		expect(namespaceHistoryGate('web').why).toBe('You may not read the history in web.');
		expect(repoReadGate('team', 'web').ok).toBe(true);
		expect(repoReadGate('platform', '').ok).toBe(true);
	});
});

describe('vmEditGate', () => {
	it('names git first, then the right to change VMs there', async () => {
		await answer({ namespace: { namespace: 'web', vm: own(false) } });
		expect(vmEditGate({ namespace: 'web', sourceFile: '' }).why).toBe(
			'Not in git: adopt this VM first',
		);
		expect(
			vmEditGate({ namespace: 'web', sourceFile: '', adoptBlock: 'it is being deleted' }).why,
		).toBe('Not in git: it is being deleted');
		expect(vmEditGate({ namespace: 'web', sourceFile: 'vms/a.yaml' }).why).toBe(
			'You may not change VMs in web.',
		);
		await answer({ namespace: { namespace: 'web', vm: own(true) } });
		expect(vmEditGate({ namespace: 'web', sourceFile: 'vms/a.yaml' }).ok).toBe(true);
	});

	it('says the check failed when it did, not a denial', async () => {
		api.api.capabilities.mockRejectedValue(new Error('down'));
		caps.invalidate();
		vmGate.update('web');
		await flush();
		expect(vmGate.update('web').why).toBe(ACCESS_UNKNOWN);
	});
});

describe('objectGate', () => {
	it('reads the field of the object kind, cluster or namespaced', async () => {
		await answer({
			cluster: { uplink: { create: true, update: false, delete: true } },
			namespace: { namespace: 'web', networkPolicy: own(true) },
		});
		expect(objectGate({ resource: 'uplink', namespace: 'cluster' }, 'create').ok).toBe(true);
		expect(objectGate({ resource: 'uplink', namespace: 'cluster' }, 'update').why).toBe(
			'You may not change uplinks.',
		);
		expect(objectGate({ resource: 'networkpolicy', namespace: 'web' }, 'delete').ok).toBe(true);
		// An answer without the kind is a no.
		expect(objectGate({ resource: 'egressfirewall', namespace: 'web' }, 'create').ok).toBe(false);
	});
});

describe('the fields the audit named', () => {
	it('baseline cluster rules read their own field, not the admin one', async () => {
		await answer({
			cluster: { adminNetworkPolicy: own(true), baselineAdminNetworkPolicy: own(false) },
		});
		const baseline = { resource: 'baselineadminnetworkpolicy', namespace: 'cluster' };
		expect(objectGate(baseline, 'update').why).toBe(
			'You may not change the baseline cluster rule.',
		);
		expect(objectGate({ ...baseline, resource: 'adminnetworkpolicy' }, 'update').ok).toBe(true);
	});

	it('turning rebalancing off is its own field', async () => {
		await answer({ cluster: { drsEnable: true, drsDisable: false } });
		expect(clusterGate.rebalanceOn().ok).toBe(true);
		expect(clusterGate.rebalanceOff().why).toBe('You may not turn off rebalancing.');
	});

	it('sync access reads the project field', async () => {
		await answer({
			cluster: { platform: true, grantAdmin: true },
			namespace: { namespace: 'web', project: { name: 'p', syncAccess: false } },
		});
		expect(projectGate.syncAccess('web').why).toBe('You may not grant sync access.');
		await answer({ namespace: { namespace: 'web', project: { name: 'p', syncAccess: true } } });
		expect(projectGate.syncAccess('web').ok).toBe(true);
	});
});

describe('repoGate', () => {
	it('attaches and recovers on the project adopt field', async () => {
		await answer({
			cluster: { namespaceCreate: false },
			namespace: { namespace: 'web', project: { name: 'p', adopt: true } },
		});
		const nss = [{ namespace: 'web' }];
		expect(repoGate({ namespaces: nss }).ok).toBe(true);
		expect(repoGate({ repo: 'https://forge/p.git', namespaces: nss }).ok).toBe(true);
		await answer({ namespace: { namespace: 'web', project: { name: 'p', adopt: false } } });
		expect(repoGate({ repo: 'https://forge/p.git', namespaces: nss }).why).toBe(
			"You may not recover this project's repo.",
		);
	});
});

describe('templateSaveGate', () => {
	it('opens on either library', async () => {
		await answer({
			cluster: { sharedLibrary: true },
			namespace: { namespace: 'web', project: { name: 'p', templateEdit: false } },
		});
		expect(templateSaveGate('web').ok).toBe(true);
		await answer({
			cluster: { sharedLibrary: false },
			namespace: { namespace: 'web', project: { name: 'p', templateEdit: false } },
		});
		expect(templateSaveGate('web').why).toBe("You may not change this project's templates.");
	});
});

describe('desktopGate', () => {
	const bobs = {
		namespace: 'web',
		name: 'eng-1',
		pool: 'eng',
		claim: { name: 'eng-bob' },
		own: false,
	};

	it('reads one answer for a desktop and its claim, by name, for its three acts', async () => {
		api.api.desktopCapabilities.mockResolvedValue({
			desktops: {
				namespace: 'web',
				desktop: 'eng-1',
				claim: 'eng-bob',
				restart: true,
				power: false,
				release: true,
			},
		});
		desktopGate.restart(bobs);
		desktopGate.power(bobs);
		desktopGate.release(bobs);
		await flush();
		expect(api.api.desktopCapabilities).toHaveBeenCalledTimes(1);
		expect(api.api.desktopCapabilities).toHaveBeenCalledWith('web', 'eng-1', 'eng-bob');
		expect(desktopGate.restart(bobs).ok).toBe(true);
		expect(desktopGate.power(bobs).why).toBe(
			"You may not start or stop others' desktops of pool eng.",
		);
		expect(desktopGate.power({ ...bobs, own: true }).why).toBe(
			'You may not start or stop your desktop of pool eng.',
		);
		expect(desktopGate.release(bobs).ok).toBe(true);
		expect(api.api.capabilities).not.toHaveBeenCalled();
	});

	it('asks each desktop, and each claim of it, apart', async () => {
		api.api.desktopCapabilities.mockImplementation(
			(namespace: string, desktop: string, claim: string) =>
				Promise.resolve({ desktops: { namespace, desktop, claim, restart: desktop === 'solo' } }),
		);
		// Its owner's claim holds a desktop made one by one: asked with it.
		const solo = { namespace: 'web', name: 'solo', pool: '', claim: { name: 'solo' }, own: true };
		desktopGate.restart(solo);
		desktopGate.restart(bobs);
		desktopGate.restart({ ...bobs, claim: { name: 'eng-carol' } });
		await flush();
		expect(api.api.desktopCapabilities).toHaveBeenCalledTimes(3);
		expect(api.api.desktopCapabilities).toHaveBeenCalledWith('web', 'solo', 'solo');
		expect(desktopGate.restart(solo).ok).toBe(true);
		expect(desktopGate.restart(bobs).why).toBe('You may not restart eng-1.');
	});

	it('names what a desktop made one by one asks, its own or another', async () => {
		api.api.desktopCapabilities.mockResolvedValue({
			desktops: { namespace: 'web', desktop: 'solo', claim: 'solo', restart: true, power: false },
		});
		const solo = { namespace: 'web', name: 'solo', pool: '', claim: { name: 'solo' }, own: false };
		desktopGate.power(solo);
		await flush();
		expect(desktopGate.power(solo).why).toBe("You may not start or stop others' desktops in web.");
		expect(desktopGate.power({ ...solo, own: true }).why).toBe(
			'You may not start or stop your desktop solo.',
		);
	});
});

describe('hostGate', () => {
	it("reads the host read's own answer", () => {
		expect(hostGate({ canCordon: true })).toEqual({ ok: true, why: '' });
		expect(hostGate({ canCordon: false })).toEqual({
			ok: false,
			why: 'You may not cordon or drain hosts.',
		});
	});
});
