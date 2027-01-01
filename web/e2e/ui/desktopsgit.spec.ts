import { expect, login, setScenario, test } from './fx';

// The Desktops section beside git: what each pool, desktop made one by one and
// class declares there, how Argo CD applies it, and adoption where the caller
// may, each state with its next step. A pool's desktops are never adopted.

const git = (page: import('@playwright/test').Page) =>
	page.locator('main').getByRole('region', { name: 'Git', exact: true });

test('a pool in git shows its file, its drift and its history', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/eng');
	const card = git(page);
	await expect(card).toContainText('In git, web-prod/desktop-pools/eng.yaml');
	await expect(card.getByText('Synced', { exact: true })).toBeVisible();
	await expect(card.getByRole('button', { name: 'Adopt into git' })).toHaveCount(0);
	const history = page.locator('main').getByRole('region', { name: 'History' });
	await expect(history.getByText(/Attach two VMs to eng/)).toBeVisible();

	// Beside its form, its manifest opens as itself, with no excuse.
	await card.getByRole('button', { name: 'Edit manifest' }).click();
	const dialog = page.getByRole('dialog');
	await expect(dialog.getByText(/^The manifest below is/)).toBeVisible();
	await expect(dialog.getByText(/The form cannot open/)).toHaveCount(0);
	await expect(dialog.getByLabel('Manifest')).toHaveValue(/kind: VdiPool/);
});

test('a pool git does not declare is adopted from its page', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/lab');
	const card = git(page);
	await expect(card).toContainText('Not in git');
	await expect(page.locator('main').getByRole('region', { name: 'History' })).toHaveCount(0);
	await card.getByRole('button', { name: 'Adopt into git' }).click();
	await expect(
		page.getByText('lab staged into Changes - open a PR to adopt it into git.'),
	).toBeVisible();
});

test('a refused apply reads as Sync failed, with the reason one click away', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-batch/batch-prod/pool/render');
	const card = git(page);
	await expect(card).toContainText('In git, batch-prod/desktop-pools/render.yaml');
	await card.getByRole('button', { name: 'Sync failed' }).click();
	await expect(page.getByRole('dialog')).toContainText('seats below held');
});

test('a desktop made one by one is in git or adopted; one its pool let go of never is', async ({
	page,
}) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	await expect(git(page)).toContainText('In git, web-prod/desktops/carol-dev.yaml');

	await page.goto('/desktops/team-db/db-prod/desktop/ops-desk');
	await expect(git(page)).toContainText('Not in git');
	await expect(git(page).getByRole('button', { name: 'Adopt into git' })).toBeVisible();

	await page.goto('/desktops/team-web/web-prod/desktop/eng-old');
	const card = git(page);
	await expect(card).toContainText("Its pool's: DeskuBe makes a pool's desktops");
	await expect(card).not.toContainText('Not in git');
	await expect(card.getByRole('button', { name: 'Adopt into git' })).toHaveCount(0);
});

test("a pool's desktops are rows of its page, never adopted", async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/eng');
	const rows = page.locator('main').getByRole('table', { name: 'Desktops of eng' });
	await expect(rows.locator('tbody tr')).toHaveCount(3);
	await expect(rows.getByRole('button', { name: 'Adopt into git' })).toHaveCount(0);
	// A pool's desktop's page offers none either: no repo declares it.
	await page.goto('/desktops/team-web/web-prod/desktop/eng-7hq2k');
	await expect(page.locator('main').getByText(/^Desktop of pool eng/)).toBeVisible();
	await expect(page.getByRole('button', { name: 'Adopt into git' })).toHaveCount(0);
});

test("a class is the platform repo's: its page shows it to who may change classes", async ({
	page,
}) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops?tab=classes');
	await page.locator('main').getByRole('link', { name: 'office' }).click();
	await expect(page).toHaveURL(/\/desktops\?tab=classes&class=office$/);
	await expect(git(page)).toContainText('In git, desktop-classes/office.yaml');
	await expect(page.locator('main').getByRole('table', { name: 'Pools' })).toContainText('eng');

	await page.goto('/desktops?tab=classes&class=cad');
	await expect(git(page)).toContainText('Not in git');
	await git(page).getByRole('button', { name: 'Adopt into git' }).click();
	await expect(
		page.getByText('cad staged into Changes - open a PR to adopt it into git.'),
	).toBeVisible();
});

test('a reader who may adopt nothing is told who may', async ({ page }) => {
	await setScenario(page, 'desktopsgitviewer');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/lab');
	const card = git(page);
	await expect(card).toContainText('Not in git');
	await expect(card.getByRole('button', { name: 'Adopt into git' })).toHaveCount(0);
	await expect(card).toContainText(
		'You may not create desktop pools in web-prod. A project admin can adopt it into git.',
	);
	await expect(card.getByRole('button', { name: 'Edit manifest' })).toHaveCount(0);

	await page.goto('/desktops?tab=classes&class=office');
	await expect(git(page)).toContainText('Its file shows to who may change desktop classes');
	await expect(git(page)).not.toContainText('Not in git');
});

test('an install that applies no desktop as its project yet says what unblocks adoption', async ({
	page,
}) => {
	await setScenario(page, 'desktopsgitheld');
	await login(page);
	await page.goto('/desktops/team-db/db-prod/desktop/ops-desk');
	const card = git(page);
	await expect(card).toContainText('Not in git');
	await expect(card).toContainText(/a cluster admin turns sync impersonation on/);
	await expect(card).not.toContainText('You may not');
	await expect(card.getByRole('button', { name: 'Adopt into git' })).toHaveCount(0);
});

test("a project's banner counts its desktops, never the policies DeskuBe makes for them", async ({
	page,
}) => {
	await setScenario(page, 'desktopsgit');
	await page.route('**/api/policies', (r) =>
		r.fulfill({
			json: {
				policies: [
					{
						name: 'ops-desk',
						kind: 'dfw',
						namespace: 'db-prod',
						backing: 'NetworkPolicy',
						adoptBlock: 'VdiInstance ops-desk manages it',
					},
					{ name: 'loose', kind: 'dfw', namespace: 'batch-prod', backing: 'NetworkPolicy' },
				],
			},
		}),
	);
	await login(page);
	await page.goto('/compute/team-db');
	const main = page.locator('main');
	await expect(main.getByText('1 object runs')).toBeVisible();

	await page.goto('/networking?tab=firewall');
	await expect(main.getByText('Not in git: VdiInstance ops-desk manages it')).toBeVisible();
	await expect(main.getByRole('button', { name: 'Adopt into git' })).toHaveCount(1);
});
