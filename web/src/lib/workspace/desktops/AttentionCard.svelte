<script lang="ts">
	import { CircleCheck } from '@lucide/svelte';
	import { api, type DesktopClass, type DesktopPoolCreate } from '#lib/api.js';
	import type { Attention } from '#lib/desktopdash.js';
	import { classRef, poolRef } from '#lib/desktops.js';
	import { plural } from '#lib/format.js';
	import { desktopGitGate, desktopsGate, projectNS } from '#lib/gates.js';
	import { hrefForScope } from '#lib/nav.js';
	import { openEdit, openManifest } from '#lib/objects.js';
	import { action } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import StatusDot from '#lib/components/StatusDot.svelte';

	// What needs a person, each with its one click through a route the console
	// has: the form, the manifest, a resync, the stage that serves a namespace.
	// A click this caller may not make names who can, or opens the page that
	// says more.
	let { items, classes }: { items: Attention[]; classes: DesktopClass[] } = $props();

	const op = action({ toast: ui.toastError });
	const projectOf = (ns: string) => desktops.owners.get(ns);
	const project = (ns: string) => desktops.projects.find((p) => p.name === projectOf(ns));
	const classHref = (name: string) => `/desktops?tab=classes&class=${encodeURIComponent(name)}`;
	const LINK = 'text-[13px] font-medium text-accent-ink hover:underline whitespace-nowrap';
</script>

{#snippet open(label: string, href: string | undefined)}
	{#if href}<a class={LINK} {href}>{label}</a>{/if}
{/snippet}

<Card title="Needs attention" meta={items.length ? plural(items.length, 'item') : undefined} flush>
	{#if !items.length}
		<p class="flex items-center gap-2 px-card py-3 text-[13px] text-ink-muted">
			<CircleCheck size={14} class="text-ok" /> Nothing needs a person now.
		</p>
	{:else}
		<ul class="divide-y divide-line-soft text-[13px]">
			{#each items as it (it.key)}
				{@const a = it.act}
				<li class="flex flex-wrap items-center gap-x-3 gap-y-1.5 px-card py-3">
					<StatusDot tone={it.tone} size="md" />
					<span class="min-w-0 flex-[1_1_320px]">
						<strong class="font-medium text-ink">{it.title}</strong>
						<span class="text-ink-soft">{it.detail}</span>
					</span>
					{#if a.kind === 'seats'}
						{@const ref = poolRef(a.pool)}
						{#if a.pool.sourceFile && desktopGitGate(ref, 'update').ok}
							<Button
								size="sm"
								onclick={() =>
									openEdit(ref, false, (s) => ({
										...(s as DesktopPoolCreate),
										seats: (s as DesktopPoolCreate).seats + a.add,
									}))}
							>
								Add {plural(a.add, 'seat')}
							</Button>
						{:else}
							{@const p = projectOf(a.pool.namespace)}
							{@render open(
								`Open ${a.pool.name}`,
								p &&
									hrefForScope({
										kind: 'pool',
										project: p,
										namespace: a.pool.namespace,
										pool: a.pool.name,
									}),
							)}
						{/if}
					{:else if a.kind === 'class'}
						{@const cls = classes.find((c) => c.name === a.name)}
						{#if cls?.sourceFile && desktopGitGate(classRef(cls), 'update').ok}
							<Button size="sm" onclick={() => openManifest(classRef(cls))}>
								Edit class {a.name}
							</Button>
						{:else}
							{@render open(`See class ${a.name}`, classHref(a.name))}
						{/if}
					{:else if a.kind === 'classPage'}
						{@render open(`Open class ${a.name}`, classHref(a.name))}
					{:else if a.kind === 'resync'}
						{#if desktopGitGate(a.ref, 'update').ok}
							<Button
								size="sm"
								disabled={op.busy}
								onclick={() =>
									op.run(async () => {
										const r = await api.resyncObject(a.ref.resource, a.ref.namespace, a.ref.name);
										ui.showToast(
											`Resync of ${a.ref.name} asked of Argo CD app "${r.application}".`,
											{ kind: 'success' },
										);
									})}
							>
								Retry sync
							</Button>
						{:else}
							<span class="text-ink-muted">A project admin can retry it.</span>
						{/if}
					{:else if a.kind === 'homes'}
						<Button size="sm" variant="outline" href="#homes">Review</Button>
					{:else if a.kind === 'serve'}
						{@const p = project(a.namespace)}
						{#if p && desktopsGate.on(projectNS(p), a.namespace).ok}
							<Button
								size="sm"
								variant="outline"
								onclick={() =>
									(ui.modal = { kind: 'desktopsOn', project: p.name, namespace: a.namespace })}
							>
								Serve it
							</Button>
						{:else}
							<span class="text-ink-muted">A platform admin can serve it.</span>
						{/if}
					{:else if a.kind === 'pool'}
						{@const p = projectOf(a.pool.namespace)}
						{@render open(
							`Open ${a.pool.name}`,
							p &&
								hrefForScope({
									kind: 'pool',
									project: p,
									namespace: a.pool.namespace,
									pool: a.pool.name,
								}),
						)}
					{:else if a.kind === 'desktop'}
						{@const p = projectOf(a.desktop.namespace)}
						{@render open(
							`Open ${a.desktop.name}`,
							p &&
								hrefForScope({
									kind: 'desktop',
									project: p,
									namespace: a.desktop.namespace,
									desktop: a.desktop.name,
								}),
						)}
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</Card>
