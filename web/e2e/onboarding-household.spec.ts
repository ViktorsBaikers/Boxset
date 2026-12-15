import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';

const origins = { root: process.env.S5_DEV_URL, media: process.env.S5_PREVIEW_URL };

const session = {
	user: {
		id: '1',
		name: 'member',
		role: 'member',
		createdAt: '2026-01-01T00:00:00Z'
	},
	rights: [
		'status:read',
		'library:read',
		'library:manage',
		'requests:read_own',
		'requests:write_own'
	],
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
			mark: 'not_started',
			working: 'unchecked',
			bindings: [{ kind: 'root', id: 'media' }]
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

const ownRequest = {
	id: 1,
	revision: 1,
	titleId: 10,
	slotId: 20,
	status: 'requested',
	reason: 'awaiting_admin_review',
	scopeText: 'exact season=2 episode=5',
	season: 2,
	episode: 5,
	edition: 'directors-cut',
	audioLanguage: 'en',
	subtitleLanguage: 'de',
	linked: 'created',
	available: false,
	createdAt: 1700000000
};

const ownSymptom = {
	id: 9,
	revision: 1,
	titleId: 10,
	requestId: 1,
	slotId: 20,
	reporterId: 2,
	status: 'unresolved',
	unknownVersion: true,
	note: 'picture stops halfway',
	createdAt: 1700000000,
	updatedAt: 1700000000
};

async function inspect(page: Page) {
	const scan = await new AxeBuilder({ page })
		.withTags(['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'])
		.analyze();
	expect(scan.violations).toEqual([]);
	expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
}

for (const [base, origin] of Object.entries(origins)) {
	test(`${base}: first household need section reaches the wizard without foreign data or optimistic availability`, async ({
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
			if (url.pathname === '/api/v1/requests') return json({ items: [ownRequest] });
			if (url.pathname === '/api/v1/request-symptoms') return json({ items: [ownSymptom] });
			if (url.pathname.endsWith('/files/catalogue'))
				return json({ generation: null, observations: [] });
			if (url.pathname.endsWith('/connections')) return json({ items: [] });
			return json({ code: 'not_found' }, 404);
		});
		await page.setViewportSize({ width: 1440, height: 900 });
		await page.goto(`${origin}/onboarding`);
		await expect(page.getByText('Your household requests')).toBeVisible();
		await expect(page.getByText(/catalogue is the same for everyone/)).toBeVisible();
		await expect(page.getByText('Problems with copies')).toBeVisible();
		await expect(page.getByText('Which copy is affected is not known yet.')).toBeVisible();
		await expect(page.getByText(/stays open until it is marked resolved/)).toBeVisible();
		// The section never claims an optimistic availability for a
		// merely saved waiting need, and no other person's request
		// data exists in this mock to leak.
		await expect(page.getByText(/Available — verified publication/)).toHaveCount(0);
		expect(writes).toEqual([]);
		await inspect(page);
		await page.setViewportSize({ width: 390, height: 844 });
		await expect(page.getByText('Your household requests')).toBeVisible();
		await inspect(page);
	});
}
