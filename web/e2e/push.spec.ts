// The push honesty journey: on the development origin (plain HTTP
// loopback, which browsers treat as a secure context) the settings page
// names the real state — push is not set up, so nothing is offered —
// and never shows an enable prompt or a success it cannot back. The
// HTTPS subscription proof needs a TLS reverse proxy in front of a real
// installation; that stays a browser-proof gate, not this spec.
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

test('connections settings claim no push the browser cannot back', async ({ page }) => {
	if (!origin) throw new Error('fixture installation missing');
	await page.setViewportSize({ width: 1440, height: 900 });
	await page.goto(new URL('/', origin).href);
	await page.getByLabel('Username').fill('owner');
	await page.getByLabel('Password', { exact: true }).fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.goto(new URL('/settings/connections', origin).href);

	await expect(page.getByRole('heading', { name: 'Browser notifications' })).toBeVisible();
	// No VAPID producer is wired on this installation: the panel says so
	// and offers no prompt, on either a secure or an insecure origin.
	await expect(
		page.getByText('Browser notifications are not set up on this Boxset yet.')
	).toBeVisible();
	await expect(page.getByRole('button', { name: 'Enable browser notifications' })).toHaveCount(0);
	const body = await page.locator('body').innerText();
	expect(body).not.toContain('Browser notifications are on for this browser.');
	await inspect(page);
});
