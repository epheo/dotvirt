<script lang="ts">
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { FIELD, HELP, LABEL } from './sheet.svelte.js';

	// The class desktops are made of, typed or picked from the classes the
	// caller reads. One the caller reads no class of is said, not refused:
	// DeskuBe makes its desktops once a class of that name exists.
	let {
		id,
		value = $bindable(),
		disabled = false,
	}: { id: string; value: string; disabled?: boolean } = $props();

	const known = $derived(
		desktops.value?.synced && desktops.may?.classes
			? desktops.value.classes.map((c) => c.name)
			: null,
	);
	const absent = $derived(!!value && !!known && !known.includes(value));
</script>

<div class="flex min-w-0 flex-col gap-1.5">
	<label class={LABEL} for={id}>Class</label>
	<input
		{id}
		class="{FIELD} font-mono"
		bind:value
		{disabled}
		list={known ? `${id}-classes` : undefined}
		placeholder={known?.[0] ?? 'office'}
		autocomplete="off"
		spellcheck="false"
	/>
	{#if known}
		<datalist id="{id}-classes">
			{#each known as c (c)}<option value={c}></option>{/each}
		</datalist>
	{/if}
	{#if absent}
		<span class="{HELP} text-warn-ink!">
			No class {value} yet: its desktops wait until a platform admin offers one.
		</span>
	{:else if !known}
		<span class={HELP}>A class a platform admin offers, by name.</span>
	{/if}
</div>
