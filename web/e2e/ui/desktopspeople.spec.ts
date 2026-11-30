import { expect, login, setScenario, test } from './fx';
import type { Page, Request } from '@playwright/test';
import { FirstDesktopClassImage } from '../../src/lib/model.gen';

// Who may claim a pool, and a desktop's owner, are picked: whom the project
// grants in git first, then the cluster's users and groups as a name is
// typed, where the cluster serves them and the caller may list them, else a
// typed name said unchecked. With no class yet, a class author adds
// DeskuBe's own in one click. Stage says one reason when it waits: the
// guard, the place, a class, who, then the fields.

const sheet = (page: Page) => page.getByRole('dialog');
const posted = (page: Page, path: string) =>
	page.waitForRequest(
		(r) =>
			r.method() === 'POST' && new URL(r.url()).pathname === path && !r.url().includes('dryRun'),
	);
const searches = (page: Page) => {
	const seen: Request[] = [];
	page.on('request', (r) => {
		if (new URL(r.url()).pathname === '/api/people/search') seen.push(r);
	});
	return seen;
};

async function newPool(page: Page) {
	await page.goto('/desktops/team-web');
	await page.locator('main').getByRole('button', { name: 'New pool' }).click();
	await expect(sheet(page).getByRole('heading', { name: 'New desktop pool' })).toBeVisible();
	return sheet(page);
}

test('who may claim one is picked from the project, then the cluster, as chips', async ({
	page,
}) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	const asked = searches(page);
	const s = await newPool(page);

	const who = s.getByLabel('Who may claim one', { exact: true });
	await who.click();
	const project = s.getByRole('list', { name: 'In this project' });
	await expect(project.getByRole('button')).toHaveText([
		/designers\s*4 members, edit/,
		/web-admins\s*2 members, admin/,
		/alice\s*admin/,
		/dana\s*edit/,
	]);
	await s.getByRole('button', { name: 'Add group designers' }).click();
	const picked = s.getByRole('list', { name: 'Who may claim one: picked' });
	await expect(picked.getByRole('listitem')).toHaveText([/designers\s*4 members/]);
	await expect(project.getByRole('button', { name: 'Add group designers' })).toHaveCount(0);

	// A burst of keys asks the cluster once, the closest names first.
	await who.pressSequentially('car', { delay: 20 });
	const elsewhere = s.getByRole('list', { name: 'Elsewhere on the cluster' });
	await expect(elsewhere.getByRole('button')).toHaveText([
		/carla\s*Carla Diaz/,
		/carol\s*Carol Chen/,
		/oscar\s*Oscar Carver/,
	]);
	expect(asked.map((r) => new URL(r.url()).search)).toEqual(['?q=car&kind=Group&kind=User']);
	await elsewhere.getByRole('button', { name: 'Add user carol' }).click();
	await expect(who).toHaveValue('');
	await expect(picked.getByRole('listitem')).toHaveText([/designers/, /carol/]);

	await s.getByRole('button', { name: 'Remove designers' }).click();
	await expect(picked.getByRole('listitem')).toHaveText([/carol/]);

	await s.getByLabel('Name', { exact: true }).fill('design');
	await s.getByLabel('Class', { exact: true }).selectOption('office');
	const body = posted(page, '/api/desktoppools');
	await s.getByRole('button', { name: 'Stage pool' }).click();
	expect((await body).postDataJSON()).toMatchObject({
		subjects: [{ kind: 'User', name: 'carol' }],
	});
	await expect(page.getByText(/Staged into Changes/)).toBeVisible();
});

test("a desktop's owner is one user, a new pick replacing the last", async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await page.locator('main').getByRole('button', { name: 'New desktop' }).click();
	const s = sheet(page);
	const owner = s.getByLabel('Owner', { exact: true });
	await owner.click();
	await expect(s.getByRole('list', { name: 'In this project' }).getByRole('button')).toHaveText([
		/alice/,
		/dana/,
	]);
	await s.getByRole('button', { name: 'Pick user alice' }).click();
	await owner.fill('dan');
	await s.getByRole('button', { name: 'Pick user dana' }).click();
	const picked = s.getByRole('list', { name: 'Owner: picked' });
	await expect(picked.getByRole('listitem')).toHaveText([/dana/]);
	await expect(s.getByText('dana owns it for good, and starts, stops and pairs it.')).toBeVisible();

	// An owner named before their first sign-in: no user of that name yet.
	await owner.fill('newhire');
	const unfound = s.getByRole('list', { name: 'Not found on this cluster' });
	await expect(unfound.getByRole('button')).toHaveText([
		/Use newhire anyway\s*not found on this cluster: they may not have signed in yet/,
	]);
	await unfound.getByRole('button', { name: 'Use user newhire anyway' }).click();
	await expect(picked.getByRole('listitem')).toHaveText([/newhire\s*not found on this cluster/]);
	await expect(
		s.getByText('newhire owns it for good, and starts, stops and pairs it.'),
	).toBeVisible();
});

test('one the search does not find is used anyway, on a deliberate click', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	const s = await newPool(page);
	const who = s.getByLabel('Who may claim one', { exact: true });
	await who.click();
	await who.fill('zoe');
	const unfound = s.getByRole('list', { name: 'Not found on this cluster' });
	await expect(unfound.getByRole('button')).toHaveText([
		/Use zoe anyway\s*not found on this cluster: it may not exist yet/,
		/Use zoe anyway\s*not found on this cluster: they may not have signed in yet/,
	]);
	// Enter takes no name the search did not find.
	await who.press('Enter');
	const picked = s.getByRole('list', { name: 'Who may claim one: picked' });
	await expect(picked).toHaveCount(0);
	await unfound.getByRole('button', { name: 'Use group zoe anyway' }).click();
	await expect(picked.getByRole('listitem')).toHaveText([/zoe\s*not found on this cluster/]);

	// A name no user or group could carry is said, never offered.
	await who.fill('ops:eu');
	await expect(s.getByText('A group name holds no :.')).toBeVisible();
	await expect(s.getByRole('list', { name: 'Not found on this cluster' })).toHaveCount(0);

	await s.getByLabel('Name', { exact: true }).fill('design');
	await s.getByLabel('Class', { exact: true }).selectOption('office');
	const body = posted(page, '/api/desktoppools');
	await s.getByRole('button', { name: 'Stage pool' }).click();
	expect((await body).postDataJSON()).toMatchObject({
		subjects: [{ kind: 'Group', name: 'zoe' }],
	});
});

test('where the cluster keeps no users or groups, a name is typed and said unchecked', async ({
	page,
}) => {
	await setScenario(page, 'desktopspeoplefree');
	await login(page);
	const asked = searches(page);
	const s = await newPool(page);
	const who = s.getByLabel('Who may claim one', { exact: true });
	await who.click();
	await expect(s.getByRole('button', { name: 'Add group designers' })).toBeVisible();
	await expect(
		s.getByText('Type a group or user name to add it: dotvirt cannot check this name here.'),
	).toBeVisible();

	await who.fill('qa-team');
	await expect(s.getByText('Elsewhere on the cluster')).toHaveCount(0);
	await expect(s.getByText('dotvirt cannot check this name here.', { exact: true })).toBeVisible();
	await expect(s.getByRole('list', { name: 'Typed' }).getByRole('button')).toHaveText([
		'qa-team',
		'qa-team',
	]);
	await who.press('Enter');
	await expect(
		s.getByRole('list', { name: 'Who may claim one: picked' }).getByRole('listitem'),
	).toHaveText([/qa-team/]);
	await expect(s.getByRole('button', { name: 'Remove qa-team' })).toBeVisible();
	expect(asked).toEqual([]);
});

test("with no class yet, a class author adds DeskuBe's own in one click", async ({ page }) => {
	await setScenario(page, 'desktopsnoclass');
	await login(page);
	const s = await newPool(page);
	await expect(s.getByRole('status')).toHaveText('Add a class first');
	await expect(s.getByText('No desktop class yet.')).toBeVisible();

	const body = posted(page, '/api/desktopclasses');
	await s.getByRole('button', { name: 'Add desktop' }).click();
	expect((await body).postDataJSON()).toEqual({
		name: 'desktop',
		image: FirstDesktopClassImage,
		idleTimeout: '1h',
		nestedSandboxes: true,
		resources: { requests: { cpu: '2', memory: '4Gi' }, limits: { memory: '4Gi' } },
	});
	await expect(s.getByLabel('Class', { exact: true })).toHaveValue('desktop');
	await expect(
		s.getByText('desktop is staged in the platform draft: its desktops wait until it merges.'),
	).toBeVisible();
	await expect(s.getByRole('link', { name: 'Review and propose it' })).toHaveAttribute(
		'href',
		'/changes?project=platform&item=desktopclass%3Acluster%2Fdesktop',
	);
	await expect(s.getByRole('status')).toHaveText('Pick who may claim one');
});

test('whoever may not list the classes types one, told whom to ask', async ({ page }) => {
	await setScenario(page, 'desktopsclassesunread');
	await login(page);
	const s = await newPool(page);
	await expect(
		s.getByText(
			'A class a platform admin offers, by name. Ask a platform admin for the class names.',
		),
	).toBeVisible();
	await expect(s.getByText(/No desktop class yet/)).toHaveCount(0);
	await s.getByLabel('Class', { exact: true }).fill('office');
	await expect(s.getByLabel('Class', { exact: true })).toHaveValue('office');
});

test('with no class yet, whoever may not add one is told who can', async ({ page }) => {
	await setScenario(page, 'desktopsnoclasstenant');
	await login(page);
	const s = await newPool(page);
	await expect(
		s.getByText('No desktop class yet: a platform admin adds one from Desktops, Classes.'),
	).toBeVisible();
	await expect(s.getByRole('button', { name: 'Add desktop' })).toHaveCount(0);
	await expect(s.getByRole('status')).toHaveText('Add a class first');
	await expect(s.getByRole('button', { name: 'Stage pool' })).toBeDisabled();
});

test('Stage says one reason, the class and who before the fields', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	const s = await newPool(page);
	const status = s.getByRole('status');
	await expect(status).toHaveText('Pick who may claim one');
	await s.getByLabel('Who may claim one', { exact: true }).click();
	await s.getByRole('button', { name: 'Add group designers' }).click();
	await expect(status).toHaveText('Name the pool');
	await s.getByLabel('Name', { exact: true }).fill('design');
	await expect(status).toHaveText('Name the class its desktops are made of.');
	await s.getByLabel('Class', { exact: true }).selectOption('cad');
	await expect(status).toHaveCount(0);
	await expect(s.getByRole('button', { name: 'Stage pool' })).toBeEnabled();
});

test('a stale guard comes first, reinstalled from the form in one click', async ({ page }) => {
	await setScenario(page, 'desktopsguardstale');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await expect(page.locator('main').getByText(/The operator guard is out of date/)).toBeVisible();
	await page.getByRole('button', { name: 'New', exact: true }).click();
	const s = sheet(page);
	await expect(s.getByRole('heading', { name: 'New desktop pool' })).toBeVisible();
	await expect(s.getByRole('status')).toHaveText('Reinstall the guard first');
	await expect(s.getByText(/The operator guard is out of date/)).toBeVisible();

	const install = posted(page, '/api/admin-objects');
	await s.getByRole('button', { name: 'Reinstall the guard' }).click();
	await install;
	await expect(s.getByText(/The operator guard is out of date/)).toHaveCount(0);
	// Then what still holds desktops back: the operator's next pass.
	await expect(s.getByRole('status')).toHaveText(
		/Argo CD does not apply desktops as their project's own account yet/,
	);
	await sheet(page).locator('input[name="desktop-kind"][value="desktop"]').check();
	await expect(s.getByRole('status')).toHaveText(
		/Argo CD does not apply desktops as their project's own account yet/,
	);
});
