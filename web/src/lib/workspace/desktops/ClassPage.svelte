<script lang="ts">
	import { classRef } from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { objectGate } from '#lib/gates.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import Card from '#lib/components/Card.svelte';
	import DesktopGit from './DesktopGit.svelte';
	import DesktopHistory from './DesktopHistory.svelte';
	import DesktopsFrame from './DesktopsFrame.svelte';
	import GitActions from './GitActions.svelte';
	import PoolTable from './PoolTable.svelte';
	import UnlistedNote from './UnlistedNote.svelte';

	// One class: the image it runs, what the platform repo declares of it, and
	// the pools of it the caller reads.
	let { name }: { name: string } = $props();

	const CLASSES = '/desktops?tab=classes';
	const data = $derived(desktops.value?.synced ? desktops.value : null);
	const may = $derived(data ? desktops.may : null);
	const cls = $derived(data?.classes.find((c) => c.name === name));
	const ref = $derived(classRef({ name }));
	// The pull tells a class's file to who may create classes, as this gate
	// reads it.
	const told = $derived(!!cls?.sourceFile || objectGate(ref, 'create').ok);
	const ROW =
		'grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 border-t border-line-soft py-2 first:border-t-0';
</script>

{#snippet acts()}
	<GitActions {ref} sourceFile={cls?.sourceFile} />
{/snippet}

<DesktopsFrame
	trail={[
		{ label: 'Desktops', href: '/desktops' },
		{ label: 'Desktop classes', href: CLASSES },
		{ label: name },
	]}
	title={name}
	context={cls ? 'Desktop class, cluster-wide' : ''}
	actions={cls?.sourceFile ? acts : undefined}
>
	{#snippet children(d)}
		{@const pools = d.pools.filter((p) => p.class === name)}
		{#if !may?.classes}
			<UnlistedNote
				lines={['Desktop classes are not shown to you: a platform admin can let you read them.']}
			/>
		{:else if !cls}
			<p class="text-[13px] text-ink-muted">
				No desktop class {name}: it was deleted, or is not applied yet.
				<a class="text-accent-ink hover:underline" href={CLASSES}>See all classes</a>
			</p>
		{:else}
			<div class="grid grid-cols-[repeat(auto-fit,minmax(min(360px,100%),1fr))] items-start gap-4">
				<Card title="Class">
					<dl class="text-[13px]">
						<div class={ROW}>
							<dt class="text-ink-muted">Image</dt>
							<dd class="font-mono text-xs break-all">{cls.image || '-'}</dd>
						</div>
					</dl>
				</Card>
				<DesktopGit {ref} git={cls} who="A platform admin" {told} />
			</div>
			{#if may.anywhere('vdipools')}
				<Card title="Pools of {name}" meta={plural(pools.length, 'pool')} flush>
					{#if pools.length}
						<PoolTable {pools} namespace />
					{:else}
						<p class="px-card py-6 text-center text-[13px] text-ink-muted">
							No pool you read makes desktops of {name}.
						</p>
					{/if}
				</Card>
			{/if}
			{#if cls.sourceFile}
				<DesktopHistory {ref} project="platform" />
			{/if}
		{/if}
	{/snippet}
</DesktopsFrame>
