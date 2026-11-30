<script module lang="ts">
	// Where a w-48 menu opened from button goes: under it, or over it where
	// height would run past the viewport's bottom.
	export function under(button: HTMLElement, height: number) {
		const r = button.getBoundingClientRect();
		const below = r.bottom + 4 + height <= window.innerHeight;
		return { x: r.right - 192, y: below ? r.bottom + 4 : r.top - 4 - height, height };
	}
</script>

<script lang="ts">
	// Generic right-click menu shell: a fixed-position container at the cursor,
	// clamped to the viewport, dismissed by click-away / another right-click /
	// Escape. Content comes from the children snippet (ActionMenu for VM rows, the
	// bulk or container panels otherwise).
	import type { Snippet } from 'svelte';
	import { dismiss } from '#lib/dismiss.js';

	let {
		x,
		y,
		height = 340,
		onclose,
		children,
	}: {
		x: number;
		y: number;
		// The panel's estimated height: a short one is not lifted as far.
		height?: number;
		onclose: () => void;
		children: Snippet;
	} = $props();

	// Clamp so the panel never opens off-screen (estimate its footprint; exact
	// measurement isn't worth a double render).
	const px = $derived(Math.max(4, Math.min(x, window.innerWidth - 208)));
	const py = $derived(Math.max(4, Math.min(y, window.innerHeight - height)));
</script>

<div class="fixed z-50" style="left: {px}px; top: {py}px" {@attach dismiss(onclose)}>
	{@render children()}
</div>
