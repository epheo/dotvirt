<script lang="ts">
	import type { Snippet } from 'svelte';
	import { api, type DesktopClassCreate } from '#lib/api.js';
	import { classRefusals } from '#lib/desktopspec.js';
	import { clusterObjectGate } from '#lib/gates.js';
	import { action } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import { NAME_HINT, validName } from '#lib/validate.js';
	import Consequence from '../Consequence.svelte';
	import SheetBody from './SheetBody.svelte';
	import SheetFooter from './SheetFooter.svelte';
	import StagesPanel from './StagesPanel.svelte';
	import { FIELD, HELP, LABEL, stagePath, useSheet } from './sheet.svelte.js';

	// A new class, cluster-wide, in the platform's repo: the image its desktops
	// run, and how long one sits idle before it stops.
	let { chooser, onclose }: { chooser: Snippet; onclose: () => void } = $props();

	const sheet = useSheet();
	let name = $state('');
	let image = $state('');
	let idleTimeout = $state('');
	let nestedSandboxes = $state(false);

	const request = $derived.by((): DesktopClassCreate => {
		const req: DesktopClassCreate = { name, image: image.trim() };
		if (idleTimeout.trim()) req.idleTimeout = idleTimeout.trim();
		if (nestedSandboxes) req.nestedSandboxes = true;
		return req;
	});
	const refusals = $derived(classRefusals(request));
	const idle = $derived(refusals.find((r) => r.path === 'spec.idleTimeout')?.why ?? '');
	const taken = $derived(!!desktops.value?.classes.some((c) => c.name === name));
	const gate = $derived(clusterObjectGate('desktopclass', 'create'));
	const missing = $derived.by(() => {
		const m: string[] = [];
		if (!name) m.push('Name the class');
		else if (!validName(name)) m.push('The name needs lowercase letters, digits and -');
		else if (taken) m.push(`${name} is taken`);
		if (!gate.ok) m.push(gate.why);
		m.push(...refusals.map((r) => r.why));
		return m;
	});

	const op = action();
	async function stage() {
		if (missing.length || op.busy) return;
		const req = request;
		if (await op.run(() => api.createDesktopClass(req))) {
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
				<label class={LABEL} for="dc-name">Name</label>
				<input
					id="dc-name"
					class="{FIELD} font-mono font-medium"
					bind:value={name}
					placeholder="office"
					autocomplete="off"
					spellcheck="false"
					data-autofocus
				/>
				{#if name && (!validName(name) || taken)}
					<span class="{HELP} text-warn-ink!">{taken ? 'Taken.' : NAME_HINT}</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dc-idle">Idle timeout</label>
				<input
					id="dc-idle"
					class="{FIELD} font-mono"
					bind:value={idleTimeout}
					placeholder="1h"
					autocomplete="off"
					spellcheck="false"
				/>
				{#if idle}
					<span class="{HELP} text-warn-ink!">{idle}</span>
				{:else}
					<span class={HELP}>A desktop sitting this long without a session stops.</span>
				{/if}
			</div>
		</div>
		<div class="flex min-w-0 flex-col gap-1.5">
			<label class={LABEL} for="dc-image">Image</label>
			<input
				id="dc-image"
				class="{FIELD} font-mono"
				bind:value={image}
				placeholder="quay.io/example/desktop:1"
				autocomplete="off"
				spellcheck="false"
			/>
			<span class={HELP}>The container image its desktops run.</span>
		</div>
		<div class="flex min-w-0 flex-col gap-1">
			<label class="flex items-center gap-2 text-[13px] text-ink">
				<input type="checkbox" bind:checked={nestedSandboxes} class="size-4" />
				Nested sandboxes
			</label>
			<span class={HELP}>
				Lets programs in its desktops build sandboxes of their own, as Chromium, Brave and Steam do:
				each desktop runs in a user namespace of its own.
			</span>
		</div>
	{/snippet}

	{#snippet aside()}
		<StagesPanel
			path={stagePath('desktopClass', request)}
			project="platform"
			preview={missing.length ? null : { kind: 'desktopClass', body: request }}
			backing="VdiClass"
		>
			{#snippet consequences()}
				<Consequence tone="info">Every project's pools and desktops may be made of it.</Consequence>
			{/snippet}
		</StagesPanel>
	{/snippet}

	{#snippet footer()}
		<SheetFooter label="Stage class" {missing} busy={op.busy} onsubmit={stage} oncancel={onclose} />
	{/snippet}
</SheetBody>
