<script lang="ts">
	import { api } from '#lib/api.js';
	import type { ClassOffer } from '#lib/classoffer.svelte.js';
	import { clusterObjectGate } from '#lib/gates.js';
	import {
		FirstDesktopClassCPU,
		FirstDesktopClassIdle,
		FirstDesktopClassImage,
		FirstDesktopClassMemory,
		FirstDesktopClassMemoryLimit,
		FirstDesktopClassName,
		FirstDesktopClassNestedSandboxes,
	} from '#lib/model.gen.js';
	import { action } from '#lib/resource.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '../Button.svelte';
	import Note from '../Note.svelte';

	// No class the caller reads, nor one on its way: a class author adds
	// DeskuBe's own in one click, staged in the platform draft through the
	// class create route; the others are told who can.
	let { offer }: { offer: ClassOffer } = $props();

	const author = $derived(clusterObjectGate('desktopclass', 'create').ok);
	const op = action({ toast: ui.toastError });
	function add() {
		return op.run(async () => {
			await api.createDesktopClass({
				name: FirstDesktopClassName,
				image: FirstDesktopClassImage,
				idleTimeout: FirstDesktopClassIdle,
				nestedSandboxes: FirstDesktopClassNestedSandboxes,
				resources: {
					requests: { cpu: FirstDesktopClassCPU, memory: FirstDesktopClassMemory },
					limits: { memory: FirstDesktopClassMemoryLimit },
				},
			});
			ui.toastStaged(`Class ${FirstDesktopClassName} staged in the platform draft.`);
		});
	}
</script>

{#if offer.none}
	<Note tone="warn" border class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
		{#if author}
			<span>No desktop class yet.</span>
			<Button variant="outline" size="sm" disabled={op.busy} onclick={add}>
				Add {FirstDesktopClassName}
			</Button>
			<span class="basis-full text-xs">
				DeskuBe's own: <span class="font-mono break-all">{FirstDesktopClassImage}</span>, each
				desktop asking {FirstDesktopClassCPU} CPU and {FirstDesktopClassMemory} of memory, at most
				{FirstDesktopClassMemoryLimit}, with the nested sandboxes its Chromium needs, stopping after
				{FirstDesktopClassIdle} idle, staged in the platform draft.
			</span>
		{:else}
			<span>No desktop class yet: a platform admin adds one from Desktops, Classes.</span>
		{/if}
	</Note>
{/if}
