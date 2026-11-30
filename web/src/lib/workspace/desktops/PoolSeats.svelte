<script lang="ts">
	import type { DesktopClass, DesktopPool } from '#lib/api.js';
	import { poolRules } from '#lib/desktopdash.js';
	import { assignment, count, seatParts } from '#lib/desktops.js';
	import { hrefForScope } from '#lib/nav.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import Card from '#lib/components/Card.svelte';
	import SeatBar, { SEAT_PARTS } from './SeatBar.svelte';

	// Every pool shown, its seats as a bar, who waits, and its rules in words.
	let { pools, classes }: { pools: DesktopPool[]; classes: DesktopClass[] } = $props();

	const TH =
		'border-b border-line px-3 py-2 text-left text-xs font-bold whitespace-nowrap text-ink-muted';
	const TD = 'border-b border-line-soft px-3 py-2.5 align-top';
</script>

{#snippet legend()}
	<span class="flex flex-wrap gap-3 text-xs text-ink-muted">
		{#each SEAT_PARTS as s (s.key)}
			<span class="inline-flex items-center gap-1">
				<span class="inline-block h-2.5 w-2.5 rounded-sm {s.fill}"></span>{s.label}
			</span>
		{/each}
	</span>
{/snippet}

<Card title="Pools" actions={pools.length ? legend : undefined} flush>
	{#if !pools.length}
		<p class="px-card py-3 text-[13px] text-ink-muted">No pool shown to you yet.</p>
	{:else}
		<div class="overflow-x-auto">
			<table class="w-full border-collapse text-[13px] tabular-nums" aria-label="Pools and seats">
				<thead>
					<tr>
						<th scope="col" class="{TH} pl-card">Pool</th>
						<th scope="col" class={TH}>Class</th>
						<th scope="col" class="{TH} w-56">Seats</th>
						<th scope="col" class="{TH} text-right">Waiting</th>
						<th scope="col" class="{TH} pr-card">Rules</th>
					</tr>
				</thead>
				<tbody>
					{#each pools as p (`${p.namespace}/${p.name}`)}
						{@const project = desktops.owners.get(p.namespace)}
						{@const parts = seatParts(p)}
						{@const waiting = count(p, 'waiting')}
						<tr class="hover:bg-select-soft">
							<td class="{TD} pl-card">
								{#if project}
									<a
										class="font-mono text-xs font-medium text-accent-ink hover:underline"
										href={hrefForScope({
											kind: 'pool',
											project,
											namespace: p.namespace,
											pool: p.name,
										})}
									>
										{p.name}
									</a>
								{:else}<span class="font-mono text-xs font-medium">{p.name}</span>{/if}
								<div class="text-xs text-ink-faint">{p.namespace}, {assignment(p)}</div>
							</td>
							<td class="{TD} font-mono text-xs">{p.class}</td>
							<td class={TD}>
								<SeatBar pool={p} />
								<div class="mt-1 text-xs text-ink-muted">
									{count(p, 'held')} of {p.seats} held, {parts.inSession} in session{#if parts.warm},
										{parts.warm} warm{/if}{#if parts.free}, {parts.free} free{/if}
								</div>
							</td>
							<td
								class="{TD} text-right {waiting ? 'font-medium text-warn-ink' : 'text-ink-muted'}"
							>
								{waiting}
							</td>
							<td class="{TD} pr-card text-xs text-ink-soft">
								{#each poolRules( p, classes.find((c) => c.name === p.class) ) as line (line)}
									<div>{line}</div>
								{/each}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</Card>
