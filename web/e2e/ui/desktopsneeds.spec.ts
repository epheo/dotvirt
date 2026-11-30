import { expect, login, setScenario, test } from './fx';

// An image that needs a class field nothing it is made of sets: DeskuBe says
// so on PodReady (ImageNeedsUnmet), and the desktop's page names where the
// field goes, its class or its own manifest, opened in the editor for
// whoever may change it, else who can.

test("a desktop whose class lacks what its image needs opens the class's manifest", async ({
	page,
}) => {
	await setScenario(page, 'desktopsneeds');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	const main = page.locator('main');
	await expect(main.getByText('Its image needs what class office does not set.')).toBeVisible();
	await expect(
		main.getByText(
			'DeskuBe reports: the image needs nestedSandboxes, which its class does not set',
		),
	).toBeVisible();
	await main.getByRole('button', { name: 'Edit class office' }).click();
	await expect(page.getByRole('dialog').getByLabel('Manifest')).toHaveValue(/kind: VdiClass/);
});

test('a desktop made of an image alone opens its own manifest', async ({ page }) => {
	await setScenario(page, 'desktopsneeds');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/brave-dev');
	const main = page.locator('main');
	await expect(main.getByText('Its image needs what its manifest does not set.')).toBeVisible();
	await main.getByRole('button', { name: 'Edit its manifest' }).click();
	await expect(page.getByRole('dialog').getByLabel('Manifest')).toHaveValue(
		/image: ghcr.io\/epheo\/deskube-brave:main/,
	);
});

test('a reader who may change neither is told who can', async ({ page }) => {
	await setScenario(page, 'desktopsneedsviewer');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	const main = page.locator('main');
	await expect(main.getByText('Its image needs what class office does not set.')).toBeVisible();
	await expect(main.getByRole('button', { name: 'Edit class office' })).toHaveCount(0);
	await expect(main.getByRole('link', { name: 'class office' })).toHaveAttribute(
		'href',
		'/desktops?tab=classes&class=office',
	);
	await page.goto('/desktops/team-web/web-prod/desktop/brave-dev');
	await expect(main.getByText('A project admin sets it in its manifest.')).toBeVisible();
	await expect(main.getByRole('button', { name: 'Edit its manifest' })).toHaveCount(0);
});
