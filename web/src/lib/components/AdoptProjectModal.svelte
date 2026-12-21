<script lang="ts">
	import { api } from '#lib/api.js';
	import { splitList } from '#lib/format.js';
	import { projectGate, repoGate } from '#lib/gates.js';
	import { resource } from '#lib/resource.svelte.js';
	import ErrorNote from './ErrorNote.svelte';
	import FormField from './FormField.svelte';
	import Note from './Note.svelte';
	import StageModal from './StageModal.svelte';
	import TextInput from './TextInput.svelte';

	// Adopt an EXISTING labeled-but-repoless project into GitOps: name and
	// namespaces are cluster facts, so this only creates the repo and stamps the
	// annotations. recover reuses the flow for a lost/moved repo. The backend
	// decides what happens to the repo: its plan is said before anything is made.
	let {
		project,
		namespaces,
		recover = false,
		onclose,
	}: {
		project: string;
		namespaces: string[];
		recover?: boolean;
		onclose: () => void;
	} = $props();

	const LABEL: Record<string, string> = {
		create: 'Create repo',
		reuse: 'Attach existing repo',
		rehome: 'Re-point project',
	};
	const TARGET: Record<string, string> = {
		create: 'Repo to create:',
		reuse: 'Existing repo:',
		rehome: 'Repo after:',
	};

	let owners = $state(''); // space/comma-separated usernames

	const plan = resource(
		() => project,
		(name) => api.planAdoptProject(name),
	);

	const adopt = $derived(
		repoGate({
			repo: recover ? project : undefined,
			namespaces: namespaces.map((namespace) => ({ namespace })),
		}),
	);
	const naming = $derived(projectGate.grantAdmin(namespaces[0] ?? ''));
	const missing = $derived([
		...(adopt.ok ? [] : [adopt.why]),
		...(plan.data ? [] : [plan.failed ? 'The repo cannot be set up' : 'Checking the forge…']),
		...(owners.trim() && !naming.ok ? [naming.why] : []),
	]);
</script>

<StageModal
	title={recover ? `Recover repo for "${project}"` : `Attach repo to "${project}"`}
	label={plan.data ? LABEL[plan.data.action] : 'Attach repo'}
	{missing}
	summary={`Stages ${namespaces.length} namespace annotation${namespaces.length === 1 ? '' : 's'} → platform repo`}
	onsubmit={() => api.adoptProject(project, splitList(owners))}
	{onclose}
>
	{#if plan.data?.action === 'create'}
		<p class="text-ink-soft">
			{recover
				? 'The forge no longer has this repo. Recovering re-creates it empty.'
				: "This project's namespaces are not backed by a git repo. Attaching creates one."}
			Your workloads keep running, and nothing syncs until something merges. Use "Adopt into git" on the
			namespaces before that first merge, so it describes everything they run.
		</p>
	{:else if plan.data?.action === 'reuse'}
		<Note tone="warn">
			This repo already exists. Whatever it holds deploys over the project once the pull request
			merges: check it first.
		</Note>
	{:else if plan.data?.action === 'rehome'}
		<p class="text-ink-soft">
			The repo lives on the current forge under the same name. Recovering re-points the project at
			it: no repo is created, and what it holds syncs once the pull request merges.
		</p>
	{/if}
	<ErrorNote error={plan.error} />
	<div class="rounded border border-line px-3 py-2 text-xs text-ink-muted">
		{#if plan.data}
			{#if plan.data.action === 'rehome'}
				<div>
					<span class="text-ink-faint">Repo today:</span>
					<code class="break-all text-ink-soft">{plan.data.from}</code>
				</div>
			{/if}
			<div class="mt-1">
				<span class="text-ink-faint">{TARGET[plan.data.action]}</span>
				<code class="break-all text-ink-soft">{plan.data.repo}</code>
			</div>
		{/if}
		<div class="mt-1">
			<span class="text-ink-faint">Namespaces:</span>
			<span class="text-ink-soft">{namespaces.join(', ')}</span>
		</div>
	</div>
	<FormField label="Owners (optional)">
		<TextInput bind:value={owners} placeholder="alice bob" data-autofocus />
		<span class="mt-1 block text-[11px] text-ink-faint">
			Usernames granted admin on the project's namespaces (space/comma separated).
		</span>
	</FormField>
</StageModal>
