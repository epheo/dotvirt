import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { openEdit, openManifest } from './objects';
import { ui } from './state/ui.svelte';

// Edit reads the object back from git before its dialog opens: that read
// must neither report a sign-out as a failure nor open over a dialog the
// user opened while it was in flight.

const ref = { resource: 'networkpolicy', namespace: 'team-a', name: 'web' };
const spec = { ...ref, sourceFile: 'team-a/web.yaml', manifest: 'kind: NetworkPolicy\n' };
const json = (body: unknown) =>
	new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });

beforeEach(() => ui.reset());
afterEach(() => vi.unstubAllGlobals());

describe('openEdit', () => {
	it('opens the manifest editor when the form cannot hold the object', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => json(spec)),
		);
		await openEdit(ref);
		expect(ui.modal).toMatchObject({ kind: 'editManifest', name: 'web', yaml: spec.manifest });
	});

	it('opens a read with no spec as its manifest, with no reason given', async () => {
		const pool = { resource: 'desktoppool', namespace: 'team-a', name: 'lab' };
		vi.stubGlobal(
			'fetch',
			vi.fn(async () =>
				json({ ...pool, sourceFile: 'team-a/desktop-pools/lab.yaml', manifest: 'kind: VdiPool\n' }),
			),
		);
		await openEdit(pool);
		expect(ui.modal).toMatchObject({ kind: 'editManifest', name: 'lab', reason: '' });
	});

	it("opens a pool's form on the version read, and its manifest on asking", async () => {
		const pool = { resource: 'desktoppool', namespace: 'team-a', name: 'lab' };
		const spec = { namespace: 'team-a', name: 'lab', class: 'office', seats: 2 };
		const read = {
			...pool,
			sourceFile: 'team-a/desktop-pools/lab.yaml',
			manifest: 'kind: VdiPool\n',
			baseBlob: 'b2',
			spec,
		};
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => json(read)),
		);
		await openEdit(pool);
		expect(ui.modal).toEqual({
			kind: 'newDesktop',
			initial: { make: 'pool', spec, sourceFile: read.sourceFile, baseBlob: 'b2' },
		});
		ui.modal = null;
		await openManifest(pool);
		expect(ui.modal).toMatchObject({
			kind: 'editManifest',
			name: 'lab',
			baseBlob: 'b2',
			reason: '',
		});
	});

	it('hands the editor the version it read, so a stale edit is refused', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => json({ ...spec, baseBlob: 'b1' })),
		);
		await openEdit(ref);
		expect(ui.modal).toMatchObject({ kind: 'editManifest', baseBlob: 'b1' });
	});

	it('a sign-out raises no error toast', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response('', { status: 401 })),
		);
		await openEdit(ref);
		expect(ui.toasts).toEqual([]);
		expect(ui.modal).toBeNull();
	});

	it('a dialog opened during the read stays', async () => {
		let answer!: (r: Response) => void;
		vi.stubGlobal(
			'fetch',
			vi.fn(() => new Promise<Response>((r) => (answer = r))),
		);
		const opening = openEdit(ref);
		ui.modal = { kind: 'propose', project: 'p' };
		answer(json(spec));
		await opening;
		expect(ui.modal).toEqual({ kind: 'propose', project: 'p' });
	});

	it('a failed read toasts', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => new Response('gone', { status: 404 })),
		);
		await openEdit(ref);
		expect(ui.toasts.map((t) => t.kind)).toEqual(['error']);
		expect(ui.modal).toBeNull();
	});
});
