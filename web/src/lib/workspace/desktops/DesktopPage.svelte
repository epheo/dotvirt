<script lang="ts">
	import { ExternalLink } from '@lucide/svelte';
	import { api, type DesktopUsage, type Event } from '#lib/api.js';
	import {
		activity,
		desktopSize,
		gpuOf,
		healthLines,
		idleStop,
		sizeUnset,
		streamLines,
		within,
	} from '#lib/desktopdash.js';
	import {
		allDesktops,
		desktopRef,
		desktopState,
		failingCondition,
		IN_GIT,
		joinClaims,
		openLabel,
		person,
		sessionLabel,
		stateLine,
		unlistedLines,
		why,
	} from '#lib/desktops.js';
	import { bytes, cores, duration, plural, relativeAge } from '#lib/format.js';
	import type { Scope } from '#lib/lenses.js';
	import { metricsGap } from '#lib/metrics.js';
	import { hrefForScope, trailForScope } from '#lib/nav.js';
	import { resource } from '#lib/resource.svelte.js';
	import { now } from '#lib/state/clock.svelte.js';
	import { desktops } from '#lib/state/desktops.svelte.js';
	import { TONE_TEXT } from '#lib/status.js';
	import Button from '#lib/components/Button.svelte';
	import Card from '#lib/components/Card.svelte';
	import EventsTable from '#lib/components/EventsTable.svelte';
	import MetricsGap from '#lib/components/MetricsGap.svelte';
	import StatusDot from '#lib/components/StatusDot.svelte';
	import ClassMissing from './ClassMissing.svelte';
	import DesktopActions from './DesktopActions.svelte';
	import DesktopGit from './DesktopGit.svelte';
	import ImageNeeds from './ImageNeeds.svelte';
	import DesktopHistory from './DesktopHistory.svelte';
	import DesktopPower from './DesktopPower.svelte';
	import DesktopsFrame from './DesktopsFrame.svelte';
	import InGitBody from './InGitBody.svelte';
	import UnlistedNote from './UnlistedNote.svelte';

	// One desktop, made one by one or by a pool: who is in session and since
	// when, the stream while one runs, its health in words, what it uses now,
	// its home, what it runs and where, its power and git, and its Events. Its
	// pod, usage and Events are read as the caller when the page opens, never
	// a screen. One git declares that does not run says what it waits on.
	let { scope }: { scope: Extract<Scope, { kind: 'desktop' }> } = $props();

	const data = $derived(desktops.value?.synced ? desktops.value : null);
	const may = $derived(data ? desktops.may : null);
	const mine = (d: { namespace: string; name: string }) =>
		d.namespace === scope.namespace && d.name === scope.desktop;
	const desktop = $derived(data ? allDesktops(data).find(mine) : undefined);
	const pool = $derived(
		desktop?.pool
			? data?.pools.find((p) => p.namespace === desktop.namespace && p.name === desktop.pool)
			: undefined,
	);
	// Git declares it and the cluster does not run it.
	const declared = $derived(
		desktop ? undefined : data?.inGit.find((r) => r.resource === 'vdiinstances' && mine(r)),
	);
	const row = $derived(desktop && data ? joinClaims([desktop], data.claims)[0] : undefined);
	const st = $derived(desktop && desktopState(desktop));
	const cls = $derived(
		desktop?.class ? data?.classes.find((c) => c.name === desktop.class) : undefined,
	);
	const here = $derived(new Set([scope.namespace]));
	const nsHref = $derived(
		hrefForScope(
			{ kind: 'namespace', project: scope.project, namespace: scope.namespace },
			'desktops',
		),
	);
	const poolHref = $derived(
		desktop?.pool &&
			hrefForScope({
				kind: 'pool',
				project: scope.project,
				namespace: scope.namespace,
				pool: desktop.pool,
			}),
	);
	const who = $derived(row ? person(row) : '');

	// Keyed on the desktop's identity alone: a frame moving its session reads
	// nothing again, and a new desktop under its name is read anew.
	const usageKey = $derived(desktop ? `${desktop.namespace}/${desktop.name}/${desktop.uid}` : '');
	const usage = resource<DesktopUsage | null>(
		() => usageKey,
		(k) => (k ? api.desktopUsage(scope.namespace, scope.desktop) : Promise.resolve(null)),
		{ poll: () => (usageKey ? 30000 : 0), reset: true },
	);
	// Events follow what its phase and session say.
	const eventsKey = $derived(
		desktop ? `${usageKey}/${desktop.phase ?? ''}/${desktop.session ?? ''}` : '',
	);
	const events = resource<Event[] | null>(
		() => eventsKey,
		(k) => (k ? api.desktopEvents(scope.namespace, scope.desktop) : Promise.resolve(null)),
	);
	const u = $derived(usage.data);
	const gap = $derived(u ? metricsGap(u.unavailable) : '');
	const pod = $derived(u?.pod);

	const context = $derived.by(() => {
		if (declared) return `Desktop in ${declared.namespace}`;
		if (!desktop) return '';
		const of = desktop.pool
			? `Desktop of pool ${desktop.pool}${who ? `, held by ${who}` : ''}`
			: desktop.owner
				? `Desktop of ${desktop.owner}`
				: 'Desktop';
		return desktop.class ? `${of}, class ${desktop.class}` : of;
	});
	const ROW =
		'grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 border-t border-line-soft py-2 first:border-t-0';
	const LINK = 'text-accent-ink hover:underline';
	const BAR = 'mt-1 h-2 overflow-hidden rounded-full bg-inset-strong';
</script>

{#snippet acts()}
	{#each desktop?.links ?? [] as url (url)}
		<Button variant="outline" size="sm" href={url} target="_blank" rel="noopener noreferrer">
			{openLabel(url, desktop?.links ?? [])}
			<ExternalLink size={12} />
		</Button>
	{/each}
	{#if row}<DesktopActions {row} />{/if}
{/snippet}

{#snippet meter(label: string, used: number, total: number, fmt: (v: number) => string, unset = '')}
	<div>
		<div class="flex justify-between text-xs">
			<span class="text-ink-muted">{label}</span>
			<span class="text-ink-soft">
				{fmt(used)}{#if total || unset}<span class="text-ink-faint">
						{total ? ` of ${fmt(total)}` : `, ${unset}`}
					</span>{/if}
			</span>
		</div>
		{#if total}
			<div class={BAR}>
				<div
					class="h-full rounded-full bg-accent"
					style="width:{Math.min(100, (used / total) * 100)}%"
				></div>
			</div>
		{/if}
	</div>
{/snippet}

<DesktopsFrame
	trail={trailForScope(scope, 'Desktops', (p) => desktops.title(p), 'desktops')}
	title={scope.desktop}
	status={st ? { tone: st.tone, text: st.label } : declared && { tone: 'warn', text: IN_GIT }}
	{context}
	actions={row ? acts : undefined}
>
	{#snippet children(d)}
		{#if declared}
			<InGitBody row={declared} project={scope.project} />
		{:else if !desktop}
			{@const lines = unlistedLines(d.unlisted, here, true)}
			{#if may?.lists(scope.namespace, 'vdiinstances')}
				<p class="text-[13px] text-ink-muted">
					No desktop {scope.desktop} in {scope.namespace}: it was deleted, or is not applied yet.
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
					outcome="this desktop does not start"
					project={scope.project}
					classes={d.classes}
				/>
			{:else if st?.imageNeeds}
				<ImageNeeds {desktop} message={st.imageNeeds} classes={d.classes} />
			{:else if st?.message}
				<p
					class="rounded-lg border border-danger/30 bg-danger-soft px-4 py-3 text-[13px] text-danger-ink"
				>
					DeskuBe reports: {st.message}
				</p>
			{/if}

			<div class="grid items-start gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(17rem,1fr)]">
				<div
					class="grid min-w-0 gap-4 xl:grid-cols-2 xl:[&>*:last-child:nth-child(odd)]:col-span-2"
				>
					<Card title="Session">
						<dl class="text-[13px]">
							<div class={ROW}>
								<dt class="text-ink-muted">Who</dt>
								<dd>{who || (desktop.pool ? 'No one: kept warm' : 'No one')}</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Since</dt>
								<dd>
									{desktop.session === 'busy' && desktop.sessionSince
										? `${duration(desktop.sessionSince)}, up to 30 s late`
										: sessionLabel(desktop.session)}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Activity</dt>
								<dd>
									{desktop.phase === 'Ready'
										? activity(desktop, now())
										: stateLine(st!).toLowerCase()}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Idle stop</dt>
								<dd>{idleStop(desktop, pool, cls)}</dd>
							</div>
						</dl>
						<p class="mt-2 text-xs text-ink-faint">
							State and usage only: this page never shows the screen.
						</p>
					</Card>

					{#if desktop.stream}
						<Card title="Stream">
							<dl class="text-[13px]">
								{#each streamLines(desktop.stream) as l (l.label)}
									<div class={ROW}>
										<dt class="text-ink-muted">{l.label}</dt>
										<dd>{l.value}</dd>
									</div>
								{/each}
							</dl>
							<p class="mt-2 text-xs text-ink-faint">
								What Sunshine logged as the session started, shown while it runs.
							</p>
						</Card>
					{/if}

					<Card title="Health">
						<ul class="flex flex-col gap-1.5 text-[13px]">
							{#each healthLines(desktop) as h (h.text)}
								<li class="flex items-start gap-2">
									<span class="mt-1.5"><StatusDot tone={h.tone} /></span>
									<span class={h.tone === 'danger' ? TONE_TEXT.danger : ''}>{h.text}</span>
								</li>
							{:else}
								<li class="text-ink-muted">DeskuBe has not reported on it yet.</li>
							{/each}
						</ul>
						{#if desktop.conditions?.length}
							<details class="mt-3 text-[13px]">
								<summary class="cursor-pointer text-accent-ink">
									Every condition DeskuBe reports
								</summary>
								<dl class="mt-2">
									{#each desktop.conditions as c (c.type)}
										<div class={ROW}>
											<dt class="text-ink-muted">{c.type}</dt>
											<dd class={failingCondition(c) ? 'text-warn-ink' : ''}>
												{c.status === 'True'
													? 'Yes'
													: c.status === 'False'
														? `No: ${why(c, desktop.class)}`
														: 'Unknown'}
											</dd>
										</div>
									{/each}
								</dl>
							</details>
						{/if}
					</Card>

					<Card title="Usage">
						<div class="flex flex-col gap-3 text-[13px]">
							{#if gap}
								<MetricsGap reason={u?.unavailable} />
							{:else if u}
								<MetricsGap reason={u.unavailable} />
								{#if u.cpu || u.memory}
									{@const unset = sizeUnset(desktop, pod)}
									{#if u.cpu}{@render meter(
											'CPU now',
											u.cpu.used,
											u.cpu.total ?? 0,
											(v) => `${cores(v)} cores`,
											unset,
										)}{/if}
									{#if u.memory}{@render meter(
											'Memory now',
											u.memory.used,
											u.memory.total ?? 0,
											bytes,
											unset,
										)}{/if}
								{:else}
									<p class="text-ink-muted">
										{pod
											? 'Cluster monitoring holds no sample of its pod yet.'
											: 'It runs no pod now.'}
									</p>
								{/if}
							{:else if usage.loading}
								<p class="text-xs text-ink-faint">Reading its usage.</p>
							{:else if usage.failed}
								<p class="text-xs text-ink-faint">Its usage could not be read: {usage.error}</p>
							{/if}
							{#if gpuOf(desktop)}
								<p class="text-ink-soft">
									GPU: {Object.entries(desktop.gpu ?? {})
										.map(([n, v]) => `${v} ${n}`)
										.join(', ')}
								</p>
							{/if}
							<p class="text-xs text-ink-faint">
								From cluster monitoring, read as you, as for VMs.
							</p>
						</div>
					</Card>

					<Card title="Home">
						<div class="flex flex-col gap-2 text-[13px]">
							{#if u?.home}
								{@render meter('Used', u.home.used, u.home.total ?? 0, bytes)}
							{:else if u && !gap}
								<p class="text-ink-muted">
									No kubelet reports on its home now: it shows while the desktop runs.
								</p>
							{/if}
							<p class="text-ink-soft">
								{#if row?.claim?.releaseAt}
									<span class="text-warn-ink">
										Deleted with its claim {within(row.claim.releaseAt, now())}, unless used before.
									</span>
								{:else if desktop.pool && pool?.assignment === 'Shared'}
									Shared: deleted with the desktop when its person gives it back.
								{:else if desktop.pool}
									Kept while its claim holds it.
								{:else}
									Kept until the desktop is deleted.
								{/if}
							</p>
						</div>
					</Card>
				</div>
				<div class="flex min-w-0 flex-col gap-4">
					<Card title="Desktop">
						<dl class="text-[13px]">
							<div class={ROW}>
								<dt class="text-ink-muted">Owner</dt>
								<dd>{desktop.owner || 'No one'}</dd>
							</div>
							{#if desktop.pool}
								<div class={ROW}>
									<dt class="text-ink-muted">Pool</dt>
									<dd class="font-mono text-xs">
										{#if pool && poolHref}<a class={LINK} href={poolHref}>{desktop.pool}</a>
										{:else}{desktop.pool}{/if}
									</dd>
								</div>
							{/if}
							<div class={ROW}>
								<dt class="text-ink-muted">Class</dt>
								<dd class="font-mono text-xs">
									{#if cls}<a
											class={LINK}
											href="/desktops?tab=classes&class={encodeURIComponent(cls.name)}"
										>
											{cls.name}
										</a>{:else}{desktop.class || '-'}{/if}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Image</dt>
								<dd class="font-mono text-xs break-all">
									{#if desktop.image}{desktop.image}
									{:else if cls}{cls.image}
										<span class="font-sans text-ink-faint">(its class's)</span>
									{:else}<span class="font-sans text-ink-faint">Its class's</span>{/if}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Size</dt>
								<dd>{desktopSize(desktop, pod, cls)}</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Runs on</dt>
								<dd>
									{#if pod?.node}
										<a class={LINK} href="/hosts/{encodeURIComponent(pod.node)}">
											{pod.node}
										</a>{#if pod.started}, up {duration(pod.started)}{/if}, {plural(
											pod.restarts,
											'restart',
										)}
									{:else if u?.podsUnlisted}<span class="text-ink-faint">
											Pods here are not shown to you
										</span>
									{:else}<span class="text-ink-faint">No node now</span>{/if}
								</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Phase</dt>
								<dd>{stateLine({ label: desktop.phase || 'Not read yet', note: st?.note })}</dd>
							</div>
							<div class={ROW}>
								<dt class="text-ink-muted">Session</dt>
								<dd>{sessionLabel(desktop.session)}</dd>
							</div>
							{#if desktop.pooled}
								<div class={ROW}>
									<dt class="text-ink-muted">Running</dt>
									<dd>
										{desktop.running ? 'Yes' : 'No'}{#if row?.claim}, on {row.claim.user}'s claim{/if}
									</dd>
								</div>
							{/if}
						</dl>
					</Card>

					{#if row && !desktop.pooled}
						<DesktopPower {row} project={scope.project} />
					{/if}

					<DesktopGit
						ref={desktopRef(desktop)}
						git={desktop}
						who="A project admin"
						pooled={desktop.pooled}
					/>
				</div>
			</div>

			<Card title="Events" flush>
				<div class="px-card py-3">
					<EventsTable
						events={events.data}
						loading={events.loading}
						error={events.failed ? events.error : ''}
						onretry={() => events.refresh()}
					/>
				</div>
			</Card>
			{#if desktop.sourceFile}
				<DesktopHistory ref={desktopRef(desktop)} project={scope.project} />
			{/if}
			{#if u}
				<p class="text-xs text-ink-faint">Pod and usage read {relativeAge(u.updated)}.</p>
			{/if}
		{/if}
	{/snippet}
</DesktopsFrame>
