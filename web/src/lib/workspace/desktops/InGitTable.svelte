<script lang="ts">
	import type { DesktopInGit } from '#lib/api.js';
	import { IN_GIT } from '#lib/desktops.js';
	import { hrefForScope } from '#lib/nav.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import StatusPill from '#lib/components/StatusPill.svelte';
	import SyncBadge from '#lib/components/SyncBadge.svelte';
	import InGitNext from './InGitNext.svelte';

	// Pools and desktops git declares that the cluster does not run, each
	// opening its page, with Argo CD's word on it and what it waits on.
	let { rows, namespace = false }: { rows: DesktopInGit[]; namespace?: boolean } = $props();

	const TH =
		'border-b border-line px-3 py-2 text-left text-xs font-bold whitespace-nowrap text-ink-muted';
	const TD = 'border-b border-line-soft px-3 py-2.5';
</script>

<div class="overflow-x-auto">
	<table class="w-full border-collapse text-[13px]" aria-label={IN_GIT}>
		<thead>
			<tr>
				<th scope="col" class="{TH} pl-card">Name</th>
				{#if namespace}<th scope="col" class={TH}>Namespace</th>{/if}
				<th scope="col" class={TH}>Kind</th>
				<th scope="col" class={TH}>Status</th>
				<th scope="col" class="{TH} pr-card">Waits on</th>
			</tr>
		</thead>
		<tbody>
			{#each rows as r (`${r.namespace}/${r.resource}/${r.name}`)}
				{@const project = desktops.owners.get(r.namespace)}
				{@const pool = r.resource === 'vdipools'}
				<tr class="hover:bg-select-soft">
					<td class="{TD} pl-card font-mono text-xs font-medium whitespace-nowrap">
						{#if project}
							<a
								class="text-accent-ink hover:underline"
								href={pool
									? hrefForScope({ kind: 'pool', project, namespace: r.namespace, pool: r.name })
									: hrefForScope({
											kind: 'desktop',
											project,
											namespace: r.namespace,
											desktop: r.name,
										})}
							>
								{r.name}
							</a>
						{:else}{r.name}{/if}
					</td>
					{#if namespace}<td class="{TD} whitespace-nowrap">{r.namespace}</td>{/if}
					<td class="{TD} whitespace-nowrap">{pool ? 'Pool' : 'Desktop'}</td>
					<td class="{TD} whitespace-nowrap">
						<span class="inline-flex items-center gap-1.5">
							<StatusPill tone="warn" label={IN_GIT} title={r.sourceFile} />
							{#if r.sync}<SyncBadge sync={r.sync} error={r.syncError ?? ''} />{/if}
						</span>
					</td>
					<td class="{TD} pr-card text-ink-muted">
						{#if project}<InGitNext row={r} {project} compact />{/if}
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
</div>
