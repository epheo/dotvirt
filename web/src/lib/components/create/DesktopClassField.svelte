<script lang="ts">
	import { untrack } from 'svelte';
	import type { ClassOffer } from '#lib/classoffer.svelte.js';
	import { CLUSTER_NS } from '#lib/gates.js';
	import { FirstDesktopClassName } from '#lib/model.gen.js';
	import { itemKey, reviewURL } from '#lib/review.js';
	import { PLATFORM_PROJECT } from '#lib/state/drafts.svelte.js';
	import { FIELD, HELP, LABEL } from './sheet.svelte.js';

	const TENANT_DESKTOPS_AGGREGATE = 'dotvirt.io/aggregate-to-tenant-desktops';

	// The class desktops are made of, picked from the classes the caller
	// reads, or DeskuBe's own once staged or proposed where none exists
	// (FirstClassNotice adds it). A caller who may not list classes types one
	// by name, which DeskuBe waits on until it exists.
	let {
		id,
		value = $bindable(),
		offer,
	}: { id: string; value: string; offer: ClassOffer } = $props();

	const names = $derived(offer.names);
	// The only class there is is the pick.
	$effect(() => {
		const only = names?.length === 1 ? names[0] : '';
		if (only) untrack(() => (value ||= only));
	});

	const ref = { resource: 'desktopclass', namespace: CLUSTER_NS, name: FirstDesktopClassName };
	const LINK = 'text-accent-ink hover:underline';
</script>

<div class="flex min-w-0 flex-col gap-1.5">
	<label class={LABEL} for={id}>Class</label>
	{#if names === null}
		<input
			{id}
			class="{FIELD} font-mono"
			bind:value
			placeholder="office"
			autocomplete="off"
			spellcheck="false"
		/>
		<span class={HELP}>
			A class a platform admin offers, by name. Ask a platform admin for the class names.
		</span>
	{:else if offer.none}
		<select {id} class={FIELD} disabled>
			<option value="">{offer.withheld ? 'No class may be used here' : 'No class yet'}</option>
		</select>
		{#if offer.withheld}
			<span class={HELP}>
				Each class asks use on it, here, of you and of the project's account Argo CD applies as. A
				cluster admin grants it: a ClusterRole granting use on the class, labelled
				{TENANT_DESKTOPS_AGGREGATE}: "true" for every namespace with desktops on, or bound in this
				one alone.
			</span>
		{/if}
	{:else}
		<select {id} class="{FIELD} font-mono" bind:value>
			<option value="">Pick a class</option>
			{#each names as c (c)}<option value={c}>{c}</option>{/each}
		</select>
		{#if offer.coming && offer.first.proposed}
			{@const pr = offer.first.proposed}
			<span class={HELP}>
				{FirstDesktopClassName} is proposed in
				<a class={LINK} href={pr.prURL} target="_blank" rel="noopener">PR #{pr.prNumber}</a>: its
				desktops wait until it merges.
			</span>
		{:else if offer.coming}
			<span class={HELP}>
				{FirstDesktopClassName} is staged in the platform draft: its desktops wait until it merges.
				<a
					class={LINK}
					href={reviewURL({ kind: 'item', project: PLATFORM_PROJECT, key: itemKey(ref) })}
				>
					Review and propose it
				</a>
			</span>
		{/if}
	{/if}
</div>
