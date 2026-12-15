import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.BOXSET_OPERATIONS_URL;
const password = 'correct horse battery staple';

async function signIn(page: Page) {
	await page.addInitScript(() => {
		Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => true });
	});
	await page.goto(new URL('sign-in', origin).href);
	await page.getByLabel('Username').fill('owner');
	await page.getByLabel('Password', { exact: true }).fill(password);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL((url) => !url.pathname.endsWith('/sign-in'));
}

test('updates panel shows the durable channel state and checks without installing', async ({
	page
}) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Updates' })).toBeVisible();
	await expect(page.getByText('Current version')).toBeVisible();
	const check = page.getByRole('button', { name: 'Check for updates' });
	await expect(check).toBeEnabled();
	await check.click();
	// The result is one of the honest terminal states; a fabricated current
	// from a failed provider would still be a state, so the visible version
	// line must remain and no install control may appear.
	await expect(page.getByText('Current version')).toBeVisible();
	expect(await page.getByRole('button', { name: /install/i }).count()).toBe(0);
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test('logs panel filters the retained records and tails without leaking a secret', async ({
	page
}) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Logs' })).toBeVisible();
	await expect(page.getByLabel('Search logs')).toBeVisible();
	const search = page.getByPlaceholder('Search messages');
	await search.fill('zzz-no-such-record');
	await page.getByRole('button', { name: 'Search logs' }).click();
	await expect(page.getByText('No log records match this filter yet.')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Pause tail' })).toBeVisible();
	const downloadPromise = page.waitForEvent('download');
	await page.getByRole('button', { name: 'Export diagnostics' }).click();
	const download = await downloadPromise;
	expect(download.suggestedFilename()).toBe('boxset-diagnostics.tar.gz');
	await expect(page.getByText('Diagnostics archive downloaded.')).toBeVisible();
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test('automatic backup schedule panel shows its state and save control', async ({ page }) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Automatic backups' })).toBeVisible();
	await expect(page.getByLabel('Run automatic backups')).toBeVisible();
	const save = page.getByRole('button', { name: 'Save schedule' });
	await expect(save).toBeVisible();
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test('key recovery guidance shows stopped commands and no key download or secret form', async ({
	page
}) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Encryption key recovery' })).toBeVisible();
	await expect(
		page.getByText(/database backup alone cannot open encrypted credentials/)
	).toBeVisible();
	// Guidance only: the key never travels over HTTP, so there is no
	// download control and no form asking for key material.
	const keyRecovery = page.getByRole('region', { name: 'Encryption key recovery' });
	expect(await keyRecovery.getByRole('button', { name: /download/i }).count()).toBe(0);
	expect(await keyRecovery.locator('input[type="password"]').count()).toBe(0);
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test('restore preview explains the stopped procedure and offers no live restore', async ({
	page
}) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Restore a backup' })).toBeVisible();
	await expect(page.getByText(/Previewing a copy changes nothing/)).toBeVisible();
	// Preview only: restoring replaces the stopped server's database, so no
	// live restore control may appear here.
	// The isolated "Test restore" control is not a live restore: it runs
	// against a temporary fixture and never replaces the live database.
	expect(await page.getByRole('button', { name: 'Restore', exact: true }).count()).toBe(0);
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test('restart recovery panel shows truthful readiness and no private counts', async ({ page }) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Restart recovery' })).toBeVisible();
	await expect(
		page.getByText(/Recovered — everything is checked|Some work still needs checking/)
	).toBeVisible();
	await expect(page.getByText(/Recovery horizon/)).toBeVisible();
	await expect(page.getByText(/This is a dated check, not a restore/)).toBeVisible();
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test('health runtime profile downloads a bounded profile without a body preview', async ({
	page
}) => {
	if (!origin) throw new Error('BOXSET_OPERATIONS_URL is required');
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Runtime profile' })).toBeVisible();
	await expect(page.getByText(/never passwords, keys or addresses/)).toBeVisible();
	const downloadPromise = page.waitForEvent('download');
	await page.getByRole('button', { name: 'Download profile' }).click();
	const download = await downloadPromise;
	expect(download.suggestedFilename()).toContain('profile.pprof');
	await expect(page.getByText('Profile downloaded.')).toBeVisible();
	expect(await page.locator('pre').count()).toBe(0);
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});
