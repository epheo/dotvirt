<script lang="ts">
	import { untrack } from 'svelte';
	import { api } from '#lib/api.js';
	import { DESKTOPS_OFF_FIX, desktopsGate, projectNS } from '#lib/gates.js';
	import { action } from '#lib/resource.svelte.js';
	import { itemKey, reviewURL } from '#lib/review.js';
	import { caps } from '#lib/state/caps.svelte.js';
	import { drafts, PLATFORM_PROJECT } from '#lib/state/drafts.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { reviewCache } from '#lib/state/reviewCache.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '../Button.svelte';
	import Note from '../Note.svelte';

	// A new pool or desktop's namespace where desktops are off, said where it
	// is picked: the platform action that turns them on, one click for whoever
	// may, else who can; then where that change stands, staged in the platform
	// draft or proposed in the caller's own platform PR.
	let { namespace }: { namespace: string } = $props();

	const off = $derived(!!caps.ns(namespace)?.desktopsOff);
	const project = $derived(
		inventory.projects.find((p) => p.namespaces.some((n) => n.namespace === namespace)),
	);
	const turnOn = $derived(project ? desktopsGate.on(projectNS(project), namespace).ok : false);
	// The platform repo's grant turning desktops on there, as a draft or a PR
	// names it.
	const grant = $derived({ resource: 'rolebinding', namespace, name: `${namespace}-desktops` });
	const isGrant = (it: { resource?: string; namespace: string; name: string }) =>
		it.resource === grant.resource && it.namespace === grant.namespace && it.name === grant.name;
	const staged = $derived(
		!!drafts.drafts.find((d) => d.project === PLATFORM_PROJECT)?.draft.items.some(isGrant),
	);
	// The caller's own open platform PRs, rebuilt when the lane moves, never
	// per frame.
	const mine = $derived.by(() => {
		void inventory.proposalsKey;
		return untrack(() =>
			inventory.proposals.filter((p) => p.project === PLATFORM_PROJECT && p.mine),
		);
	});
	$effect(() => {
		if (off) reviewCache.loadProposals(mine);
	});
	const proposed = $derived(
		mine.find((p) => reviewCache.proposal(p.project, p.prNumber)?.data?.items.some(isGrant)),
	);

	const op = action({ toast: ui.toastError });
	function stage() {
		const p = project;
		if (!p) return;
		return op.run(async () => {
			await api.desktopsOn(p.name, namespace);
			ui.toastStaged(`Desktops in ${namespace} staged in the platform draft.`);
		});
	}
	const LINK = 'text-accent-ink hover:underline';
</script>

{#if off}
	<Note tone="warn" border class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
		{#if proposed}
			<span>
				Desktops are off in {namespace}: turning them on is proposed in
				<a class={LINK} href={proposed.prURL} target="_blank" rel="noopener">
					PR #{proposed.prNumber}
				</a>. A pool or a desktop goes here once it merges.
			</span>
		{:else if staged}
			<span>Desktops are off in {namespace}: turning them on is staged in the platform draft.</span>
			<a
				class={LINK}
				href={reviewURL({ kind: 'item', project: PLATFORM_PROJECT, key: itemKey(grant) })}
			>
				Review and propose it
			</a>
		{:else if turnOn}
			<span>Desktops are off in {namespace}.</span>
			<Button variant="outline" size="sm" disabled={op.busy} onclick={stage}>
				Turn desktops on
			</Button>
		{:else}
			<span>Desktops are off in {namespace}: {DESKTOPS_OFF_FIX}</span>
		{/if}
	</Note>
{/if}
