<script lang="ts">
	import { ChevronDown, ExternalLink } from '@lucide/svelte';
	import { api, type Desktop, type DesktopClaim } from '#lib/api.js';
	import { toastStageResult } from '#lib/actions.js';
	import {
		actingClaim,
		desktopRef,
		idleStopLine,
		openLabel,
		person,
		restartHeld,
		type DesktopRow,
	} from '#lib/desktops.js';
	import { desktopGate, desktopGitGate } from '#lib/gates.js';
	import { action } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { drafts } from '#lib/state/drafts.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { session } from '#lib/state/session.svelte.js';
	import { ui } from '#lib/state/ui.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import ConfirmDelete from '#lib/components/ConfirmDelete.svelte';
	import Consequence from '#lib/components/Consequence.svelte';
	import ContextMenu, { under } from '#lib/components/ContextMenu.svelte';
	import ErrorNote from '#lib/components/ErrorNote.svelte';
	import MenuItem from '#lib/components/MenuItem.svelte';
	import Modal from '#lib/components/Modal.svelte';
	import GitItems from './GitItems.svelte';

	// The acts on one desktop, run now under the caller's account: a restart of
	// any desktop, and a start or stop on the claim holding it, of its pool or
	// on a desktop made one by one its owner's. A pool's desktop is also
	// released; one made one by one never is: deleting its owner's claim frees
	// no seat, keeps its home, and DeskuBe keeps the claim's last stop on it.
	// One made one by one that no claim of its owner holds, before its first
	// use, is started and stopped in git instead, through a pull request; one
	// DeskuBe stopped while idle says that only its owner's claim starts it.
	// Open, on each door serving it, comes first; Edit and Delete..., as its
	// Git card offers them, last.
	// The menu, and the dialog it opens, act on the desktop and the claim shown
	// when the menu opened, each named by its UID, and the desktop by the
	// person it was for: one deleted since, another made under its name, or a
	// warm desktop a claim took meanwhile, is never acted on. The rights are
	// asked when the menu first opens, and what an act changes arrives on the
	// live stream once DeskuBe writes it.
	let { row }: { row: DesktopRow } = $props();

	type Target = {
		namespace: string;
		name: string;
		desktop: Desktop;
		pool: string;
		claim?: DesktopClaim;
		who: string;
		own: boolean;
	};
	let target = $state.raw<Target | null>(null);
	let menu = $state<{ x: number; y: number; height: number } | null>(null);
	let confirming = $state<'release' | 'restart' | null>(null);
	const run = action({ toast: ui.toastError });
	const confirm = action();

	// A pool's desktop is given back, never edited or deleted in git.
	const fileOf = (d: Desktop) => (d.pool || d.pooled ? '' : (d.sourceFile ?? ''));
	function open(e: MouseEvent) {
		const d = row.desktop;
		const claim = actingClaim(row);
		const git = !claim && !d.pool && !d.pooled && !!d.sourceFile;
		const links = d.links?.length ?? 0;
		const idle = git && !!d.idleStopped ? 32 : 0;
		const edits = fileOf(d) ? 74 : 0;
		const height =
			(d.pool ? 110 : d.pooled ? 36 : git ? 84 : 64) + idle + edits + (links ? links * 28 + 9 : 0);
		target = {
			namespace: d.namespace,
			name: d.name,
			desktop: d,
			pool: d.pool ?? '',
			claim,
			who: person(row),
			own: !!claim && claim.user === session.user?.username,
		};
		menu = under(e.currentTarget as HTMLElement, height);
	}

	// What holds an act back before the caller's rights: a watch it reads
	// lost, or no claim to read. A restart reads no claim.
	const stale = $derived(new Set(desktops.value?.stale));
	const lost = (what: string) =>
		`The console lost its watch on the ${what}: acts wait until it is back.`;
	const claimHeld = $derived.by(() => {
		if (!target) return '';
		if (stale.has('vdiinstances')) return lost('desktops');
		if (stale.has('vdiclaims')) return lost('claims');
		if (target.claim) return '';
		if (!desktops.may?.lists(target.namespace, 'vdiclaims'))
			return 'Claims here are not shown to you.';
		if (target.pool) return 'No one holds this desktop: its pool keeps it warm.';
		const owner = target.desktop.owner;
		return owner
			? `No claim of ${owner}'s holds this desktop: their claim starts and stops it.`
			: 'No one owns this desktop: no claim starts or stops it.';
	});
	const power = $derived(target && (claimHeld || desktopGate.power(target).why));
	const release = $derived(target && (claimHeld || desktopGate.release(target).why));
	const restart = $derived.by(() => {
		if (!target) return '';
		if (stale.has('vdiinstances')) return lost('desktops');
		return restartHeld(target.desktop) || desktopGate.restart(target).why;
	});
	// No claim of its owner holds it: git turns it on or off, as its Power
	// card does, a change staged and not proposed reading as git will.
	const inGit = $derived(
		!!target &&
			!target.claim &&
			!target.pool &&
			!target.desktop.pooled &&
			!!target.desktop.sourceFile,
	);
	const gitPower = $derived.by(() => {
		if (!target || !inGit) return '';
		if (stale.has('vdiinstances')) return lost('desktops');
		return desktopGitGate(desktopRef(target.desktop), 'update').why;
	});
	const stagedPower = $derived.by(() => {
		const t = target;
		if (!t || !inGit) return undefined;
		return drafts.drafts
			.find((x) => x.project === inventory.projectOf(t.namespace))
			?.draft.items.find(
				(i) => i.resource === 'desktop' && i.namespace === t.namespace && i.name === t.name,
			)
			?.changes.find((c) => c.field === 'Power');
	});
	const declaredOn = $derived(
		stagedPower ? stagedPower.to === 'On' : target?.desktop.running !== false,
	);
	// Without a claim, the item reads as the desktop stands.
	const stopping = $derived(
		target?.claim
			? target.claim.running !== false
			: target?.desktop.running !== false && !target?.desktop.idleStopped,
	);

	function pick(fn: () => void) {
		menu = null;
		fn();
	}

	async function setPower(t: Target, start: boolean) {
		if (!t.claim) return;
		const { name: claim, uid } = t.claim;
		const done = await run.run(() =>
			api.desktopAct(start ? 'start' : 'stop', t.namespace, t.name, claim, uid),
		);
		if (done)
			ui.showToast(`${start ? 'Start' : 'Stop'} requested for ${t.name}.`, { kind: 'success' });
	}

	async function turnInGit(t: Target, on: boolean) {
		const ref = desktopRef(t.desktop);
		await run.run(async () => {
			const view = await api.desktopRunning(t.namespace, t.name, on);
			toastStageResult(
				view,
				ref,
				`Power ${on ? 'On' : 'Off'} staged for ${t.name}. It applies when the PR merges.`,
			);
		});
	}

	async function released(t: Target) {
		if (!t.claim) return;
		const { name: claim, uid } = t.claim;
		const done = await confirm.run(() =>
			api.desktopAct('release', t.namespace, t.name, claim, uid),
		);
		if (!done) return;
		confirming = null;
		ui.showToast(`${t.name} given back: ${t.who}'s desktop and home are being deleted.`, {
			kind: 'success',
		});
	}

	async function restarted(t: Target) {
		const { uid, owner = '' } = t.desktop;
		const done = await confirm.run(() => api.desktopRestart(t.namespace, t.name, uid, owner));
		if (!done) return;
		confirming = null;
		ui.showToast(`Restart requested for ${t.name}.`, { kind: 'success' });
	}

	function close() {
		confirming = null;
		confirm.clear();
	}
</script>

<button
	onclick={open}
	disabled={run.busy}
	aria-label="Actions for {row.desktop.name}"
	aria-expanded={!!menu}
	class="flex items-center gap-1 rounded px-2 py-1 text-xs font-medium text-ink-soft hover:bg-inset disabled:opacity-50"
>
	Actions <ChevronDown size={12} />
</button>

{#if menu && target}
	{@const t = target}
	{@const file = fileOf(t.desktop)}
	<ContextMenu x={menu.x} y={menu.y} height={menu.height} onclose={() => (menu = null)}>
		<div
			role="group"
			aria-label="Actions for {t.name}"
			class="w-48 rounded border border-line bg-panel py-1 text-xs shadow-lg"
		>
			{#each t.desktop.links ?? [] as url (url)}
				<a
					href={url}
					target="_blank"
					rel="noopener noreferrer"
					onclick={() => (menu = null)}
					class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-ink-soft hover:bg-inset"
				>
					{openLabel(url, t.desktop.links ?? [])}
					<ExternalLink size={12} />
				</a>
			{/each}
			{#if t.desktop.links?.length}<div class="my-1 border-t border-line-soft"></div>{/if}
			{#if inGit}
				{@const on = !declaredOn}
				<MenuItem
					disabled={!!gitPower}
					title={gitPower || undefined}
					onclick={() => pick(() => turnInGit(t, on))}
				>
					{on ? 'Start in git' : 'Stop in git'}
				</MenuItem>
				<p class="px-3 pb-1 text-[11px] leading-4 text-ink-faint">
					Applies when its pull request merges.
				</p>
				{#if t.desktop.idleStopped}
					<p class="px-3 pb-1 text-[11px] leading-4 text-ink-muted">
						{idleStopLine(t.desktop.owner)}
					</p>
				{/if}
			{:else if t.pool || !t.desktop.pooled}
				<MenuItem
					disabled={!!power}
					title={power || undefined}
					onclick={() => pick(() => setPower(t, !stopping))}
				>
					{stopping ? 'Stop' : 'Start'}
				</MenuItem>
			{/if}
			<MenuItem
				disabled={!!restart}
				title={restart || undefined}
				onclick={() => pick(() => (confirming = 'restart'))}
			>
				Restart...
			</MenuItem>
			{#if file}
				<div class="my-1 border-t border-line-soft"></div>
				<GitItems ref={desktopRef(t.desktop)} sourceFile={file} close={() => (menu = null)} />
			{/if}
			{#if t.pool}
				<div class="my-1 border-t border-line-soft"></div>
				<MenuItem
					danger
					disabled={!!release}
					title={release || undefined}
					onclick={() => pick(() => (confirming = 'release'))}
				>
					Give back...
				</MenuItem>
			{/if}
		</div>
	</ContextMenu>
{/if}

{#if confirming === 'release' && target?.claim}
	{@const t = target}
	<ConfirmDelete
		title="Give back {t.name}"
		confirmWord={t.name}
		verb="Give back"
		busy={confirm.busy}
		error={confirm.error}
		onconfirm={() => released(t)}
		onclose={close}
	>
		<div class="flex flex-col gap-3">
			<p>
				Deletes {t.who}'s claim <span class="font-mono">{t.claim?.name}</span> on pool {t.pool}.
			</p>
			<div class="flex flex-col gap-1.5">
				<Consequence tone="danger">
					{t.name} and its home, {t.who}'s files, are deleted for good.
				</Consequence>
				<Consequence tone="warn">{t.who}'s session, if one is open, ends.</Consequence>
				<Consequence>Runs now, under your account. It is not a pull request.</Consequence>
			</div>
		</div>
	</ConfirmDelete>
{:else if confirming === 'restart' && target}
	{@const t = target}
	<Modal title="Restart {t.name}?" onclose={close}>
		<div class="flex flex-col gap-1.5 px-5 py-4">
			<Consequence tone="warn">
				{t.who ? `${t.who}'s session` : 'Its session'}, if one is open, ends.
			</Consequence>
			<Consequence tone="info">A new pod starts. The home, and the files in it, stay.</Consequence>
			<Consequence>Runs now, under your account. It is not a pull request.</Consequence>
			<ErrorNote error={confirm.error} />
		</div>
		{#snippet footer()}
			<Button variant="secondary" class="ml-auto" onclick={close}>Cancel</Button>
			<Button onclick={() => restarted(t)} disabled={confirm.busy}>
				{confirm.busy ? 'Restarting...' : 'Restart'}
			</Button>
		{/snippet}
	</Modal>
{/if}
