<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import {
		api,
		type DesktopAssignment,
		type DesktopPoolCreate,
		type DesktopSubject,
		type NamespaceQuota,
	} from '#lib/api.js';
	import { classOffer } from '#lib/classoffer.svelte.js';
	import { POOL_NAME_HINT, poolRefusals } from '#lib/desktopspec.js';
	import { guardReason, PICK_CLAIMERS, stageReasons } from '#lib/desktopstage.js';
	import { plural } from '#lib/format.js';
	import { clusterGate, desktopGitGate, desktopPlaceHeld, desktopsOffPlace } from '#lib/gates.js';
	import { adminObjects } from '#lib/state/adminobjects.svelte.js';
	import { CHECKING } from '#lib/state/caps.svelte.js';
	import { quotaShort } from '#lib/quotafit.js';
	import { action, resource } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { inventory } from '#lib/state/inventory.svelte.js';
	import { ui, type DesktopInitial } from '#lib/state/ui.svelte.js';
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

	// A new pool: its class and seats, how many it keeps warm, how long a
	// person keeps a desktop, and who may claim one, picked. What DeskuBe
	// would refuse is said by the field before anything is sent. Read back
	// from git (initial) it edits that pool: its name and place are set once,
	// and it may be closed.
	let {
		namespace = $bindable(),
		chooser,
		initial,
		onclose,
	}: {
		namespace: string;
		chooser?: Snippet;
		initial?: Extract<DesktopInitial, { make: 'pool' }>;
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
	let cls = $state(was?.class ?? '');
	let seats = $state<number | null>(was ? was.seats : 1);
	let warm = $state<number | null>(was?.warm ?? 0);
	let assignment = $state<DesktopAssignment>(
		(was?.assignment as DesktopAssignment | undefined) || 'Personal',
	);
	let releaseAfter = $state(was?.releaseAfter ?? '');
	let idleTimeout = $state(was?.idleTimeout ?? '');
	let claimers = $state<DesktopSubject[]>(was?.subjects ?? []);
	let closed = $state(!!was?.closed);
	// What the namespace's quotas leave for the seats it adds, all running.
	const quotas = resource<NamespaceQuota[]>(
		() => namespace,
		() => api.quotas({ namespace }),
	);
	const short = $derived(
		quotaShort(
			quotas.failed ? [] : (quotas.data ?? []),
			desktops.value?.classes.find((c) => c.name === cls.trim())?.size,
			(seats ?? 0) - (was?.seats ?? 0),
		),
	);
	const offer = classOffer(
		() => namespace,
		() => was?.class ?? '',
	);

	const request = $derived.by((): DesktopPoolCreate => {
		const req: DesktopPoolCreate = {
			namespace,
			name,
			class: cls.trim(),
			seats: seats ?? 0,
			assignment,
		};
		if (warm) req.warm = warm;
		if (releaseAfter.trim()) req.releaseAfter = releaseAfter.trim();
		if (idleTimeout.trim()) req.idleTimeout = idleTimeout.trim();
		if (claimers.length) req.subjects = claimers.map((s) => ({ kind: s.kind, name: s.name }));
		if (closed) req.closed = true;
		return req;
	});
	const refusals = $derived(poolRefusals(request));
	const refused = (path: string) => refusals.find((r) => r.path === path)?.why ?? '';
	// A name that runs, or that git declares and the cluster does not run yet.
	const taken = $derived(
		!was &&
			!!desktops.value &&
			[
				...desktops.value.pools,
				...desktops.value.inGit.filter((r) => r.resource === 'vdipools'),
			].some((p) => p.namespace === namespace && p.name === name),
	);
	const gate = $derived(
		desktopGitGate({ resource: 'desktoppool', namespace }, was ? 'update' : 'create'),
	);
	const guard = $derived(
		guardReason(clusterGate.adminObjects().ok ? adminObjects.value?.desktopsGuard : ''),
	);
	const subjects = $derived(request.subjects?.length ?? 0);
	const missing = $derived.by(() => {
		const held = was ? (gate.ok ? '' : gate.why) : desktopPlaceHeld(namespace, gate);
		const fields: string[] = [];
		if (!name) fields.push('Name the pool');
		else if (taken) fields.push(`${name} is taken in ${namespace}`);
		if (held === CHECKING) fields.push(held);
		fields.push(...refusals.filter((r) => name || r.path !== 'metadata.name').map((r) => r.why));
		return stageReasons({
			guard,
			place: held === CHECKING ? '' : held,
			cls: offer.reason,
			who: subjects || was ? '' : PICK_CLAIMERS,
			fields,
		});
	});

	const op = action();
	async function stage() {
		if (missing.length || op.busy) return;
		const req = request;
		const blob = initial?.baseBlob;
		const sent = was
			? () => api.updateObjectForm('desktoppool', req.namespace, req.name, req, blob)
			: () => api.createDesktopPool(req);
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
				<label class={LABEL} for="dp-name">Name</label>
				<input
					id="dp-name"
					class="{FIELD} font-mono font-medium"
					bind:value={name}
					placeholder="design"
					autocomplete="off"
					spellcheck="false"
					readonly={!!was}
					data-autofocus={was ? undefined : true}
				/>
				{#if was}
					<span class={HELP}>Set once: its desktops' names start with it.</span>
				{:else if name && (refused('metadata.name') || taken)}
					<span class="{HELP} text-warn-ink!">
						{taken ? `Taken in ${namespace}.` : POOL_NAME_HINT}
					</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-where">Project and namespace</label>
				{#if was}
					<input id="dp-where" class="{FIELD} font-mono" value={namespace} readonly />
					<span class={HELP}>Set once: a pool elsewhere is a new pool.</span>
				{:else}
					<PlacePicker
						id="dp-where"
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
		<FirstClassNotice {offer} />

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
			<DesktopClassField id="dp-class" bind:value={cls} {offer} />
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-seats">Seats</label>
				<input id="dp-seats" type="number" min="1" class="{FIELD} font-mono" bind:value={seats} />
				{#if refused('spec.seats')}
					<span class="{HELP} text-warn-ink!">{refused('spec.seats')}</span>
				{:else}
					<span class={HELP}>Desktops it may hold, stopped and warm ones too.</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-warm">Warm</label>
				<input id="dp-warm" type="number" min="0" class="{FIELD} font-mono" bind:value={warm} />
				{#if refused('spec.warm')}
					<span class="{HELP} text-warn-ink!">{refused('spec.warm')}</span>
				{:else}
					<span class={HELP}>Running ahead of claims, within its seats.</span>
				{/if}
			</div>
		</div>

		{#if short.length}
			<p class="text-xs text-warn-ink">
				{namespace}'s quota has no room for its seats, all running: {short.join('; ')}. DeskuBe
				holds back what is past it until there is room.
			</p>
		{/if}

		<fieldset class="min-w-0">
			<legend class="mb-2 {LABEL}">Mode</legend>
			<div class="flex flex-col gap-2 text-[13px]">
				<label class="flex items-start gap-2">
					<input
						type="radio"
						name="dp-mode"
						value="Personal"
						bind:group={assignment}
						class="mt-0.5 size-4 accent-accent"
					/>
					<span>
						<b class="text-ink">Personal</b>
						<span class="text-ink-muted">
							Each person keeps their desktop and its home until they let go.
						</span>
					</span>
				</label>
				<label class="flex items-start gap-2">
					<input
						type="radio"
						name="dp-mode"
						value="Shared"
						bind:group={assignment}
						class="mt-0.5 size-4 accent-accent"
					/>
					<span>
						<b class="text-ink">Shared</b>
						<span class="text-ink-muted">
							Any free desktop, deleted with its home when the person leaves.
						</span>
					</span>
				</label>
			</div>
		</fieldset>

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-release">Release after (Personal only)</label>
				<input
					id="dp-release"
					class="{FIELD} font-mono"
					bind:value={releaseAfter}
					placeholder="720h"
					autocomplete="off"
					spellcheck="false"
				/>
				{#if refused('spec.releaseAfter')}
					<span class="{HELP} text-warn-ink!">{refused('spec.releaseAfter')}</span>
				{:else}
					<span class={HELP}>No session this long deletes the desktop and its home.</span>
				{/if}
			</div>
			<div class="flex min-w-0 flex-col gap-1.5">
				<label class={LABEL} for="dp-idle">Idle timeout</label>
				<input
					id="dp-idle"
					class="{FIELD} font-mono"
					bind:value={idleTimeout}
					placeholder="30m"
					autocomplete="off"
					spellcheck="false"
				/>
				{#if refused('spec.idleTimeout')}
					<span class="{HELP} text-warn-ink!">{refused('spec.idleTimeout')}</span>
				{:else}
					<span class={HELP}>Over the class's; 0s never stops one.</span>
				{/if}
			</div>
		</div>

		<div class="flex flex-col gap-1.5">
			<PeoplePicker
				id="dp-claimers"
				label="Who may claim one"
				{namespace}
				kinds={['Group', 'User']}
				multiple
				bind:value={claimers}
			/>
			<span class={HELP}>
				DeskuBe binds them to claim here: setting them asks you for create on role bindings in
				{namespace || 'the namespace'}.
			</span>
		</div>

		{#if was}
			<div class="flex min-w-0 flex-col gap-1">
				<label class="flex items-center gap-2 text-[13px] text-ink">
					<input type="checkbox" bind:checked={closed} class="size-4" />
					Closed
				</label>
				<span class={HELP}>
					No claim gets a new seat, and none is kept warm; whoever holds one keeps it. A pool is
					closed before it is deleted.
				</span>
			</div>
		{/if}
	{/snippet}

	{#snippet aside()}
		<StagesPanel
			path={initial?.sourceFile ?? stagePath('desktopPool', request)}
			{project}
			edit={!!initial}
			merges={initial ? 'Changed when the pull request merges.' : undefined}
			preview={missing.length || initial ? null : { kind: 'desktopPool', body: request }}
			backing="VdiPool"
		>
			{#snippet consequences()}
				<Consequence tone="info">
					Up to {plural(request.seats, 'desktop')} of {request.class || 'its class'}, {request.warm ??
						0} kept running ahead of claims.
				</Consequence>
				<Consequence tone={subjects ? 'ok' : 'warn'}>
					{subjects
						? `${plural(subjects, 'user or group', 'users or groups')} may claim one.`
						: 'No one may claim one yet: pick who may.'}
				</Consequence>
			{/snippet}
		</StagesPanel>
	{/snippet}

	{#snippet footer()}
		<SheetFooter
			label={initial ? 'Stage changes' : 'Stage pool'}
			{missing}
			busy={op.busy}
			onsubmit={stage}
			oncancel={onclose}
		/>
	{/snippet}
</SheetBody>
