<script lang="ts">
	import { api, type Desktops, type HostCapacity, type Node } from '#lib/api.js';
	import {
		attention,
		glance,
		homesSoon,
		served,
		unlinked,
		updatesWaiting,
		within,
	} from '#lib/desktopdash.js';
	import { desktopsStanding, unlistedLines, type Rights } from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { clusterGate, desktopsGate, projectNS } from '#lib/gates.js';
	import { ksmName } from '#lib/headroom.js';
	import { hrefForScope } from '#lib/nav.js';
	import { resource } from '#lib/resource.svelte.js';
	import { caps } from '#lib/state/caps.svelte.js';
	import { now } from '#lib/state/clock.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import CountTile from '#lib/components/CountTile.svelte';
	import ScopeChanges from '#lib/components/ScopeChanges.svelte';
	import AttentionCard from './AttentionCard.svelte';
	import DesktopCapacity from './DesktopCapacity.svelte';
	import PoolSeats from './PoolSeats.svelte';
	import SessionsCard from './SessionsCard.svelte';
	import UnlistedNote from './UnlistedNote.svelte';

	// The Desktops landing: how sessions and seats stand at a glance, what
	// needs a person and its one click, the pools and who streams now, and
	// beside them the hosts' room, the homes about to go, the updates held for
	// a session, the portal, and what changes. Everything reads the one pull
	// the section holds, but the hosts' capacity, a cached node read for
	// whoever may list the hosts. Never a pod, a usage or a screen.
	let { data, may }: { data: Desktops; may: Rights } = $props();

	// To the minute: what reads the clock here counts minutes and days.
	const t = $derived(Math.floor(now() / 60_000) * 60_000);
	// The label state is asked only of the namespaces whose desktops no portal
	// links, one project's answer each, and told as Configure tells it.
	const unserved = $derived(
		unlinked(data).filter((ns) => {
			const p = desktops.projects.find((x) => x.name === desktops.owners.get(ns));
			return !!p && desktopsStanding(caps.ns(projectNS(p))?.project, ns) === 'unserved';
		}),
	);
	const g = $derived(glance(data, may, t));
	const items = $derived(attention(data, t, unserved));
	const soon = $derived(homesSoon(data.claims, t));
	const updates = $derived(updatesWaiting(data));
	const portal = $derived(served(data));

	const hosts = $derived(clusterGate.hosts().ok);
	const cap = resource<HostCapacity | null>(
		() => (hosts ? 'capacity' : ''),
		(k) => (k ? api.capacity() : Promise.resolve(null)),
		{ poll: () => (hosts ? 30000 : 0) },
	);
	const nodes = resource<Node[] | null>(
		() => (hosts ? 'nodes' : ''),
		(k) => (k ? api.nodeStates() : Promise.resolve(null)),
		{ poll: () => (hosts ? 30000 : 0) },
	);
	const gpuTotal = $derived.by(() => {
		const names = new Set(
			[...data.classes.flatMap((c) => Object.keys(c.size?.gpu ?? {}))].map(ksmName),
		);
		let total = 0;
		let on = 0;
		for (const n of cap.data?.nodes ?? []) {
			const here = Object.entries(n.extended ?? {}).filter(([k]) => names.has(k));
			if (here.length) on++;
			for (const [, r] of here) total += r.allocatable;
		}
		return total ? { total, on } : null;
	});
	const breakdown = $derived.by(() => {
		const by = (grp: string) => items.filter((i) => i.group === grp).length;
		const failed = by('failed');
		const sync = by('sync');
		const other = items.length - failed - sync;
		return [failed && `${failed} failed`, sync && `${sync} sync`, other && `${other} other`]
			.filter(Boolean)
			.join(', ');
	});
	const lines = $derived(unlistedLines(data.unlisted, null));
	const LINK = 'text-accent-ink hover:underline';
</script>

<UnlistedNote {lines} />

<section aria-label="At a glance" class="grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-3">
	{#if g.inSession !== null}
		<CountTile
			value={g.inSession}
			label="In session now"
			body={g.running !== null
				? `of ${g.running} running${g.idleLong ? `, ${g.idleLong} idle over 30 min` : ''}`
				: undefined}
		/>
	{/if}
	{#if g.held !== null}
		<CountTile
			value="{g.held} / {g.seats}"
			label="Seats held"
			body="across {plural(g.pools, 'pool')}{g.warm ? `, ${g.warm} warm` : ''}"
		/>
	{/if}
	{#if g.waiting !== null}
		<CountTile
			value={g.waiting}
			label="Waiting for a seat"
			tone={g.waiting ? 'warn' : 'none'}
			body={g.full.length
				? `${g.full.join(', ')} ${g.full.length === 1 ? 'is' : 'are'} full`
				: 'No pool is full'}
		/>
	{/if}
	<CountTile
		value={items.length}
		label="Needs attention"
		tone={items.some((i) => i.tone === 'danger') ? 'danger' : items.length ? 'warn' : 'none'}
		body={breakdown || 'Nothing now'}
	/>
	{#if g.gpu !== null && (g.gpu || gpuTotal)}
		<CountTile
			value={gpuTotal ? `${g.gpu} / ${gpuTotal.total}` : g.gpu}
			label="GPU shares"
			body={gpuTotal ? `on ${plural(gpuTotal.on, 'host')}` : 'held by running desktops'}
		/>
	{/if}
</section>

<div class="flex flex-wrap items-start gap-4">
	<div class="flex min-w-0 flex-[999_1_640px] flex-col gap-4">
		<AttentionCard {items} classes={data.classes} />
		{#if may.anywhere('vdipools')}
			<PoolSeats pools={data.pools} classes={data.classes} />
		{/if}
		{#if may.anywhere('vdiinstances')}
			<SessionsCard {data} />
		{/if}
	</div>

	<div class="flex min-w-0 flex-[1_1_300px] flex-col gap-4">
		{#if hosts}
			<DesktopCapacity
				{data}
				cap={cap.failed ? null : cap.data}
				nodes={nodes.failed ? null : nodes.data}
				loading={cap.loading}
			/>
		{/if}

		<div id="homes" class="scroll-mt-4">
			<Card title="Homes">
				{#if !may.anywhere('vdiclaims')}
					<p class="text-[13px] text-ink-muted">
						Claims are not shown to you: when a pool deletes a home is theirs to say.
					</p>
				{:else if !soon.length}
					<p class="text-[13px] text-ink-muted">No home is deleted in the next 7 days.</p>
				{:else}
					<p class="text-[13px] font-medium text-warn-ink">Deleted in the next 7 days</p>
					<ul class="mt-1.5 flex flex-col gap-1 text-[13px] text-ink-soft">
						{#each soon as c (`${c.namespace}/${c.name}`)}
							<li>{c.user}'s, {c.pool || c.desktop}: {within(c.releaseAt, t)}</li>
						{/each}
					</ul>
					<p class="mt-2 text-xs text-ink-faint">A session, or its person starting it, keeps it.</p>
				{/if}
			</Card>
		</div>

		{#if may.anywhere('vdiinstances')}
			<Card title="Updates waiting">
				{#if !updates.length}
					<p class="text-[13px] text-ink-muted">No update waits for a session to end.</p>
				{:else}
					<p class="text-[13px]">
						{plural(updates.length, 'desktop updates', 'desktops update')} when {updates.length ===
						1
							? 'its session ends'
							: 'their session ends'}:
					</p>
					<ul class="mt-1.5 flex flex-col gap-1 text-[13px]">
						{#each updates.slice(0, 5) as x (`${x.namespace}/${x.name}`)}
							{@const project = desktops.owners.get(x.namespace)}
							<li class="font-mono text-xs">
								{#if project}<a
										class={LINK}
										href={hrefForScope({
											kind: 'desktop',
											project,
											namespace: x.namespace,
											desktop: x.name,
										})}
									>
										{x.name}
									</a>{:else}{x.name}{/if}
							</li>
						{/each}
					</ul>
					{#if updates.length > 5}<p class="mt-1 text-xs text-ink-faint">
							and {updates.length - 5} more
						</p>{/if}
				{/if}
			</Card>

			<Card title="Portal">
				<div class="flex flex-col gap-2 text-[13px]">
					{#if portal.namespaces.length}
						<p class="text-ink-soft">
							Serves {portal.namespaces.join(', ')}{portal.hosts.length
								? `, through ${portal.hosts.join(', ')}`
								: ''}.
						</p>
					{:else}
						<p class="text-ink-muted">No portal links a desktop shown to you.</p>
					{/if}
					{#each unserved as ns (ns)}
						{@const p = desktops.projects.find((x) => x.name === desktops.owners.get(ns))}
						<div class="flex flex-wrap items-center gap-2">
							<span class="text-warn-ink">Not served: {ns}.</span>
							{#if p && desktopsGate.on(projectNS(p), ns).ok}
								<Button
									size="sm"
									variant="outline"
									onclick={() =>
										(ui.modal = { kind: 'desktopsOn', project: p.name, namespace: ns })}
								>
									Serve it
								</Button>
							{/if}
						</div>
					{/each}
				</div>
			</Card>
		{/if}

		<ScopeChanges />
	</div>
</div>
