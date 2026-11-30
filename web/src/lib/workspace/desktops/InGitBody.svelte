<script lang="ts">
	import type { DesktopInGit } from '#lib/api.js';
	import { inGitNoun } from '#lib/desktops.js';
	import Note from '#lib/components/Note.svelte';
	import DesktopGit from './DesktopGit.svelte';
	import DesktopHistory from './DesktopHistory.svelte';
	import InGitNext from './InGitNext.svelte';

	// The page of a pool or a desktop git declares and the cluster does not
	// run: what it waits on and its next step, its file and Argo CD's word on
	// it, and its history.
	let { row, project }: { row: DesktopInGit; project: string } = $props();

	const ref = $derived({
		resource: row.resource === 'vdipools' ? 'desktoppool' : 'desktop',
		namespace: row.namespace,
		name: row.name,
	});
</script>

<Note tone="warn" border class="flex flex-col gap-1.5 px-4 py-3 text-[13px]">
	<span>Git declares this {inGitNoun(row)}, and the cluster does not run it.</span>
	<InGitNext {row} {project} />
</Note>

<div class="grid grid-cols-[repeat(auto-fit,minmax(min(360px,100%),1fr))] items-start gap-4">
	<DesktopGit {ref} git={row} who="A project admin" />
</div>
<DesktopHistory {ref} {project} />
