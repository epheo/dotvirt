<script lang="ts">
	import type { Desktops } from '#lib/api.js';
	import { activity, sessionsNow } from '#lib/desktopdash.js';
	import { duration } from '#lib/format.js';
	import { hrefForScope } from '#lib/nav.js';
	import { now } from '#lib/state/clock.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import Card from '#lib/components/Card.svelte';

	// Who streams now and since when, then who holds a running desktop
	// without a session: state alone, never a screen.
	let { data }: { data: Desktops } = $props();

	const rows = $derived(sessionsNow(data));
	const inSession = $derived(rows.filter((r) => r.busy).length);
	const MAX = 10;
	const TH =
		'border-b border-line px-3 py-2 text-left text-xs font-bold whitespace-nowrap text-ink-muted';
	const TD = 'border-b border-line-soft px-3 py-2.5 whitespace-nowrap';
</script>

<Card
	title="Sessions now"
	meta={rows.length ? `${inSession} in session, ${rows.length - inSession} idle` : undefined}
	link={rows.length > MAX ? { label: 'All desktops', href: '/desktops?tab=desktops' } : undefined}
	flush
>
	{#if !rows.length}
		<p class="px-card py-3 text-[13px] text-ink-muted">No one is in a session now.</p>
	{:else}
		<div class="overflow-x-auto">
			<table class="w-full border-collapse text-[13px] tabular-nums" aria-label="Sessions now">
				<thead>
					<tr>
						<th scope="col" class="{TH} pl-card">Person</th>
						<th scope="col" class={TH}>Desktop</th>
						<th scope="col" class={TH}>Since</th>
						<th scope="col" class={TH}>Activity</th>
						<th scope="col" class="{TH} pr-card">Stream</th>
					</tr>
				</thead>
				<tbody>
					{#each rows.slice(0, MAX) as s (`${s.row.desktop.namespace}/${s.row.desktop.name}`)}
						{@const d = s.row.desktop}
						{@const project = desktops.owners.get(d.namespace)}
						<tr class="hover:bg-select-soft">
							<td class="{TD} pl-card">{s.who || '-'}</td>
							<td class={TD}>
								{#if project}
									<a
										class="font-mono text-xs text-accent-ink hover:underline"
										href={hrefForScope({
											kind: 'desktop',
											project,
											namespace: d.namespace,
											desktop: d.name,
										})}
									>
										{d.name}
									</a>
								{:else}<span class="font-mono text-xs">{d.name}</span>{/if}
								<span class="text-xs text-ink-faint">{d.pool || 'one by one'}</span>
							</td>
							<td class={TD}>{s.busy && d.sessionSince ? duration(d.sessionSince) : '-'}</td>
							<td class="{TD} {s.busy ? 'text-ok-ink' : 'text-warn-ink'}">{activity(d, now())}</td>
							<td class="{TD} pr-card">
								{#if s.busy && d.stream?.width}
									{d.stream.width}x{d.stream.height}, {d.stream.gpu ? 'GPU' : 'CPU'} encoder
								{:else}<span class="text-ink-faint">-</span>{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
		<p class="px-card py-2 text-xs text-ink-faint">
			State and usage only: no one's screen is ever shown here.
		</p>
	{/if}
</Card>
