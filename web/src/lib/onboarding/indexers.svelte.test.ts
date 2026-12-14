import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Indexers from './indexers.svelte';

const api = vi.hoisted(() => ({
	indexers: vi.fn(),
	indexerSettings: vi.fn(),
	createIndexer: vi.fn(),
	updateIndexer: vi.fn(),
	deleteIndexer: vi.fn(),
	testIndexer: vi.fn(),
	previewIndexerPull: vi.fn(),
	applyIndexerPull: vi.fn(),
	saveIndexerSettings: vi.fn()
}));

vi.mock('$app/navigation', () => ({ beforeNavigate: vi.fn(), goto: vi.fn() }));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		indexers: api.indexers,
		indexerSettings: api.indexerSettings,
		createIndexer: api.createIndexer,
		updateIndexer: api.updateIndexer,
		deleteIndexer: api.deleteIndexer,
		testIndexer: api.testIndexer,
		previewIndexerPull: api.previewIndexerPull,
		applyIndexerPull: api.applyIndexerPull,
		saveIndexerSettings: api.saveIndexerSettings
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const settingsFixture = {
	fields: [
		{ name: 'key', label: 'Key', kind: 'text', required: true },
		{ name: 'name', label: 'Name', kind: 'text', required: true },
		{ name: 'kind', label: 'Kind', kind: 'text', required: true },
		{ name: 'baseUrl', label: 'Base URL', kind: 'text', required: true },
		{ name: 'apiPath', label: 'API path', kind: 'text', required: false },
		{ name: 'apiKey', label: 'API key', kind: 'secret', required: false },
		{ name: 'apiLimit', label: 'API limit', kind: 'number', required: true },
		{ name: 'grabLimit', label: 'Grab limit', kind: 'number', required: true }
	],
	rss: { minutes: 30, clamped: 30, enabled: true, revision: 1 }
};

function previewPage(overrides: Record<string, unknown> = {}) {
	return {
		id: 'a'.repeat(64),
		digest: 'a'.repeat(64),
		managerRevision: 'b'.repeat(64),
		localRevision: 'c'.repeat(64),
		schemaRevision: 1,
		targetCount: 1,
		targetRevision: 'd'.repeat(64),
		cursor: '',
		total: 1,
		actionable: 1,
		changes: [
			{
				sourceKey: 'news',
				sourceId: 1,
				sourceName: 'News',
				field: 'baseUrl',
				action: 'set',
				current: 'http://old.test',
				next: 'http://new.test'
			}
		],
		...overrides
	};
}

async function renderEditable() {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(settingsFixture));
	await render(Indexers, { props: { editable: true } });
}

test('schema form and manager pull mount with local limits untouched', async () => {
	await renderEditable();

	// The actual admitted schema fields render, secrets masked as passwords.
	await expect.element(page.getByLabelText(/Name/)).toBeVisible();
	await expect.element(page.getByLabelText(/API limit/)).toBeVisible();
	await expect.element(page.getByText(/masked manager key never replaces/)).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Preview changes' })).toBeVisible();
});

test('partial preview cannot apply until every page is reviewed', async () => {
	await renderEditable();
	api.previewIndexerPull
		.mockResolvedValueOnce(previewPage({ cursor: 'next-page', total: 2, actionable: 2 }))
		.mockResolvedValueOnce(
			previewPage({
				total: 2,
				actionable: 2,
				changes: [
					{
						sourceKey: 'news',
						sourceId: 1,
						sourceName: 'News',
						field: 'apiPath',
						action: 'set',
						current: '/api',
						next: '/api/v2'
					}
				]
			})
		);
	api.applyIndexerPull.mockResolvedValue({ applied: 1, unchanged: 0, stopped: 0, sources: [] });

	await page.getByLabelText(/Prowlarr base URL/).fill('http://manager.test');
	await page.getByLabelText(/Prowlarr API key/).fill('manager-key');
	await page.getByRole('button', { name: 'Preview changes' }).click();

	await expect.element(page.getByText(/Showing 1 of 2 reviewed field changes/)).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Apply reviewed changes' })).toBeDisabled();

	await page.getByRole('button', { name: 'Load more changes' }).click();
	await expect.element(page.getByText(/Showing 2 of 2 reviewed field changes/)).toBeVisible();
	await page.getByRole('button', { name: 'Apply reviewed changes' }).click();

	await expect.element(page.getByText(/Applied 1 sources, 0 unchanged, 0 stopped/)).toBeVisible();
	// The apply carries the reviewed identity, never field values or keys.
	expect(api.applyIndexerPull).toHaveBeenCalledWith(
		expect.objectContaining({ previewId: 'a'.repeat(64), digest: 'a'.repeat(64) })
	);
	const applied = api.applyIndexerPull.mock.calls.at(-1)?.[0] as Record<string, unknown>;
	expect(applied).not.toHaveProperty('changes');
});

test('without provider rights the form and pull stay hidden', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(settingsFixture));
	await render(Indexers, { props: { editable: false } });

	await expect.element(page.getByText(/masked manager key never replaces/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Preview changes' }).query()).toBeNull();
	expect(document.body.textContent ?? '').not.toContain('Prowlarr base URL');
});
