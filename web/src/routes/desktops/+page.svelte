<script lang="ts">
	import { page } from '$app/state';
	import ClassPage from '#lib/workspace/desktops/ClassPage.svelte';
	import DesktopsRoot from '#lib/workspace/desktops/DesktopsRoot.svelte';

	// A class is cluster-wide, so its page rides the root's query: no path
	// segment under /desktops is free of a project's name.
	const cls = $derived(page.url.searchParams.get('class'));
</script>

{#if cls}
	<ClassPage name={cls} />
{:else}
	<DesktopsRoot />
{/if}
