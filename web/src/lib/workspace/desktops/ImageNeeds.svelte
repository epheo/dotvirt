<script lang="ts">
	import type { Desktop, DesktopClass } from '#lib/api.js';
	import { classRef, desktopRef } from '#lib/desktops.js';
	import { desktopGitGate } from '#lib/gates.js';
	import { openManifest } from '#lib/objects.js';
	import Button from '#lib/components/Button.svelte';

	// A desktop whose image needs a field nothing it is made of sets: what
	// DeskuBe says, then where that field goes, its class or, with none, its
	// own manifest, opened in the manifest editor for whoever may change it,
	// else who can.
	let {
		desktop,
		message,
		classes,
	}: { desktop: Desktop; message: string; classes: DesktopClass[] } = $props();

	const cls = $derived(desktop.class ? classes.find((c) => c.name === desktop.class) : undefined);
	const editClass = $derived(cls?.sourceFile ? desktopGitGate(classRef(cls), 'update').ok : false);
	const editOwn = $derived(
		!desktop.class && desktop.sourceFile && !desktop.pooled
			? desktopGitGate(desktopRef(desktop), 'update').ok
			: false,
	);
	const LINK = 'text-accent-ink hover:underline';
</script>

<div
	class="flex flex-col gap-1.5 rounded-lg border border-danger/30 bg-danger-soft px-4 py-3 text-[13px] text-danger-ink"
>
	<p class="font-medium">
		Its image needs what {desktop.class ? `class ${desktop.class}` : 'its manifest'} does not set.
	</p>
	<p>DeskuBe reports: {message}</p>
	<div class="flex flex-wrap items-center gap-2">
		{#if desktop.class && editClass}
			<Button
				variant="outline"
				size="sm"
				onclick={() => openManifest(classRef({ name: desktop.class! }))}
			>
				Edit class {desktop.class}
			</Button>
			<span>The change restarts every desktop of it, one in a session once the session ends.</span>
		{:else if desktop.class && cls}
			<span>
				Set it on
				<a class={LINK} href="/desktops?tab=classes&class={encodeURIComponent(desktop.class)}">
					class {desktop.class}
				</a>, from its page.
			</span>
		{:else if desktop.class}
			<span>A platform admin sets it on class {desktop.class}.</span>
		{:else if editOwn}
			<Button variant="outline" size="sm" onclick={() => openManifest(desktopRef(desktop))}>
				Edit its manifest
			</Button>
		{:else}
			<span>A project admin sets it in its manifest.</span>
		{/if}
	</div>
</div>
