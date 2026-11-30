<script lang="ts">
	import type { Project } from '#lib/api.js';
	import { UNSERVED, desktopsStanding } from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { desktopsGate, projectGate, projectNS, publishGate } from '#lib/gates.js';
	import { caps } from '#lib/state/caps.svelte.js';
	import { modules } from '#lib/state/modules.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from './Button.svelte';
	import Consequence from './Consequence.svelte';
	import RebalanceCard from './RebalanceCard.svelte';
	import InfoCard from './InfoCard.svelte';
	import QuotaBand from './QuotaBand.svelte';
	import Row from './Row.svelte';
	import StageChip from './StageChip.svelte';

	// The container Configure tab: read-only project settings for compute
	// containers, cluster services (rebalancing) at the Hosts root. dotvirt owns nothing
	// here - projects are namespace labels, config is the repo. Node and network
	// facts live on their own object pages.
	let {
		projects,
		cluster = false,
	}: {
		projects: Project[];
		cluster?: boolean;
	} = $props();

	const domain = $derived(modules.value?.publishDomain ?? '');
	const desktops = $derived(!!modules.value?.desktops);
</script>

<div class="grid items-start gap-4 lg:grid-cols-2">
	{#if cluster}
		<RebalanceCard />
	{/if}
	{#each projects as p (p.name)}
		<InfoCard title="Project: {p.name}">
			<dl class="divide-y divide-line-soft text-[13px]">
				<Row label="Repository">
					{#if p.repo}
						<a
							href={p.repoPage || p.repo}
							target="_blank"
							rel="noopener"
							class="font-mono text-xs text-accent-ink hover:underline"
						>
							{p.repo}
						</a>
					{:else}
						<span class="text-ink-muted">Not configured</span>
					{/if}
				</Row>
				<Row label="Namespaces">
					{#each p.namespaces as n (n.namespace)}
						<span
							class="ml-1 inline-block rounded bg-inset-strong px-1.5 py-0.5 text-xs text-ink-soft"
						>
							<span class="font-mono">{n.namespace}</span>, {plural(n.vms.length, 'VM')}
						</span>
					{/each}
				</Row>
			</dl>
			{#if p.error}
				<p class="border-t border-warn-soft bg-warn-soft/60 px-card py-2 text-xs text-warn-ink">
					{p.error}
				</p>
			{/if}
			{#if p.repo}
				{@const sync = projectGate.syncAccess(projectNS(p))}
				<div class="flex flex-col gap-1.5 border-t border-line-soft px-card py-3">
					<div class="flex flex-wrap items-center gap-2">
						<Button
							variant="outline"
							size="sm"
							disabled={!sync.ok}
							title={sync.why}
							onclick={() => (ui.modal = { kind: 'syncAccess', project: p.name })}
						>
							Grant sync access
						</Button>
						<StageChip kind="pr" />
					</div>
					<Consequence size="sm">
						ArgoCD syncs {p.name} as its own account once the platform PR merges.
					</Consequence>
				</div>
			{/if}
			{#if domain && p.namespaces.length}
				{@const c = caps.ns(projectNS(p))?.project}
				{@const gate = publishGate.on(projectNS(p))}
				{@const reach = c?.publishingReach ?? []}
				{@const apart = p.namespaces
					.map((n) => n.namespace)
					.filter((n) => reach.length && !reach.includes(n))}
				<div class="flex flex-col gap-1.5 border-t border-line-soft px-card py-3 text-[13px]">
					<span class="text-xs font-semibold text-ink-soft">Publishing</span>
					{#if c?.publishingOn}
						<span class="text-ink-soft">
							On, at <span class="font-mono">*.{p.name}.{domain}</span>
						</span>
					{:else if c?.publishingWaits}
						<span class="text-ink-muted">
							Not yet: a project on a VM Network waits on a portail update.
						</span>
					{:else if c?.publishingApart}
						<span class="text-ink-muted">
							Not offered: each namespace has a VM Network of its own, where it runs its own
							Gateway.
						</span>
					{:else if c?.publishingUnhoused}
						{@const create = publishGate.namespace(projectNS(p))}
						<span class="text-ink-muted">
							Not yet: publishing needs the namespace <span class="font-mono">
								{c.publishNamespace}
							</span>, which holds the project's Gateway.
						</span>
						{#if c.publishNameRequested}
							<span class="text-ink-muted">
								A user's own project holds that name, requested before the platform's: delete it,
								then create <span class="font-mono">{c.publishNamespace}</span> here.
							</span>
						{:else if c.publishNameHeld}
							<span class="text-ink-muted">
								Another namespace holds that name: free it, moving what it holds first, then create <span
									class="font-mono"
								>
									{c.publishNamespace}
								</span> here.
							</span>
						{:else}
							<div class="flex flex-wrap items-center gap-2">
								<Button
									variant="outline"
									size="sm"
									disabled={!create.ok}
									title={create.why}
									onclick={() => (ui.modal = { kind: 'publishNamespace', project: p.name })}
								>
									Create {c.publishNamespace}
								</Button>
								<StageChip kind="pr" />
							</div>
						{/if}
					{/if}
					{#if !c?.publishingWaits && !c?.publishingUnhoused && !c?.publishingApart && (!c?.publishingOn || c.publishing)}
						<div class="flex flex-wrap items-center gap-2">
							<Button
								variant="outline"
								size="sm"
								disabled={!gate.ok}
								title={gate.why}
								onclick={() => (ui.modal = { kind: 'publishing', project: p.name })}
							>
								{c?.publishingOn ? 'Update publishing' : 'Turn publishing on'}
							</Button>
							<StageChip kind="pr" />
						</div>
					{/if}
					{#if apart.length}
						<span class="text-ink-muted">
							Not reached: {apart.join(', ')}, on a VM Network of {apart.length === 1
								? 'its'
								: 'their'} own.
						</span>
					{/if}
				</div>
			{/if}
			{#if desktops && p.repo && p.namespaces.length}
				{@const first = projectNS(p)}
				{@const c = caps.ns(first)?.project}
				<div class="flex flex-col gap-1.5 border-t border-line-soft px-card py-3 text-[13px]">
					<div class="flex items-center gap-2">
						<span class="text-xs font-semibold text-ink-soft">Desktops</span>
						<StageChip kind="pr" />
					</div>
					{#each p.namespaces as n (n.namespace)}
						{@const standing = desktopsStanding(c, n.namespace)}
						{@const on = standing === 'on' || standing === 'unserved'}
						{@const unseen = standing === 'unseen'}
						{@const gate = desktopsGate.on(first, n.namespace)}
						<div class="flex flex-wrap items-center gap-2">
							<span class="font-mono text-xs">{n.namespace}</span>
							{#if on}
								<span class="text-ink-soft">On</span>
								{#if standing === 'unserved'}
									<span class="text-ink-muted">{UNSERVED}</span>
								{/if}
							{:else if unseen}
								<span class="text-ink-muted">
									You may not see whether desktops are on here: that needs listing its role
									bindings.
								</span>
							{/if}
							{#if c?.desktopsUngranted?.includes(n.namespace)}
								<span class="text-ink-muted">
									Not yet: desktops follow its admin grant, which Grant sync access stages.
								</span>
							{:else if gate.ok || (!on && !unseen)}
								<Button
									variant="outline"
									size="sm"
									disabled={!gate.ok}
									title={gate.why}
									onclick={() =>
										(ui.modal = { kind: 'desktopsOn', project: p.name, namespace: n.namespace })}
								>
									{on ? 'Update desktops' : 'Turn desktops on'}
								</Button>
							{/if}
						</div>
					{/each}
				</div>
			{/if}
			<!-- Quota-aware capacity: the project's ResourceQuotas. -->
			<div class="border-t border-line-soft px-card py-2">
				<QuotaBand scope={{ project: p.name }} showEmpty />
			</div>
		</InfoCard>
	{/each}
</div>
