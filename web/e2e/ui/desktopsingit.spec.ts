import { expect, login, setScenario, test } from './fx';
import type { Page } from '@playwright/test';

// A pool or a desktop git declares and the cluster does not run is a row and
// a page of its own, marked In git, not running, with what Argo CD says of it
// and its next step: desktops turned on where they are off, a resync of the
// revision Argo CD gave up on, or Argo CD's own refusal. No pool or desktop
// is made where desktops are off: the form says so where its place is picked,
// with the one click that turns them on, else who can.

const OFF =
	"Desktops are off in web-prod: a platform admin turns them on from the project's Configure tab.";
const ELSEWHERE = 'Pick a namespace where desktops are on';
const main = (page: Page) => page.locator('main');
const inGit = (page: Page) => main(page).getByRole('table', { name: 'In git, not running' });

test('where desktops are off, nothing new is offered, and the form stages nothing there', async ({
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
	await expect(sheet.getByRole('status')).toHaveText(ELSEWHERE);
	await expect(sheet.getByRole('button', { name: 'Stage pool' })).toBeDisabled();
	await sheet.locator('input[name="desktop-kind"][value="desktop"]').check();
	await sheet.getByLabel('Name', { exact: true }).fill('dana-dev');
	await expect(sheet.getByRole('status')).toHaveText(ELSEWHERE);
	await expect(sheet.getByRole('button', { name: 'Stage desktop' })).toBeDisabled();
});

test('the form turns desktops on in one click, then says where that stands', async ({ page }) => {
	await setScenario(page, 'desktopsoff');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await page.getByRole('button', { name: 'New', exact: true }).click();
	const sheet = page.getByRole('dialog');
	await expect(sheet.getByText('Desktops are off in web-prod.', { exact: true })).toBeVisible();
	const staged = page.waitForRequest(
		(r) =>
			r.method() === 'POST' &&
			new URL(r.url()).pathname === '/api/projects/team-web/namespaces/web-prod/desktops',
	);
	await sheet.getByRole('button', { name: 'Turn desktops on' }).click();
	await staged;
	await expect(
		sheet.getByText(
			'Desktops are off in web-prod: turning them on is staged in the platform draft.',
		),
	).toBeVisible();
	await expect(sheet.getByRole('link', { name: 'Review and propose it' })).toHaveAttribute(
		'href',
		'/changes?project=platform&item=rolebinding%3Aweb-prod%2Fweb-prod-desktops',
	);
	await expect(sheet.getByRole('button', { name: 'Stage pool' })).toBeDisabled();
});

test('once proposed, the form links the PR that turns desktops on', async ({ page }) => {
	await setScenario(page, 'desktopsoffproposed');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await page.getByRole('button', { name: 'New', exact: true }).click();
	const sheet = page.getByRole('dialog');
	await expect(sheet.getByText(/turning them on is proposed in PR #79/)).toBeVisible();
	await expect(sheet.getByRole('link', { name: 'PR #79' })).toHaveAttribute(
		'href',
		'https://forge.example/dotvirt/platform/pulls/79',
	);
	await expect(sheet.getByRole('button', { name: 'Turn desktops on' })).toHaveCount(0);
});

test('who may not turn desktops on is told who can, and a place they are off in is not chosen', async ({
	page,
}) => {
	await setScenario(page, 'desktopsoffadmin');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await expect(main(page).getByText(OFF, { exact: false })).toBeVisible();
	// Moving within the app keeps what it read of web-prod.
	await page
		.locator('aside')
		.first()
		.getByRole('link', { name: /^db-prod/ })
		.click();
	await expect(page).toHaveURL(/\/desktops\/team-db\/db-prod$/);
	await main(page).getByRole('button', { name: 'New pool' }).click();
	const sheet = page.getByRole('dialog');
	const place = sheet.getByLabel('Project and namespace');
	await expect(place).toContainText('db-prod');
	await place.click();
	const webProd = sheet.getByRole('option', { name: /web-prod/ });
	await expect(webProd).toHaveAttribute('aria-disabled', 'true');
	await expect(webProd).toContainText('desktops off');
	await webProd.dispatchEvent('pointerdown');
	await expect(place).toContainText('db-prod');

	await page.goto('/desktops/team-web/web-prod');
	await page.getByRole('button', { name: 'New', exact: true }).click();
	await expect(page.getByRole('dialog').getByText(OFF, { exact: true })).toBeVisible();
	await expect(
		page.getByRole('dialog').getByRole('button', { name: 'Turn desktops on' }),
	).toHaveCount(0);
});

test('a failed desktop says its failing part, never a condition whose False is well', async ({
	page,
}) => {
	await setScenario(page, 'desktopscrash');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/de');
	await expect(
		main(page).getByText(
			'DeskuBe reports: back-off 5m0s restarting failed container=desktop pod=de-74d5989bf5-69vfd_default(75429a32-4dd2-49d6-b716-1659023f724b)',
		),
	).toBeVisible();
	await expect(main(page).getByText(/DeskuBe reports: NoFormerClients/)).toHaveCount(0);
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
		'Desktops are off here.',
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
	await sheet.getByLabel('Who may claim one', { exact: true }).click();
	await sheet.getByRole('button', { name: 'Add group designers' }).click();
	await sheet.getByLabel('Name', { exact: true }).fill('design');
	await expect(sheet.getByRole('status')).toHaveText('design is taken in web-prod');
});

test('a viewer is told who may resync, and offered no resync', async ({ page }) => {
	await setScenario(page, 'desktopsstalledviewer');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/de');
	await expect(main(page).getByText(/A project admin can resync it\./)).toBeVisible();
	await expect(main(page).getByRole('button', { name: 'Resync' })).toHaveCount(0);
	await main(page).getByRole('button', { name: 'Sync failed' }).click();
	await expect(page.getByRole('dialog')).toContainText(
		'Argo CD could not apply it; a project admin can read why',
	);
	await expect(page.getByRole('dialog')).not.toContainText('forbidden');
});
