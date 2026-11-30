<script lang="ts">
	import { GitBranch } from '@lucide/svelte';
	import { api, type DesktopUse } from '#lib/api.js';
	import { toastStageResult } from '#lib/actions.js';
	import { poolRef } from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { desktopGitGate } from '#lib/gates.js';
	import { action, resource } from '#lib/resource.svelte.js';
	import { drafts } from '#lib/state/drafts.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import ConfirmDelete from '#lib/components/ConfirmDelete.svelte';
	import Consequence from '#lib/components/Consequence.svelte';

	// Deleting a pool, a desktop made one by one or a class: its file's
	// removal staged as a pull request, confirmed by typing its name. The
	// confirm says what DeskuBe does once Argo CD prunes it, from what the
	// server tells of it now: whose home goes, the seats a pool holds, with
	// the drain that comes first, and what names a class.
	let {
		resource: kind,
		namespace,
		name,
		sourceFile,
		onclose,
	}: {
		resource: string;
		namespace: string;
		name: string;
		sourceFile: string;
		onclose: () => void;
	} = $props();

	const facts = resource(
		() => `${kind}/${namespace}/${name}`,
		() => api.objectRemoval(kind, namespace, name),
	);
	const f = $derived(facts.data);

	const project = $derived(
		namespace === 'cluster' ? 'platform' : (inventory.projectOf(namespace) ?? ''),
	);
	// A pool's closing staged and not proposed yet: what git will declare.
	const closing = $derived(
		kind === 'desktoppool' &&
			!!drafts.drafts
				.find((d) => d.project === project)
				?.draft.items.find(
					(i) => i.resource === kind && i.namespace === namespace && i.name === name,
				)
				?.changes.some((c) => c.field === 'Closed' && c.to === 'Yes'),
	);
	const drain = $derived(desktopGitGate(poolRef({ namespace, name }), 'update'));
	const closeOp = action({ toast: ui.toastError });
	function close() {
		return closeOp.run(async () => {
			const view = await api.poolClosed(namespace, name, true);
			toastStageResult(
				view,
				{ resource: kind, namespace, name },
				`Closing ${name} staged. It applies when the PR merges.`,
			);
		});
	}

	const op = action();
	async function confirm() {
		if (await op.run(() => api.deleteObject(kind, namespace, name))) {
			ui.toastStaged();
			onclose();
		}
	}

	const where = (u: DesktopUse) => `${u.namespace}/${u.name}${u.pool ? `, of pool ${u.pool}` : ''}`;
</script>

<ConfirmDelete
	title="Delete {name}"
	confirmWord={name}
	busy={op.busy}
	error={op.error}
	onconfirm={confirm}
	{onclose}
>
	<div class="flex flex-col gap-3">
		<p>
			Removes <span class="font-mono text-xs">{sourceFile}</span> from git and stages the change
			into
			<strong>Changes</strong>. Once its pull request merges:
		</p>
		<div class="flex flex-col gap-1.5">
			{#if kind === 'desktop'}
				<Consequence tone="danger">
					{#if f?.owner}
						Deletes {name} and its home, {f.owner}'s files, unless its storage keeps them.
					{:else}
						Deletes {name} and its home, and the files in it, unless its storage keeps them.
					{/if}
				</Consequence>
			{:else if kind === 'desktoppool'}
				<Consequence tone="danger">
					Deletes the pool once no seat is held: DeskuBe refuses while desktops are held. Each held
					desktop's home goes when its claim is given back.
				</Consequence>
				{#if f?.counted}
					<Consequence tone={f.held ? 'warn' : 'ok'}>
						{f.held ? `${plural(f.held, 'seat')} held now.` : 'No seat is held now.'}
					</Consequence>
				{:else if f}
					<Consequence>
						Its held seats are not read: it does not run, or is not shown to you.
					</Consequence>
				{/if}
			{:else}
				<Consequence tone="danger">
					The class goes once no desktop names it, a pool's included; until then it stays,
					Terminating. A pool of it with no desktop then makes none: ClassNotFound.
				</Consequence>
			{/if}
			<Consequence>Staged as a pull request: nothing is deleted until it merges.</Consequence>
		</div>

		{#if kind === 'desktoppool' && f?.counted && f.held}
			<div class="flex flex-col gap-2 rounded-md border border-line bg-inset px-3 py-2.5">
				{#if f.closed}
					<p>Closed in git: no claim gets a new seat. Each holder gives theirs back.</p>
				{:else if closing}
					<p>Closing staged, not proposed: propose it before, or with, this deletion.</p>
				{:else}
					<p>
						Drain it first: closed, it gives no claim a new seat, and each holder gives theirs back.
					</p>
					{#if drain.ok}
						<Button
							variant="outline"
							size="sm"
							class="self-start"
							onclick={close}
							disabled={closeOp.busy}
						>
							Close it in git <GitBranch size={12} class="text-accent-ink" />
						</Button>
					{:else}
						<p class="text-ink-muted">{drain.why}</p>
					{/if}
				{/if}
			</div>
		{/if}

		{#if kind === 'desktopclass' && f}
			<div class="flex flex-col gap-1">
				{#if f.desktops?.length}
					<p class="font-medium text-ink">
						{plural(f.desktops.length, 'desktop')} name it, and hold it:
					</p>
					<ul class="font-mono text-xs">
						{#each f.desktops as u (`${u.namespace}/${u.name}`)}<li>{where(u)}</li>{/each}
					</ul>
				{:else}
					<p>No desktop you read names it.</p>
				{/if}
				{#if f.pools?.length}
					<p class="mt-1 font-medium text-ink">
						{plural(f.pools.length, 'pool')} name it, holding it only through their desktops:
					</p>
					<ul class="font-mono text-xs">
						{#each f.pools as u (`${u.namespace}/${u.name}`)}<li>{where(u)}</li>{/each}
					</ul>
				{/if}
				{#if f.unlisted}
					<p class="text-ink-muted">Others you may not list may name it too.</p>
				{/if}
				{#if !f.known}
					<p class="text-ink-muted">The desktops are being read: these may be out of date.</p>
				{/if}
			</div>
		{/if}

		{#if facts.error}
			<p class="text-warn-ink">What deleting it takes could not be read: {facts.error}</p>
		{/if}
	</div>
</ConfirmDelete>
