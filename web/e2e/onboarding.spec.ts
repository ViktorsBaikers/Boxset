import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

const origins = { root: process.env.S5_DEV_URL, media: process.env.S5_PREVIEW_URL };

const session = {
	user: {
		id: 1,
		username: 'owner',
		role: 'admin',
		revision: 1,
		disabled: false,
		createdAt: '2026-10-24T00:00:00Z'
	},
	rights: ['status:read', 'library:read'],
	credential: 'cookie',
	installId: 'abcdef123456',
	permissionKey: 'a'.repeat(64),
	restoreEpoch: 1,
	expiresAt: '2026-11-23T00:00:00Z',
	localBypassEnabled: false,
	canLogout: true
};

function titlesPage() {
	return {
		items: [
			{
				id: 1,
				name: 'America',
				kind: 'movie',
				slotId: 1,
				revision: 1,
				monitored: true,
				profile: 'HD-1080p',
				mediaState: 'on_disk',
				sizeBytes: 100,
				spine: { fullCount: 1, omittedCount: 0, marks: [{ id: 'slot:1:0', state: 'on_disk' }] }
			}
		],
		total: 1,
		collectionRevision: 4,
		changed: false,
		projectionVersion: 1,
		queryFingerprint: 'b'.repeat(64),
		resolvedLanguage: 'en'
	};
}

async function inspect(page: Page) {
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
}

for (const [base, origin] of Object.entries(origins)) {
	test(`${base}: catalogue and read-only lookup work before setup completion`, async ({ page }) => {
		expect(origin).toBeTruthy();
		const writes: string[] = [];
		await page.route('**/ping', (route) =>
			route.fulfill({ status: 200, headers: { 'X-Boxset-State': 'ready' }, body: '' })
		);
		await page.route('**/api/v1/**', (route) => {
			const url = new URL(route.request().url());
			if (route.request().method() !== 'GET')
				writes.push(`${route.request().method()} ${url.pathname}`);
			const json = (body: unknown, status = 200) =>
				route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
			if (url.pathname.endsWith('/session')) return json(session);
			if (url.pathname.endsWith('/system/status')) return json({ state: 'ready' });
			if (url.pathname.endsWith('/home')) return json({ sections: [] });
			if (url.pathname.endsWith('/library/titles')) return json(titlesPage());
			if (url.pathname.endsWith('/metadata/search'))
				return json([
					{ tmdbId: 42, title: 'Found Film', year: 2024, overview: 'A find.', posterPath: '' }
				]);
			return json({ code: 'not_found' }, 404);
		});
		await page.setViewportSize({ width: 1440, height: 900 });
		await page.goto(`${origin}/`);
		await expect(page.getByText('America')).toBeVisible();
		await expect(page.getByText(/Wanted means/)).toBeVisible();
		await page.getByLabel('Title to look up').fill('Found Film');
		await page.getByRole('button', { name: 'Look up' }).click();
		await expect(page.getByText(/Found Film/)).toBeVisible();
		await inspect(page);
		await page.setViewportSize({ width: 390, height: 844 });
		await expect(page.getByText('America')).toBeVisible();
		await inspect(page);
		expect(writes).toEqual([]);
	});
}
