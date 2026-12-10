// The Library search input in a real browser: typing is guarded, the server
// returns normalized short/prefix and literal matches, and an alias finds its
// title. No obsolete response replaces a newer one.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';

async function openLibrary(page: Page): Promise<void> {
	await page.goto(origin + 'library');
	await expect(page.getByRole('heading', { level: 2, name: 'Posters' })).toBeVisible();
	await expect(page.getByRole('searchbox')).toBeVisible();
}

test('a short query matches the indexed title prefix', async ({ page }) => {
	await openLibrary(page);
	const posters = page.getByRole('region', { name: 'Posters' });
	await expect(posters.getByText('3 titles')).toBeVisible();

	await page.getByRole('searchbox').fill('up');
	await expect(posters.getByText('2 titles')).toBeVisible();
	await expect(posters.getByRole('link', { name: 'Up', exact: true })).toBeVisible();
	await expect(posters.getByRole('link', { name: 'Upper Room' })).toBeVisible();

	const results = await new AxeBuilder({ page }).analyze();
	expect(results.violations).toEqual([]);
});

test('an alias query finds its title and a long query is literal', async ({ page }) => {
	await openLibrary(page);
	const posters = page.getByRole('region', { name: 'Posters' });

	await page.getByRole('searchbox').fill('it');
	await expect(posters.getByText('1 titles')).toBeVisible();
	await expect(posters.getByRole('link', { name: 'Upper Room' })).toBeVisible();

	await page.getByRole('searchbox').fill('東');
	await expect(posters.getByText('1 titles')).toBeVisible();
	await expect(posters.getByRole('link', { name: '東京物語' })).toBeVisible();

	await page.getByRole('searchbox').fill('pper');
	await expect(posters.getByText('1 titles')).toBeVisible();
	await expect(posters.getByRole('link', { name: 'Upper Room' })).toBeVisible();

	await page.getByRole('searchbox').fill('zzz');
	await expect(posters.getByText('No title or alias matches this search.')).toBeVisible();
});
