<script lang="ts">
	import { clusterObjectGate } from '#lib/gates.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import type { DesktopInitial, DesktopMake } from '#lib/state/ui.svelte.js';
	import DesktopClassForm from './DesktopClassForm.svelte';
	import DesktopOneForm from './DesktopOneForm.svelte';
	import DesktopPoolForm from './DesktopPoolForm.svelte';
	import { LABEL, useSheet } from './sheet.svelte.js';

	// What DeskuBe serves, by what it makes: a pool people claim desktops of,
	// one desktop made one by one, or a class every project's are made of.
	// The opener's kind picks the start; a kind the caller may make nowhere
	// is not offered. One read back from git (initial) is that one's edit
	// form, its kind fixed.
	let {
		namespace = $bindable(),
		make,
		initial,
		onclose,
	}: {
		namespace: string;
		make?: DesktopMake;
		initial?: DesktopInitial;
		onclose: () => void;
	} = $props();

	// svelte-ignore state_referenced_locally
	let kind = $state<DesktopMake>(initial?.make ?? make ?? 'pool');
	const KINDS: { id: DesktopMake; label: string; text: string; title: string }[] = [
		{
			id: 'pool',
			label: 'Pool',
			text: 'Desktops of one class that people claim, one per seat.',
			title: 'New desktop pool',
		},
		{
			id: 'desktop',
			label: 'Desktop',
			text: 'One desktop, made one by one, for one owner.',
			title: 'New desktop',
		},
		{
			id: 'class',
			label: 'Class',
			text: "A kind of desktop for every project, in the platform's repo.",
			title: 'New desktop class',
		},
	];
	const projects = $derived(inventory.namespaces.length > 0);
	const classes = $derived(clusterObjectGate('desktopclass', 'create').ok);
	const kinds = $derived(
		KINDS.filter((k) => k.id === kind || (k.id === 'class' ? classes : projects)),
	);

	const sheet = useSheet();
	$effect(() => {
		sheet.title = KINDS.find((k) => k.id === kind)!.title;
		return () => (sheet.title = '');
	});
</script>

{#snippet chooser()}
	<fieldset class="min-w-0">
		<legend class="mb-2 {LABEL}">What it makes</legend>
		<div class="flex flex-col overflow-hidden rounded-lg border border-line">
			{#each kinds as k (k.id)}
				{@const on = kind === k.id}
				<label
					class="grid cursor-pointer grid-cols-[16px_minmax(0,1fr)] items-start gap-x-3 border-t border-line-soft px-3.5 py-3 first:border-t-0 {on
						? 'bg-select-soft shadow-[inset_3px_0_0_var(--color-accent)]'
						: 'hover:bg-inset'}"
				>
					<input
						type="radio"
						name="desktop-kind"
						value={k.id}
						bind:group={kind}
						class="mt-0.5 size-4 accent-accent"
					/>
					<span class="flex min-w-0 flex-wrap items-baseline gap-x-2.5">
						<b class="font-bold text-ink">{k.label}</b>
						<span class="text-[13px] text-ink-muted">{k.text}</span>
					</span>
				</label>
			{/each}
		</div>
	</fieldset>
{/snippet}

{#if initial?.make === 'pool'}
	<DesktopPoolForm bind:namespace {initial} {onclose} />
{:else if initial?.make === 'desktop'}
	<DesktopOneForm bind:namespace {initial} {onclose} />
{:else if initial?.make === 'class'}
	<DesktopClassForm {initial} {onclose} />
{:else}
	{#key kind}
		{#if kind === 'pool'}
			<DesktopPoolForm bind:namespace {chooser} {onclose} />
		{:else if kind === 'desktop'}
			<DesktopOneForm bind:namespace {chooser} {onclose} />
		{:else}
			<DesktopClassForm {chooser} {onclose} />
		{/if}
	{/key}
{/if}
