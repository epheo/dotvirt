import { expect, login, setScenario, test } from './fx';

const MERGE_HASH = 'ab12cd34ef' + '0'.repeat(30);

// The /changes review route on its own: PR review state from the forge, the
// merge-in-forge doctrine, and deep-linkability.

test('the PR lane shows checks and approval state, merge stays in the forge', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page.goto('/changes');

	const main = page.locator('main');
	const laneRow = main.getByRole('button', { name: /PR #41/ });
	await expect(laneRow).toBeVisible();
	await expect(main.getByText('Checks passed').first()).toBeVisible();
	await expect(main.getByText('Awaiting 1 approval').first()).toBeVisible();

	// Selecting the PR reviews its diff here and offers exactly one action: the
	// forge deep link. No in-app merge button exists.
	await laneRow.click();
	await expect(main.getByText('12Gi', { exact: true })).toBeVisible();
	await expect(main.getByText('yours')).toBeVisible();
	const link = main.getByRole('link', { name: /Open PR to approve and merge/ });
	await expect(link).toBeVisible();
	await expect(link).toHaveAttribute('href', /pulls\/41/);
	await expect(main.getByRole('button', { name: /^Merge/ })).toHaveCount(0);
	await expect(main.getByText(/Approval and merge happen in the forge/)).toBeVisible();

	// A colleague's PR is in the lane too, attributed; the Mine filter hides it.
	const bobs = main.getByRole('button', { name: /PR #42/ });
	await expect(bobs).toContainText('by bob');
	await bobs.click();
	await expect(main.getByText('by bob').last()).toBeVisible();
	await expect(main.getByText('Excluded', { exact: true })).toBeVisible();
	await main.getByRole('button', { name: 'Mine', exact: true }).click();
	await expect(bobs).toHaveCount(0);
	await expect(laneRow).toBeVisible();
	await main.getByRole('button', { name: 'All', exact: true }).click();
	await expect(bobs).toBeVisible();
});

test('a PR from a fork is reviewed in the forge, and leaves no VM waiting', async ({ page }) => {
	await setScenario(page, 'forkpr');
	await login(page);
	await page.goto('/changes');

	// Its row links the forge: it has no branch here to render.
	const main = page.locator('main');
	const fork = main.getByRole('link', { name: /PR #43/ });
	await expect(fork).toHaveAttribute('href', /pulls\/43/);
	await expect(main.getByText('by mallory')).toBeVisible();
	await expect(main.getByRole('button', { name: /PR #43/ })).toHaveCount(0);

	// In review opens on the first PR the app reviews, past the fork's.
	const note = 'This pull request has no branch in this repository; review it in the forge.';
	await page.goto('/changes?tab=review');
	await expect(main.getByText('Excluded', { exact: true })).toBeVisible();
	await expect(main.getByText(note)).toHaveCount(0);

	// Reached by URL, the fork's review says where it is.
	await page.goto('/changes?project=team-db&pr=43');
	await expect(main.getByText(note)).toBeVisible();

	// The VM's Changes tab settles without a review it will never load.
	await page.goto('/vm/db-prod/db-1?tab=changes');
	await expect(main.getByText('No open pull request touches this VM.')).toBeVisible();
});

test('a branch pushed without a pull request keeps its link to open one', async ({ page }) => {
	await setScenario(page, 'pushedbranch');
	await login(page);
	await page.goto('/changes?tab=review');

	const main = page.locator('main');
	await expect(main.getByText('dotvirt/proposed/admin/team-web', { exact: true })).toBeVisible();
	await expect(main.getByRole('link', { name: 'Open the pull request' })).toHaveAttribute(
		'href',
		/compare\/main\.\.\.dotvirt\/proposed\/admin\/team-web$/,
	);
	// The draft holds it until a PR carries it: nothing to dismiss.
	await expect(main.getByRole('button', { name: 'Dismiss' })).toHaveCount(0);

	// The Staged tab says the next step is the forge's, not a propose.
	await page.goto('/changes?tab=staged');
	await expect(main.getByText(/^Pushed to dotvirt\/proposed\/admin\/team-web\./)).toBeVisible();
	await expect(main.getByRole('link', { name: 'Open the pull request' })).toHaveAttribute(
		'href',
		/compare\/main\.\.\./,
	);
});

test('the route explains the write model when nothing is in flight', async ({ page }) => {
	await setScenario(page, 'empty');
	await login(page);
	await page.goto('/changes');
	await expect(page.locator('main').getByText('Nothing in flight.')).toBeVisible();
});

test('a past change reviews like a staged one and reverts as a new PR', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page.goto('/changes');

	const main = page.locator('main');
	await main.getByRole('link', { name: /^History/ }).click();
	await main.getByRole('button', { name: /^team-web$/ }).click();
	// A forge merge is named by the PR it merged, not the merge boilerplate.
	const row = main.getByRole('button', { name: /web-2: add data disk/ });
	await expect(row).toBeVisible();
	await row.click();

	await expect(main.getByRole('link', { name: /PR #40/ })).toHaveAttribute('href', /pulls\/40/);
	await expect(main.getByText(/data \(50Gi\)/)).toBeVisible();

	// Undo confirms in a dialog and yields a pull request, never a direct change.
	await main.getByRole('button', { name: 'Undo this change' }).click();
	const dialog = page.getByRole('dialog', { name: /Undo this change/ });
	await expect(dialog.getByText(/web-2: add data disk/)).toBeVisible();
	await dialog.getByRole('button', { name: 'Open pull request' }).click();
	await expect(dialog).toHaveCount(0);
	// The stepper and the note both link the revert PR.
	await expect(main.getByRole('link', { name: /PR #78/ }).first()).toHaveAttribute(
		'href',
		/pulls\/78/,
	);
	await expect(main.getByText(/Approve and merge it in the forge/)).toBeVisible();
});

test('a review is deep-linkable, and the VM page links its own history', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page.goto(`/changes?project=team-web&commit=${MERGE_HASH}`);

	const main = page.locator('main');
	// The commit is under review without a click, its project history open beside it.
	await expect(main.getByText(/data \(50Gi\)/)).toBeVisible();
	await expect(main.getByRole('button', { name: /web-2: add data disk/ })).toBeVisible();
	// The manifest reads as a text diff of the two committed sides.
	await main.getByText('Manifest diff').click();
	await expect(main.getByText(/^\+\s+- name: data$/)).toBeVisible();
	await expect(main.getByText(/^-\s+/)).toHaveCount(0);
	// Selecting a PR moves the URL with it.
	await main.getByRole('link', { name: /^In review/ }).click();
	await main.getByRole('button', { name: /PR #41/ }).click();
	await expect(page).toHaveURL(/\/changes\?project=team-db&pr=41$/);

	// The VM's Changes tab lists its versions; each title opens the same review.
	await page.goto('/vm/web-prod/web-2?tab=changes');
	const row = page.locator('main').getByRole('link', { name: /web-2: add data disk/ });
	await expect(row).toBeVisible();
	await row.click();
	await expect(page).toHaveURL(new RegExp(`/changes\\?project=team-web&commit=${MERGE_HASH}$`));
	await expect(page.locator('main').getByText(/data \(50Gi\)/)).toBeVisible();
});

test('one job per tab: the page opens on what waits and says so', async ({ page }) => {
	await setScenario(page, 'drift');
	await login(page);
	await page.goto('/changes');

	const main = page.locator('main');
	// A staged draft opens on Staged; the header names the refused merge and
	// where to deal with it.
	await expect(main.getByRole('link', { name: /^Staged\s*1$/ })).toHaveAttribute(
		'aria-current',
		'page',
	);
	await expect(main.getByText(/The cluster refused the last merge in team-web/)).toBeVisible();
	await expect(main.getByText('1 staged, 0 in review, 2 projects')).toBeVisible();
	await main.getByRole('link', { name: 'Open history' }).click();
	await expect(page).toHaveURL(/\/changes\/team-web\?tab=history$/);
	await expect(main.getByRole('button', { name: /web-2: add data disk/ })).toBeVisible();
	// Unstage and discard say what they drop before anything is sent.
	await main.getByRole('link', { name: /^Staged/ }).click();
	await expect(main.getByText(/Drops this change from the team-web draft/)).toBeVisible();
	await main.getByRole('button', { name: 'Discard all' }).click();
	await expect(
		main.getByText('Drops every staged change in team-web. Nothing reaches git.'),
	).toBeVisible();
	await main.getByRole('button', { name: 'Keep' }).click();
});

test('at scale, history pages its projects and the tree folds', async ({ page }) => {
	test.setTimeout(90_000);
	await setScenario(page, 'scale');
	await login(page);
	await page.goto('/changes?tab=history');

	const main = page.locator('main');
	const aside = page.locator('aside');
	await expect(main.getByRole('navigation', { name: 'Pages' })).toContainText('Showing 1-50 of 53');
	await main.getByLabel('Find a project').fill('team-w');
	await expect(main.getByRole('button', { name: /^team-web$/ })).toBeVisible();
	await expect(main.getByRole('button', { name: /^analytics$/ })).toHaveCount(0);
	// The rail keeps what is in flight and folds the rest; an open namespace
	// lists its first VMs.
	await expect(aside.getByRole('button', { name: '47 more projects' })).toBeVisible();
	await aside.locator('a[href="/changes/team-web?tab=history"]').click();
	await aside.locator('a[href="/changes/team-web/web-prod?tab=history"]').click();
	await expect(aside.getByRole('link', { name: /^\d+ more VMs$/ })).toBeVisible();
});

test('a failed drafts read says so in the Staged card and retries', async ({ page }) => {
	await setScenario(page, 'draftsdown');
	await login(page);
	await page.goto('/changes');
	const main = page.locator('main');
	await expect(
		main.getByText(/Could not read your staged changes: drafts unavailable/),
	).toBeVisible();
	await expect(main.getByRole('button', { name: 'Retry' })).toBeEnabled();
	await expect(main.getByText('Nothing staged')).toHaveCount(0);
});

test('a platform stager without platform read reviews their own platform PRs', async ({ page }) => {
	await setScenario(page, 'platstager');
	await login(page);
	await page.goto('/changes/platform?tab=review');
	const main = page.locator('main');
	// The tree reaches the platform through the caller's own PRs.
	await expect(page.locator('aside').getByRole('link', { name: /^platform/ })).toBeVisible();

	await main.getByRole('button', { name: /PR #7/ }).click();
	await expect(main.getByText('dc-vlan-120').first()).toBeVisible();
	await expect(main.getByText('yours')).toBeVisible();

	// Changed outside the console: the server's answer is the review, with nothing to retry.
	await main.getByRole('button', { name: /PR #8/ }).click();
	await expect(
		main.getByText('Pull request #8 changed outside the console since you proposed it.'),
	).toBeVisible();
	await expect(main.getByText('A platform administrator can review it.')).toBeVisible();
	await expect(main.getByRole('button', { name: 'Retry' })).toHaveCount(0);
	await expect(main.getByRole('link', { name: /Open PR to approve and merge/ })).toHaveAttribute(
		'href',
		/platform\/pulls\/8/,
	);

	// History stays the readers'; it says so and points back at the PRs.
	await page.goto('/changes/platform?tab=history');
	await expect(main.getByText("You cannot read the platform's history.")).toBeVisible();
	await expect(main.getByText('Pick a change')).toHaveCount(0);
	await main.getByRole('link', { name: '2 pull requests in review' }).click();
	await expect(main.getByRole('button', { name: /PR #7/ })).toBeVisible();
});

test('a caller who sees part of a project reads its history one namespace at a time', async ({
	page,
}) => {
	await setScenario(page, 'partialrepo');
	// From before sign-in: the landing page's own reads count too.
	const refused: string[] = [];
	page.on('response', (r) => {
		if (r.status() === 403) refused.push(r.url());
	});
	await login(page);
	const main = page.locator('main');

	// The summary's change card places a merge against its project's whole
	// history, which this caller may not read: the row settles without that
	// state, and nothing was asked.
	await page.goto('/compute');
	const merge = main.getByRole('listitem').filter({ hasText: 'PR #40' });
	await expect(merge).toHaveAttribute('aria-busy', 'false');
	expect(refused).toEqual([]);

	// The project's whole history is not asked for: its lane points at the namespace.
	await page.goto('/changes/team-web?tab=history');
	await expect(main.getByText('You may not read all of team-web.')).toBeVisible();
	await expect(main.getByText('Pick a change')).toHaveCount(0);
	await main.getByRole('link', { name: 'web-prod', exact: true }).click();
	await expect(page).toHaveURL(/\/changes\/team-web\/web-prod\?tab=history$/);

	// The namespace lists its commits by who made them; none opens a review that
	// reads the whole repo.
	await expect(main.getByText('Change by admin')).toHaveCount(2);
	await expect(main.getByText('web-2: add data disk')).toHaveCount(0);
	await expect(main.getByRole('button', { name: /Change by admin/ })).toHaveCount(0);
	await expect(main.getByText('You may not read all of team-web.')).toBeVisible();

	// A deep link to one says the same instead of asking.
	await page.goto(`/changes?project=team-web&commit=${MERGE_HASH}`);
	await expect(
		main.getByText("A past change's review and its Undo read everything in team-web's repo."),
	).toBeVisible();

	// The VM's versions still restore and open their own diffs; their titles
	// and reviews read the whole repo.
	await page.goto('/vm/web-prod/web-2?tab=changes');
	await expect(main.getByText('Change by admin')).toHaveCount(2);
	await expect(main.getByText('web-2: add data disk')).toHaveCount(0);
	await expect(main.getByRole('link', { name: /Change by admin/ })).toHaveCount(0);
	await expect(main.getByRole('button', { name: 'Diff', exact: true })).toHaveCount(2);
	await expect(main.getByRole('button', { name: 'Restore this version' })).toBeVisible();
	expect(refused).toEqual([]);
});

// A commit may change several objects of one file, so its diff reads the
// whole repo; one object's own change in it reads that object alone.
test("a caller who sees part of a project opens an object's own change, never its title", async ({
	page,
}) => {
	await setScenario(page, 'partialrepo');
	const refused: string[] = [];
	page.on('response', (r) => {
		if (r.status() === 403) refused.push(r.url());
	});
	const opened: string[] = [];
	page.on('request', (r) => {
		if (/\/history\/[0-9a-f]{40}$/.test(new URL(r.url()).pathname)) opened.push(r.url());
	});
	await login(page);
	const main = page.locator('main');

	await page.goto('/vm/web-prod/web-2?tab=changes');
	const diffs = main.getByRole('button', { name: 'Diff', exact: true });
	await diffs.first().click();
	await expect(main.getByText(/data \(50Gi\)/)).toBeVisible();
	await main.getByText('Manifest diff').click();
	await expect(main.getByText(/^\+\s+- name: data$/)).toBeVisible();
	await main.getByRole('button', { name: 'Hide diff' }).click();
	await expect(main.getByText(/data \(50Gi\)/)).toHaveCount(0);
	// Opened again, it is the answer already loaded.
	await diffs.first().click();
	await expect(main.getByText(/data \(50Gi\)/)).toBeVisible();
	await expect(main.getByText('web-2: add data disk')).toHaveCount(0);
	expect(opened.filter((u) => u.includes('/api/vms/web-prod/web-2/history/'))).toHaveLength(1);

	await page.goto('/networking/web-prod/web-net?tab=history');
	await expect(main.getByText('Change by admin')).toHaveCount(2);
	await main.getByRole('button', { name: 'Diff', exact: true }).first().click();
	await expect(
		main.getByText('Moved from web-prod/web-net.yaml to web-prod/networks/web-net.yaml.'),
	).toBeVisible();
	await main.getByRole('button', { name: 'Diff', exact: true }).last().click();
	await main.getByText('Manifest diff').click();
	await expect(main.getByText(/^\+.*10\.0\.0\.0\/16/)).toBeVisible();
	await expect(main.getByText(/Attach two VMs|Move web-net/)).toHaveCount(0);
	expect(refused).toEqual([]);
});

// A file may declare objects of several namespaces: its download and its
// manifest editor hand a reader of one of them its own document alone, and a
// reader of the whole repo the file.
for (const [scenario, whole] of [
	['partialrepo', false],
	['base', true],
] as const) {
	test(`a ${whole ? 'reader of the whole repo' : 'caller who sees part of a project'} downloads and edits ${whole ? "an object's file" : "an object's own document"}`, async ({
		page,
	}) => {
		await setScenario(page, scenario);
		await login(page);
		const main = page.locator('main');

		await page.goto('/vm/web-prod/web-2?tab=configure');
		await main.getByRole('button', { name: 'Source & sync' }).click();
		const [file] = await Promise.all([
			page.waitForEvent('download'),
			main.getByRole('link', { name: /Download manifest/ }).click(),
		]);
		const vm = Buffer.concat(await (await file.createReadStream()).toArray()).toString();
		expect(vm).toContain('name: data');
		expect(vm.includes('web-canary')).toBe(whole);

		await page.goto('/networking?tab=firewall');
		await main
			.locator('li', { hasText: 'allow-https' })
			.getByRole('button', { name: 'Edit', exact: true })
			.click();
		const manifest = page.getByRole('dialog').getByLabel('Manifest');
		await expect(manifest).toHaveValue(/name: allow-https/);
		expect((await manifest.inputValue()).includes('web-canary')).toBe(whole);
	});

	// An object's history lists a merge that changed only another object of
	// its file to a reader of the whole repo alone: anyone else would learn who
	// changed what they may not read, and when.
	test(`a ${whole ? 'reader of the whole repo' : 'caller who sees part of a project'} gets ${whole ? "every merge to an object's file" : 'only the merges that changed the object'}`, async ({
		page,
	}) => {
		await setScenario(page, scenario);
		await login(page);
		const main = page.locator('main');

		await page.goto('/networking/web-prod/web-net?tab=history');
		await expect(main.getByText(`Showing ${whole ? 3 : 2} versions.`)).toBeVisible();
		const neighbour = main.locator('li', {
			hasText: whole ? 'Widen canary-net' : 'Change by carol',
		});
		await expect(neighbour).toHaveCount(whole ? 1 : 0);
		if (whole) {
			await neighbour.getByRole('button', { name: 'Diff', exact: true }).click();
			await expect(
				main.getByText("This change touched web-net's file, not web-net."),
			).toBeVisible();
		}
	});

	// A staged edit or restore of an object reviews, to a reader of it alone,
	// its own document on either side: never the text beside it in its file,
	// as it is now or as the restored version held it.
	test(`a ${whole ? 'reader of the whole repo' : 'caller who sees part of a project'} reviews ${whole ? "an object's file" : "an object's own document"} in a staged edit and restore`, async ({
		page,
	}) => {
		await setScenario(page, scenario);
		await login(page);
		const main = page.locator('main');
		const manifestDiff = async () => {
			await page.goto('/changes/team-web');
			await main.getByText('Manifest diff').click();
		};

		await page.goto('/networking?tab=firewall');
		const rule = main.locator('li', { hasText: 'allow-https' }).first();
		await rule.getByRole('button', { name: 'Edit', exact: true }).click();
		const dialog = page.getByRole('dialog');
		const manifest = dialog.getByLabel('Manifest');
		await expect(manifest).toHaveValue(/port: 443/);
		// Only a reader of the file sees, and so edits, the text beside the rule.
		const read = await manifest.inputValue();
		await manifest.fill(
			read.replace('port: 443', 'port: 444').replace('8443 rule', '8443 rule, reviewed'),
		);
		await dialog.getByRole('button', { name: 'Stage edit' }).click();
		await expect(dialog).toHaveCount(0);
		await manifestDiff();
		await expect(main.getByText(/^\+\s+- port: 444$/)).toBeVisible();
		await expect(main.getByText(/web-canary/)).toHaveCount(whole ? 2 : 0);

		await page.goto('/networking?tab=firewall');
		await rule.getByRole('button', { name: 'History', exact: true }).click();
		await rule.getByRole('button', { name: 'Restore this version' }).last().click();
		await expect(page.getByText(/Restore of allow-https to c39c39c3 staged/)).toBeVisible();
		await manifestDiff();
		await expect(main.getByText('version c39c39c3')).toBeVisible();
		await expect(main.getByText(/^\+\s+- port: 8443$/)).toBeVisible();
		await expect(main.getByText(/web-canary/)).toHaveCount(whole ? 2 : 0);
	});
}

// A merge's title speaks for every file it changed, so an object's history
// shows it only to who reads the whole repo; anyone else learns who changed
// the object and when.
test("a reader of the whole repo sees an object's merges by title and pull request", async ({
	page,
}) => {
	await setScenario(page, 'base');
	await login(page);
	const main = page.locator('main');
	await page.goto('/vm/web-prod/web-2');
	await expect(main.getByText('Last change: web-2: add data disk')).toBeVisible();
	await page.goto('/networking/web-prod/web-net');
	await expect(main.getByRole('link', { name: '#42 Attach two VMs to web-net' })).toBeVisible();
	await expect(main.getByText(/Merged .* by admin/).first()).toBeVisible();
});

test("a caller who sees part of a project gets who changed an object, never the merge's title", async ({
	page,
}) => {
	await setScenario(page, 'partialrepo');
	await login(page);
	const main = page.locator('main');
	await page.goto('/vm/web-prod/web-2');
	await expect(main.getByText('Last change by admin')).toHaveAttribute(
		'title',
		/only readers of the whole repo see it/,
	);
	await expect(main.getByText(/web-2: add data disk/)).toHaveCount(0);
	await page.goto('/networking/web-prod/web-net');
	await expect(main.getByText('Change by admin')).toHaveCount(2);
	await expect(main.getByText(/Attach two VMs|Move web-net/)).toHaveCount(0);
	await expect(main.getByRole('link', { name: /#4\d/ })).toHaveCount(0);
});

// A pull request's title, number and link speak for every file it changes,
// so another's reach only who reads the whole repo.
test('a reader of the whole repo gets every pull request and merge, by title', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page.getByRole('button', { name: /^Recent tasks/ }).click();
	const rows = page.locator('section').getByRole('row');
	await expect(rows.filter({ hasText: 'web-prod: open 8443 to web-1' })).toContainText('bob');
	await expect(rows.filter({ hasText: 'web-1: exclude from the balancer' })).toContainText('bob');
	await expect(rows.filter({ hasText: 'web-2: add data disk' })).toContainText('admin');
	await page.goto('/vm/web-prod/web-1?tab=changes');
	await expect(
		page
			.locator('main')
			.getByText(/PR #42/)
			.first(),
	).toBeVisible();
});

test('a caller who may not list a kind the repo holds gets only their own pull requests and merges there', async ({
	page,
}) => {
	await setScenario(page, 'kindrepo');
	await login(page);
	// What this page asks; the sign-in landing's own reads carry its referer.
	const asked: string[] = [];
	page.on('request', (r) => {
		if (/\/changes/.test(r.headers()['referer'] ?? '')) asked.push(r.url());
	});
	const main = page.locator('main');
	const theirs = /PR #4[2-9]|PR #39|exclude from the balancer|open 8443/;

	// No namespace of team-web opens its history, so the lane names no namespace to try.
	await page.goto('/changes/team-web?tab=history');
	await expect(main.getByText('Its repo holds kinds you may not list.')).toBeVisible();
	await expect(main.getByRole('link', { name: 'web-prod', exact: true })).toHaveCount(0);

	// Another's PR there is not in the lane; the caller's own still reviews here.
	await page.goto('/changes?tab=review');
	await main.getByRole('button', { name: /PR #41/ }).click();
	await expect(page).toHaveURL(/\/changes\?project=team-db&pr=41$/);
	await expect(main.getByText(theirs)).toHaveCount(0);

	// A deep link to it finds nothing to name, and asks nothing.
	await page.goto('/changes?project=team-web&pr=42');
	await expect(main.getByRole('button', { name: /PR #41/ })).toBeVisible();
	await expect(main.getByText(theirs)).toHaveCount(0);
	expect(asked.filter((u) => /\/api\/projects\/team-web\//.test(u))).toEqual([]);

	// The VM it touches shows none of it either.
	await page.goto('/vm/web-prod/web-1?tab=changes');
	await expect(main.getByText('No open pull request touches this VM.')).toBeVisible();
	await expect(main.getByText(theirs)).toHaveCount(0);

	// Recent tasks keeps their own merge, titled; another's is gone.
	await page.getByRole('button', { name: /^Recent tasks/ }).click();
	const rows = page.locator('section').getByRole('row');
	await expect(rows.filter({ hasText: 'web-2: add data disk' })).toContainText('admin');
	await expect(rows.filter({ hasText: theirs })).toHaveCount(0);
});
