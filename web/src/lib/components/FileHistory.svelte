<script lang="ts">
	import { History, RotateCcw } from '@lucide/svelte';
	import { type Commit } from '#lib/api.js';
	import { relativeAge } from '#lib/format.js';
	import { changesHref } from '#lib/nav.js';
	import { action, resource } from '#lib/resource.svelte.js';
	import { COMMIT_WITHHELD, commitTitle, itemKey, reviewURL } from '#lib/review.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { reviewCache } from '#lib/state/reviewCache.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import ChangeList from './ChangeList.svelte';
	import Button from './Button.svelte';
	import ErrorNote from './ErrorNote.svelte';
	import InfoCard from './InfoCard.svelte';
	import ManifestDiff from './ManifestDiff.svelte';
	import Skeleton from './Skeleton.svelte';

	// One object's manifest history in git, each version restorable: the VM
	// page's History card, shared with networks, rules and uplinks. Restore is
	// the object-level undo: it stages one file as a past commit held it and
	// goes through Propose like any edit. Undo of a whole pull request stays in
	// the Changes section, at the project.
	let {
		project,
		object,
		version = '',
		load,
		restore: restoreVersion,
	}: {
		project: string;
		// The object by its draft identity, a VM's without a resource.
		object: { resource?: string; namespace: string; name: string };
		// What else moves the object's history where no head does, for a
		// caller who sees part of the project: its declared shape, or the
		// network catalog's version.
		version?: string;
		load: () => Promise<Commit[]>;
		// Absent when the caller may not stage here: the history stays readable.
		restore?: (hash: string) => Promise<unknown>;
	} = $props();
	const name = $derived(object.name);

	const historyRes = resource<Commit[] | null>(
		() => {
			const mark = inventory.historyMark(project);
			return mark && `${project}/${itemKey(object)}|${mark}|${version}`;
		},
		(k) => (k ? load() : Promise.resolve(null)),
		{
			reset: true,
		},
	);
	const commits = $derived(historyRes.data ?? []);
	// A version's title and its review at the project read the whole repo.
	const reads = $derived(inventory.repoRead(project));

	// One version's diff, opened inline: this object's own document on each
	// side of the commit, which whoever reads its history may read.
	let open = $state<string | null>(null);
	function toggle(hash: string) {
		open = open === hash ? null : hash;
		if (open) reviewCache.loadObjectChange(object, hash);
	}

	// Restore stages, nothing more: the draft is where it can still be
	// unstaged, and the PR is where it is approved.
	const restoreOp = action();
	let restoring = $state<string | null>(null);
	async function restore(c: Commit) {
		if (restoreOp.busy) return;
		restoring = c.hash;
		const ok = await restoreOp.run(() => restoreVersion!(c.hash));
		restoring = null;
		if (ok) {
			ui.toastStaged(`Restore of ${name} to ${c.shortHash} staged.`, {
				target: { kind: 'history', project },
			});
		}
	}
</script>

<InfoCard title="History">
	{#snippet action()}
		<span class="text-xs text-ink-faint">every version of {name} in git, newest first</span>
	{/snippet}
	<ErrorNote error={restoreOp.error} class="m-3" />
	{#if historyRes.loading || (!historyRes.data && !historyRes.failed)}
		<p class="px-card py-2 text-xs text-ink-faint">loading…</p>
	{:else if historyRes.failed}
		<p class="px-card py-2 text-xs text-danger-ink">{historyRes.error}</p>
	{:else if commits.length === 0}
		<p class="px-card py-2 text-xs text-ink-faint">No merged changes yet.</p>
	{:else}
		<ul class="divide-y divide-line-soft text-[13px]">
			{#each commits as c, i (c.hash)}
				{@const current = i === 0}
				{@const shown = open === c.hash}
				<li>
					<div class="flex items-center gap-3 px-card py-2 {shown ? 'bg-select-soft' : ''}">
						<span
							class="h-2.5 w-2.5 shrink-0 rounded-full border-2 border-accent {current
								? 'bg-accent'
								: 'bg-panel'}"
						></span>
						{#snippet label()}
							{commitTitle(c)}{#if c.prNumber}<span class="ml-1 font-normal text-ink-faint">
									#{c.prNumber}
								</span>{/if}
						{/snippet}
						{#if reads.ok}
							<a
								href={reviewURL({ kind: 'commit', project, hash: c.hash })}
								class="min-w-0 truncate font-medium text-ink hover:text-accent-ink"
								title="Review this change at the project, with Undo"
							>
								{@render label()}
							</a>
						{:else}
							<span
								class="min-w-0 truncate font-medium text-ink"
								title={c.withheld ? COMMIT_WITHHELD : undefined}
							>
								{@render label()}
							</span>
						{/if}
						{#if current}<span class="shrink-0 text-xs text-ink-faint">· current</span>{/if}
						<span class="ml-auto shrink-0 text-xs text-ink-faint">
							{relativeAge(c.when)}{c.withheld ? '' : ` · ${c.author}`}
						</span>
						<Button variant="link" size="sm" class="shrink-0" onclick={() => toggle(c.hash)}>
							{shown ? 'Hide diff' : 'Diff'}
						</Button>
						{#if current}
							<span class="shrink-0 rounded border border-line px-2 py-0.5 text-xs text-ink-faint">
								Current version
							</span>
						{:else if restoreVersion}
							<Button
								variant="secondary"
								size="sm"
								class="shrink-0 text-ink"
								onclick={() => restore(c)}
								disabled={restoreOp.busy}
							>
								<RotateCcw size={11} />
								{restoring === c.hash ? 'Restoring…' : 'Restore this version'}
							</Button>
						{/if}
					</div>
					{#if shown}
						{@const diff = reviewCache.objectChange(object, c.hash)}
						<div class="space-y-2 border-t border-line-soft bg-inset px-3 py-2 pl-9">
							{#if diff?.error}
								<ErrorNote error={diff.error} />
							{:else if !diff?.data}
								<Skeleton class="h-10" />
							{:else}
								{@const { item: it, from, to } = diff.data}
								{#if from && to}
									<p class="text-xs text-ink-soft">
										Moved from <code class="font-mono">{from}</code> to
										<code class="font-mono">{to}</code>.
									</p>
								{/if}
								{#if it}
									<ChangeList changes={it.changes} />
									{#if it.yaml}
										<details class="rounded border border-line bg-panel">
											<summary
												class="cursor-pointer px-3 py-1 text-xs font-semibold tracking-wide text-ink-muted uppercase"
											>
												{it.baseYAML ? 'Manifest diff' : 'Manifest'}
											</summary>
											<ManifestDiff before={it.baseYAML} after={it.yaml} />
										</details>
									{/if}
								{:else if !from}
									<p class="text-xs text-ink-faint">
										This change touched {name}'s file, not {name}.
									</p>
								{/if}
								{#if !current && restoreVersion}
									<p class="text-xs text-ink-faint">
										Restoring stages {name} exactly as it was after this change into your
										{project} draft. Nothing changes until that pull request merges.
									</p>
								{/if}
							{/if}
						</div>
					{/if}
				</li>
			{/each}
		</ul>
		<p
			class="flex items-center gap-2 border-t border-line-soft bg-inset px-card py-1.5 text-xs text-ink-faint"
		>
			<History size={12} />
			<span>
				Showing {commits.length} version{commits.length === 1 ? '' : 's'}.
				{#if reads.ok}
					Undo of a whole pull request lives under
					<Button variant="link" href={changesHref(project)}>Changes</Button>, at the project.
				{:else if reads.why !== CHECKING}
					A change's title, and Undo of its whole pull request, read everything in {project}'s repo.
				{/if}
			</span>
		</p>
	{/if}
</InfoCard>
