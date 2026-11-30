import { CLASS_FIRST } from '#lib/desktopstage.js';
import { CLUSTER_NS } from '#lib/gates.js';
import { FirstDesktopClassName } from '#lib/model.gen.js';
import { platformChange } from '#lib/platformchange.svelte.js';
import { desktops } from '#lib/state/desktops.svelte.js';

// The classes a new pool's or desktop's form picks from: those the caller
// reads, by name, or null where it may not list them. Where it reads none,
// DeskuBe's own may be on its way, staged in the caller's platform draft or
// proposed in their PR: a pool or a desktop may name it already, as DeskuBe
// makes its desktops once the class exists. Call during component init.
export function classOffer() {
	const known = $derived(
		desktops.value?.synced && desktops.may?.classes
			? desktops.value.classes.map((c) => c.name)
			: null,
	);
	const empty = $derived(known?.length === 0);
	const first = platformChange(
		() => ({ resource: 'desktopclass', namespace: CLUSTER_NS, name: FirstDesktopClassName }),
		() => empty,
	);
	const coming = $derived(empty && (first.staged || !!first.proposed));
	return {
		// What the Class picker lists; null types a name instead.
		get names(): string[] | null {
			return coming ? [FirstDesktopClassName] : known;
		},
		// No class to pick, nor one on its way.
		get none(): boolean {
			return empty && !coming;
		},
		// None to pick but DeskuBe's own, staged or proposed.
		get coming(): boolean {
			return coming;
		},
		get first() {
			return first;
		},
		get reason(): string {
			return empty && !coming ? CLASS_FIRST : '';
		},
	};
}

export type ClassOffer = ReturnType<typeof classOffer>;
