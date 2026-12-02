import { CLASS_FIRST, CLASS_UNUSABLE } from '#lib/desktopstage.js';
import { CLUSTER_NS } from '#lib/gates.js';
import { FirstDesktopClassName } from '#lib/model.gen.js';
import { platformChange } from '#lib/platformchange.svelte.js';
import { api } from '#lib/api.js';
import { desktops } from '#lib/state/desktops.svelte.js';

// The classes a new pool's or desktop's form picks from: those the caller
// reads, by name, that it and the project's sync account may use in
// namespace once the server says so, or null where it may not list them. Where it reads none, DeskuBe's own may be on its way, staged in the
// caller's platform draft or proposed in their PR: a pool or a desktop may
// name it already, as DeskuBe makes its desktops once the class exists. The
// class git holds for an object being edited stays offered: keeping it asks
// no use.
// Call during component init.
export function classOffer(namespace: () => string, held: () => string = () => '') {
	const read = $derived(
		desktops.value?.synced && desktops.may?.classes
			? desktops.value.classes.map((c) => c.name)
			: null,
	);
	// Asked per namespace picked, never per row: each class is two reviews.
	let usable = $state<string[] | null>(null);
	$effect(() => {
		const ns = namespace();
		usable = null;
		if (!ns) return;
		let current = true;
		api.classCapabilities(ns).then(
			(c) => {
				if (current) usable = c.classes?.usable ?? null;
			},
			() => {},
		);
		return () => {
			current = false;
		};
	});
	const known = $derived.by(() => {
		const may = usable;
		return read && may ? read.filter((c) => may.includes(c) || c === held()) : read;
	});
	const empty = $derived(read?.length === 0);
	// Classes there, none of them usable here.
	const withheld = $derived(!!read?.length && known?.length === 0);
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
			return (empty && !coming) || withheld;
		},
		// Classes exist, and none may be used in the namespace.
		get withheld(): boolean {
			return withheld;
		},
		// None to pick but DeskuBe's own, staged or proposed.
		get coming(): boolean {
			return coming;
		},
		get first() {
			return first;
		},
		get reason(): string {
			if (empty && !coming) return CLASS_FIRST;
			return withheld ? CLASS_UNUSABLE : '';
		},
	};
}

export type ClassOffer = ReturnType<typeof classOffer>;
