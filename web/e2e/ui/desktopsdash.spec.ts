import { expect, login, setScenario, test } from './fx';

// The Desktops overview and the pages it opens: what needs a person with its
// one click, the seats and sessions, the hosts' room, the homes about to go,
// and a desktop's session, stream, usage and home. The overview reads the one
// pull: never a pod, a usage nor a home.

test('the overview says what needs a person, each with its one click', async ({ page }) => {
	await setScenario(page, 'desktopsdash');
	const pageReads: string[] = [];
	page.on('request', (r) => {
		const p = new URL(r.url()).pathname;
		if (/\/(usage|events|homes)$/.test(p)) pageReads.push(p);
	});
	await login(page);
	await page.goto('/desktops');
	const main = page.locator('main');
	const glance = main.getByRole('region', { name: 'At a glance' });
	await expect(glance).toContainText(/2\s*In session now\s*of 5 running, 1 idle over 30 min/);
	await expect(glance).toContainText(/3 \/ 4\s*Seats held\s*across 2 pools/);
	await expect(glance).toContainText(/2\s*Waiting for a seat\s*design is full/);
	await expect(glance).toContainText(/5\s*Needs attention\s*1 failed, 1 sync, 3 other/);
	await expect(glance).toContainText(/2 \/ 12\s*GPU shares\s*on 1 host/);

	const items = main.getByRole('region', { name: 'Needs attention' }).getByRole('listitem');
	await expect(items).toHaveText([
		/^\s*qa-desk failed\. Its image needs nestedSandboxes, which class office does not set\.\s*Edit class office$/,
		/^\s*eng-gpu: sync failed\. admission webhook denied.*Retry sync$/,
		/^\s*design is full\. bob waits \d+ min, carol waits \d+ min\. All 2 seats are held; 1 without a session\.\s*Add 2 seats$/,
		/^\s*1 home is deleted in the next 7 days\..*Review$/,
		/^\s*batch-prod is not served by the portal\..*Serve it$/,
	]);

	// Add seats opens the pool's form, its seats raised by those waiting.
	await items.nth(2).getByRole('button', { name: 'Add 2 seats' }).click();
	const form = page.getByRole('dialog');
	await expect(form.getByLabel('Seats', { exact: true })).toHaveValue('4');
	await form.getByRole('button', { name: 'Cancel' }).click();

	const resync = page.waitForRequest((r) =>
		new URL(r.url()).pathname.endsWith('/objects/desktoppool/web-prod/eng-gpu/resync'),
	);
	await items.nth(1).getByRole('button', { name: 'Retry sync' }).click();
	await resync;

	await items.nth(4).getByRole('button', { name: 'Serve it' }).click();
	await expect(page.getByRole('dialog')).toContainText('Update desktops in batch-prod');
	await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();

	await expect(main.getByRole('table', { name: 'Pools and seats' }).locator('tbody tr')).toHaveText(
		[
			/^design\s*web-prod, Personal\s*office\s*2 of 2 held, 1 in session\s*2\s*Stopped after 30 min without a session\s*Home kept 30 d unused/,
			/^eng-gpu\s*web-prod, Personal\s*gpu\s*1 of 2 held, 0 in session, 1 free\s*0/,
		],
	);
	await expect(
		main.getByRole('img', { name: /^Seats of design: 1 in session, 1 held, no session$/ }),
	).toBeVisible();

	const sessions = main.getByRole('table', { name: 'Sessions now' }).locator('tbody tr');
	await expect(sessions).toHaveText([
		/^alice\s*design-1\s*design\s*2h \d+m\s*active\s*1920x1080, CPU encoder$/,
		/^epheo\s*brave\s*one by one\s*\d+m\s*active\s*2560x1440, GPU encoder$/,
		/^gina\s*design-2\s*design\s*-\s*idle \d+ min/,
		/^frank\s*render-1\s*one by one\s*-\s*no session yet/,
		/^dave\s*eng-gpu-1/,
	]);
	await expect(
		main.getByText("State and usage only: no one's screen is ever shown here."),
	).toBeVisible();

	await expect(main.getByRole('region', { name: 'Capacity' })).toContainText(
		'Room for 2 more of class gpu and 8 more of class office.',
	);
	await expect(main.getByRole('region', { name: 'Homes' })).toContainText(
		"gina's, design: in 2 days",
	);
	await expect(main.getByRole('region', { name: 'Updates waiting' })).toContainText(
		'1 desktop updates when its session ends',
	);
	const portal = main.getByRole('region', { name: 'Portal' });
	await expect(portal).toContainText('Serves web-prod, through desktops.example.');
	await expect(portal).toContainText('Not served: batch-prod.');

	expect(pageReads).toEqual([]);
});

test("a pool's page says who waits in order, and who holds a seat with their home", async ({
	page,
}) => {
	await setScenario(page, 'desktopsdash');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/pool/design');
	const main = page.locator('main');
	await expect(main.getByText('Full, 2 waiting')).toBeVisible();
	await expect(
		main.getByRole('region', { name: 'Waiting for a seat' }).getByRole('listitem'),
	).toHaveText([/^1\. bob\s*waiting \d+m$/, /^2\. carol\s*waiting \d+m$/]);
	const rows = main.getByRole('table', { name: 'Desktops of design' }).locator('tbody tr');
	await expect(rows.nth(0)).toContainText(
		/alice.*In session, 2h \d+m.*12\.0 GiB\s*of 50\.0 GiB\s*while claimed/,
	);
	await expect(rows.nth(1)).toContainText(/gina.*31\.0 GiB\s*of 50\.0 GiB\s*deleted in 2 days/);
	await expect(main.getByRole('region', { name: 'Health', exact: true })).toContainText(
		'1 desktop updates when its session ends',
	);
	await main.getByRole('button', { name: 'Add seats' }).click();
	await expect(page.getByRole('dialog').getByLabel('Seats', { exact: true })).toHaveValue('4');
});

test("a desktop's page says its session, stream, use and home, never its screen", async ({
	page,
}) => {
	await setScenario(page, 'desktopsdash');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/brave');
	const main = page.locator('main');
	await expect(main.getByRole('region', { name: 'Session' })).toContainText(
		/Who\s*epheo\s*Since\s*\d+m, up to 30 s late\s*Activity\s*active/,
	);
	await expect(main.getByRole('region', { name: 'Stream' })).toContainText(
		/Display\s*2560x1440 at 60 fps, as the client asked\s*Encoder\s*h264_nvenc, on the GPU\s*Bitrate\s*12 Mbit\/s/,
	);
	await expect(main.getByRole('region', { name: 'Usage' })).toContainText(
		/CPU now\s*1\.30 cores\s*of 4\.00 cores.*Memory now\s*3\.1 GiB\s*of 8\.0 GiB.*GPU: 1 nvidia\.com\/gpu/,
	);
	await expect(main.getByRole('region', { name: 'Home' })).toContainText(
		/Used\s*12\.0 GiB\s*of 50\.0 GiB\s*Kept until the desktop is deleted\./,
	);
	await expect(main.getByRole('region', { name: 'Desktop', exact: true })).toContainText(
		/Size\s*Requests 4 CPU, 8\.0 GiB, 1 nvidia\.com\/gpu; limits 4 CPU, 8\.0 GiB\s*Runs on\s*worker-1, up \d+m, 0 restarts/,
	);
	await expect(main.getByRole('region', { name: 'Events' })).toContainText(
		'Started container desktop',
	);
	await expect(
		main.getByText('State and usage only: this page never shows the screen.'),
	).toBeVisible();

	// No session, no stream.
	await page.goto('/desktops/team-web/web-prod/desktop/design-2');
	await expect(main.getByRole('region', { name: 'Session' })).toContainText(
		/Activity\s*idle \d+ min/,
	);
	await expect(main.getByRole('region', { name: 'Stream' })).toHaveCount(0);
	await expect(main.getByRole('region', { name: 'Health', exact: true })).toContainText(
		'An update waits for the session to end.',
	);
	await expect(main.getByRole('region', { name: 'Home' })).toContainText(
		/Deleted with its claim in 2 days, unless used before\./,
	);
});

test('a desktop never used says so, and its class setting no size, never the bridge share', async ({
	page,
}) => {
	await setScenario(page, 'desktopsunsized');
	await login(page);
	await page.goto('/desktops/team-web/web-prod/desktop/carol-dev');
	const main = page.locator('main');
	await expect(main.getByRole('region', { name: 'Session' })).toContainText(
		/Activity\s*no session yet/,
	);
	await expect(main.getByRole('region', { name: 'Usage' })).toContainText(
		/CPU now\s*0\.02 cores, size not set by its class.*Memory now\s*81\.0 MiB, size not set by its class/,
	);
	await expect(main.getByRole('region', { name: 'Desktop', exact: true })).toContainText(
		/Size\s*Not set by its class\s*Runs on/,
	);
});
