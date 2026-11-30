<script lang="ts">
	import { ChevronDown } from '@lucide/svelte';
	import type { ObjectRef } from '#lib/objects.js';
	import ContextMenu, { under } from '#lib/components/ContextMenu.svelte';
	import GitItems from './GitItems.svelte';

	// A pool's or a class's Actions, where a desktop's are: what its Git card
	// offers. Git declaring none of it, there is nothing to offer.
	let { ref, sourceFile }: { ref: ObjectRef; sourceFile?: string } = $props();

	let menu = $state<{ x: number; y: number; height: number } | null>(null);
	// Two items, the rule between them, and the panel's padding.
	const HEIGHT = 73;
</script>

{#if sourceFile}
	<button
		onclick={(e) => (menu = under(e.currentTarget, HEIGHT))}
		aria-label="Actions for {ref.name}"
		aria-expanded={!!menu}
		class="flex items-center gap-1 rounded px-2 py-1 text-xs font-medium text-ink-soft hover:bg-inset"
	>
		Actions <ChevronDown size={12} />
	</button>
{/if}

{#if menu && sourceFile}
	<ContextMenu x={menu.x} y={menu.y} height={menu.height} onclose={() => (menu = null)}>
		<div
			role="group"
			aria-label="Actions for {ref.name}"
			class="w-48 rounded border border-line bg-panel py-1 text-xs shadow-lg"
		>
			<GitItems {ref} {sourceFile} close={() => (menu = null)} />
		</div>
	</ContextMenu>
{/if}
