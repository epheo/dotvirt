import { expect, login, setScenario, test } from './fx';

// A project refused across namespaces: a platform admin reads why, anyone
// else one generic line, on the issues plane and the project's Configure tab.

const cause = "this repo is also another project's: give each project its own repo";
const generic = "This project's repo settings need a platform admin.";

const personas = [
	{ who: 'a platform admin', scenario: 'refused', shown: cause, hidden: generic },
	{ who: 'a tenant', scenario: 'refusedtenant', shown: generic, hidden: cause },
];

for (const { who, scenario, shown, hidden } of personas) {
	test(`${who} reads the refusal the server words for them`, async ({ page }) => {
		await setScenario(page, scenario);
		await login(page);

		await page.locator('button[title^="Issues"]').click();
		const menu = page.getByRole('banner');
		await expect(menu.getByRole('button', { name: 'team-ops Repository problem' })).toHaveAttribute(
			'title',
			shown,
		);
		await expect(menu.getByText(hidden)).toHaveCount(0);

		await page.goto('/compute/team-ops?tab=configure');
		const main = page.locator('main');
		await expect(main.getByText(shown, { exact: true })).toBeVisible();
		await expect(page.getByText(hidden)).toHaveCount(0);
	});
}
