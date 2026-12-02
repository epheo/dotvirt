<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import { api, type DesktopCreate, type DesktopSubject, type NamespaceQuota } from '#lib/api.js';
	import { classOffer } from '#lib/classoffer.svelte.js';
	import { allDesktops } from '#lib/desktops.js';
	import { guardReason, PICK_OWNER, stageReasons } from '#lib/desktopstage.js';
	import { clusterGate, desktopGitGate, desktopPlaceHeld, desktopsOffPlace } from '#lib/gates.js';
	import { adminObjects } from '#lib/state/adminobjects.svelte.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { quotaShort } from '#lib/quotafit.js';
	import { action, resource } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { ui, type DesktopInitial } from '#lib/state/ui.svelte.js';
	import { NAME_HINT, validName } from '#lib/validate.js';
	import Consequence from '../Consequence.svelte';
	import DesktopClassField from './DesktopClassField.svelte';
	import DesktopsGuardNotice from './DesktopsGuardNotice.svelte';
	import DesktopsOffNotice from './DesktopsOffNotice.svelte';
	import FirstClassNotice from './FirstClassNotice.svelte';
	import PeoplePicker from './PeoplePicker.svelte';
	import PlacePicker from './PlacePicker.svelte';
	import SheetBody from './SheetBody.svelte';
	import SheetFooter from './SheetFooter.svelte';
	import StagesPanel from './StagesPanel.svelte';
	import { FIELD, HELP, LABEL, stagePath, useSheet } from './sheet.svelte.js';

	// A desktop made one by one: of a class or an image, for its owner,
	// picked, on or off in git. Its owner is set once, which the form says
	// before it is sent. Read back from git (initial) it edits that desktop:
	// its name, its place and an owner git holds are shown, not changed, and
	// its image stays as git holds it.
	let {
		namespace = $bindable(),
		chooser,
		initial,
		onclose,
	}: {
		namespace: string;
		chooser?: Snippet;
		initial?: Extract<DesktopInitial, { make: 'desktop' }>;
		onclose: () => void;
	} = $props();

	const sheet = useSheet();
	// svelte-ignore state_referenced_locally
	const was = initial?.spec;
	if (was) namespace = was.namespace;
	// svelte-ignore state_referenced_locally
	const opener = inventory.projectOf(namespace);
	const places = $derived(inventory.namespaces);
	$effect(() => {
		const list = places;
		untrack(() => {
			if (!was && !list.includes(namespace)) namespace = list[0] ?? '';
		});
	});
	const project = $derived(inventory.projectOf(namespace));

	let name = $state(was?.name ?? '');
	let owners = $state<DesktopSubject[]>(was?.owner ? [{ kind: 'User', name: was.owner }] : []);
	let cls = $state(was?.class ?? '');
	let running = $state(was ? was.running : true);
	// What the namespace's quotas leave for one more desktop, running.
	const quotas = resource<NamespaceQuota[]>(
		() => namespace,
		() => api.quotas({ namespace }),
	);
	const short = $derived(
		quotaShort(
			quotas.failed ? [] : (quotas.data ?? []),
			desktops.value?.classes.find((c) => c.name === cls.trim())?.size,
			was ? 0 : 1,
		),
	);
	const offer = classOffer(
		() => namespace,
		() => was?.class ?? '',
	);

	// Made of a class alone: a class carries what its image needs to run,
	// which a bare image would leave unset. One made of an image is its
	// manifest's, edited in place.
	const request = $derived.by((): DesktopCreate => {
		const req: DesktopCreate = { namespace, name, running };
		if (owners.length) req.owner = owners[0].name;
		if (cls.trim()) req.class = cls.trim();
		return req;
	});
	// A name that runs, or that git declares and the cluster does not run yet.
	const taken = $derived(
		!was &&
			!!desktops.value &&
			[
				...allDesktops(desktops.value),
				...desktops.value.inGit.filter((r) => r.resource === 'vdiinstances'),
			].some((d) => d.namespace === namespace && d.name === name),
	);
	const gate = $derived(
		desktopGitGate({ resource: 'desktop', namespace }, was ? 'update' : 'create'),
	);
	const guard = $derived(
		guardReason(clusterGate.adminObjects().ok ? adminObjects.value?.desktopsGuard : ''),
	);
	const missing = $derived.by(() => {
		const held = was ? (gate.ok ? '' : gate.why) : desktopPlaceHeld(namespace, gate);
		const fields: string[] = [];
		if (!name) fields.push('Name the desktop');
		else if (!validName(name)) fields.push('The name needs lowercase letters, digits and -');
		else if (taken) fields.push(`${name} is taken in ${namespace}`);
		if (held === CHECKING) fields.push(held);
		// One made of an image alone runs without a class.
		if (!request.class && !was?.image) fields.push('Pick its class');
		return stageReasons({
			guard,
			place: held === CHECKING ? '' : held,
			// One made of an image alone names no class, and asks no use.
			cls: was?.image && !request.class ? '' : offer.reason,
			who: request.owner || was ? '' : PICK_OWNER,
			fields,
		});
	});

	const op = action();
	async function stage() {
		if (missing.length || op.busy) return;
		const req = request;
		const blob = initial?.baseBlob;
		const sent = was
			? () => api.updateObjectForm('desktop', req.namespace, req.name, req, blob)
			: () => api.createDesktop(req);
		if (await op.run(sent)) {
			ui.toastStaged();
			onclose();
		}
	}
	sheet.submit = stage;
</script>

<SheetBody error={op.error}>
	{#snippet form()}
		{@render chooser?.()}
		<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dd-name">Name</label>
				<input
					id="dd-name"
					class="{FIELD} font-mono font-medium"
					bind:value={name}
					placeholder="carol-dev"
					autocomplete="off"
					spellcheck="false"
					readonly={!!was}
					data-autofocus={was ? undefined : true}
				/>
				{#if was}
					<span class={HELP}>Set once: another name is a new desktop, with a fresh home.</span>
				{:else if name && (!validName(name) || taken)}
					<span class="{HELP} text-warn-ink!">{taken ? `Taken in ${namespace}.` : NAME_HINT}</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dd-where">Project and namespace</label>
				{#if was}
					<input id="dd-where" class="{FIELD} font-mono" value={namespace} readonly />
					<span class={HELP}>
						Set once: a desktop elsewhere is a new desktop, with a fresh home.
					</span>
				{:else}
					<PlacePicker
						id="dd-where"
						bind:value={namespace}
						namespaces={places}
						first={opener}
						held={desktopsOffPlace}
					/>
				{/if}
			</div>
		</div>
		<DesktopsGuardNotice />
		<DesktopsOffNotice {namespace} />

		<div class="flex min-w-0 flex-col gap-1.5">
			{#if was?.owner}
				<label class={LABEL} for="dd-owner">Owner</label>
				<input id="dd-owner" class="{FIELD} font-mono" value={was.owner} readonly />
				<span class={HELP}>
					Set once: handing it to someone else is a new desktop under another name, with a fresh
					home.
				</span>
			{:else}
				<PeoplePicker
					id="dd-owner"
					label="Owner"
					{namespace}
					kinds={['User']}
					bind:value={owners}
				/>
				<span class={HELP}>
					Set once: handing it to someone else is a new desktop under another name, with a fresh
					home. Setting it asks you for create on role bindings in {namespace || 'the namespace'}.
				</span>
			{/if}
		</div>

		<FirstClassNotice {offer} />
		<DesktopClassField id="dd-class" bind:value={cls} {offer} />
		{#if short.length}
			<p class="text-xs text-warn-ink">
				{namespace}'s quota has no room for it, running: {short.join('; ')}. DeskuBe holds back what
				is past it until there is room.
			</p>
		{/if}

		<label class="flex items-center gap-2 text-[13px] text-ink">
			<input type="checkbox" bind:checked={running} class="size-4" />
			Running
		</label>
	{/snippet}

	{#snippet aside()}
		<StagesPanel
			path={initial?.sourceFile ?? stagePath('desktop', request)}
			{project}
			edit={!!initial}
			merges={initial ? 'Changed when the pull request merges.' : undefined}
			preview={missing.length || initial ? null : { kind: 'desktop', body: request }}
			backing="VdiInstance"
		>
			{#snippet consequences()}
				<Consequence tone="info">
					{request.owner
						? `${request.owner} owns it for good, and starts, stops and pairs it.`
						: 'No owner yet: pick who owns it.'}
				</Consequence>
				<Consequence tone={running ? 'ok' : 'none'}>
					{running ? 'It starts once applied.' : 'It stays off until git turns it on.'}
				</Consequence>
			{/snippet}
		</StagesPanel>
	{/snippet}

	{#snippet footer()}
		<SheetFooter
			label={initial ? 'Stage changes' : 'Stage desktop'}
			{missing}
			busy={op.busy}
			onsubmit={stage}
			oncancel={onclose}
		/>
	{/snippet}
</SheetBody>
