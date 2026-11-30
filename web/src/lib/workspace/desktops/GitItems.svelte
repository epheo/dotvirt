<script lang="ts">
	import { desktopGitGate, objectGate } from '#lib/gates.js';
	import { openDelete, openEdit, type ObjectRef } from '#lib/objects.js';
	import MenuItem from '#lib/components/MenuItem.svelte';

	// The Git card's Edit and Delete... as an Actions menu's last items: the
	// same form, the same typed-name confirm, the same gates, a refusal said.
	// Each acts before it closes the menu: its props may read the menu's state.
	let { ref, sourceFile, close }: { ref: ObjectRef; sourceFile: string; close: () => void } =
		$props();

	const edit = $derived(desktopGitGate(ref, 'update'));
	const del = $derived(objectGate(ref, 'delete'));
</script>

<MenuItem
	disabled={!edit.ok}
	title={edit.why || undefined}
	onclick={() => {
		openEdit(ref);
		close();
	}}
>
	Edit
</MenuItem>
<div class="my-1 border-t border-line-soft"></div>
<MenuItem
	danger
	disabled={!del.ok}
	title={del.why || undefined}
	onclick={() => {
		openDelete(ref, sourceFile);
		close();
	}}
>
	Delete...
</MenuItem>
