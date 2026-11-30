<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import { api, type DesktopCreate } from '#lib/api.js';
	import { allDesktops } from '#lib/desktops.js';
	import { desktopRefusals } from '#lib/desktopspec.js';
	import { desktopGitGate, desktopPlaceHeld, desktopsOffPlace } from '#lib/gates.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { action } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import { NAME_HINT, validName } from '#lib/validate.js';
	import Consequence from '../Consequence.svelte';
	import DesktopClassField from './DesktopClassField.svelte';
	import DesktopsOffNotice from './DesktopsOffNotice.svelte';
	import PlacePicker from './PlacePicker.svelte';
	import SheetBody from './SheetBody.svelte';
	import SheetFooter from './SheetFooter.svelte';
	import StagesPanel from './StagesPanel.svelte';
	import { FIELD, HELP, LABEL, stagePath, useSheet } from './sheet.svelte.js';

	// A desktop made one by one: of a class or an image, for an owner or none
	// yet, on or off in git. Its owner is set once, which the form says
	// before it is sent.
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

	let name = $state('');
	let owner = $state('');
	let from = $state<'class' | 'image'>('class');
	let cls = $state('');
	let image = $state('');
	let running = $state(true);

	const request = $derived.by((): DesktopCreate => {
		const req: DesktopCreate = { namespace, name, running };
		if (owner.trim()) req.owner = owner.trim();
		if (from === 'class' && cls.trim()) req.class = cls.trim();
		if (from === 'image' && image.trim()) req.image = image.trim();
		return req;
	});
	// A name that runs, or that git declares and the cluster does not run yet.
	const taken = $derived(
		!!desktops.value &&
			[
				...allDesktops(desktops.value),
				...desktops.value.inGit.filter((r) => r.resource === 'vdiinstances'),
			].some((d) => d.namespace === namespace && d.name === name),
	);
	const gate = $derived(desktopGitGate({ resource: 'desktop', namespace }, 'create'));
	const missing = $derived.by(() => {
		const m: string[] = [];
		// The place, and what holds it back, come first: no other field fixes them.
		const held = desktopPlaceHeld(namespace, gate);
		if (held && held !== CHECKING) m.push(held);
		if (!name) m.push('Name the desktop');
		else if (!validName(name)) m.push('The name needs lowercase letters, digits and -');
		else if (taken) m.push(`${name} is taken in ${namespace}`);
		if (held === CHECKING) m.push(held);
		m.push(...desktopRefusals(request).map((r) => r.why));
		return m;
	});

	const op = action();
	async function stage() {
		if (missing.length || op.busy) return;
		const req = request;
		if (await op.run(() => api.createDesktop(req))) {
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
				<label class={LABEL} for="dd-name">Name</label>
				<input
					id="dd-name"
					class="{FIELD} font-mono font-medium"
					bind:value={name}
					placeholder="carol-dev"
					autocomplete="off"
					spellcheck="false"
					data-autofocus
				/>
				{#if name && (!validName(name) || taken)}
					<span class="{HELP} text-warn-ink!">{taken ? `Taken in ${namespace}.` : NAME_HINT}</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dd-where">Project and namespace</label>
				<PlacePicker
					id="dd-where"
					bind:value={namespace}
					namespaces={places}
					first={opener}
					held={desktopsOffPlace}
				/>
			</div>
		</div>
		<DesktopsOffNotice {namespace} />

		<div class="flex min-w-0 flex-col gap-1.5">
			<label class={LABEL} for="dd-owner">Owner (optional)</label>
			<input
				id="dd-owner"
				class="{FIELD} font-mono"
				bind:value={owner}
				placeholder="carol"
				autocomplete="off"
				spellcheck="false"
			/>
			<span class={HELP}>
				Set once: handing it to someone else is a new desktop under another name, with a fresh home.
				Setting it asks you for create on role bindings in {namespace || 'the namespace'}.
			</span>
		</div>

		<fieldset class="min-w-0">
			<legend class="mb-2 {LABEL}">Made of</legend>
			<div class="flex gap-4 text-[13px] text-ink">
				<label class="flex items-center gap-2">
					<input type="radio" name="dd-from" value="class" bind:group={from} class="size-4" />
					A class
				</label>
				<label class="flex items-center gap-2">
					<input type="radio" name="dd-from" value="image" bind:group={from} class="size-4" />
					An image
				</label>
			</div>
		</fieldset>
		{#if from === 'class'}
			<DesktopClassField id="dd-class" bind:value={cls} />
		{:else}
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dd-image">Image</label>
				<input
					id="dd-image"
					class="{FIELD} font-mono"
					bind:value={image}
					placeholder="quay.io/example/desktop:1"
					autocomplete="off"
					spellcheck="false"
				/>
			</div>
		{/if}

		<label class="flex items-center gap-2 text-[13px] text-ink">
			<input type="checkbox" bind:checked={running} class="size-4" />
			Running
		</label>
	{/snippet}

	{#snippet aside()}
		<StagesPanel
			path={stagePath('desktop', request)}
			{project}
			preview={missing.length ? null : { kind: 'desktop', body: request }}
			backing="VdiInstance"
		>
			{#snippet consequences()}
				<Consequence tone="info">
					{request.owner
						? `${request.owner} owns it for good, and starts, stops and pairs it.`
						: 'No owner yet: one may be set once, later.'}
				</Consequence>
				<Consequence tone={running ? 'ok' : 'none'}>
					{running ? 'It starts once applied.' : 'It stays off until git turns it on.'}
				</Consequence>
			{/snippet}
		</StagesPanel>
	{/snippet}

	{#snippet footer()}
		<SheetFooter
			label="Stage desktop"
			{missing}
			busy={op.busy}
			onsubmit={stage}
			oncancel={onclose}
		/>
	{/snippet}
</SheetBody>
