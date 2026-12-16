// Explicit anime scope in a real browser: recorded titles, namespaced
// cross-references and the source licence notice paint from the production
// API at desktop and phone widths. Root runs this spec in the admitted
// browser cohort against the composed server fixture.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';
const titleRef = process.env.ANIME_TITLE_REF ?? '1';

async function openAnime(page: Page): Promise<void> {
	await page.goto(origin + 'series/' + titleRef + '/anime');
	await expect(page.getByRole('heading', { level: 1, name: 'Anime sources' })).toBeVisible();
}

test('recorded alias, cross-reference and attribution are visible', async ({ page }) => {
	const failures: string[] = [];
	page.on('pageerror', (error) => failures.push(String(error)));
	page.on('response', (response) => {
		if (response.status() >= 500) failures.push(`${response.status()} ${response.url()}`);
	});
	await openAnime(page);
	await expect(
		page.getByRole('region', { name: 'Evidence for this title' }).getByText('進撃の巨人')
	).toBeVisible();
	await expect(
		page
			.getByRole('region', { name: 'Evidence for this title' })
			.getByText(/also recorded for another title/)
	).toBeVisible();
	await expect(
		page
			.getByRole('region', { name: 'Evidence for this title' })
			.getByText(/anidb:9409 ↔ anilist:117929/)
	).toBeVisible();
	await expect(page.getByText(/Fribb\/anime-lists/).first()).toBeVisible();
	await expect(page.getByText(/used with attribution/).first()).toBeVisible();
	expect(failures).toEqual([]);
});

test('numbering choice persists for this title across reopen', async ({ page }) => {
	await openAnime(page);
	await page.getByLabel(/Absolute numbering/).click();
	await expect(page.getByText('Absolute numbering preferred')).toBeVisible();
	await page.reload();
	await expect(page.getByText('Absolute numbering preferred')).toBeVisible();
	const checked = page.getByLabel(/Absolute numbering/);
	await expect(checked).toBeChecked();
});

test('anime scope stays accessible at phone width', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await openAnime(page);
	await expect(
		page.getByRole('region', { name: 'Evidence for this title' }).getByText('進撃の巨人')
	).toBeVisible();
	const results = await new AxeBuilder({ page }).analyze();
	expect(results.violations).toEqual([]);
});
