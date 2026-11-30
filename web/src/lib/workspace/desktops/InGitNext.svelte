<script lang="ts">
	import { api, type DesktopInGit } from '#lib/api.js';
	import { inGitNoun, inGitStep } from '#lib/desktops.js';
	import { DESKTOPS_OFF_FIX, desktopGitGate, desktopsGate, projectNS } from '#lib/gates.js';
	import { hrefForScope } from '#lib/nav.js';
	import { action } from '#lib/resource.svelte.js';
	import { caps } from '#lib/state/caps.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import ErrorNote from '#lib/components/ErrorNote.svelte';

	// What a pool or a desktop git declares and the cluster does not run waits
	// on, and its next step for this caller: desktops turned on, where the
	// caller is told they are off; a resync of the revision Argo CD gave up
	// on; or Argo CD's own refusal. compact is one line, for a table row.
	let {
		row,
		project,
		compact = false,
	}: { row: DesktopInGit; project: string; compact?: boolean } = $props();

	const ref = $derived({
		resource: row.resource === 'vdipools' ? 'desktoppool' : 'desktop',
		namespace: row.namespace,
		name: row.name,
	});
	const step = $derived(inGitStep(row, !!caps.ns(row.namespace)?.desktopsOff));
	const noun = $derived(inGitNoun(row));
	const p = $derived(desktops.projects.find((x) => x.name === project));
	const turnOn = $derived(!!p && desktopsGate.on(projectNS(p), row.namespace).ok);
	const configure = $derived(
		`${hrefForScope({ kind: 'project', project }, 'compute')}?tab=configure`,
	);
	const resync = $derived(desktopGitGate(ref, 'update'));
	const op = action({ toast: ui.toastError });

	function run() {
		return op.run(async () => {
			const r = await api.resyncObject(ref.resource, row.namespace, row.name);
			ui.showToast(`Resync of ${row.name} asked of Argo CD app "${r.application}".`, {
				kind: 'success',
			});
		});
	}
	const LINK = 'text-accent-ink hover:underline';
</script>

{#if step.step === 'off' && compact}
	<span>
		Desktops are not on here.
		{#if turnOn}<a class={LINK} href={configure}>Turn them on</a>{/if}
	</span>
{:else if step.step === 'off'}
	<span>
		Desktops are not on in {row.namespace}:
		{#if turnOn}
			turn them on from <a class={LINK} href={configure}>the project's Configure tab</a>.
		{:else}
			{DESKTOPS_OFF_FIX}
		{/if}
	</span>
{:else if step.step === 'resync'}
	<span class="inline-flex flex-wrap items-center gap-x-2 gap-y-1">
		<span>
			{compact
				? 'Argo CD gave up on it.'
				: `Argo CD tried the revision declaring this ${noun}, failed, and does not try it again by itself: a resync applies it now.`}
		</span>
		{#if resync.ok}
			<Button variant="outline" size="sm" disabled={op.busy} onclick={run}>Resync</Button>
		{:else if !compact}
			<span>{resync.why} A project admin can resync it.</span>
		{/if}
	</span>
{:else if step.step === 'failed'}
	{#if compact}
		<span>Argo CD could not apply it.</span>
	{:else}
		<div class="flex flex-col gap-1.5">
			<span>Argo CD could not apply this {noun}, and tries again on its own:</span>
			<ErrorNote error={step.error} class="max-h-48 overflow-auto" />
		</div>
	{/if}
{:else}
	<span>Argo CD has not applied it yet.</span>
{/if}
