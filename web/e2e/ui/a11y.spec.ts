import AxeBuilder from '@axe-core/playwright';
import { expect, login, openTray, openVM, setScenario, test } from './fx';

// Axe pass over the main surfaces (base scenario), color-contrast included —
// the ink/accent tokens are tuned to clear 4.5:1 on every ground, in both
// themes. Serious/critical violations fail; the rest land in the report.

async function checkA11y(page: import('@playwright/test').Page, surface: string) {
	const results = await new AxeBuilder({ page }).analyze();
	const blocking = results.violations.filter(
		(v) => v.impact === 'serious' || v.impact === 'critical',
	);
	expect(
		blocking.map((v) => `${surface}: [${v.impact}] ${v.id} — ${v.help} (${v.nodes.length} nodes)`),
	).toEqual([]);
}

test('login screen is accessible', async ({ page }) => {
	await setScenario(page, 'base');
	await page.goto('/');
	await page.waitForSelector('textarea');
	await checkA11y(page, 'login');
});

test('inventory surfaces are accessible', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await checkA11y(page, 'compute summary');
	await page.emulateMedia({ colorScheme: 'dark' });
	await checkA11y(page, 'compute summary (dark)');
	await page.emulateMedia({ colorScheme: 'light' });

	await page
		.locator('main')
		.getByRole('link', { name: /^VMs [\d,]+$/ })
		.click();
	await checkA11y(page, 'vm table');

	await openVM(page, 'web-1');
	await checkA11y(page, 'vm detail');
});

test('networking and security surfaces are accessible', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page.goto('/networking?find=db-1');
	await expect(page.getByRole('complementary', { name: /Inspector, db-1/ })).toBeVisible();
	await checkA11y(page, 'map');

	await page.goto('/networking?tab=firewall');
	await checkA11y(page, 'firewall');

	await page.goto('/networking/web-prod/web-net');
	await expect(page.getByRole('heading', { name: 'Address use' })).toBeVisible();
	await checkA11y(page, 'network page');
});

test('desktops surfaces are accessible', async ({ page }) => {
	await setScenario(page, 'desktops');
	await login(page);
	await page.goto('/desktops?tab=desktops');
	await expect(page.getByRole('table', { name: 'All desktops' })).toBeVisible();
	await checkA11y(page, 'all desktops');
	await page.emulateMedia({ colorScheme: 'dark' });
	await checkA11y(page, 'all desktops (dark)');
	await page.emulateMedia({ colorScheme: 'light' });

	await setScenario(page, 'desktopsdash');
	await page.goto('/desktops');
	await expect(page.getByRole('table', { name: 'Pools and seats' })).toBeVisible();
	await checkA11y(page, 'desktops overview');
	await page.emulateMedia({ colorScheme: 'dark' });
	await checkA11y(page, 'desktops overview (dark)');
	await page.emulateMedia({ colorScheme: 'light' });
	await page.goto('/desktops/team-web/web-prod/desktop/brave');
	await expect(page.getByRole('region', { name: 'Stream' })).toBeVisible();
	await checkA11y(page, 'a desktop in session');
	await setScenario(page, 'desktops');

	await page.goto('/desktops/team-web/web-prod/pool/lab');
	await expect(page.getByText(/^Class gpu-lab does not exist/)).toBeVisible();
	await checkA11y(page, 'pool without its class');

	await page.goto('/desktops/team-batch/batch-prod/pool/render');
	await expect(page.getByText(/^Desktops here are not shown to you/)).toBeVisible();
	await checkA11y(page, 'pool with desktops not shown');

	await page.goto('/desktops/team-web/web-prod/pool/eng');
	await page.getByRole('button', { name: 'Actions for eng-7hq2k' }).click();
	await expect(page.getByRole('button', { name: 'Give back...' })).toBeEnabled();
	await checkA11y(page, "a desktop's actions");
	await page.getByRole('button', { name: 'Give back...' }).click();
	await expect(page.getByRole('dialog')).toBeVisible();
	await checkA11y(page, 'release confirm');
	await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
	await page.getByRole('button', { name: 'Actions for eng-7hq2k' }).click();
	await page.getByRole('button', { name: 'Restart...' }).click();
	await expect(page.getByRole('dialog')).toBeVisible();
	await checkA11y(page, 'restart confirm');
});

test('the desktop create sheet is accessible, its refusals said', async ({ page }) => {
	await setScenario(page, 'desktopsgit');
	await login(page);
	await page.goto('/desktops/team-web/web-prod');
	await page.locator('main').getByRole('button', { name: 'New pool' }).click();
	const sheet = page.getByRole('dialog');
	await sheet.getByLabel('Warm', { exact: true }).fill('3');
	await expect(sheet.getByText(/Warm cannot exceed seats/).first()).toBeVisible();
	await sheet.getByLabel('Who may claim one', { exact: true }).click();
	await sheet.getByRole('button', { name: 'Add group designers' }).click();
	await expect(sheet.getByRole('button', { name: 'Remove designers' })).toBeVisible();
	await checkA11y(page, 'pool sheet, its people picker open');
	await sheet.locator('input[name="desktop-kind"][value="desktop"]').check();
	await expect(sheet.getByLabel('Owner', { exact: true })).toBeVisible();
	await checkA11y(page, 'desktop sheet');
	await sheet.locator('input[name="desktop-kind"][value="class"]').check();
	await page.evaluate(() => (document.documentElement.dataset.theme = 'dark'));
	await expect(sheet.getByRole('heading', { name: 'New desktop class' })).toBeVisible();
	await checkA11y(page, 'class sheet (dark)');
});

test('a VM opens by keyboard alone', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page
		.locator('main')
		.getByRole('link', { name: /^VMs [\d,]+$/ })
		.click();
	// The name cell is a real link, so Tab reaches it and Enter opens it — the
	// row's mouse onclick alone left keyboard users no way in.
	const link = page.locator('main tbody').getByRole('link', { name: 'web-1' });
	await link.focus();
	await page.keyboard.press('Enter');
	await expect(page).toHaveURL(/\/vm\/web-prod\/web-1/);
	await expect(page.getByRole('button', { name: /Edit Settings/ })).toBeVisible();
});

test('hosts, storage, templates and trouble states are accessible', async ({ page }) => {
	await setScenario(page, 'drift');
	await login(page);
	for (const path of ['/hosts', '/storage', '/compute?tab=templates']) {
		await page.goto(path);
		await page.waitForTimeout(300);
		await checkA11y(page, path);
	}
	await page.goto('/compute');
	await page.locator('button[title^="Issues"]').click();
	await checkA11y(page, 'issues bell (drift)');
	await page.keyboard.press('Escape');
	await (await openTray(page)).getByRole('link', { name: 'Open in Changes' }).first().click();
	await page.waitForTimeout(300);
	await checkA11y(page, 'changes route (drift)');
});

test('the create sheet is accessible, editors open, in both themes', async ({ page }) => {
	await setScenario(page, 'base');
	await login(page);
	await page.goto('/compute/team-web/web-prod');
	await page.getByTitle('Create a VM, network, rule or project').click();
	const sheet = page.getByRole('dialog');
	await sheet.getByRole('button', { name: 'Change network' }).click();
	await sheet.getByRole('button', { name: 'Show YAML' }).click();
	await expect(sheet.getByText('kind: VirtualMachine')).toBeVisible();
	await checkA11y(page, 'vm sheet');
	await sheet.getByRole('radio', { name: 'Network', exact: true }).click();
	await sheet.getByLabel('Subnet').fill('10.200.0.0/16');
	await checkA11y(page, 'network sheet');
	await page.evaluate(() => (document.documentElement.dataset.theme = 'dark'));
	await checkA11y(page, 'network sheet (dark)');
});
