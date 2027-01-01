<script lang="ts">
	import { untrack } from 'svelte';
	import { GitPullRequest } from '@lucide/svelte';
	import { adoptNamespaces } from '#lib/actions.js';
	import { desktopGitGate } from '#lib/gates.js';
	import { adoptable } from '#lib/gitops.js';
	import { canAdoptNetwork, canAdoptPolicy } from '#lib/objects.js';
	import { action } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { desktopsOn, vmsOff } from '#lib/state/modules.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Banner from './Banner.svelte';
	import Button from './Button.svelte';

	// Brownfield guidance: a repo-backed project running objects git does not
	// describe gets the adopt call-to-action where the user already is, not only
	// in the tree's right-click menu. RepoBanner owns the broken-repo states
	// (attach/recover), so this shows only when the repo is healthy and adoption
	// would actually stage something.
	let { project, namespace }: { project: string; namespace?: string } = $props();

	const p = $derived(inventory.projects.find((x) => x.name === project));
	const healthy = $derived(!!p?.repo && !p?.error && !p?.gitOps?.syncError);
	const scoped = $derived(
		(namespace ? [namespace] : (p?.namespaces.map((n) => n.namespace) ?? [])).filter((ns) =>
			inventory.canAuthor(ns),
		),
	);
	// The layout pulls desktops only under their own section.
	const pulls = $derived(healthy && desktopsOn());
	$effect(() => {
		void inventory.desktopsVersion;
		if (pulls) untrack(() => desktops.pull());
	});

	// The namespace of each object the capture would take; it sweeps disks too,
	// so the copy says so.
	const untrackedIn = $derived.by(() => {
		const want = new Set(scoped);
		// Before any gate: each first ask of one reads that namespace's rights.
		const here = <T extends { namespace?: string }>(all: readonly T[] | undefined) =>
			(all ?? []).filter((o) => want.has(o.namespace ?? ''));
		const made = pulls ? desktops.value : null;
		const makes = (resource: string, o: { namespace: string; sourceFile?: string }) =>
			!o.sourceFile && desktopGitGate({ resource, namespace: o.namespace }).ok;
		return [
			...here(inventory.allVMs).filter((v) => adoptable(v) && inventory.canAuthorVMs(v.namespace)),
			...here(inventory.networks).filter((n) => n.scope === 'project' && canAdoptNetwork(n)),
			...here(inventory.policies).filter(canAdoptPolicy),
			...here(made?.pools).filter((d) => makes('desktoppool', d)),
			...here(made?.desktops).filter((d) => !d.pooled && makes('desktop', d)),
		].map((o) => o.namespace ?? '');
	});
	const untracked = $derived(untrackedIn.length);
	const kinds = $derived(
		`${vmsOff() ? 'networks, policies, volumes' : 'VMs, networks, policies, disks'}${desktopsOn() ? ', desktops' : ''}`,
	);
	// One string, so the sentence never wraps in the markup: locators match it whole.
	const copy = $derived(
		`in this ${namespace ? 'namespace' : 'project'} but ${untracked === 1 ? 'is' : 'are'} not described in git, so GitOps does not manage ${untracked === 1 ? 'it' : 'them'}. Adopting captures the live manifests of everything untracked here (${kinds}) into one pull request; nothing changes until it merges.`,
	);

	const op = action({ toast: ui.toastError });
	const adopt = () => op.run(() => adoptNamespaces(new Set(untrackedIn)));
</script>

{#if healthy && untracked > 0}
	<Banner tone="accent">
		<GitPullRequest size={14} class="shrink-0" />
		<span class="min-w-0 truncate">
			<strong>{untracked} {untracked === 1 ? 'object runs' : 'objects run'}</strong>
			{copy}
		</span>
		<Button variant="link" class="ml-auto shrink-0 font-medium" onclick={adopt} disabled={op.busy}>
			{op.busy ? 'Capturing…' : 'Adopt into git'}
		</Button>
	</Banner>
{/if}
