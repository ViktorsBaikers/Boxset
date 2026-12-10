// The Library Poster page in a real browser: the production SPA reaches the
// generated server page, renders the server order and total, keeps a withheld
// name as a named state, and meets the accessibility bar at desktop and phone
// widths.
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

declare const process: { env: Record<string, string | undefined> };

const origin = process.env.S5_DEV_URL ?? 'http://127.0.0.1:8484';

async function openLibrary(page: Page): Promise<void> {
	await page.goto(origin + 'library');
	await expect(page.getByRole('heading', { level: 2, name: 'Posters' })).toBeVisible();
}

test('the poster page shows the server order, real total and withheld name', async ({ page }) => {
	const failures: string[] = [];
	page.on('pageerror', (error) => failures.push(String(error)));
	page.on('response', (response) => {
		if (response.status() >= 500) failures.push(`${response.status()} ${response.url()}`);
	});
	page.on('console', (message) => {
		if (message.type() === 'error' && !/status of 5\d\d/.test(message.text()))
			failures.push(message.text());
	});
	await openLibrary(page);
	const posters = page.getByRole('region', { name: 'Posters' });
	await expect(posters.getByText('3 titles')).toBeVisible();
	const names = (await posters.getByRole('link').allTextContents()).map((text) => text.trim());
	expect(names.slice(0, 2)).toEqual(['America', 'アメリア']);
	await expect(posters.getByText('The source cannot show this name here.')).toBeVisible();
	const results = await new AxeBuilder({ page }).analyze();
	expect(results.violations).toEqual([]);
	expect(failures).toEqual([]);
});

test('the poster page stays readable on a phone', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await openLibrary(page);
	const posters = page.getByRole('region', { name: 'Posters' });
	await expect(posters.getByText('3 titles')).toBeVisible();
	await expect(posters.getByRole('link', { name: 'America' })).toBeVisible();
	const overflow = await page.evaluate(
		() => document.documentElement.scrollWidth <= window.innerWidth + 1
	);
	expect(overflow).toBe(true);
});
