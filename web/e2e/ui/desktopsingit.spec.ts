import { expect, login, setScenario, test } from './fx';
import type { Page } from '@playwright/test';

// A pool or a desktop git declares and the cluster does not run is a row and
// a page of its own, marked In git, not running, with what Argo CD says of it
// and its next step: desktops turned on where they are off, a resync of the
// revision Argo CD gave up on, or Argo CD's own refusal. No pool or desktop
// is made where desktops are off: the form says so before it sends.

const OFF =
	"Desktops are not on in web-prod: a platform admin turns them on from the project's Configure tab.";
const main = (page: Page) => page.locator('main');
const inGit = (page: Page) => main(page).getByRole('table', { name: 'In git, not running' });

test('where desktops are off, nothing new is offered, and the form says who turns them on', async ({
	page,
}) => {
	await setScenario(page, 'desktopsoff');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await expect(main(page).getByText(`${OFF} Then add pools and desktops here.`)).toBeVisible();
	await expect(main(page).getByRole('button', { name: 'New pool' })).toHaveCount(0);
	await expect(main(page).getByRole('button', { name: 'New desktop' })).toHaveCount(0);

	await page.getByRole('button', { name: 'New', exact: true }).click();
	const sheet = page.getByRole('dialog');
	await expect(sheet.getByRole('heading', { name: 'New desktop pool' })).toBeVisible();
	await expect(sheet.getByRole('status')).toHaveText(OFF);
	await expect(sheet.getByRole('button', { name: 'Stage pool' })).toBeDisabled();
	await sheet.locator('input[name="desktop-kind"][value="desktop"]').check();
	await sheet.getByLabel('Name', { exact: true }).fill('dana-dev');
	await expect(sheet.getByRole('status')).toHaveText(OFF);
	await expect(sheet.getByRole('button', { name: 'Stage desktop' })).toBeDisabled();
});

test('a desktop Argo CD may not create here is a row and a page that lead to turning desktops on', async ({
	page,
}) => {
	await setScenario(page, 'desktopsoff');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	const rows = inGit(page);
	await expect(rows.locator('tbody tr')).toHaveCount(2);
	await expect(rows.getByRole('row', { name: /de Desktop/ })).toContainText(
		'Desktops are not on here.',
	);

	await rows.getByRole('link', { name: 'de', exact: true }).click();
	await expect(page).toHaveURL(/\/desktops\/team-web\/web-prod\/desktop\/de$/);
	await expect(main(page).getByText('In git, not running').first()).toBeVisible();
	await expect(
		main(page).getByText('Git declares this desktop, and the cluster does not run it.'),
	).toBeVisible();
	const git = main(page).getByRole('region', { name: 'Git', exact: true });
	await expect(git).toContainText('In git, web-prod/desktops/de.yaml');
	await git.getByRole('button', { name: 'Sync failed' }).click();
	await expect(page.getByRole('dialog')).toContainText('cannot create resource "vdiinstances"');
	await page.keyboard.press('Escape');

	await main(page).getByRole('link', { name: "the project's Configure tab" }).click();
	await expect(page).toHaveURL(/\/compute\/team-web\?tab=configure$/);
	await expect(page.getByRole('button', { name: 'Turn desktops on' })).toBeVisible();
});

test('once desktops are on, a desktop Argo CD gave up on is resynced from its page', async ({
	page,
}) => {
	await setScenario(page, 'desktopsstalled');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/de');
	const note = main(page).getByText(/Argo CD tried the revision declaring this desktop, failed/);
	await expect(note).toBeVisible();
	const resync = page.waitForRequest(
		(r) =>
			r.method() === 'POST' &&
			new URL(r.url()).pathname === '/api/objects/desktop/web-prod/de/resync',
	);
	await main(page).getByRole('button', { name: 'Resync' }).click();
	await resync;
	await expect(
		page.getByText('Resync of de asked of Argo CD app "dotvirt-team-web".'),
	).toBeVisible();
	// Argo CD tries again: its refusal stands until it applies it.
	await expect(
		main(page).getByText(/Argo CD could not apply this desktop, and tries again/),
	).toBeVisible();

	// The pool Argo CD has not applied yet waits on Argo CD alone, and its
	// name is git's: a new pool does not take it.
	await page.goto('/desktops/team-web/web-prod/pool/design');
	await expect(main(page).getByText('Argo CD has not applied it yet.')).toBeVisible();
	await page.getByRole('button', { name: 'New', exact: true }).click();
	const sheet = page.getByRole('dialog');
	await sheet.getByLabel('Name', { exact: true }).fill('design');
	await expect(sheet.getByRole('status')).toHaveText('design is taken in web-prod');
});

test('a viewer is told who may resync, and offered no resync', async ({ page }) => {
	await setScenario(page, 'desktopsstalledviewer');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/de');
	await expect(main(page).getByText(/A project admin can resync it\./)).toBeVisible();
	await expect(main(page).getByRole('button', { name: 'Resync' })).toHaveCount(0);
});
