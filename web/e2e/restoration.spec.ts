import { expect, test } from '@playwright/test';

// Public-shell deployment proof: the worker caches public build assets only,
// the shell reopens offline as the public shell, and no API response is ever
// a cache entry. Origins are full shell URLs served by the Go driver.

const origins = {
	dev: process.env.BOXSET_RESTORATION_DEV_URL,
	preview: process.env.BOXSET_RESTORATION_PREVIEW_URL
};

for (const [mode, origin] of Object.entries(origins)) {
	test(`${mode}: worker caches public assets only and the shell reopens offline`, async ({
		page,
		context
	}) => {
		expect(origin, `BOXSET_RESTORATION URL for ${mode}`).toBeTruthy();

		const script = await page.request.get(new URL('service-worker.js', origin).toString());
		expect(script.status()).toBe(200);
		expect(script.headers()['cache-control']).toBe('no-cache');

		await page.goto(origin as string);
		await page.waitForFunction(async () => {
			const registration = await navigator.serviceWorker.ready;
			return registration.active !== null;
		});

		const inventory = await page.evaluate(async () => {
			const names = await caches.keys();
			const entries: string[] = [];
			for (const name of names) {
				const cache = await caches.open(name);
				for (const request of await cache.keys()) entries.push(new URL(request.url).pathname);
			}
			return { names, entries };
		});
		expect(inventory.names.length).toBeGreaterThan(0);
		for (const name of inventory.names) expect(name.startsWith('boxset-assets-')).toBe(true);
		expect(inventory.entries.length).toBeGreaterThan(0);
		for (const pathname of inventory.entries) {
			expect(pathname.includes('/api/')).toBe(false);
			expect(
				pathname.includes('/_app/') ||
					pathname === new URL(origin as string).pathname.replace(/\/$/, '') ||
					pathname === new URL(origin as string).pathname
			).toBe(true);
		}

		await context.setOffline(true);
		await page.reload();
		await expect(page.locator('body')).toContainText('Boxset');
	});
}
