<script lang="ts">
	import { clusterGate } from '#lib/gates.js';
	import { action } from '#lib/resource.svelte.js';
	import { adminObjects } from '#lib/state/adminobjects.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '../Button.svelte';
	import Note from '../Note.svelte';

	// The operator guard that keeps Argo CD's controllers from writing
	// desktops, read by whoever may install it: until it stands no repo
	// declares a pool or a desktop, so the form says so first, with the
	// console's Install, which applies all the install asks a cluster admin
	// for, the guard among it. Others are told what holds desktops back by
	// the place they pick.
	const allowed = $derived(clusterGate.adminObjects().ok);
	$effect(() => {
		if (allowed) adminObjects.load();
	});
	const state = $derived(allowed ? (adminObjects.value?.desktopsGuard ?? '') : '');
	const op = action({ toast: ui.toastError });
	function install() {
		return op.run(async () => {
			await adminObjects.install();
			ui.showToast('Installed what the install asked a cluster admin for.', { kind: 'success' });
		});
	}
</script>

{#if state === 'Outdated' || state === 'NotInstalled'}
	{@const again = state === 'Outdated'}
	<Note tone="warn" border class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
		<span>
			The operator guard is {again ? 'out of date' : 'not installed'}: Argo CD applies no pool or
			desktop as its project's own account until it is {again ? 'reinstalled' : 'installed'}.
		</span>
		<Button variant="outline" size="sm" disabled={op.busy} onclick={install}>
			{op.busy ? 'Installing...' : again ? 'Reinstall the guard' : 'Install the guard'}
		</Button>
	</Note>
{/if}
