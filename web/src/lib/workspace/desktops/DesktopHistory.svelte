<script lang="ts">
	import { api } from '#lib/api.js';
	import { desktopGitGate } from '#lib/gates.js';
	import type { ObjectRef } from '#lib/objects.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import FileHistory from '#lib/components/FileHistory.svelte';

	// A pool's, a desktop's or a class's file history, each version
	// restorable where the caller may change it. project is the repo's,
	// 'platform' for a class.
	let { ref, project }: { ref: ObjectRef; project: string } = $props();
</script>

<FileHistory
	{project}
	object={ref}
	version={String(inventory.desktopsVersion)}
	load={() => api.objectHistory(ref.resource, ref.namespace, ref.name)}
	restore={desktopGitGate(ref, 'update').ok
		? (hash) => api.restoreObjectVersion(ref.resource, ref.namespace, ref.name, hash)
		: undefined}
/>
