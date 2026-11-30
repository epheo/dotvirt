<script lang="ts">
	import type { Desktops, HostCapacity, Node } from '#lib/api.js';
	import { allDesktops } from '#lib/desktops.js';
	import { bytes, cores } from '#lib/format.js';
	import { desktopRoom, requested } from '#lib/headroom.js';
	import { metricsGap } from '#lib/metrics.js';
	import Card from '#lib/components/Card.svelte';
	import MetricsGap from '#lib/components/MetricsGap.svelte';

	// How many more desktops of each class in use fit, and what the hosts
	// taking new pods have requested of what they offer: node data, read by
	// whoever may list the hosts. A hint: the scheduler decides.
	let {
		data,
		cap,
		nodes,
		loading,
	}: { data: Desktops; cap: HostCapacity | null; nodes: Node[] | null; loading: boolean } =
		$props();

	const used = $derived(
		new Set([...data.pools.map((p) => p.class), ...allDesktops(data).map((d) => d.class ?? '')]),
	);
	const sized = $derived(data.classes.filter((c) => used.has(c.name) && c.size));
	const room = $derived(
		cap && !metricsGap(cap.unavailable)
			? sized.map((c) => ({ name: c.name, n: desktopRoom(cap, nodes, c.size) ?? 0 }))
			: [],
	);
	const gpuNames = $derived([
		...new Set([
			...sized.flatMap((c) => Object.keys(c.size?.gpu ?? {})),
			...allDesktops(data).flatMap((d) => Object.keys(d.gpu ?? {})),
		]),
	]);
	const req = $derived(cap ? requested(cap, nodes, gpuNames) : null);
	const bars = $derived(
		req
			? [
					{
						label: 'CPU requested',
						used: req.cpu.used,
						total: req.cpu.total,
						fmt: (v: number) => `${cores(v)} cores`,
					},
					{ label: 'Memory requested', used: req.memory.used, total: req.memory.total, fmt: bytes },
					...(req.gpu.total
						? [
								{
									label: 'GPU shares requested',
									used: req.gpu.used,
									total: req.gpu.total,
									fmt: String,
								},
							]
						: []),
				]
			: [],
	);
</script>

<Card title="Capacity" link={{ label: 'Hosts', href: '/hosts' }}>
	{#if cap && metricsGap(cap.unavailable)}
		<MetricsGap reason={cap.unavailable} />
	{:else if cap && req}
		<div class="flex flex-col gap-3 text-[13px]">
			<MetricsGap reason={cap.unavailable} />
			{#if room.length}
				<p>
					Room for
					{#each room as r, i (r.name)}{i ? (i === room.length - 1 ? ' and ' : ', ') : ''}<strong
							class="font-medium"
						>
							{r.n} more
						</strong>
						of class {r.name}{/each}.
				</p>
			{:else}
				<p class="text-ink-muted">No class in use says its size: room is not counted.</p>
			{/if}
			{#each bars as b (b.label)}
				<div>
					<div class="flex justify-between text-xs text-ink-muted">
						<span>{b.label}</span><span>{b.fmt(b.used)} of {b.fmt(b.total)}</span>
					</div>
					<div class="mt-1 h-2 overflow-hidden rounded-full bg-inset-strong">
						<div
							class="h-full rounded-full bg-accent"
							style="width:{b.total ? Math.min(100, (b.used / b.total) * 100) : 0}%"
						></div>
					</div>
				</div>
			{/each}
			<p class="text-xs text-ink-faint">
				On the hosts taking new pods. A hint: the scheduler decides.
			</p>
		</div>
	{:else if loading}
		<p class="text-xs text-ink-faint">Reading the hosts' capacity.</p>
	{:else}
		<p class="text-xs text-ink-faint">The hosts' capacity could not be read.</p>
	{/if}
</Card>
