<script lang="ts">
	import { api, type DesktopHomes, type DesktopPoolCreate } from '#lib/api.js';
	import { isFull, queueOf, served, updatesWaiting } from '#lib/desktopdash.js';
	import {
		assignment,
		count,
		desktopState,
		duration,
		IN_GIT,
		joinClaims,
		poolRef,
		poolState,
		QUOTA_EXCEEDED,
		readyOf,
		seatParts,
		unlistedLines,
		why,
	} from '#lib/desktops.js';
	import { duration as since, plural } from '#lib/format.js';
	import { desktopGitGate } from '#lib/gates.js';
	import type { Scope } from '#lib/lenses.js';
	import { hrefForScope, trailForScope } from '#lib/nav.js';
	import { openEdit } from '#lib/objects.js';
	import { resource } from '#lib/resource.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import QuotaBand from '#lib/components/QuotaBand.svelte';
	import ClassMissing from './ClassMissing.svelte';
	import DesktopGit from './DesktopGit.svelte';
	import DesktopHistory from './DesktopHistory.svelte';
	import DesktopTable from './DesktopTable.svelte';
	import DesktopsFrame from './DesktopsFrame.svelte';
	import GitActions from './GitActions.svelte';
	import InGitBody from './InGitBody.svelte';
	import RepoLink from './RepoLink.svelte';
	import SeatBar from './SeatBar.svelte';
	import UnlistedNote from './UnlistedNote.svelte';

	// One pool: how its seats stand, who waits for one in order, who holds
	// one with their session, home and how long it is kept, its rules in
	// words, who may claim, its health, and what git declares of it. One git
	// declares that does not run says what it waits on. Homes are read from
	// cluster monitoring as the caller, when the page opens.
	let { scope }: { scope: Extract<Scope, { kind: 'pool' }> } = $props();

	const data = $derived(desktops.value?.synced ? desktops.value : null);
	const may = $derived(data ? desktops.may : null);
	const pool = $derived(
		data?.pools.find((p) => p.namespace === scope.namespace && p.name === scope.pool),
	);
	// Git declares it and the cluster does not run it.
	const declared = $derived(
		pool
			? undefined
			: data?.inGit.find(
					(r) =>
						r.resource === 'vdipools' && r.namespace === scope.namespace && r.name === scope.pool,
				),
	);
	const st = $derived(pool && poolState(pool));
	const full = $derived(!!pool && isFull(pool));
	const ready = $derived(pool && readyOf(pool.conditions));
	const personal = $derived(!!pool && assignment(pool) === 'Personal');
	const parts = $derived(pool && seatParts(pool));
	const cls = $derived(pool && data?.classes.find((c) => c.name === pool.class));
	const here = $derived(new Set([scope.namespace]));
	const nsHref = $derived(
		hrefForScope(
			{ kind: 'namespace', project: scope.project, namespace: scope.namespace },
			'desktops',
		),
	);
	const listsDesktops = $derived(may?.lists(scope.namespace, 'vdiinstances') ?? false);
	const listsClaims = $derived(may?.lists(scope.namespace, 'vdiclaims') ?? false);
	const queue = $derived(pool && data ? queueOf(pool, data.claims) : []);
	const edit = $derived(pool?.sourceFile ? desktopGitGate(poolRef(pool), 'update') : null);

	// Keyed on the pool's desktops by name: a frame moving a session reads
	// nothing again.
	const homesKey = $derived(
		pool && listsDesktops && may?.lists(scope.namespace, 'vdipools')
			? `${pool.namespace}/${pool.name}/${pool.desktops.map((x) => x.name).join(',')}`
			: '',
	);
	const homes = resource<DesktopHomes | null>(
		() => homesKey,
		(k) => (k ? api.desktopHomes(scope.namespace, scope.pool) : Promise.resolve(null)),
		{ poll: () => (homesKey ? 60000 : 0) },
	);

	function addSeats(n: number) {
		if (!pool) return;
		openEdit(poolRef(pool), false, (s) => ({
			...(s as DesktopPoolCreate),
			seats: (s as DesktopPoolCreate).seats + n,
		}));
	}

	const PARTS = [
		{
			key: 'inSession',
			label: 'In session',
			title: 'Desktops a client streams from, a warm one included',
		},
		{
			key: 'idle',
			label: 'Held, no session',
			title: 'Held seats without a session: running, starting, or with no desktop yet',
		},
		{ key: 'stopped', label: 'Stopped', title: 'Held desktops their claim stopped' },
		{ key: 'warm', label: 'Warm', title: 'Running desktops no claim holds yet' },
		{ key: 'free', label: 'Free', title: 'Seats without a desktop' },
	] as const;
	const ROW =
		'grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 border-t border-line-soft py-2 first:border-t-0';
	const STAT = 'text-xl font-bold text-ink tabular-nums';
	const LINK = 'text-accent-ink hover:underline';
</script>

{#snippet acts()}
	{#if pool && edit?.ok}
		<Button
			variant="outline"
			size="sm"
			onclick={() => addSeats(Math.max(1, count(pool, 'waiting')))}
		>
			Add seats
		</Button>
	{/if}
	{#if pool}<GitActions ref={poolRef(pool)} sourceFile={pool.sourceFile} />{/if}
{/snippet}

<DesktopsFrame
	trail={trailForScope(scope, 'Desktops', (p) => desktops.title(p), 'desktops')}
	title={scope.pool}
	status={st
		? full
			? { tone: 'warn', text: `Full, ${count(pool!, 'waiting')} waiting` }
			: { tone: st.tone, text: st.label }
		: declared && { tone: 'warn', text: IN_GIT }}
	actions={pool?.sourceFile ? acts : undefined}
	context={pool
		? `${assignment(pool)} pool of class ${pool.class} in ${pool.namespace}${pool.closed ? ', closed' : ''}`
		: declared
			? `Pool in ${declared.namespace}`
			: ''}
>
	{#snippet children(d)}
		{#if declared}
			<InGitBody row={declared} project={scope.project} />
		{:else if !pool}
			{@const lines = unlistedLines(d.unlisted, here, true)}
			{#if may?.lists(scope.namespace, 'vdipools')}
				<p class="text-[13px] text-ink-muted">
					No pool {scope.pool} in {scope.namespace}: it was deleted, or is not applied yet.
					<a class={LINK} href={nsHref}>See {scope.namespace}</a>
				</p>
			{:else if lines.length}
				<UnlistedNote {lines} />
			{:else}
				<p class="text-[13px] text-ink-muted">
					{scope.namespace} is not a namespace of your projects with a repo.
					<a class={LINK} href="/desktops">See all desktops</a>
				</p>
			{/if}
		{:else}
			{#if st?.missingClass}
				<ClassMissing
					name={st.missingClass}
					outcome="this pool makes no desktop and its claims wait"
					project={scope.project}
					classes={d.classes}
				/>
			{:else if st?.message}
				<p
					class="rounded-lg border border-warn/50 bg-warn-soft px-4 py-3 text-[13px] text-warn-ink"
				>
					DeskuBe reports this pool not ready: {st.message}
				</p>
			{/if}
			{#if pool.closed}
				<p class="rounded-lg border border-line bg-inset px-4 py-3 text-[13px] text-ink-soft">
					Closed: claims without a desktop wait, and none is kept warm. Reopen it in
					<RepoLink project={scope.project} />.
				</p>
			{/if}

			<Card
				title="Seats"
				meta="{count(pool, 'held')} of {pool.seats} held{pool.keepWarm
					? `, ${pool.keepWarm} kept warm`
					: ''}"
			>
				<SeatBar {pool} />
				<!-- The parts never overlap: they add up to held, warm and free. -->
				<dl class="mt-3 grid grid-cols-[repeat(auto-fit,minmax(96px,1fr))] gap-x-4 gap-y-3">
					{#each PARTS as s (s.key)}
						<div title={s.title}>
							<dt class="text-xs text-ink-muted">{s.label}</dt>
							<dd class={STAT}>{parts?.[s.key]}</dd>
						</div>
					{/each}
					<div title="Claims with no seat yet">
						<dt class="text-xs text-ink-muted">Waiting</dt>
						<dd class="{STAT} {count(pool, 'waiting') ? 'text-warn-ink' : ''}">
							{count(pool, 'waiting')}
						</dd>
					</div>
				</dl>
				{#if count(pool, 'waiting') && !st?.missingClass}
					<p class="mt-3 text-[13px] text-ink-muted">
						{#if pool.closed}
							{plural(count(pool, 'waiting'), 'claim')} waiting: claims wait until the pool is reopened
							in
							<RepoLink project={scope.project} />.
						{:else}
							{plural(count(pool, 'waiting'), 'claim')} waiting for a seat: raise the seats in
							<RepoLink project={scope.project} /> to seat them.
						{/if}
					</p>
				{/if}
			</Card>

			<div class="grid items-start gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(17rem,1fr)]">
				<div
					class="grid min-w-0 gap-4 xl:grid-cols-2 xl:[&>*:last-child:nth-child(odd)]:col-span-2"
				>
					<Card title="Health">
						{@const desks = pool.desktops}
						{@const readyDesks = desks.filter((x) => x.phase === 'Ready').length}
						{@const failing = desks.filter((x) => desktopState(x).tone === 'danger').length}
						{@const waits = updatesWaiting({ ...d, pools: [pool], desktops: [] }).length}
						{@const linked = served({ ...d, pools: [pool], desktops: [] }).namespaces.length > 0}
						<dl class="text-[13px]">
							<div class={ROW}>
								<dt class="text-ink-muted">Ready</dt>
								<dd>
									{#if !ready}<span class="text-ink-faint">Not read by DeskuBe yet</span>
									{:else if ready.status === 'True'}Yes
									{:else if ready.status === 'False'}No: {why(ready, pool.class)}
									{:else}Unknown{/if}
								</dd>
							</div>
							{#if listsDesktops}
								<div class={ROW}>
									<dt class="text-ink-muted">Desktops</dt>
									<dd>
										{readyDesks} of {plural(desks.length, 'desktop')} ready{#if failing}<span
												class="text-danger-ink"
											>
												, {failing} failed
											</span>{/if}
									</dd>
								</div>
								{#if waits}
									<div class={ROW}>
										<dt class="text-ink-muted">Updates</dt>
										<dd>
											{plural(waits, 'desktop updates', 'desktops update')} when {waits === 1
												? 'its session ends'
												: 'their sessions end'}
										</dd>
									</div>
								{/if}
								{#if desks.length}
									<div class={ROW}>
										<dt class="text-ink-muted">Portal</dt>
										<dd>{linked ? `Serves ${pool.namespace}` : 'Links none of its desktops'}</dd>
									</div>
								{/if}
							{/if}
						</dl>
					</Card>

					<Card
						title="Waiting for a seat"
						meta={queue.length ? plural(queue.length, 'claim') : undefined}
					>
						{#if !listsClaims}
							<p class="text-[13px] text-ink-muted">
								Claims here are not shown to you: {plural(count(pool, 'waiting'), 'claim')} waiting.
							</p>
						{:else if !queue.length}
							<p class="text-[13px] text-ink-muted">No one waits.</p>
						{:else}
							<ol class="flex flex-col gap-1.5 text-[13px]">
								{#each queue as c, i (c.name)}
									<li class="flex justify-between gap-3">
										<span>{i + 1}. {c.user}</span>
										<span class="text-ink-muted">
											{c.reason === QUOTA_EXCEEDED ? 'no room in its quota, ' : ''}{c.created
												? `waiting ${since(c.created)}`
												: 'waiting'}
										</span>
									</li>
								{/each}
							</ol>
							<p class="mt-2 text-xs text-ink-faint">
								They get the next free seat in this order{parts?.idle
									? `; ${plural(parts.idle, 'held seat')} without a session could be given back`
									: ''}.
							</p>
						{/if}
					</Card>

					<Card title="Who may claim">
						{#if pool.subjects?.length}
							<ul class="flex flex-wrap gap-1.5 text-[13px]">
								{#each pool.subjects as s (`${s.kind}/${s.name}`)}
									<li class="rounded border border-line bg-inset px-2 py-0.5">{s.kind} {s.name}</li>
								{/each}
							</ul>
							<p class="mt-2 text-xs text-ink-faint">
								{plural(pool.subjects.length, 'subject')} named; {plural(pool.seats, 'seat')}.
							</p>
						{:else}
							<p class="text-[13px] text-ink-muted">
								No one named: rights granted elsewhere decide.
							</p>
						{/if}
					</Card>
				</div>
				<div class="flex min-w-0 flex-col gap-4">
					<Card title="Rules">
						<dl class="text-[13px]">
							<div class={ROW}>
								<dt class="text-ink-muted">Class</dt>
								<dd class="font-mono text-xs">
									{#if cls}<a
											class={LINK}
											href="/desktops?tab=classes&class={encodeURIComponent(pool.class)}"
										>
											{pool.class}
										</a>{:else}{pool.class}{/if}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Assignment</dt>
								<dd>
									{personal
										? 'Personal: each person keeps a desktop and its home'
										: 'Shared: any free desktop, given back when its person leaves'}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Idle timeout</dt>
								<dd>
									{#if !pool.idleTimeout}The class's{#if cls?.idleTimeout}: {cls.idleTimeout ===
											'0s'
												? 'never'
												: duration(cls.idleTimeout)}{/if}
									{:else if pool.idleTimeout === '0s'}Never
									{:else}
										{personal ? 'Stopped' : 'Given back'} after {duration(pool.idleTimeout)} without a
										session
									{/if}
								</dd>
							</div>
							{#if personal}
								<div class={ROW}>
									<dt class="text-ink-muted">Release after</dt>
									<dd>
										{#if !pool.releaseAfter || pool.releaseAfter === '0s'}Never
										{:else}
											Claim, desktop and home deleted after {duration(pool.releaseAfter)} without a session
										{/if}
									</dd>
								</div>
							{/if}
							<div class={ROW}>
								<dt class="text-ink-muted">Keeps warm</dt>
								<dd>
									{pool.closed
										? 'None, closed'
										: pool.keepWarm
											? plural(pool.keepWarm, 'desktop')
											: 'None'}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Closed</dt>
								<dd>
									{pool.closed ? 'Yes: claims without a desktop wait' : 'No: new claims open'}
								</dd>
							</div>
						</dl>
					</Card>

					<DesktopGit ref={poolRef(pool)} git={pool} who="A project admin" />
					<QuotaBand scope={{ namespace: pool.namespace }} card />
				</div>
			</div>

			<Card
				title="Who holds a seat"
				meta={listsDesktops ? plural(pool.desktops.length, 'desktop') : undefined}
				flush
			>
				{@const lines = unlistedLines(d.unlisted, here, true)}
				{#if lines.length}
					<div class="px-card py-3"><UnlistedNote {lines} /></div>
				{/if}
				{#if listsDesktops}
					<DesktopTable
						rows={joinClaims(pool.desktops, d.claims)}
						data={d}
						homes={homes.failed ? null : (homes.data?.homes ?? null)}
						label="Desktops of {pool.name}"
					>
						{#snippet empty()}
							<div class="px-card py-6 text-center text-[13px]">
								<p class="text-ink-muted">No desktop yet.</p>
								<p class="text-ink-faint">
									{st?.missingClass
										? 'None is made until its class exists.'
										: pool.closed
											? 'A closed pool keeps none warm.'
											: pool.keepWarm
												? `It makes ${plural(pool.keepWarm, 'desktop')} to keep warm.`
												: 'One is made when a person claims a seat.'}
								</p>
							</div>
						{/snippet}
					</DesktopTable>
					{#if pool.desktops.length}
						<p class="px-card py-2 text-xs text-ink-faint">
							Home use comes from cluster monitoring, read as you.
						</p>
					{/if}
				{/if}
			</Card>

			{#if pool.sourceFile}
				<DesktopHistory ref={poolRef(pool)} project={scope.project} />
			{/if}
		{/if}
	{/snippet}
</DesktopsFrame>
