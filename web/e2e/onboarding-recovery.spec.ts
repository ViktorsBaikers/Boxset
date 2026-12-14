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
	rights: ['status:read', 'library:read', 'library:manage'],
	credential: 'cookie',
	installId: 'abcdef123456',
	permissionKey: 'a'.repeat(64),
	restoreEpoch: 1,
	expiresAt: '2026-11-23T00:00:00Z',
	localBypassEnabled: false,
	canLogout: true
};

const progress = {
	contract: 'onboarding-progress-1',
	revision: '1',
	resumeStep: 'folders',
	configured: false,
	completed: false,
	steps: [
		{
			step: 'folders',
			mark: 'committed',
			revision: '1',
			capability: 'current',
			bindings: [{ kind: 'root', id: 'media', revision: '1' }]
		}
	]
};

const routeEvidence = {
	rootId: 'media',
	revision: '1',
	observedRevision: '1',
	state: 'available',
	capability: 'current',
	writable: true,
	hardlink: 'supported',
	binRename: 'same_filesystem',
	case: 'sensitive',
	normalize: 'none',
	inodeStable: true
};

function catalogue() {
	return {
		generation: {
			id: 3,
			rootPath: '/media',
			state: 'complete',
			entryCount: 3,
			candidateCount: 2,
			unknownCount: 1,
			createdAt: 1705028645
		},
		observations: [
			{
				id: 1,
				generationId: 3,
				rawRelativePath: 'Movies/Film/Film.mkv',
				sizeBytes: 1234,
				mtimeNs: 1,
				kind: 'media',
				classification: 'candidate',
				observedAt: 1705028645
			},
			{
				id: 2,
				generationId: 3,
				rawRelativePath: 'Movies/Film/poster.jpg',
				sizeBytes: 55,
				mtimeNs: 1,
				kind: 'image',
				classification: 'unmatched',
				observedAt: 1705028645
			}
		]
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
	test(`${base}: nested existing media preview reaches the wizard and a guessed confirmation is refused without a receipt`, async ({
		page
	}) => {
		expect(origin).toBeTruthy();
		const writes: string[] = [];
		await page.route('**/ping', (route) =>
			route.fulfill({ status: 200, headers: { 'X-Boxset-State': 'ready' }, body: '' })
		);
		await page.route('**/api/v1/**', (route) => {
			const url = new URL(route.request().url());
			const json = (body: unknown, status = 200) =>
				route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
			if (route.request().method() !== 'GET')
				writes.push(`${route.request().method()} ${url.pathname}`);
			if (url.pathname.endsWith('/session')) return json(session);
			if (url.pathname === '/api/v1/onboarding') return json(progress);
			if (url.pathname.startsWith('/api/v1/onboarding/routes/')) return json(routeEvidence);
			if (url.pathname.endsWith('/files/catalogue')) return json(catalogue());
			if (url.pathname.endsWith('/versions/assignments')) {
				return json({
					items: [
						{
							state: 'ambiguous',
							reason: 'correspondence_unverified',
							slotId: 7,
							relativePath: 'Movies/Film/Film.mkv'
						}
					]
				});
			}
			return json({ code: 'not_found' }, 404);
		});
		await page.setViewportSize({ width: 1440, height: 900 });
		await page.goto(`${origin}/onboarding`);
		await expect(page.getByText('Movies/Film/Film.mkv')).toBeVisible();
		await expect(page.getByText('Present, but not adoptable')).toBeVisible();

		// Confirming without a verified match ref keeps the button
		// disabled; with a ref the original owner refuses the guessed
		// correspondence and no receipt is claimed.
		const slot = page.getByLabel('Version slot ID for Movies/Film/Film.mkv');
		const confirm = page.getByRole('button', { name: 'Confirm this file' }).first();
		await expect(confirm).toBeDisabled();
		await slot.fill('7');
		await page.getByLabel('Verified match reference for Movies/Film/Film.mkv').fill('sel:film');
		await confirm.click();
		await expect(page.getByText(/stays in review\. Nothing was recorded/)).toBeVisible();
		await expect(page.getByText(/Confirmed in place/)).toHaveCount(0);
		expect(writes).toEqual(['POST /api/v1/versions/assignments']);

		await inspect(page);
		await page.setViewportSize({ width: 390, height: 844 });
		await expect(page.getByText('Movies/Film/Film.mkv')).toBeVisible();
		await inspect(page);
	});
}
