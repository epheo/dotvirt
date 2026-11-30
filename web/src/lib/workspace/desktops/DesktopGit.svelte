<script lang="ts">
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { DESKTOPS_HELD, desktopGitGate, objectGate } from '#lib/gates.js';
	import { openAdopt, openDelete, openEdit, openManifest, type ObjectRef } from '#lib/objects.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import StatusPill from '#lib/components/StatusPill.svelte';
	import SyncBadge from '#lib/components/SyncBadge.svelte';

	// What git declares of one pool, desktop made one by one or class, beside
	// what runs: its file and how Argo CD applies it, or its adoption, each
	// state with its next step, and the changes staged to it: its form, its
	// manifest, its deletion. told is false where the pull tells this caller
	// no file (a class, to who may not change classes); pooled marks a
	// desktop a pool made, which no repo declares.
	let {
		ref,
		git,
		who,
		told = true,
		pooled = false,
	}: {
		ref: ObjectRef;
		git: { sourceFile?: string; sync?: string; health?: string; syncError?: string };
		// Who may adopt it, said to a caller who may not.
		who: string;
		told?: boolean;
		pooled?: boolean;
	} = $props();

	const adoptable = $derived(!git.sourceFile && told && !pooled);
	const adopt = $derived(adoptable ? desktopGitGate(ref) : null);
	const edit = $derived(git.sourceFile ? desktopGitGate(ref, 'update') : null);
	const del = $derived(git.sourceFile && !pooled ? objectGate(ref, 'delete') : null);
	const health = $derived(git.health === 'Missing' || git.health === 'Degraded' ? git.health : '');
	const ROW =
		'grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 border-t border-line-soft py-2 first:border-t-0';
</script>

<Card title="Git">
	{#snippet actions()}
		{#if edit?.ok}
			<Button variant="outline" size="sm" onclick={() => openEdit(ref)}>Edit</Button>
			<Button variant="link" size="sm" onclick={() => openManifest(ref)}>Edit manifest</Button>
		{:else if adopt?.ok}
			<Button variant="outline" size="sm" onclick={() => openAdopt(ref)}>Adopt into git</Button>
		{/if}
		{#if del?.ok && git.sourceFile}
			{@const file = git.sourceFile}
			<Button variant="danger-secondary" size="sm" onclick={() => openDelete(ref, file)}>
				Delete...
			</Button>
		{/if}
	{/snippet}
	<dl class="text-[13px]">
		<div class={ROW}>
			<dt class="text-ink-muted">Config</dt>
			<dd>
				{#if pooled}
					Its pool's: DeskuBe makes a pool's desktops, and git declares the pool
				{:else if git.sourceFile}
					In git, <span class="font-mono text-xs break-all">{git.sourceFile}</span>
				{:else if told}
					Not in git
				{:else}
					<span class="text-ink-faint">Its file shows to who may change desktop classes</span>
				{/if}
			</dd>
		</div>
		{#if git.sync}
			<div class={ROW}>
				<dt class="text-ink-muted">Sync</dt>
				<dd class="flex flex-wrap items-center gap-2">
					<SyncBadge sync={git.sync} error={git.syncError ?? ''} />
					{#if health}<StatusPill tone="danger" label={health} title="Argo CD health" />{/if}
				</dd>
			</div>
		{/if}
	</dl>
	{#if adopt && !adopt.ok}
		<p class="mt-2 text-[13px] text-ink-muted">
			{#if adopt.why === CHECKING}
				{CHECKING}
			{:else if adopt.why === DESKTOPS_HELD}
				{DESKTOPS_HELD} Then adopt it here.
			{:else}
				{adopt.why} {who} can adopt it into git.
			{/if}
		</p>
	{:else if adopt?.ok}
		<p class="mt-2 text-[13px] text-ink-muted">
			Adopting stages its running manifest into Changes, to propose as a pull request.
		</p>
	{/if}
</Card>
