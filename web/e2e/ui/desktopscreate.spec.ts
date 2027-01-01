import { expect, login, setScenario, test } from './fx';
import type { Page } from '@playwright/test';

// New pools, desktops made one by one and classes: each staged as a new file
// into its repo, what DeskuBe would refuse said by the form before anything
// is sent, and offered only where the caller may make one, else said why.

const sheet = (page: Page) => page.getByRole('dialog');
const posted = (page: Page, path: string) =>
	page.waitForRequest(
		(r) =>
			r.method() === 'POST' && new URL(r.url()).pathname === path && !r.url().includes('dryRun'),
	);

test('a pool is made from its project, what DeskuBe refuses said first', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web');
	await page.locator('main').getByRole('button', { name: 'New pool' }).click();
	const s = sheet(page);
	await expect(s.getByRole('heading', { name: 'New desktop pool' })).toBeVisible();
	const stage = s.getByRole('button', { name: 'Stage pool' });

	await s.getByLabel('Name', { exact: true }).fill('9design');
	await expect(
		s.getByText(/A DNS label that starts with a letter, 40 characters/).first(),
	).toBeVisible();
	await s.getByLabel('Name', { exact: true }).fill('design');
	await s.getByLabel('Class', { exact: true }).selectOption('office');
	await s.getByLabel('Seats', { exact: true }).fill('2');
	await s.getByLabel('Warm', { exact: true }).fill('3');
	await expect(s.getByText(/Warm cannot exceed seats/).first()).toBeVisible();
	await expect(stage).toBeDisabled();
	await s.getByLabel('Warm', { exact: true }).fill('1');

	const release = s.getByLabel('Release after (Personal only)');
	await release.fill('30d');
	await expect(
		s.getByText('Release after is a duration such as 30m or 720h.').first(),
	).toBeVisible();
	await release.fill('720h');
	await s.getByRole('radio', { name: /^Shared/ }).check();
	await expect(
		s.getByText(/Release after is for a Personal pool: a Shared desktop keeps no home/).first(),
	).toBeVisible();
	await expect(stage).toBeDisabled();
	await s.getByRole('radio', { name: /^Personal/ }).check();

	await s.getByLabel('Who may claim one', { exact: true }).click();
	await s.getByRole('button', { name: 'Add group designers' }).click();
	await expect(s.getByText('web-prod/desktop-pools/design.yaml')).toBeVisible();
	await s.getByRole('button', { name: 'Show YAML' }).click();
	await expect(s.getByLabel('YAML of web-prod/desktop-pools/design.yaml')).toContainText(
		'kind: VdiPool',
	);

	const body = posted(page, '/api/desktoppools');
	await stage.click();
	expect((await body).postDataJSON()).toEqual({
		namespace: 'web-prod',
		name: 'design',
		class: 'office',
		seats: 2,
		warm: 1,
		assignment: 'Personal',
		releaseAfter: '720h',
		subjects: [{ kind: 'Group', name: 'designers' }],
	});
	await expect(page.getByText(/Staged into Changes/)).toBeVisible();
	await expect(s).toBeHidden();
});

test('a desktop says its owner is set once, and is made of a class', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await page.locator('main').getByRole('button', { name: 'New desktop' }).click();
	const s = sheet(page);
	await expect(s.getByRole('heading', { name: 'New desktop', exact: true })).toBeVisible();
	await expect(
		s.getByText(/Set once: handing it to someone else is a new desktop under another name/),
	).toBeVisible();
	const stage = s.getByRole('button', { name: 'Stage desktop' });

	await expect(s.getByRole('status')).toHaveText('Pick its owner');
	await s.getByLabel('Owner', { exact: true }).click();
	await s.getByRole('button', { name: 'Pick user dana' }).click();
	await s.getByLabel('Name', { exact: true }).fill('carol-dev');
	await expect(s.getByText('carol-dev is taken in web-prod')).toBeVisible();
	await s.getByLabel('Name', { exact: true }).fill('dana-dev');
	await expect(s.getByRole('status')).toHaveText('Pick its class');
	await expect(stage).toBeDisabled();
	// A class carries what its image needs: no bare image is offered.
	await expect(s.getByLabel('Image', { exact: true })).toHaveCount(0);
	await s.getByLabel('Class', { exact: true }).selectOption('office');
	await s.getByLabel('Running', { exact: true }).uncheck();
	await expect(s.getByText('It stays off until git turns it on.')).toBeVisible();

	const body = posted(page, '/api/desktops');
	await stage.click();
	expect((await body).postDataJSON()).toEqual({
		namespace: 'web-prod',
		name: 'dana-dev',
		owner: 'dana',
		class: 'office',
		running: false,
	});
	await expect(page.getByText(/Staged into Changes/)).toBeVisible();
});

test('an owner set by who may bind no one is refused, naming the right', async ({ page }) => {
	await setScenario(page, 'desktopsunbound');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await page.locator('main').getByRole('button', { name: 'New desktop' }).click();
	const s = sheet(page);
	await s.getByLabel('Name', { exact: true }).fill('dana-dev');
	await s.getByLabel('Owner', { exact: true }).click();
	await s.getByRole('button', { name: 'Pick user dana' }).click();
	await s.getByLabel('Class', { exact: true }).selectOption('office');
	await s.getByRole('button', { name: 'Stage desktop' }).click();
	await expect(s.getByText(/you may not create rolebindings in web-prod/)).toBeVisible();
	await expect(s).toBeVisible();

	// The owner is picked, never left out: without one, Stage waits on it.
	await s.getByRole('button', { name: 'Remove dana' }).click();
	await expect(s.getByRole('status')).toHaveText('Pick its owner');
	await expect(s.getByRole('button', { name: 'Stage desktop' })).toBeDisabled();
});

test('a class is made by a class author, in the platform repo', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops?tab=classes');
	await page.locator('main').getByRole('button', { name: 'New class' }).click();
	const s = sheet(page);
	await expect(s.getByRole('heading', { name: 'New desktop class' })).toBeVisible();
	await s.getByLabel('Name', { exact: true }).fill('office');
	await expect(s.getByText('office is taken')).toBeVisible();
	await s.getByLabel('Name', { exact: true }).fill('kiosk');
	await s.getByLabel('Idle timeout', { exact: true }).fill('1d');
	await expect(
		s.getByText('Idle timeout is a duration such as 30m or 720h.').first(),
	).toBeVisible();
	await s.getByLabel('Idle timeout', { exact: true }).fill('2h');
	await expect(s.getByText('Name the image its desktops run.')).toBeVisible();
	await s.getByLabel('Image', { exact: true }).fill('quay.io/example/desktop-kiosk:1');
	await expect(s.getByText('desktop-classes/kiosk.yaml')).toBeVisible();
	await expect(s.getByText('New file in the')).toContainText('platform');
	await s.getByLabel('Nested sandboxes').check();

	const body = posted(page, '/api/desktopclasses');
	await s.getByRole('button', { name: 'Stage class' }).click();
	expect((await body).postDataJSON()).toEqual({
		name: 'kiosk',
		image: 'quay.io/example/desktop-kiosk:1',
		idleTimeout: '2h',
		nestedSandboxes: true,
	});
	await expect(page.getByText(/Staged into Changes/)).toBeVisible();
});

test('a reader is offered no new pool, desktop or class, and told who can', async ({ page }) => {
	await setScenario(page, 'desktopsgitviewer');
	await login(page);
	await page.goto('/desktops/team-web');
	const main = page.locator('main');
	await expect(
		main.getByText(
			'You may not create desktop pools or desktops in team-web. A project admin can add them.',
		),
	).toBeVisible();
	await expect(main.getByRole('button', { name: 'New pool' })).toHaveCount(0);
	await expect(main.getByRole('button', { name: 'New desktop' })).toHaveCount(0);

	await page.goto('/desktops?tab=classes');
	await expect(main.getByText('Cluster-wide, offered by a platform admin')).toBeVisible();
	await expect(main.getByRole('button', { name: 'New class' })).toHaveCount(0);
});

test('an install that applies no desktop as its project yet says what unblocks a new one', async ({
	page,
}) => {
	await setScenario(page, 'desktopsgitheld');
	await login(page);
	await page.goto('/desktops/team-db');
	const main = page.locator('main');
	await expect(main.getByText(/a cluster admin turns sync impersonation on/).first()).toBeVisible();
	await expect(main.getByText('Then add pools and desktops here.', { exact: false })).toBeVisible();
	await expect(main).not.toContainText('You may not');
	await expect(main.getByRole('button', { name: 'New pool' })).toHaveCount(0);
});

test('New in Desktops opens on a pool, and on a class from the classes', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	const create = page.getByRole('button', { name: 'New', exact: true });
	await page.goto('/desktops/team-web/web-prod/pool/eng');
	await expect(create).toHaveAttribute('title', 'Create a desktop pool, desktop or class');
	await create.click();
	await expect(sheet(page).getByRole('heading', { name: 'New desktop pool' })).toBeVisible();
	await sheet(page).locator('input[name="desktop-kind"][value="desktop"]').check();
	await expect(
		sheet(page).getByRole('heading', { name: 'New desktop', exact: true }),
	).toBeVisible();
	await page.keyboard.press('Escape');

	// It opens on the namespace of the page, not the first there is.
	await page.goto('/desktops/team-batch/batch-prod/pool/render');
	await create.click();
	await expect(sheet(page).getByLabel('Project and namespace')).toContainText('batch-prod');
	await page.keyboard.press('Escape');

	await page.goto('/desktops?tab=classes');
	await create.click();
	await expect(sheet(page).getByRole('heading', { name: 'New desktop class' })).toBeVisible();
});
