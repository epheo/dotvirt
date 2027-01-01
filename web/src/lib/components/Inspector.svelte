<script lang="ts">
	import { ChevronDown, Maximize2, X } from '@lucide/svelte';
	import { goto } from '$app/navigation';
	import { vmKey, vmRef, type VM } from '#lib/api.js';
	import { dispatchVMAction, vmActions } from '#lib/actions.js';
	import { vmHref } from '#lib/nav.js';
	import { duration } from '#lib/format.js';
	import { vmSizing } from '#lib/sizing.js';
	import { phaseTone, runPhase } from '#lib/status.js';
	import { drafts } from '#lib/state/drafts.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import ActionMenu from './ActionMenu.svelte';
	import Button from './Button.svelte';
	import HeaderMenu from './HeaderMenu.svelte';
	import HostLink from './HostLink.svelte';
	import Row from './Row.svelte';
	import StagedBadge from './StagedBadge.svelte';
	import StatusDot from './StatusDot.svelte';
	import StatusPill from './StatusPill.svelte';
	import SyncBadge from './SyncBadge.svelte';
	import GitOpsStepper from './GitOpsStepper.svelte';

	// The side peek: selecting a grid row inspects the VM here while the list
	// stays on screen; Enter (or the expand icon) opens the full page. Pure
	// cache read - everything shown rides the streamed inventory, so opening a
	// peek costs no cluster round-trip.
	let { vm, onclose }: { vm: VM; onclose: () => void } = $props();

	const key = $derived(vmKey(vm));
	const stagedItem = $derived(drafts.stagedByKey.get(key));
	const vmIssues = $derived(inventory.issues.filter((i) => i.scope === key));

	// Quick actions: the registry rows the mock's toolbar promotes; the rest
	// stay under the Actions menu so gating lives in one place.
	const quick = $derived(
		vmActions.filter((a) => ['console', 'migrate', 'edit'].includes(a.id) && a.enabled(vm)),
	);

	const openFull = () => goto(vmHref(vm.namespace, vm.name));

	function onkeydown(e: KeyboardEvent) {
		if (ui.modal || ui.ctx) return;
		const t = e.target as HTMLElement | null;
		if (t && t.closest('input, textarea, select, [contenteditable]')) return;
		if (e.key === 'Escape') {
			e.preventDefault();
			onclose();
		} else if (e.key === 'Enter') {
			e.preventDefault();
			openFull();
		}
	}

	const sizing = $derived(vmSizing(vm, inventory.options));
</script>

<svelte:window {onkeydown} />

<aside
	class="flex w-96 shrink-0 flex-col overflow-y-auto border-l border-line bg-panel"
	aria-label="VM inspector"
>
	<div class="flex items-center gap-2 border-b border-line px-3 py-2.5">
		<span class="min-w-0 truncate text-[15px] font-semibold text-ink">{vm.name}</span>
		<StatusPill
			tone={phaseTone(runPhase(vm), vm.paused)}
			label={vm.paused ? 'Paused' : (runPhase(vm) ?? '—')}
		/>
		<span class="ml-auto flex shrink-0 items-center gap-0.5">
			<button
				onclick={openFull}
				title="Open full page (Enter)"
				class="rounded p-1.5 text-ink-faint hover:bg-inset hover:text-ink-soft"
			>
				<Maximize2 size={14} />
			</button>
			<button
				onclick={onclose}
				title="Close (Esc)"
				class="rounded p-1.5 text-ink-faint hover:bg-inset hover:text-ink-soft"
			>
				<X size={15} />
			</button>
		</span>
	</div>

	<div class="flex flex-wrap items-center gap-1 border-b border-line px-2 py-1.5">
		{#each quick as a (a.id)}
			<button
				onclick={() => dispatchVMAction(a, vm)}
				title={a.title}
				class="rounded px-2 py-1 text-xs text-ink-soft hover:bg-inset"
			>
				{a.label.replace('…', '')}
			</button>
		{/each}
		<HeaderMenu class="ml-auto" align="right" panel={false}>
			{#snippet trigger({ toggle })}
				<button
					onclick={toggle}
					class="flex items-center gap-1 rounded px-2 py-1 text-xs text-ink-soft hover:bg-inset"
				>
					Actions <ChevronDown size={12} />
				</button>
			{/snippet}
			{#snippet children({ close })}
				<ActionMenu
					{vm}
					onpick={(a) => {
						close();
						dispatchVMAction(a, vm);
					}}
				/>
			{/snippet}
		</HeaderMenu>
	</div>

	{#if vmIssues.length > 0}
		<div class="border-b border-line px-3 py-2">
			{#each vmIssues as i (i.label)}
				<div class="flex items-start gap-2 py-0.5 text-xs">
					<span class="mt-1"><StatusDot tone={i.severity} size="xs" /></span>
					<span class="text-ink-soft">{i.label}{i.detail ? ` — ${i.detail}` : ''}</span>
				</div>
			{/each}
		</div>
	{/if}

	<div class="px-3 pt-2 pb-1 text-[11px] font-semibold tracking-wide text-ink-faint uppercase">
		Status
	</div>
	<dl class="divide-y divide-line-soft border-b border-line-soft text-[13px]">
		<Row label="Host">
			{#if vm.nodeName}<HostLink
					node={vm.nodeName}
					class="text-accent-ink hover:underline"
				/>{:else}—{/if}
		</Row>
		<Row label="Guest IP" value={vm.guestIP ?? ''} mono />
		<Row label="Uptime" value={vm.startedAt && vm.power === 'On' ? duration(vm.startedAt) : ''} />
		<Row label="OS" value={vm.os ?? ''} />
	</dl>

	<div class="px-3 pt-3 pb-1 text-[11px] font-semibold tracking-wide text-ink-faint uppercase">
		GitOps
	</div>
	<div class="flex items-center gap-2 px-3 py-1.5">
		{#if vm.sourceFile}
			<GitOpsStepper stage={vm.sync === 'Synced' ? 'synced' : 'merged'} compact />
		{/if}
		<SyncBadge sync={vm.sync} error={vm.syncError} compact />
		{#if stagedItem}
			<StagedBadge
				item={stagedItem}
				onopen={() => (ui.modal = { kind: 'staged', vm: vmRef(vm) })}
			/>
		{/if}
		{#if stagedItem}
			<Button variant="link" size="sm" class="ml-auto" onclick={() => ui.openChanges()}>
				Review
			</Button>
		{/if}
	</div>
	{#if vm.sourceFile}
		<dl class="divide-y divide-line-soft border-b border-line-soft text-[13px]">
			<Row label="Source">
				<span class="block truncate font-mono text-xs text-ink" title={vm.sourceFile}>
					{vm.sourceFile}
				</span>
			</Row>
		</dl>
	{/if}

	<div class="px-3 pt-3 pb-1 text-[11px] font-semibold tracking-wide text-ink-faint uppercase">
		Hardware
	</div>
	<dl class="divide-y divide-line-soft border-b border-line-soft text-[13px]">
		{#if vm.instancetype}
			<Row label="Instance type" value={vm.instancetype} />
		{/if}
		<Row label="vCPU / Memory" value="{sizing.cpu ?? '—'} / {sizing.memory ?? '—'}" />
		<Row label="Disks">
			{vm.disks?.length ?? 0}
			{#if vm.disks?.some((d) => d.size)}
				<span class="text-ink-faint">
					({vm.disks
						.filter((d) => d.size)
						.map((d) => d.size)
						.join(', ')})
				</span>
			{/if}
		</Row>
		<Row
			label="Networks"
			value={vm.networks?.length ? vm.networks.map((n) => n.network || n.name).join(', ') : ''}
		/>
	</dl>

	<div
		class="mt-auto flex items-center gap-3 border-t border-line px-3 py-2 text-[11px] text-ink-faint"
	>
		<span><kbd class="rounded border border-line-strong bg-inset px-1">Enter</kbd> full page</span>
		<span><kbd class="rounded border border-line-strong bg-inset px-1">Esc</kbd> close</span>
	</div>
</aside>
