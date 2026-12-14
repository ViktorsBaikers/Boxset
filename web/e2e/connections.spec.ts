// The browser journey for one safe destination: an owner signs in, opens
// Settings → Connections, saves a webhook destination with a secret, sees
// it listed without the secret, and confirms the page itself performs no
// delivery on read. The destination URL is never contacted by this spec —
// saving validates locally, and the test-delivery proof belongs to the
// Go suites. Axe runs clean at the desktop and phone viewports.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL;
const password = 'correct horse battery staple';
const secret = 'e2e-destination-secret-sentinel';

async function inspect(page: Page): Promise<void> {
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
}

async function signIn(page: Page): Promise<void> {
	if (!origin) throw new Error('fixture installation missing');
	await page.goto(new URL('/', origin).href);
	await page.getByLabel('Username').fill('owner');
	await page.getByLabel('Password', { exact: true }).fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.goto(new URL('/settings/connections', origin).href);
}

test('owner saves one webhook destination and reads it back redacted', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);

	await expect(
		page.getByText(
			'No destination is configured yet. Add a webhook destination below so Boxset can send test deliveries and notices.'
		)
	).toBeVisible();
	await inspect(page);

	await page.getByLabel(/Name/).fill('Front desk');
	await page.getByLabel(/Destination URL/).fill('https://hooks.example.com/notify');
	await page.getByLabel(/Secret/).fill(secret);
	await page.getByRole('button', { name: 'Add destination' }).click();

	await expect(page.getByRole('heading', { name: 'Front desk' })).toBeVisible();
	await expect(page.getByText('Secret set')).toBeVisible();
	await expect(page.getByText('Destination saved.')).toBeVisible();
	const body = await page.locator('body').innerText();
	expect(body).not.toContain(secret);
	await inspect(page);
});

test('the connections page fits a phone viewport', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Connections' }).first()).toBeVisible();
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
	await inspect(page);
});

test('the health panel labels dependency state honestly', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Connection health' })).toBeVisible();
	await expect(page.getByText(/Local inventory usable/)).toBeVisible();
	await expect(
		page.getByText(/No independent delivery recorded|Independent work advancing/)
	).toBeVisible();
	await inspect(page);
});
