import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';

// Discover modes over the shared catalogue: a member browses each
// mode, hides only their own requested titles, and never sees a
// sibling member's request facts. The API fixture answers the session
// and the one Discover read; no identity filter is ever sent.
const origins = [process.env.S5_DEV_URL].filter(Boolean) as string[];

const session = {
	user: {
		id: 7,
		username: 'member',
		role: 'member',
		revision: 1,
		disabled: false,
		createdAt: '2026-10-24T00:00:00Z'
	},
	rights: ['library:read', 'status:read'],
	credential: 'cookie',
	installId: 'abcdef123456',
	permissionKey: 'b'.repeat(64),
	restoreEpoch: 1,
	expiresAt: '2026-11-23T00:00:00Z',
	localBypassEnabled: false,
	canLogout: true
};

test.describe('Discover', () => {
	for (const origin of origins) {
		test(`modes and own hide-requested at ${origin}`, async ({ page }) => {
			const discoverUrls: string[] = [];
			await page.route('**/api/v1/session', (route) => route.fulfill({ json: session }));
			await page.route('**/api/v1/discover**', async (route) => {
				discoverUrls.push(route.request().url());
				const url = new URL(route.request().url());
				const hideRequested = url.searchParams.get('hide_requested') === 'true';
				await route.fulfill({
					json: {
						mode: url.searchParams.get('mode') ?? 'trending',
						total: hideRequested ? 1 : 2,
						items: hideRequested
							? [
									{
										key: 'quiet',
										slotId: 0,
										title: 'Quiet',
										kind: 'movie',
										trendScore: 1,
										popularity: 1,
										owned: false,
										requested: false
									}
								]
							: [
									{
										key: 'trend-top',
										slotId: 1,
										title: 'Trending Top',
										kind: 'movie',
										trendScore: 90,
										popularity: 10,
										owned: false,
										requested: true
									},
									{
										key: 'quiet',
										slotId: 0,
										title: 'Quiet',
										kind: 'movie',
										trendScore: 1,
										popularity: 1,
										owned: false,
										requested: false
									}
								]
					}
				});
			});

			await page.goto(`${origin}/discover`);
			await expect(page.getByText('Trending Top')).toBeVisible();
			await expect(page.getByText('You requested this')).toBeVisible();

			await page.getByLabel('Hide what I requested').check();
			await expect(page.getByText('Trending Top')).toHaveCount(0);
			await expect(page.getByText('Quiet')).toBeVisible();

			for (const url of discoverUrls) {
				expect(url).not.toContain('actor');
				expect(url).not.toContain('user_id');
				expect(url).not.toContain('requested_by');
			}

			const results = await new AxeBuilder({ page }).analyze();
			expect(results.violations).toEqual([]);
		});
	}
});
