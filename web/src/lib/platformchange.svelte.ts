import { untrack } from 'svelte';
import type { Proposal } from '#lib/api.js';
import { drafts, PLATFORM_PROJECT } from '#lib/state/drafts.svelte.js';
import { inventory } from '#lib/state/inventory.svelte.js';
import { reviewCache } from '#lib/state/reviewCache.svelte.js';

type Item = { resource?: string; namespace: string; name: string };

// Where one change to the platform repo stands for the caller: staged in
// their platform draft, or proposed in one of their own open platform PRs,
// whose items are read only while watched() holds. Call during component
// init: it registers an effect.
export function platformChange(item: () => Item, watched: () => boolean) {
	const is = $derived.by(() => {
		const want = item();
		return (it: Item) =>
			it.resource === want.resource && it.namespace === want.namespace && it.name === want.name;
	});
	const staged = $derived(
		!!drafts.drafts.find((d) => d.project === PLATFORM_PROJECT)?.draft.items.some(is),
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
		if (watched()) reviewCache.loadProposals(mine);
	});
	const proposed = $derived(
		mine.find((p) => reviewCache.proposal(p.project, p.prNumber)?.data?.items.some(is)),
	);
	return {
		get staged(): boolean {
			return staged;
		},
		get proposed(): Proposal | undefined {
			return proposed;
		},
	};
}
