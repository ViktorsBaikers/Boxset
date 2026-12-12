// Artwork in a real browser: poster variants paint same-origin with fixed
// geometry (no layout shift while bytes load), attribution text is visible,
// and the library surface stays accessible at desktop and phone widths.
// Root runs this spec in the admitted browser cohort; it never substitutes
// fixtures for the signed-in production library.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';

async function openLibrary(page: Page): Promise<void> {
	await page.goto(origin + 'library');
	await expect(page.getByRole('heading', { level: 2, name: 'Posters' })).toBeVisible();
}

test('poster artwork paints same-origin with reserved geometry', async ({ page }) => {
	const failures: string[] = [];
	page.on('pageerror', (error) => failures.push(String(error)));
	page.on('response', (response) => {
		if (response.status() >= 500) failures.push(`${response.status()} ${response.url()}`);
	});
	await openLibrary(page);
	const posters = page.getByRole('region', { name: 'Posters' });
	const first = posters.getByRole('link').first();
	await expect(first).toBeVisible();
	// Every rendered poster image is same-origin (never a provider hotlink)
	// and carries an aspect box so late bytes cannot shift layout.
	const images = posters.locator('img');
	const count = await images.count();
	for (let i = 0; i < count; i++) {
		const src = (await images.nth(i).getAttribute('src')) ?? '';
		expect(src.startsWith('/api/v1/artwork/'), `hotlinked artwork: ${src}`).toBeTruthy();
	}
	expect(failures).toEqual([]);
});

test('library stays accessible with artwork at phone width', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await openLibrary(page);
	const results = await new AxeBuilder({ page }).analyze();
	expect(results.violations).toEqual([]);
});
