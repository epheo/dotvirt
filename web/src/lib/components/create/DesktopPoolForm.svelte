<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import { Plus, X } from '@lucide/svelte';
	import { api, type DesktopAssignment, type DesktopPoolCreate } from '#lib/api.js';
	import { POOL_NAME_HINT, poolRefusals } from '#lib/desktopspec.js';
	import { plural } from '#lib/format.js';
	import { desktopGitGate, desktopPlaceHeld, desktopsOffPlace } from '#lib/gates.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { action } from '#lib/resource.svelte.js';
	import { rowList } from '#lib/rowlist.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '../Button.svelte';
	import Consequence from '../Consequence.svelte';
	import DesktopClassField from './DesktopClassField.svelte';
	import DesktopsOffNotice from './DesktopsOffNotice.svelte';
	import PlacePicker from './PlacePicker.svelte';
	import SheetBody from './SheetBody.svelte';
	import SheetFooter from './SheetFooter.svelte';
	import StagesPanel from './StagesPanel.svelte';
	import { FIELD, HELP, LABEL, SMALL, stagePath, useSheet } from './sheet.svelte.js';

	// A new pool: its class and seats, how many it keeps warm, how long a
	// person keeps a desktop, and who may claim one. What DeskuBe would refuse
	// is said by the field before anything is sent.
	let {
		namespace = $bindable(),
		chooser,
		onclose,
	}: { namespace: string; chooser: Snippet; onclose: () => void } = $props();

	const sheet = useSheet();
	// svelte-ignore state_referenced_locally
	const opener = inventory.projectOf(namespace);
	const places = $derived(inventory.namespaces);
	$effect(() => {
		const list = places;
		untrack(() => {
			if (!list.includes(namespace)) namespace = list[0] ?? '';
		});
	});
	const project = $derived(inventory.projectOf(namespace));

	type Row = { kind: 'User' | 'Group'; name: string };
	let name = $state('');
	let cls = $state('');
	let seats = $state<number | null>(1);
	let warm = $state<number | null>(0);
	let assignment = $state<DesktopAssignment>('Personal');
	let releaseAfter = $state('');
	let idleTimeout = $state('');
	const claimers = rowList<Row>(() => ({ kind: 'Group', name: '' }), undefined, { empty: true });

	const request = $derived.by((): DesktopPoolCreate => {
		const req: DesktopPoolCreate = {
			namespace,
			name,
			class: cls.trim(),
			seats: seats ?? 0,
			assignment,
		};
		if (warm) req.warm = warm;
		if (releaseAfter.trim()) req.releaseAfter = releaseAfter.trim();
		if (idleTimeout.trim()) req.idleTimeout = idleTimeout.trim();
		const subjects = claimers.rows
			.filter((r) => r.name.trim())
			.map((r) => ({ kind: r.kind, name: r.name.trim() }));
		if (subjects.length) req.subjects = subjects;
		return req;
	});
	const refusals = $derived(poolRefusals(request));
	const refused = (path: string) => refusals.find((r) => r.path === path)?.why ?? '';
	// A name that runs, or that git declares and the cluster does not run yet.
	const taken = $derived(
		!!desktops.value &&
			[
				...desktops.value.pools,
				...desktops.value.inGit.filter((r) => r.resource === 'vdipools'),
			].some((p) => p.namespace === namespace && p.name === name),
	);
	const gate = $derived(desktopGitGate({ resource: 'desktoppool', namespace }, 'create'));
	const missing = $derived.by(() => {
		const m: string[] = [];
		// The place, and what holds it back, come first: no other field fixes them.
		const held = desktopPlaceHeld(namespace, gate);
		if (held && held !== CHECKING) m.push(held);
		if (!name) m.push('Name the pool');
		else if (taken) m.push(`${name} is taken in ${namespace}`);
		if (held === CHECKING) m.push(held);
		m.push(...refusals.filter((r) => name || r.path !== 'metadata.name').map((r) => r.why));
		return m;
	});
	const subjects = $derived(request.subjects?.length ?? 0);

	const op = action();
	async function stage() {
		if (missing.length || op.busy) return;
		const req = request;
		if (await op.run(() => api.createDesktopPool(req))) {
			ui.toastStaged();
			onclose();
		}
	}
	sheet.submit = stage;
</script>

<SheetBody error={op.error}>
	{#snippet form()}
		{@render chooser()}
		<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-name">Name</label>
				<input
					id="dp-name"
					class="{FIELD} font-mono font-medium"
					bind:value={name}
					placeholder="design"
					autocomplete="off"
					spellcheck="false"
					data-autofocus
				/>
				{#if name && (refused('metadata.name') || taken)}
					<span class="{HELP} text-warn-ink!">
						{taken ? `Taken in ${namespace}.` : POOL_NAME_HINT}
					</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-where">Project and namespace</label>
				<PlacePicker
					id="dp-where"
					bind:value={namespace}
					namespaces={places}
					first={opener}
					held={desktopsOffPlace}
				/>
			</div>
		</div>
		<DesktopsOffNotice {namespace} />

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
			<DesktopClassField id="dp-class" bind:value={cls} />
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-seats">Seats</label>
				<input id="dp-seats" type="number" min="1" class="{FIELD} font-mono" bind:value={seats} />
				{#if refused('spec.seats')}
					<span class="{HELP} text-warn-ink!">{refused('spec.seats')}</span>
				{:else}
					<span class={HELP}>Desktops it may hold, stopped and warm ones too.</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-warm">Warm</label>
				<input id="dp-warm" type="number" min="0" class="{FIELD} font-mono" bind:value={warm} />
				{#if refused('spec.warm')}
					<span class="{HELP} text-warn-ink!">{refused('spec.warm')}</span>
				{:else}
					<span class={HELP}>Running ahead of claims, within its seats.</span>
				{/if}
			</div>
		</div>

		<fieldset class="min-w-0">
			<legend class="mb-2 {LABEL}">Mode</legend>
			<div class="flex flex-col gap-2 text-[13px]">
				<label class="flex items-start gap-2">
					<input
						type="radio"
						name="dp-mode"
						value="Personal"
						bind:group={assignment}
						class="mt-0.5 size-4 accent-accent"
					/>
					<span>
						<b class="text-ink">Personal</b>
						<span class="text-ink-muted">
							Each person keeps their desktop and its home until they let go.
						</span>
					</span>
				</label>
				<label class="flex items-start gap-2">
					<input
						type="radio"
						name="dp-mode"
						value="Shared"
						bind:group={assignment}
						class="mt-0.5 size-4 accent-accent"
					/>
					<span>
						<b class="text-ink">Shared</b>
						<span class="text-ink-muted">
							Any free desktop, deleted with its home when the person leaves.
						</span>
					</span>
				</label>
			</div>
		</fieldset>

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-release">Release after (Personal only)</label>
				<input
					id="dp-release"
					class="{FIELD} font-mono"
					bind:value={releaseAfter}
					placeholder="720h"
					autocomplete="off"
					spellcheck="false"
				/>
				{#if refused('spec.releaseAfter')}
					<span class="{HELP} text-warn-ink!">{refused('spec.releaseAfter')}</span>
				{:else}
					<span class={HELP}>No session this long deletes the desktop and its home.</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-idle">Idle timeout</label>
				<input
					id="dp-idle"
					class="{FIELD} font-mono"
					bind:value={idleTimeout}
					placeholder="30m"
					autocomplete="off"
					spellcheck="false"
				/>
				{#if refused('spec.idleTimeout')}
					<span class="{HELP} text-warn-ink!">{refused('spec.idleTimeout')}</span>
				{:else}
					<span class={HELP}>Over the class's; 0s never stops one.</span>
				{/if}
			</div>
		</div>

		<div class="flex flex-col gap-2">
			<span class={LABEL} id="dp-claimers">Who may claim</span>
			{#each claimers.rows as r, i (i)}
				<div class="flex items-center gap-2" role="group" aria-labelledby="dp-claimers">
					<select class={SMALL} bind:value={r.kind} aria-label="Who may claim {i + 1}, kind">
						<option>Group</option><option>User</option>
					</select>
					<input
						class="{SMALL} min-w-0 flex-1 font-mono"
						bind:value={r.name}
						placeholder={r.kind === 'Group' ? 'designers' : 'alice'}
						aria-label="Who may claim {i + 1}, name"
					/>
					<button
						type="button"
						onclick={() => claimers.remove(i)}
						aria-label="Remove who may claim {i + 1}"
						class="flex size-8 items-center justify-center rounded-md text-ink-muted hover:bg-inset-strong hover:text-danger"
					>
						<X size={15} />
					</button>
				</div>
			{/each}
			<div>
				<Button variant="link" onclick={claimers.add}><Plus size={14} /> Add who may claim</Button>
			</div>
			<span class={HELP}>
				DeskuBe binds them to claim here: setting them asks you for create on role bindings in
				{namespace || 'the namespace'}.
			</span>
		</div>
	{/snippet}

	{#snippet aside()}
		<StagesPanel
			path={stagePath('desktopPool', request)}
			{project}
			preview={missing.length ? null : { kind: 'desktopPool', body: request }}
			backing="VdiPool"
		>
			{#snippet consequences()}
				<Consequence tone="info">
					Up to {plural(request.seats, 'desktop')} of {request.class || 'its class'}, {request.warm ??
						0} kept running ahead of claims.
				</Consequence>
				<Consequence tone={subjects ? 'ok' : 'warn'}>
					{subjects
						? `${plural(subjects, 'user or group', 'users or groups')} may claim one.`
						: 'No one may claim one yet: add who may, or grant it elsewhere.'}
				</Consequence>
			{/snippet}
		</StagesPanel>
	{/snippet}

	{#snippet footer()}
		<SheetFooter label="Stage pool" {missing} busy={op.busy} onsubmit={stage} oncancel={onclose} />
	{/snippet}
</SheetBody>
