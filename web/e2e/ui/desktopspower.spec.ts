import { expect, login, setScenario, test } from './fx';

// A desktop made one by one runs as git declares it, unless its owner's claim
// stops it on top, or DeskuBe does with no claim holding it. Its page says
// which, and the step that turns it on: git, through a pull request; the
// claim, now, from Actions; or its owner.

const power = (page: import('@playwright/test').Page) =>
	page.locator('main').getByRole('region', { name: 'Power', exact: true });
const actions = (page: import('@playwright/test').Page, desktop: string) =>
	page.locator('main').getByRole('button', { name: `Actions for ${desktop}` });
const open = (page: import('@playwright/test').Page, desktop: string) =>
	page.goto(`/desktops/team-web/web-prod/desktop/${desktop}`);

test('each desktop says how git, its owner claim and DeskuBe power it, and what turns it on', async ({
	page,
}) => {
	await setScenario(page, 'desktopspower');
	await login(page);
	for (const [desktop, rows, why, button] of [
		[
			'carol-dev',
			[/In git\s*On/, /Owner's claim\s*Running, claim carol/],
			"On in git, and on carol's claim.",
			'Turn off in git',
		],
		[
			'erin-dev',
			[/In git\s*Off/, /Owner's claim\s*Running, claim erin/],
			'Off in git. Turn it on in git: it starts once the PR merges.',
			'Turn on in git',
		],
		[
			'frank-dev',
			[/In git\s*On/, /Owner's claim\s*Stopped, claim frank, last used 4\dm ago/],
			"On in git, and stopped on frank's claim. Start it from Actions, on frank's claim: it runs now.",
			'Turn off in git',
		],
		[
			'gina-dev',
			[/In git\s*On/, /Owner's claim\s*None/, /Stopped by DeskuBe\s*3h \d+m ago/],
			'On in git, and DeskuBe stopped it with no claim holding it. Stopped while idle: gina starts it from the portal.',
			'Turn off in git',
		],
	] as const) {
		await open(page, desktop);
		const card = power(page);
		for (const row of rows) await expect(card).toContainText(row);
		await expect(card).toContainText(why);
		await expect(card.getByRole('button', { name: button })).toBeVisible();
	}
	// A claim stopping the desktop says so itself: DeskuBe's record of it is
	// no stop of its own.
	await open(page, 'frank-dev');
	await expect(power(page)).not.toContainText('Stopped by DeskuBe');
});

test('turning a desktop on or off in git stages it as a pull request, as a VM power change', async ({
	page,
}) => {
	await setScenario(page, 'desktopspower');
	await login(page);
	await open(page, 'carol-dev');
	const sent: unknown[] = [];
	page.on('request', (r) => {
		if (new URL(r.url()).pathname === '/api/objects/desktop/web-prod/carol-dev/running')
			sent.push(r.postDataJSON());
	});
	const card = power(page);
	await card.getByRole('button', { name: 'Turn off in git' }).click();
	await expect(
		page.getByText('Power Off staged for carol-dev. It applies when the PR merges.'),
	).toBeVisible();
	// What runs is unchanged until the merge; the change waits to be proposed.
	await expect(card).toContainText(/In git\s*On\s*Off staged, not proposed/);
	await card.getByRole('button', { name: 'Off staged, not proposed' }).click();
	await expect(page.getByRole('dialog')).toContainText('carol-dev');
	await page.keyboard.press('Escape');
	// Turned on again, it is what git declares: nothing stays staged.
	await card.getByRole('button', { name: 'Turn on in git' }).click();
	await expect(
		page.getByText('carol-dev already matches git; nothing is staged for it.'),
	).toBeVisible();
	await expect(card.getByRole('button', { name: /staged, not proposed/ })).toHaveCount(0);
	await expect(card.getByRole('button', { name: 'Turn off in git' })).toBeVisible();
	expect(sent).toEqual([{ running: false }, { running: true }]);

	await open(page, 'erin-dev');
	await power(page).getByRole('button', { name: 'Turn on in git' }).click();
	await expect(
		page.getByText('Power On staged for erin-dev. It applies when the PR merges.'),
	).toBeVisible();
	await expect(power(page)).toContainText(
		'Off in git. Propose the change staged: it starts once the PR merges.',
	);
});

test("the owner's claim starts and stops it now, from Actions, and is never released", async ({
	page,
}) => {
	await setScenario(page, 'desktopspower');
	await login(page);
	await open(page, 'frank-dev');
	const bodies: unknown[] = [];
	page.on('request', (r) => {
		if (/\/api\/desktops\/web-prod\/frank-dev\/(start|stop)$/.test(new URL(r.url()).pathname))
			bodies.push(r.postDataJSON());
	});
	await actions(page, 'frank-dev').click();
	await expect(page.getByRole('button', { name: 'Give back...' })).toHaveCount(0);
	await page.getByRole('button', { name: 'Start', exact: true }).click();
	await expect(page.getByText('Start requested for frank-dev.')).toBeVisible();
	await expect(power(page)).toContainText(/Owner's claim\s*Running, claim frank/);
	await expect(power(page)).toContainText("On in git, and on frank's claim.");
	await actions(page, 'frank-dev').click();
	await page.getByRole('button', { name: 'Stop', exact: true }).click();
	await expect(page.getByText('Stop requested for frank-dev.')).toBeVisible();
	await expect(power(page)).toContainText(/Owner's claim\s*Stopped, claim frank/);
	const sent = { claim: 'frank', uid: 'uid-frank' };
	expect(bodies).toEqual([sent, sent]);
});

test('with no claim holding it, Actions turns it in git and says only its owner starts it; one not in git says whose claim does', async ({
	page,
}) => {
	await setScenario(page, 'desktopspower');
	await login(page);
	await open(page, 'gina-dev');
	await actions(page, 'gina-dev').click();
	// Git already says on, and only gina's claim starts it: no Start, and why.
	await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Start in git' })).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Stop in git' })).toBeEnabled();
	await expect(page.getByText('Applies when its pull request merges.')).toBeVisible();
	const idle = 'Stopped while idle: gina starts it from the portal.';
	await expect(page.getByText(idle)).toHaveCount(2);
	await page.keyboard.press('Escape');
	await expect(power(page).getByText(idle)).toBeVisible();

	// With no owner yet, it starts once one opens it.
	await open(page, 'hal-dev');
	const none = 'Stopped while idle; it starts once its owner opens it.';
	await expect(power(page)).toContainText(none);
	await actions(page, 'hal-dev').click();
	await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Stop in git' })).toBeEnabled();
	await expect(page.getByText(none)).toHaveCount(2);
	await page.keyboard.press('Escape');

	await setScenario(page, 'desktopsgit');
	await page.goto('/desktops/team-db/db-prod/desktop/ops-desk');
	await actions(page, 'ops-desk').click();
	const start = page.getByRole('button', { name: 'Start', exact: true });
	await expect(start).toBeDisabled();
	await expect(start).toHaveAttribute(
		'title',
		"No claim of dave's holds this desktop: their claim starts and stops it.",
	);
});

test('a claim act is held to the claim seen when its menu opened', async ({ page }) => {
	await setScenario(page, 'desktopspower');
	await login(page);
	await open(page, 'frank-dev');
	let sent: unknown;
	page.on('request', (r) => {
		if (new URL(r.url()).pathname.endsWith('/frank-dev/start')) sent = r.postDataJSON();
	});
	await actions(page, 'frank-dev').click();
	// Meanwhile frank deleted his claim and made another under its name.
	await setScenario(page, 'desktopspowerreclaimed');
	await page.getByRole('button', { name: 'Start', exact: true }).click();
	await expect(
		page.getByText('claim frank no longer holds frank-dev: look at it again'),
	).toBeVisible();
	expect(sent).toEqual({ claim: 'frank', uid: 'uid-frank' });
	await expect(power(page)).toContainText(/Owner's claim\s*Stopped, claim frank/);
});

test('a reader who may change none is told who may, and acts on nothing', async ({ page }) => {
	await setScenario(page, 'desktopspowerviewer');
	await login(page);
	await open(page, 'erin-dev');
	const card = power(page);
	await expect(card).toContainText('Off in git. A project admin turns it on in git.');
	await expect(card.getByRole('button')).toHaveCount(0);
	await open(page, 'frank-dev');
	await actions(page, 'frank-dev').click();
	const start = page.getByRole('button', { name: 'Start', exact: true });
	await expect(start).toBeDisabled();
	await expect(start).toHaveAttribute(
		'title',
		"You may not start or stop others' desktops in web-prod.",
	);
});
