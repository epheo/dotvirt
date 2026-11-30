<script lang="ts">
	import { page } from '$app/state';
	import {
		allDesktops,
		classRef,
		IN_GIT,
		joinClaims,
		poolState,
		unlistedLines,
	} from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { clusterObjectGate } from '#lib/gates.js';
	import { DESKTOPS_TABS } from '#lib/nav.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import SyncBadge from '#lib/components/SyncBadge.svelte';
	import DesktopTable from './DesktopTable.svelte';
	import DesktopsFrame from './DesktopsFrame.svelte';
	import DesktopsOverview from './DesktopsOverview.svelte';
	import GitActions from './GitActions.svelte';
	import InGitTable from './InGitTable.svelte';
	import MissingClasses from './MissingClasses.svelte';
	import PoolTable from './PoolTable.svelte';
	import UnlistedNote from './UnlistedNote.svelte';

	// The Desktops root: the overview first, then every desktop the caller may
	// see, or its pools where it may list no desktop, and the classes they are
	// made from. A kind counts only where the caller may list it: a 0 there
	// would read as none.
	const tab = $derived.by(() => {
		const t = page.url.searchParams.get('tab');
		return DESKTOPS_TABS.find((x) => x.id === t)?.id ?? 'overview';
	});
	const data = $derived(desktops.value?.synced ? desktops.value : null);
	const may = $derived(data ? desktops.may : null);
	const all = $derived(data ? allDesktops(data) : []);
	const rows = $derived(data ? joinClaims(all, data.claims) : []);
	const listsDesktops = $derived(may?.anywhere('vdiinstances') ?? false);
	const listsPools = $derived(may?.anywhere('vdipools') ?? false);
	const stuck = $derived(data?.pools.filter((p) => poolState(p).missingClass).length ?? 0);

	const tabs = $derived(
		DESKTOPS_TABS.map((t) => ({
			...t,
			count:
				t.id === 'overview'
					? undefined
					: t.id === 'classes'
						? may?.classes
							? data?.classes.length
							: undefined
						: listsDesktops
							? all.length
							: undefined,
		})),
	);
	const context = $derived(
		[
			listsDesktops ? plural(all.length, 'desktop') : '',
			listsPools && data ? plural(data.pools.length, 'pool') : '',
		]
			.filter(Boolean)
			.join(', '),
	);
	const label = $derived(DESKTOPS_TABS.find((t) => t.id === tab)!.label);
	// Offered to class authors alone: the card says who offers classes.
	const newClass = $derived(clusterObjectGate('desktopclass', 'create'));
	const TH =
		'border-b border-line px-3 py-2 text-left text-xs font-bold whitespace-nowrap text-ink-muted';
	const TD = 'border-b border-line-soft px-3 py-2.5';
</script>

{#snippet addClass()}
	<Button
		variant="outline"
		size="sm"
		onclick={() => (ui.modal = { kind: 'newDesktop', make: 'class' })}
	>
		New class
	</Button>
{/snippet}

{#snippet none(line: string)}
	<div class="px-card py-6 text-center text-[13px]">
		<p class="text-ink-muted">{line}</p>
		<p class="text-ink-faint">A pool or a desktop declared in a project's repo shows here.</p>
	</div>
{/snippet}

<DesktopsFrame
	trail={[{ label: 'Desktops', href: '/desktops' }, { label }]}
	title="Desktops"
	status={stuck ? { tone: 'danger', text: `${plural(stuck, 'pool')} without a class` } : undefined}
	{context}
	{tabs}
	{tab}
>
	{#snippet children(d)}
		{#if tab === 'overview' && may}
			<DesktopsOverview data={d} {may} />
		{:else if tab === 'classes'}
			{#if !may?.classes}
				<UnlistedNote
					lines={['Desktop classes are not shown to you: a platform admin can let you read them.']}
				/>
			{:else}
				<Card
					title="Desktop classes"
					meta="Cluster-wide, offered by a platform admin"
					actions={newClass.ok ? addClass : undefined}
					flush
				>
					{#if d.classes.length}
						{@const acts = d.classes.some((c) => c.sourceFile)}
						<div class="overflow-x-auto">
							<table class="w-full border-collapse text-[13px]" aria-label="Desktop classes">
								<thead>
									<tr>
										<th scope="col" class="{TH} pl-card">Class</th>
										<th scope="col" class="{TH} {acts ? '' : 'pr-card'}">Image</th>
										{#if acts}
											<th scope="col" class="{TH} w-px pr-card">
												<span class="sr-only">Actions</span>
											</th>
										{/if}
									</tr>
								</thead>
								<tbody>
									{#each d.classes as c (c.name)}
										<tr class="hover:bg-select-soft">
											<td class="{TD} pl-card font-mono text-xs font-medium">
												<a
													class="text-accent-ink hover:underline"
													href="/desktops?tab=classes&class={encodeURIComponent(c.name)}"
												>
													{c.name}
												</a>
												{#if c.sync && c.sync !== 'Synced'}<SyncBadge
														sync={c.sync}
														error={c.syncError ?? ''}
														compact
													/>{/if}
											</td>
											<td
												class="{TD} {acts
													? ''
													: 'pr-card'} font-mono text-xs break-all text-ink-muted"
											>
												{c.image}
											</td>
											{#if acts}
												<td class="{TD} py-1 pr-card">
													<GitActions ref={classRef(c)} sourceFile={c.sourceFile} />
												</td>
											{/if}
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					{:else}
						<div class="px-card py-6 text-center text-[13px]">
							<p class="text-ink-muted">No desktop class yet.</p>
							<p class="text-ink-faint">A platform admin offers classes for the whole cluster.</p>
						</div>
					{/if}
				</Card>
			{/if}
		{:else}
			<UnlistedNote lines={unlistedLines(d.unlisted, null)} />
			<MissingClasses pools={d.pools} />
			{#if d.inGit.length}
				<Card title={IN_GIT} meta={plural(d.inGit.length, 'object')} flush>
					<InGitTable rows={d.inGit} namespace />
				</Card>
			{/if}
			{#if listsDesktops}
				<Card title="All desktops" meta={plural(all.length, 'desktop')} flush>
					<DesktopTable {rows} data={d} namespace pool label="All desktops">
						{#snippet empty()}
							{@render none(
								may?.everywhere('vdiinstances')
									? 'No desktop in your projects yet.'
									: 'No desktop shown to you yet.',
							)}
						{/snippet}
					</DesktopTable>
				</Card>
			{:else if listsPools}
				<Card title="Pools" meta={plural(d.pools.length, 'pool')} flush>
					{#if d.pools.length}
						<PoolTable pools={d.pools} namespace />
					{:else}
						{@render none(
							may?.everywhere('vdipools')
								? 'No pool in your projects yet.'
								: 'No pool shown to you yet.',
						)}
					{/if}
				</Card>
			{/if}
		{/if}
	{/snippet}
</DesktopsFrame>
