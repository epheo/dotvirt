<script lang="ts">
	import { untrack } from 'svelte';
	import { SvelteMap, SvelteSet } from 'svelte/reactivity';
	import { User, Users, X } from '@lucide/svelte';
	import { api, Unauthorized, type DesktopSubject, type Person } from '#lib/api.js';
	import { friendlyError } from '#lib/format.js';
	import {
		anywayChoices,
		choose,
		clusterChoices,
		memberCount,
		nameProblem,
		personFacts,
		personKey,
		projectChoices,
		searchedKinds,
		typedChoices,
		typedKinds,
		type PersonKind,
	} from '#lib/people.js';
	import { resource } from '#lib/resource.svelte.js';
	import { FIELD, LABEL } from './sheet.svelte.js';

	// Who a pool lets claim, or a desktop's owner, picked rather than typed:
	// whom the project's role bindings bind first, then, as a name is typed, the
	// cluster's users and groups where it serves them and the caller may list
	// them. A name the search does not find stays a click away, marked, as an
	// owner is often named before their first sign-in. A kind no search finds
	// is typed, and said unchecked. Choices show as chips; a picker of one
	// replaces its choice.
	let {
		id,
		label,
		namespace,
		kinds,
		multiple = false,
		value = $bindable([]),
	}: {
		id: string;
		label: string;
		namespace: string;
		kinds: PersonKind[];
		multiple?: boolean;
		value: DesktopSubject[];
	} = $props();

	// A search waits for typing to pause, so a burst of keys asks once.
	const SEARCH_MS = 250;

	const people = resource(
		() => namespace,
		(ns) => (ns ? api.people(ns) : Promise.resolve(null)),
		{ reset: true },
	);

	let q = $state('');
	let open = $state(false);
	let input = $state<HTMLInputElement>();
	let panel = $state<HTMLElement>();
	// What a read said of each person picked, for its chip.
	const known = new SvelteMap<string, Person>();

	const needle = $derived(q.trim());
	const searched = $derived(searchedKinds(kinds, people.data));
	const typed = $derived(typedKinds(kinds, people.data, people.failed));
	const inProject = $derived(projectChoices(people.data?.project ?? [], kinds, value, q));

	let found = $state<{ people: Person[]; more: boolean } | null>(null);
	let searching = $state(false);
	let searchError = $state('');
	const searchKey = $derived(needle && searched.length ? `${searched.join(',')}\n${needle}` : '');
	$effect(() => {
		const key = searchKey;
		found = null;
		searchError = '';
		searching = !!key;
		if (!key) return;
		const [k, n] = key.split('\n');
		const current = () => untrack(() => searchKey) === key;
		const t = setTimeout(async () => {
			try {
				const r = await api.peopleSearch(n, k.split(','));
				if (current()) found = { people: r.found, more: !!r.more };
			} catch (e) {
				if (!(e instanceof Unauthorized) && current()) searchError = friendlyError(e);
			} finally {
				if (current()) searching = false;
			}
		}, SEARCH_MS);
		return () => clearTimeout(t);
	});
	const elsewhere = $derived(found ? clusterChoices(found.people, value, inProject) : []);
	const typedNow = $derived(typedChoices(q, typed, value));
	// Enter never takes a name the search did not find: that is a click.
	const firstChoice = $derived(inProject[0] ?? elsewhere[0] ?? typedNow[0]);
	// Once a search answered: the typed name as each kind it found no one
	// of, else why no such one can carry it.
	const answered = $derived(!!found && !searching && !searchError);
	const matches = $derived([...inProject, ...(found?.people ?? [])]);
	const anyway = $derived(answered ? anywayChoices(q, searched, matches, value) : []);
	const misnamed = $derived(
		answered && !anyway.length
			? (searched
					.filter((k) => !matches.some((p) => p.kind === k))
					.map((k) => nameProblem(needle, k))
					.find(Boolean) ?? '')
			: '',
	);
	// Picks the search did not find, marked on their chips.
	const unfound = new SvelteSet<string>();
	const UNFOUND: Record<string, string> = {
		User: 'not found on this cluster: they may not have signed in yet',
		Group: 'not found on this cluster: it may not exist yet',
	};

	const WORD: Record<string, string> = { User: 'user', Group: 'group' };
	const verb = $derived(multiple ? 'Add' : 'Pick');
	// A chip says a group's members, where a read counted them.
	const members = (s: DesktopSubject) =>
		memberCount(
			known.get(personKey(s)) ??
				people.data?.project.find((x) => personKey(x) === personKey(s)) ??
				{},
		);

	function pick(p: Person) {
		known.set(personKey(p), p);
		value = choose(value, p, multiple);
		q = '';
		input?.focus();
	}
	function pickAnyway(p: DesktopSubject) {
		unfound.add(personKey(p));
		pick(p);
	}
	function remove(s: DesktopSubject) {
		value = value.filter((c) => personKey(c) !== personKey(s));
		unfound.delete(personKey(s));
		input?.focus();
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Enter') {
			e.preventDefault();
			if (firstChoice) pick(firstChoice);
		} else if (e.key === 'Escape' && open) {
			e.preventDefault();
			open = false;
		} else if (e.key === 'ArrowDown') {
			e.preventDefault();
			open = true;
			panel?.querySelector<HTMLButtonElement>('[data-choice]')?.focus();
		}
	}
	function onchoicekey(e: KeyboardEvent) {
		const items = [...(panel?.querySelectorAll<HTMLButtonElement>('[data-choice]') ?? [])];
		const at = items.indexOf(document.activeElement as HTMLButtonElement);
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			e.preventDefault();
			const next = at + (e.key === 'ArrowDown' ? 1 : -1);
			(next < 0 ? input : items[Math.min(next, items.length - 1)])?.focus();
		} else if (e.key === 'Escape') {
			e.preventDefault();
			// Back on the field first: its focus opens the panel.
			input?.focus();
			open = false;
		}
	}
	function onfocusout(e: FocusEvent & { currentTarget: HTMLElement }) {
		if (!e.currentTarget.contains(e.relatedTarget as Node | null)) open = false;
	}
	// A choice keeps the focus on the field, so the panel stays open under
	// the pointer on every browser.
	const hold = (e: MouseEvent) => e.preventDefault();

	const ROW =
		'flex w-full min-w-0 items-center gap-2 px-3 py-1.5 text-left text-[13px] hover:bg-inset focus:bg-select-soft focus:outline-none';
	const HEAD = 'px-3 pt-2 pb-1 text-xs font-semibold text-ink-soft';
	const QUIET = 'px-3 pb-2 text-xs text-ink-muted';
</script>

{#snippet icon(kind: string)}
	{#if kind === 'Group'}<Users size={14} class="shrink-0 text-ink-muted" aria-hidden="true" />
	{:else}<User size={14} class="shrink-0 text-ink-muted" aria-hidden="true" />{/if}
{/snippet}

{#snippet choice(p: Person)}
	{@const f = personFacts(p)}
	<li>
		<button
			type="button"
			data-choice
			class={ROW}
			aria-label="{verb} {WORD[p.kind]} {p.name}"
			onmousedown={hold}
			onclick={() => pick(p)}
			onkeydown={onchoicekey}
		>
			{@render icon(p.kind)}
			<span class="truncate font-mono text-ink">{p.name}</span>
			{#if f.length}<span class="truncate text-xs text-ink-muted">{f.join(', ')}</span>{/if}
		</button>
	</li>
{/snippet}

<div class="relative flex min-w-0 flex-col gap-1.5" {onfocusout}>
	<label class={LABEL} for={id}>{label}</label>
	{#if value.length}
		<ul class="flex flex-wrap gap-1.5" aria-label="{label}: picked">
			{#each value as s (personKey(s))}
				{@const m = members(s)}
				<li
					class="inline-flex max-w-full items-center gap-1.5 rounded-full border border-line bg-inset py-0.5 pr-1 pl-2 text-[13px] text-ink"
				>
					{@render icon(s.kind)}
					<span class="truncate font-mono">{s.name}</span>
					{#if m}<span class="text-xs text-ink-muted">{m}</span>{/if}
					{#if unfound.has(personKey(s))}
						<span class="text-xs text-warn-ink" title={UNFOUND[s.kind]}>
							not found on this cluster
						</span>
					{/if}
					<button
						type="button"
						aria-label="Remove {s.name}"
						onclick={() => remove(s)}
						class="flex size-5 items-center justify-center rounded-full text-ink-muted hover:bg-inset-strong hover:text-danger"
					>
						<X size={12} />
					</button>
				</li>
			{/each}
		</ul>
	{/if}
	<input
		{id}
		bind:this={input}
		bind:value={q}
		type="search"
		class="{FIELD} font-mono"
		placeholder={kinds.includes('Group') ? 'Search people and groups' : 'Search people'}
		autocomplete="off"
		spellcheck="false"
		aria-controls={open ? `${id}-choices` : undefined}
		onfocus={() => (open = true)}
		oninput={() => (open = true)}
		{onkeydown}
	/>
	{#if open}
		<div
			id="{id}-choices"
			bind:this={panel}
			role="group"
			aria-label="{label}: choices"
			class="flex max-h-72 flex-col overflow-y-auto rounded-md border border-line bg-panel"
		>
			{#if !needle || inProject.length}
				<span class={HEAD}>In this project</span>
				{#if people.loading}
					<p class={QUIET}>Reading whom the project grants...</p>
				{:else if people.failed}
					<p class={QUIET}>Whom the project grants could not be read: {people.error}</p>
				{:else if inProject.length}
					<ul aria-label="In this project">
						{#each inProject as p (personKey(p))}{@render choice(p)}{/each}
					</ul>
				{:else if people.data}
					<p class={QUIET}>
						{multiple ? 'No one else this project grants.' : 'No other user this project grants.'}
					</p>
				{/if}
				{#if people.data?.unseen?.length}
					<p class={QUIET}>
						Not shown: whom {people.data.unseen.join(', ')} grants, as that needs listing its role bindings.
					</p>
				{/if}
			{/if}
			{#if needle && searched.length}
				<span class={HEAD}>Elsewhere on the cluster</span>
				{#if searching}
					<p class={QUIET}>Searching...</p>
				{:else if searchError}
					<p class={QUIET}>{searchError}</p>
				{:else if elsewhere.length}
					<ul aria-label="Elsewhere on the cluster">
						{#each elsewhere as p (personKey(p))}{@render choice(p)}{/each}
					</ul>
					{#if found?.more}<p class={QUIET}>More match: type more of the name.</p>{/if}
				{:else if found}
					<p class={QUIET}>No one else on the cluster matches.</p>
				{/if}
				{#if anyway.length}
					<ul aria-label="Not found on this cluster">
						{#each anyway as p (personKey(p))}
							<li>
								<button
									type="button"
									data-choice
									class={ROW}
									aria-label="Use {WORD[p.kind]} {p.name} anyway"
									onmousedown={hold}
									onclick={() => pickAnyway(p)}
									onkeydown={onchoicekey}
								>
									{@render icon(p.kind)}
									<span class="shrink-0 text-ink">
										Use <span class="font-mono">{p.name}</span> anyway
									</span>
									<span class="truncate text-xs text-warn-ink">{UNFOUND[p.kind]}</span>
								</button>
							</li>
						{/each}
					</ul>
				{:else if misnamed}
					<p class={QUIET}>{misnamed}</p>
				{/if}
			{/if}
			{#if typedNow.length}
				<ul aria-label="Typed">
					{#each typedNow as p (personKey(p))}{@render choice(p)}{/each}
				</ul>
				<p class={QUIET}>dotvirt cannot check this name here.</p>
			{:else if !needle && typed.length}
				<p class={QUIET}>
					Type a {typed.map((k) => WORD[k]).join(' or ')} name to add it: dotvirt cannot check this name
					here.
				</p>
			{/if}
		</div>
	{/if}
</div>
