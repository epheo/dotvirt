<script lang="ts">
	import type { Scope } from '#lib/lenses.js';
	import { ACCESS_UNKNOWN } from '#lib/authoring.js';
	import { IN_GIT, joinClaims, poolState, unlistedLines } from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { DESKTOPS_HELD, desktopCreateGate, desktopsGate, projectNS } from '#lib/gates.js';
	import { hrefForScope, trailForScope } from '#lib/nav.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import QuotaBand from '#lib/components/QuotaBand.svelte';
	import DesktopsGuardNotice from '#lib/components/create/DesktopsGuardNotice.svelte';
	import DesktopTable from './DesktopTable.svelte';
	import DesktopsFrame from './DesktopsFrame.svelte';
	import InGitTable from './InGitTable.svelte';
	import MissingClasses from './MissingClasses.svelte';
	import PoolTable from './PoolTable.svelte';
	import UnlistedNote from './UnlistedNote.svelte';

	// A project's or a namespace's desktops: its pools, and the desktops made
	// one by one there. A pool's desktops are on its page.
	let { scope }: { scope: Extract<Scope, { kind: 'project' | 'namespace' }> } = $props();

	const one = $derived(scope.kind === 'namespace' ? scope.namespace : '');
	const project = $derived(desktops.projects.find((p) => p.name === scope.project));
	const known = $derived(
		!!project && (!one || project.namespaces.some((n) => n.namespace === one)),
	);
	// The namespaces in scope the answer covers: a project without a repo has none.
	const namespaces = $derived(
		new Set(
			(one ? [one] : (project?.namespaces.map((n) => n.namespace) ?? [])).filter((ns) =>
				desktops.covered.has(ns),
			),
		),
	);

	const data = $derived(desktops.value?.synced ? desktops.value : null);
	const may = $derived(data ? desktops.may : null);
	const pools = $derived(data?.pools.filter((p) => namespaces.has(p.namespace)) ?? []);
	const loose = $derived(data?.desktops.filter((d) => namespaces.has(d.namespace)) ?? []);
	const inGit = $derived(data?.inGit.filter((r) => namespaces.has(r.namespace)) ?? []);
	const byOne = $derived(loose.filter((d) => !d.pool));
	// The desktops of pools the caller is not shown: still desktops it may see.
	const orphans = $derived(loose.filter((d) => d.pool));
	const total = $derived(pools.reduce((n, p) => n + p.desktops.length, 0) + loose.length);
	const stuck = $derived(pools.filter((p) => poolState(p).missingClass).length);
	const lists = (r: string) => may?.anywhere(r, namespaces) ?? false;

	const title = $derived(one || desktops.title(scope.project));
	// A kind counts only where the caller may list it somewhere in scope: a 0
	// would read as none.
	const context = $derived.by(() => {
		if (!data) return '';
		const size = [
			lists('vdipools') ? plural(pools.length, 'pool') : '',
			lists('vdiinstances') ? plural(total, 'desktop') : '',
		]
			.filter(Boolean)
			.join(', ');
		return one ? [size, `in ${desktops.title(scope.project)}`].filter(Boolean).join(' ') : size;
	});
	const lines = $derived(data ? unlistedLines(data.unlisted, namespaces, !!one) : []);

	// A new pool or desktop lands in the first namespace in scope that takes
	// one. Where none does, the page says why and who can, once known.
	const newPool = $derived(desktopCreateGate('desktoppool', namespaces));
	const newDesktop = $derived(desktopCreateGate('desktop', namespaces));
	// Desktops are off in every namespace in scope: where the caller may turn
	// them on itself, that is one click away.
	const allOff = $derived(newPool.off.length > 0 && newPool.off.length === namespaces.size);
	const newWhy = $derived.by(() => {
		if (newPool.ok || newDesktop.ok) return '';
		const whys = [newPool.why, newDesktop.why];
		if (whys.includes(DESKTOPS_HELD)) return `${DESKTOPS_HELD} Then add pools and desktops here.`;
		if (whys.includes(ACCESS_UNKNOWN)) return ACCESS_UNKNOWN;
		if (allOff) return `${newPool.why} Then add pools and desktops here.`;
		return newPool.why && newPool.why !== CHECKING
			? `You may not create desktop pools or desktops in ${title}. A project admin can add them.`
			: '';
	});
	const turnOn = $derived(
		allOff && !!project && newPool.off.some((ns) => desktopsGate.on(projectNS(project), ns).ok),
	);
	const create = (make: 'pool' | 'desktop', namespace: string) =>
		(ui.modal = { kind: 'newDesktop', make, namespace });
</script>

{#snippet acts()}
	{#if newPool.ok}
		<Button variant="outline" size="sm" onclick={() => create('pool', newPool.namespace)}>
			New pool
		</Button>
	{/if}
	{#if newDesktop.ok}
		<Button variant="outline" size="sm" onclick={() => create('desktop', newDesktop.namespace)}>
			New desktop
		</Button>
	{/if}
{/snippet}

<DesktopsFrame
	trail={trailForScope(scope, 'Desktops', (p) => desktops.title(p), 'desktops')}
	{title}
	status={stuck ? { tone: 'danger', text: `${plural(stuck, 'pool')} without a class` } : undefined}
	{context}
	actions={newPool.ok || newDesktop.ok ? acts : undefined}
>
	{#snippet children(d)}
		{#if !known}
			<p class="text-[13px] text-ink-muted">
				{one
					? `No namespace ${one} in ${desktops.title(scope.project)} is shown to you.`
					: `No project ${scope.project} is shown to you.`}
				<a class="text-accent-ink hover:underline" href="/desktops">See all desktops</a>
			</p>
		{:else if namespaces.size === 0}
			<p class="text-[13px] text-ink-muted">
				Desktops are read in projects with a repo, and {desktops.title(scope.project)} has none.
				<a
					class="text-accent-ink hover:underline"
					href={hrefForScope({ kind: 'project', project: scope.project })}
				>
					Its project page says how to give it one
				</a>
			</p>
		{:else}
			{#if newWhy}
				<p class="text-[13px] text-ink-muted">
					{newWhy}
					{#if turnOn}
						<a
							class="text-accent-ink hover:underline"
							href="{hrefForScope({ kind: 'project', project: scope.project })}?tab=configure"
						>
							Turn them on
						</a>
					{/if}
				</p>
				{#if newWhy.startsWith(DESKTOPS_HELD)}<DesktopsGuardNotice />{/if}
			{/if}
			<UnlistedNote {lines} />
			<MissingClasses {pools} />
			{#if pools.length === 0 && loose.length === 0 && inGit.length === 0 && lines.length === 0}
				<div class="rounded-lg border border-line bg-panel px-card py-6 text-center text-[13px]">
					<p class="text-ink-muted">No desktop here yet.</p>
					<p class="text-ink-faint">
						A pool or a desktop declared in the project's repo shows here.
					</p>
				</div>
			{/if}
			{#if inGit.length}
				<Card title={IN_GIT} meta={plural(inGit.length, 'object')} flush>
					<InGitTable rows={inGit} namespace={!one} />
				</Card>
			{/if}
			{#if pools.length}
				<Card title="Pools" meta={plural(pools.length, 'pool')} flush>
					<PoolTable {pools} namespace={!one} />
				</Card>
			{/if}
			{#if byOne.length}
				<Card title="Desktops made one by one" meta={plural(byOne.length, 'desktop')} flush>
					<DesktopTable
						rows={joinClaims(byOne, d.claims)}
						data={d}
						namespace={!one}
						label="Desktops made one by one"
					/>
				</Card>
			{/if}
			{#if one}
				<QuotaBand scope={{ namespace: one }} card />
			{/if}
			{#if orphans.length}
				<Card
					title="Desktops of pools not shown to you"
					meta={plural(orphans.length, 'desktop')}
					flush
				>
					<DesktopTable
						rows={joinClaims(orphans, d.claims)}
						data={d}
						namespace={!one}
						pool
						label="Desktops of pools not shown to you"
					/>
				</Card>
			{/if}
		{/if}
	{/snippet}
</DesktopsFrame>
