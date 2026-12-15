// The Settings delivery journey: an owner signs in and opens Settings.
// Over the HTTP fixture origin the browser-notifications section must
// name the HTTPS requirement, show the reverse-proxy guidance, and
// offer no enable/install affordance — the library stays usable, the
// prompt stays absent. Over an HTTPS origin (when the fixture provides
// one) the section must instead name the push setup state without a
// misleading success claim. Axe runs clean at desktop and phone sizes.
// Actual HTTPS registration/send/receipt is checkpoint-gated on a real
// HTTPS origin and push recipient; this spec never fakes either.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL;
const password = 'correct horse battery staple';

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
	await page.goto(new URL('/settings', origin).href);
}

test('Settings names the HTTPS requirement over HTTP and offers no prompt', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);

	await expect(page.getByRole('heading', { name: 'Browser notifications' })).toBeVisible();
	const scheme = new URL(origin as string).protocol;
	if (scheme === 'https:') {
		await expect(
			page.getByText(
				/Browser notifications are not set up|on for this browser|denied|does not offer/
			)
		).toBeVisible();
	} else {
		await expect(page.getByText(/Browser notifications and installation need HTTPS/)).toBeVisible();
		await expect(page.getByText(/reverse proxy that terminates HTTPS/)).toBeVisible();
		await expect(page.getByRole('button', { name: 'Enable browser notifications' })).toBeHidden();
	}
	await inspect(page);
});

test('the delivery section fits a phone viewport', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Browser notifications' })).toBeVisible();
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
	await inspect(page);
});
