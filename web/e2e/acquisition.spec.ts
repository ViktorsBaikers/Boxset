// The acquisition settings surface in a real browser: the generated indexer
// form renders from the backend schema, the submitted credential never appears
// in the DOM, and the page meets the accessibility bar. The harness does not
// run this file yet; it is the recorded browser proof for the acquisition
// settings route.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';
const password = 'correct horse battery staple';

async function signIn(page: Page): Promise<void> {
	await page.goto(origin);
	await page.getByRole('link', { name: 'Sign in', exact: true }).click();
	await page.getByLabel('Username').fill('owner');
	await page.getByLabel('Password', { exact: true }).fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await expect(page.getByRole('status')).toHaveText(/^\s*Boxset is ready\.\s*$/);
}

test('acquisition settings renders the generated form and never renders a typed secret', async ({
	page
}) => {
	await signIn(page);
	await page.goto(origin + '/settings/acquisition');
	await expect(page.getByRole('heading', { name: 'Acquisition' })).toBeVisible();
	await expect(page.getByRole('button', { name: 'Add indexer' })).toBeVisible();
	const key = page.getByLabel('API key', { exact: true });
	await expect(key).toHaveAttribute('type', 'password');
	// A typed secret lives in the input's value only: it is never rendered as
	// body text and never lands in an attribute.
	await key.fill('secret-key');
	await expect(key).toHaveValue('secret-key');
	expect(await page.locator('body').evaluate((el) => el.outerHTML)).not.toContain('secret-key');
	await expect(page.locator('body')).not.toContainText('secret-key');

	const results = await new AxeBuilder({ page }).analyze();
	expect(results.violations).toEqual([]);
});

test('a signed-out account sees the denial copy and no form', async ({ page }) => {
	await page.goto(origin + '/settings/acquisition');
	await expect(page.getByText('Sign in to check this Boxset.')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Add indexer' })).toHaveCount(0);
	await expect(page.getByText('This account cannot manage acquisition settings.')).toHaveCount(0);
});
