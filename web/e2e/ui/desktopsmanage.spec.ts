import { expect, login, setScenario, test, type Page } from './fx';

// Managing what git declares of a pool, a desktop made one by one and a
// class: each edited from its form, what is set once shown and kept; each
// deleted through a pull request, its confirm saying what DeskuBe then does,
// typed by name; a desktop no claim holds yet started in git; and a
// desktop opened on each door serving it.

const git = (page: Page) => page.locator('main').getByRole('region', { name: 'Git', exact: true });
const sheet = (page: Page, name: string) => page.getByRole('dialog', { name: `Change ${name}` });
const STAGED = /^Staged into Changes/;

// Each request body sent to path, by method.
function sent(page: Page, method: string, path: string) {
	const bodies: unknown[] = [];
	page.on('request', (r) => {
		if (r.method() === method && new URL(r.url()).pathname === path)
			bodies.push(r.postData() ? r.postDataJSON() : null);
	});
	return bodies;
}

test('a pool is edited from its form, read from git, its name and place set once', async ({
	page,
}) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/eng');
	const bodies = sent(page, 'PUT', '/api/objects/desktoppool/web-prod/eng');
	await git(page).getByRole('button', { name: 'Edit', exact: true }).click();
	const form = sheet(page, 'eng');
	await expect(form.getByLabel('Name', { exact: true })).toHaveValue('eng');
	await expect(form.getByLabel('Name', { exact: true })).toHaveJSProperty('readOnly', true);
	await expect(form).toContainText("Set once: its desktops' names start with it.");
	await expect(form.getByLabel('Project and namespace')).toHaveValue('web-prod');
	await expect(form.getByRole('radiogroup', { name: 'What to create' })).toHaveCount(0);
	await expect(form).toContainText('Changes this file in the');
	await expect(form).toContainText('web-prod/desktop-pools/eng.yaml');
	await form.getByLabel('Seats').fill('6');
	await form.getByLabel('Closed').check();
	await form.getByRole('button', { name: 'Stage changes' }).click();
	await expect(page.getByText(STAGED)).toBeVisible();
	await expect(form).toHaveCount(0);
	expect(bodies).toEqual([
		{
			spec: {
				namespace: 'web-prod',
				name: 'eng',
				class: 'office',
				seats: 6,
				assignment: 'Personal',
				subjects: [{ kind: 'Group', name: 'engineers' }],
				closed: true,
			},
			baseBlob: 'f00d',
		},
	]);
});

test("a desktop's owner and a class's name show as set once; Edit manifest stays beside", async ({
	page,
}) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	const bodies = sent(page, 'PUT', '/api/objects/desktop/web-prod/carol-dev');
	await git(page).getByRole('button', { name: 'Edit', exact: true }).click();
	let form = sheet(page, 'carol-dev');
	await expect(form.getByLabel('Owner')).toHaveValue('carol');
	await expect(form.getByLabel('Owner')).toHaveJSProperty('readOnly', true);
	await expect(form).toContainText(
		'Set once: handing it to someone else is a new desktop under another name, with a fresh home.',
	);
	await form.getByLabel('Running').uncheck();
	await form.getByRole('button', { name: 'Stage changes' }).click();
	await expect(page.getByText(STAGED)).toBeVisible();
	expect(bodies).toEqual([
		{
			spec: {
				namespace: 'web-prod',
				name: 'carol-dev',
				owner: 'carol',
				class: 'office',
				running: false,
			},
			baseBlob: 'f00d',
		},
	]);

	await git(page).getByRole('button', { name: 'Edit manifest' }).click();
	await expect(page.getByRole('dialog').getByLabel('Manifest')).toHaveValue(/owner: carol/);
	await page.keyboard.press('Escape');

	await page.goto('/desktops?tab=classes&class=office');
	const classBodies = sent(page, 'PUT', '/api/objects/desktopclass/cluster/office');
	await git(page).getByRole('button', { name: 'Edit', exact: true }).click();
	form = sheet(page, 'office');
	await expect(form.getByLabel('Name', { exact: true })).toHaveJSProperty('readOnly', true);
	await form.getByLabel('Image').fill('quay.io/example/desktop-office:1.5');
	await form.getByRole('button', { name: 'Stage changes' }).click();
	await expect(page.getByText(STAGED)).toBeVisible();
	expect(classBodies).toEqual([
		{ spec: { name: 'office', image: 'quay.io/example/desktop-office:1.5' }, baseBlob: 'f00d' },
	]);
});

// Typing the name enables the delete, which stages the file's removal.
async function typeAndDelete(page: Page, name: string) {
	const dialog = page.getByRole('dialog', { name: `Delete ${name}` });
	const button = dialog.getByRole('button', { name: 'Delete', exact: true });
	await expect(button).toBeDisabled();
	await dialog.getByLabel(/to confirm/).fill(name);
	await button.click();
	await expect(page.getByText(STAGED)).toBeVisible();
	await expect(dialog).toHaveCount(0);
}

test("a desktop is deleted through git, its owner's home said first", async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	const deletes = sent(page, 'DELETE', '/api/objects/desktop/web-prod/carol-dev');
	await git(page).getByRole('button', { name: 'Delete...' }).click();
	const dialog = page.getByRole('dialog', { name: 'Delete carol-dev' });
	await expect(dialog).toContainText(
		"Deletes carol-dev and its home, carol's files, unless its storage keeps them.",
	);
	await expect(dialog).toContainText('Removes web-prod/desktops/carol-dev.yaml from git');
	await expect(dialog).toContainText(
		'Staged as a pull request: nothing is deleted until it merges.',
	);
	await typeAndDelete(page, 'carol-dev');
	expect(deletes).toEqual([null]);
});

test('a pool holding seats offers its drain first; a free one says none is held', async ({
	page,
}) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/eng');
	const closes = sent(page, 'POST', '/api/objects/desktoppool/web-prod/eng/closed');
	await git(page).getByRole('button', { name: 'Delete...' }).click();
	const dialog = page.getByRole('dialog', { name: 'Delete eng' });
	await expect(dialog).toContainText(
		"Deletes the pool once no seat is held: DeskuBe refuses while desktops are held. Each held desktop's home goes when its claim is given back.",
	);
	await expect(dialog).toContainText('2 seats held now.');
	await dialog.getByRole('button', { name: 'Close it in git' }).click();
	await expect(page.getByText('Closing eng staged. It applies when the PR merges.')).toBeVisible();
	await expect(dialog).toContainText('Closing staged, not proposed');
	expect(closes).toEqual([{ closed: true }]);
	await typeAndDelete(page, 'eng');

	await page.goto('/desktops/team-web/web-prod/pool/lab');
	await git(page).getByRole('button', { name: 'Delete...' }).click();
	const free = page.getByRole('dialog', { name: 'Delete lab' });
	await expect(free).toContainText('No seat is held now.');
	await expect(free.getByRole('button', { name: 'Close it in git' })).toHaveCount(0);
	await typeAndDelete(page, 'lab');
});

test('a class in use says what holds it, and that it waits Terminating', async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops?tab=classes&class=office');
	await git(page).getByRole('button', { name: 'Delete...' }).click();
	const dialog = page.getByRole('dialog', { name: 'Delete office' });
	await expect(dialog).toContainText(
		"The class goes once no desktop names it, a pool's included; until then it stays, Terminating. A pool of it with no desktop then makes none: ClassNotFound.",
	);
	await expect(dialog).toContainText('6 desktops name it, and hold it:');
	await expect(dialog).toContainText('web-prod/eng-7hq2k, of pool eng');
	await expect(dialog).toContainText('web-prod/carol-dev');
	await expect(dialog).toContainText('1 pool name it, holding it only through their desktops:');
	await expect(dialog).toContainText('Others you may not list may name it too.');
	await typeAndDelete(page, 'office');
});

test("a pool's desktop, and one a reader may not delete, offer no delete", async ({ page }) => {
	await setScenario(page, 'desktopsgitviewer');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	await expect(git(page)).toContainText('In git, web-prod/desktops/carol-dev.yaml');
	await expect(git(page).getByRole('button')).toHaveCount(0);
	await setScenario(page, 'desktopsmanage');
	await page.goto('/desktops/team-web/web-prod/desktop/eng-old');
	await expect(git(page).getByRole('button', { name: 'Delete...' })).toHaveCount(0);
});

// Edit and Delete... are also in Actions, where a desktop's acts are: on each
// page and each row, after the acts, the Git card's form and confirm.
const opener = (page: Page, name: string) =>
	page.locator('main').getByRole('button', { name: `Actions for ${name}`, exact: true });
const menu = (page: Page, name: string) =>
	page.getByRole('group', { name: `Actions for ${name}`, exact: true });

test("Edit and Delete... are in each page's Actions, after its acts", async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	await opener(page, 'carol-dev').click();
	let m = menu(page, 'carol-dev');
	await expect(m.getByRole('button')).toHaveText(['Stop', 'Restart...', 'Edit', 'Delete...']);
	await m.getByRole('button', { name: 'Edit', exact: true }).click();
	await expect(m).toHaveCount(0);
	await expect(sheet(page, 'carol-dev').getByLabel('Owner')).toHaveValue('carol');
	await page.keyboard.press('Escape');
	await expect(sheet(page, 'carol-dev')).toHaveCount(0);
	await opener(page, 'carol-dev').click();
	await m.getByRole('button', { name: 'Delete...' }).click();
	let confirm = page.getByRole('dialog', { name: 'Delete carol-dev' });
	await expect(confirm).toContainText('Removes web-prod/desktops/carol-dev.yaml from git');
	await confirm.getByRole('button', { name: 'Cancel' }).click();

	await page.goto('/desktops/team-web/web-prod/pool/eng');
	await opener(page, 'eng').click();
	m = menu(page, 'eng');
	await expect(m.getByRole('button')).toHaveText(['Edit', 'Delete...']);
	await m.getByRole('button', { name: 'Edit', exact: true }).click();
	await expect(sheet(page, 'eng').getByLabel('Seats')).toBeVisible();
	await page.keyboard.press('Escape');
	await expect(sheet(page, 'eng')).toHaveCount(0);
	await opener(page, 'eng').click();
	await m.getByRole('button', { name: 'Delete...' }).click();
	confirm = page.getByRole('dialog', { name: 'Delete eng' });
	await expect(confirm).toContainText('2 seats held now.');
	await confirm.getByRole('button', { name: 'Cancel' }).click();

	await page.goto('/desktops?tab=classes&class=office');
	await opener(page, 'office').click();
	m = menu(page, 'office');
	await expect(m.getByRole('button')).toHaveText(['Edit', 'Delete...']);
	await m.getByRole('button', { name: 'Delete...' }).click();
	await expect(page.getByRole('dialog', { name: 'Delete office' })).toContainText(
		'6 desktops name it, and hold it:',
	);
});

test('each row of desktops, pools and classes carries the same Actions', async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	const byOne = page.locator('main').getByRole('table', { name: 'Desktops made one by one' });
	await byOne.getByRole('button', { name: 'Actions for dana-dev' }).click();
	await expect(menu(page, 'dana-dev').getByRole('button')).toHaveText([
		'Start in git',
		'Restart...',
		'Edit',
		'Delete...',
	]);
	await page.keyboard.press('Escape');
	await byOne.getByRole('button', { name: 'Actions for carol-dev' }).click();
	let m = menu(page, 'carol-dev');
	await m.getByRole('button', { name: 'Edit', exact: true }).click();
	await expect(sheet(page, 'carol-dev').getByLabel('Owner')).toHaveValue('carol');
	await page.keyboard.press('Escape');
	await expect(sheet(page, 'carol-dev')).toHaveCount(0);

	const pools = page.locator('main').getByRole('table', { name: 'Pools' });
	await pools.getByRole('button', { name: 'Actions for lab' }).click();
	await menu(page, 'lab').getByRole('button', { name: 'Delete...' }).click();
	const confirm = page.getByRole('dialog', { name: 'Delete lab' });
	await expect(confirm).toContainText('No seat is held now.');
	await confirm.getByRole('button', { name: 'Cancel' }).click();

	await page.goto('/desktops?tab=classes');
	const classes = page.locator('main').getByRole('table', { name: 'Desktop classes' });
	await classes.getByRole('button', { name: 'Actions for office' }).click();
	m = menu(page, 'office');
	await m.getByRole('button', { name: 'Edit', exact: true }).click();
	await expect(sheet(page, 'office').getByLabel('Name', { exact: true })).toHaveValue('office');
});

test("a pool's desktop offers no Edit or Delete...: Give back stays its act", async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/eng');
	await opener(page, 'eng-7hq2k').click();
	await expect(menu(page, 'eng-7hq2k').getByRole('button')).toHaveText([
		'Stop',
		'Restart...',
		'Give back...',
	]);
	await page.keyboard.press('Escape');
	// One its pool let go of is still DeskuBe's, no repo's.
	await page.goto('/desktops/team-web/web-prod/desktop/eng-old');
	await opener(page, 'eng-old').click();
	await expect(menu(page, 'eng-old').getByRole('button')).toHaveText(['Restart...']);
});

test('a reader sees Edit and Delete... disabled, saying why; a class untold, none', async ({
	page,
}) => {
	await setScenario(page, 'desktopsgitviewer');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	await opener(page, 'carol-dev').click();
	let m = menu(page, 'carol-dev');
	let edit = m.getByRole('button', { name: 'Edit', exact: true });
	let del = m.getByRole('button', { name: 'Delete...' });
	await expect(edit).toBeDisabled();
	await expect(edit).toHaveAttribute('title', 'You may not change desktops in web-prod.');
	await expect(del).toBeDisabled();
	await expect(del).toHaveAttribute('title', 'You may not delete desktops in web-prod.');
	await page.keyboard.press('Escape');

	await page.goto('/desktops/team-web/web-prod');
	await opener(page, 'eng').click();
	m = menu(page, 'eng');
	edit = m.getByRole('button', { name: 'Edit', exact: true });
	del = m.getByRole('button', { name: 'Delete...' });
	await expect(edit).toBeDisabled();
	await expect(edit).toHaveAttribute('title', 'You may not change desktop pools in web-prod.');
	await expect(del).toBeDisabled();
	await expect(del).toHaveAttribute('title', 'You may not delete desktop pools in web-prod.');
	await page.keyboard.press('Escape');

	// Its file is told to who may create classes alone, as on its Git card.
	await page.goto('/desktops?tab=classes');
	await expect(page.locator('main').getByRole('table', { name: 'Desktop classes' })).toBeVisible();
	await expect(opener(page, 'office')).toHaveCount(0);
	await page.goto('/desktops?tab=classes&class=office');
	await expect(git(page)).toContainText('Its file shows to who may change desktop classes');
	await expect(opener(page, 'office')).toHaveCount(0);
	await expect(opener(page, 'eng')).toBeVisible();
});

test('a desktop no claim holds yet is started in git, from Actions', async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/dana-dev');
	const turns = sent(page, 'POST', '/api/objects/desktop/web-prod/dana-dev/running');
	await page.locator('main').getByRole('button', { name: 'Actions for dana-dev' }).click();
	await expect(page.getByText('Applies when its pull request merges.')).toBeVisible();
	await page.getByRole('button', { name: 'Start in git' }).click();
	await expect(
		page.getByText('Power On staged for dana-dev. It applies when the PR merges.'),
	).toBeVisible();
	expect(turns).toEqual([{ running: true }]);
	// Staged, it reads as git will: Stop in git undoes it.
	await page.locator('main').getByRole('button', { name: 'Actions for dana-dev' }).click();
	await expect(page.getByRole('button', { name: 'Stop in git' })).toBeVisible();
	await page.keyboard.press('Escape');

	// Once a claim holds it, Start and Stop act on that claim, as before.
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	await page.locator('main').getByRole('button', { name: 'Actions for carol-dev' }).click();
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeVisible();
	await expect(page.getByRole('button', { name: /^(Start|Stop) in git$/ })).toHaveCount(0);
});

test('a desktop opens on each door serving it, from its page and its Actions', async ({ page }) => {
	await setScenario(page, 'desktopsmanage');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	const main = page.locator('main');
	const open = main.getByRole('link', { name: 'Open', exact: true });
	await expect(open).toHaveAttribute(
		'href',
		'https://desktops.example/desktops/web-prod/carol-dev',
	);
	await expect(open).toHaveAttribute('target', '_blank');
	await expect(open).toHaveAttribute('rel', 'noopener noreferrer');

	await page.goto('/desktops/team-web/web-prod/desktop/dana-dev');
	await expect(main.getByRole('link', { name: 'Open on desktops.example' })).toHaveAttribute(
		'href',
		'https://desktops.example/desktops/web-prod/dana-dev',
	);
	await expect(main.getByRole('link', { name: 'Open on lab.example' })).toHaveAttribute(
		'href',
		'https://lab.example/desktops/web-prod/dana-dev',
	);
	await main.getByRole('button', { name: 'Actions for dana-dev' }).click();
	await expect(page.getByRole('link', { name: 'Open on lab.example' })).toHaveCount(2);
});
