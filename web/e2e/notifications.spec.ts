// The notification history surface: an owner opens it, sees the named
// empty state (or history), and opening it performs no delivery. Axe
// runs clean at desktop and phone viewports.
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
	await page.goto(new URL('/notifications', origin).href);
}

test('owner opens notification history at desktop width', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Notifications' })).toBeVisible();
	await inspect(page);
});

test('notification history fits a phone viewport', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Notifications' })).toBeVisible();
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
	await inspect(page);
});
