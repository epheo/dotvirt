<script lang="ts" module>
	// The parts a seat bar draws, in its order, and the legend's words.
	export const SEAT_PARTS = [
		{ key: 'inSession', label: 'in session', fill: 'bg-accent' },
		{ key: 'idle', label: 'held, no session', fill: 'bg-accent/45' },
		{ key: 'stopped', label: 'stopped', fill: 'bg-wire' },
		{ key: 'warm', label: 'warm', fill: 'bg-ok' },
		{ key: 'free', label: 'free', fill: 'bg-inset-strong' },
	] as const;
</script>

<script lang="ts">
	import type { DesktopPool } from '#lib/api.js';
	import { seatParts } from '#lib/desktops.js';

	// A pool's seats as one bar, its parts never overlapping, said in words
	// for whoever cannot see it.
	let { pool }: { pool: DesktopPool } = $props();

	const parts = $derived(seatParts(pool));
	const total = $derived(SEAT_PARTS.reduce((n, s) => n + parts[s.key], 0));
	const words = $derived(
		SEAT_PARTS.filter((s) => parts[s.key])
			.map((s) => `${parts[s.key]} ${s.label}`)
			.join(', ') || 'no seat',
	);
</script>

<div
	role="img"
	aria-label="Seats of {pool.name}: {words}"
	class="flex h-2.5 w-full min-w-24 overflow-hidden rounded-sm bg-inset-strong"
>
	{#each SEAT_PARTS as s (s.key)}
		{#if parts[s.key] && total}
			<span class={s.fill} style="flex:{parts[s.key]} 1 0"></span>
		{/if}
	{/each}
</div>
