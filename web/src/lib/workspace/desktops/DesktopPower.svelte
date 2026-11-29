<script lang="ts">
	import { GitBranch } from '@lucide/svelte';
	import { api } from '#lib/api.js';
	import { toastStageResult } from '#lib/actions.js';
	import { actingClaim, desktopRef, powerOf, type DesktopRow } from '#lib/desktops.js';
	import { relativeAge } from '#lib/format.js';
	import { DESKTOPS_HELD, desktopGitGate } from '#lib/gates.js';
	import { action } from '#lib/resource.svelte.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { drafts } from '#lib/state/drafts.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import { TONE_PILL } from '#lib/status.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';

	// A desktop made one by one runs as git declares it, unless its owner's
	// claim stops it on top, or, with no claim holding it, DeskuBe's own stop
	// does. Each is shown with why the desktop is off and the step that turns
	// it on: git through a pull request, here; the claim, from Actions; or its
	// owner. The power in git is staged as a VM's is, and only where the
	// caller may change the desktop in git.
	let { row, project }: { row: DesktopRow; project: string } = $props();

	const d = $derived(row.desktop);
	const ref = $derived(desktopRef(d));
	const claim = $derived(actingClaim(row));
	const claims = $derived(!!desktops.may?.lists(d.namespace, 'vdiclaims'));
	const power = $derived(powerOf(d, claim, claims));
	const edit = $derived(d.sourceFile ? desktopGitGate(ref, 'update') : null);
	// A power change staged and not proposed yet: what git will declare.
	const staged = $derived(
		drafts.drafts
			.find((x) => x.project === project)
			?.draft.items.find(
				(i) => i.resource === 'desktop' && i.namespace === d.namespace && i.name === d.name,
			)
			?.changes.find((c) => c.field === 'Power'),
	);
	const declaredOn = $derived(staged ? staged.to === 'On' : d.running);

	const turnOp = action({ toast: ui.toastError });
	function turn() {
		const target = d;
		const on = !declaredOn;
		if (!target.sourceFile || turnOp.busy) return;
		return turnOp.run(async () => {
			const view = await api.desktopRunning(target.namespace, target.name, on);
			toastStageResult(
				view,
				desktopRef(target),
				`Power ${on ? 'On' : 'Off'} staged for ${target.name}. It applies when the PR merges.`,
			);
		});
	}

	const claimLine = $derived.by(() => {
		if (claim) {
			const used = claim.lastUsed ? `, last used ${relativeAge(claim.lastUsed)}` : '';
			return `${claim.running ? 'Running' : 'Stopped'}, claim ${claim.name}${used}`;
		}
		if (!claims) return 'Not shown to you';
		return d.owner ? 'None' : 'None: no one owns it';
	});

	// Off in git with the claim stopped too, both must turn it on.
	const gitStep = $derived.by(() => {
		if (staged?.to === 'On') return 'Propose the change staged: it starts once the PR merges.';
		if (edit?.ok) return 'Turn it on in git: it starts once the PR merges.';
		if (!d.sourceFile) return 'Adopt it into git to turn it on there.';
		if (edit?.why === CHECKING) return CHECKING;
		if (edit?.why === DESKTOPS_HELD) return DESKTOPS_HELD;
		return 'A project admin turns it on in git.';
	});
	const next = $derived.by(() => {
		switch (power.next) {
			case 'git':
				return claim && !claim.running
					? `${gitStep} ${claim.user}'s claim stops it too: start it from Actions.`
					: gitStep;
			case 'claim':
				return `Start it from Actions, on ${claim?.user}'s claim: it runs now.`;
			case 'owner':
				return `It starts when ${d.owner} starts it on their claim.`;
			case 'cycle':
				return 'With no owner to claim it, it starts again once git turns it off, then on.';
		}
		return '';
	});

	const ROW =
		'grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 border-t border-line-soft py-2 first:border-t-0';
</script>

<Card title="Power">
	{#snippet actions()}
		{#if edit?.ok}
			<Button
				variant="outline"
				size="sm"
				onclick={turn}
				disabled={turnOp.busy}
				title="Stages a power change into a PR; nothing happens until it merges"
			>
				{declaredOn ? 'Turn off in git' : 'Turn on in git'}
				<GitBranch size={12} class="text-accent-ink" />
			</Button>
		{/if}
	{/snippet}
	<dl class="text-[13px]">
		<div class={ROW}>
			<dt class="text-ink-muted">{d.sourceFile ? 'In git' : 'Declared'}</dt>
			<dd class="flex flex-wrap items-center gap-2">
				{d.running ? 'On' : 'Off'}
				{#if staged}
					<button
						class="rounded-full px-2 py-0.5 text-xs hover:underline {TONE_PILL.info}"
						onclick={() => (ui.modal = { kind: 'propose', project })}
					>
						{staged.to} staged, not proposed
					</button>
				{/if}
			</dd>
		</div>
		<div class={ROW}>
			<dt class="text-ink-muted">Owner's claim</dt>
			<dd>{claimLine}</dd>
		</div>
		{#if d.idleStopped && !claim}
			<div class={ROW}>
				<dt class="text-ink-muted">Stopped by DeskuBe</dt>
				<dd>{relativeAge(d.idleStopped)}</dd>
			</div>
		{/if}
	</dl>
	<p class="mt-2 text-[13px] {power.on ? 'text-ink-muted' : 'text-ink'}">
		{power.why}
		{next}
	</p>
</Card>
