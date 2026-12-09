import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Settings from './Settings.svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/settings/acquisition/+page.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({
	session: vi.fn(),
	indexers: vi.fn(),
	indexerSettings: vi.fn(),
	createIndexer: vi.fn(),
	updateIndexer: vi.fn(),
	deleteIndexer: vi.fn(),
	testIndexer: vi.fn(),
	pullIndexers: vi.fn(),
	saveIndexerSettings: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		session: api.session,
		indexers: api.indexers,
		indexerSettings: api.indexerSettings,
		createIndexer: api.createIndexer,
		updateIndexer: api.updateIndexer,
		deleteIndexer: api.deleteIndexer,
		testIndexer: api.testIndexer,
		pullIndexers: api.pullIndexers,
		saveIndexerSettings: api.saveIndexerSettings
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const fields = [
	{ name: 'key', label: 'Key', kind: 'text', required: true },
	{ name: 'name', label: 'Name', kind: 'text', required: true },
	{
		name: 'kind',
		label: 'Kind',
		kind: 'text',
		required: true,
		options: ['newznab', 'torznab']
	},
	{ name: 'baseUrl', label: 'Base URL', kind: 'text', required: true },
	{ name: 'apiPath', label: 'API path', kind: 'text', required: false },
	{ name: 'apiKey', label: 'API key', kind: 'secret', required: false },
	{ name: 'enabled', label: 'Enabled', kind: 'boolean', required: false },
	{ name: 'apiLimit', label: 'API limit', kind: 'number', required: true },
	{ name: 'apiWindowSeconds', label: 'API window', kind: 'number', required: true },
	{ name: 'grabLimit', label: 'Grab limit', kind: 'number', required: true },
	{ name: 'grabWindowSeconds', label: 'Grab window', kind: 'number', required: true }
];

const settings = { fields, rss: { minutes: 30, clamped: 30, enabled: true, revision: 1 } };

const configured = {
	id: 1,
	key: 'news',
	name: 'News',
	kind: 'newznab',
	baseUrl: 'http://indexer.test',
	apiPath: '/api',
	masked: '••••-key',
	enabled: true,
	configRevision: 2,
	capabilityRevision: 1,
	apiLimit: 1,
	apiWindowSeconds: 60,
	grabLimit: 1,
	grabWindowSeconds: 60
};

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

test('the acquisition settings composition mounts the existing indexer form and its states', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	await render(Settings, { props: { editable: true } });
	await expect.element(page.getByText('No indexer is configured yet.')).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Add indexer' })).toBeVisible();
	await expect.element(page.getByRole('combobox', { name: 'Kind' })).toBeVisible();
	expect(page.getByRole('combobox', { name: 'Kind' }).element().tagName).toBe('SELECT');
});

test('a denied account sees the denial and no form', async () => {
	api.indexers.mockRejectedValue(new ApiError(403, 'forbidden'));
	api.indexerSettings.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Settings, { props: { editable: false } });
	await expect.element(page.getByText('This account cannot manage indexers.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Add indexer' }).query()).toBeNull();
});

test('the route reports 401, 403 and 500 with its own copy and no form', async () => {
	for (const [status, copy] of [
		[401, 'Sign in to check this Boxset.'],
		[403, 'This account cannot manage acquisition settings.'],
		[500, 'The acquisition settings could not be loaded.']
	] as const) {
		api.session.mockRejectedValue(new ApiError(status, 'failure'));
		await renderPage();
		await expect.element(page.getByText(copy)).toBeVisible();
		expect(page.getByRole('button', { name: 'Add indexer' }).query()).toBeNull();
		await cleanup();
	}
});

test('a configured source saves a valid edit and never renders the submitted secret', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	api.createIndexer.mockResolvedValue(structuredClone(configured));
	await render(Settings, { props: { editable: true } });
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect.element(page.getByText('Saved News.')).toBeVisible();
	await expect.element(page.getByLabelText('API key')).toHaveValue('');
	const kind = page.getByRole('combobox', { name: 'Kind' }).element() as HTMLSelectElement;
	expect(kind.value).toBe('newznab');
	expect(kind.getAttribute('aria-invalid')).toBeNull();
	expect(kind.checkValidity()).toBe(true);
	expect(page.getByLabelText('API key').element().outerHTML).not.toContain('secret-key');
	expect(document.body.outerHTML).not.toContain('secret-key');
	const payload = api.createIndexer.mock.calls[0]?.[0];
	expect(payload.apiKey).toBe('secret-key');
	expect(payload.kind).toBe('newznab');
});

test('a save is announced and the submit stays disabled until it settles', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	let resolve: (value: unknown) => void = () => {};
	api.createIndexer.mockImplementation(() => {
		const deferred = Promise.withResolvers<unknown>();
		resolve = deferred.resolve;
		return deferred.promise;
	});
	await render(Settings, { props: { editable: true } });
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect.element(page.getByText('Saving…')).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Add indexer' })).toBeDisabled();
	resolve(structuredClone(configured));
	await expect.element(page.getByText('Saved News.')).toBeVisible();
});

test('an invalid submission and a provider refusal name their own plain cause', async () => {
	api.indexers.mockResolvedValue([structuredClone(configured)]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	api.createIndexer.mockRejectedValue(new ApiError(400, 'body_invalid'));
	await render(Settings, { props: { editable: true } });
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect.element(page.getByText('Check the indexer fields and try again.')).toBeVisible();

	await cleanup();
	api.testIndexer.mockRejectedValue(new ApiError(422, 'provider_auth_failed'));
	await render(Settings, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Test News' }));
	await expect
		.element(page.getByText('News refused the API key. Check the key and test again.'))
		.toBeVisible();
	expect(document.body.textContent).not.toContain('provider_auth_failed');
});

test('editing a configured row reuses the form and keeps the sealed key', async () => {
	api.indexers.mockResolvedValue([structuredClone(configured)]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	api.updateIndexer.mockImplementation((_id: number, body: Record<string, unknown>) =>
		Promise.resolve({
			...structuredClone(configured),
			name: String(body.name),
			enabled: body.enabled === true
		})
	);
	await render(Settings, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Edit News' }));
	await vi.waitFor(() => {
		expect(document.activeElement).toBe(page.getByRole('heading', { name: 'Edit News' }).element());
	});
	await expect.element(page.getByLabelText('API key')).toHaveValue('');
	await userEvent.click(page.getByRole('button', { name: 'Save changes' }));
	await expect.element(page.getByText('Saved News.')).toBeVisible();
	const [id, unchanged] = api.updateIndexer.mock.calls[0] as [number, Record<string, unknown>];
	expect(id).toBe(1);
	expect(unchanged.expectedRevision).toBe(2);
	expect(unchanged.apiKey).toBe('');
	expect(unchanged.enabled).toBe(true);

	await userEvent.click(page.getByRole('button', { name: 'Edit News' }));
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Renamed');
	await userEvent.click(page.getByRole('button', { name: 'Save changes' }));
	await expect
		.element(page.getByText('Saved Renamed. It stays disabled until a new Test passes.'))
		.toBeVisible();
	const [, changed] = api.updateIndexer.mock.calls[1] as [number, Record<string, unknown>];
	expect(changed.enabled).toBe(false);

	await userEvent.click(page.getByRole('button', { name: 'Edit Renamed' }));
	await userEvent.click(page.getByRole('button', { name: 'Cancel' }));
	await expect.element(page.getByRole('heading', { name: 'Add indexer' })).toBeVisible();
	const kind = page.getByRole('combobox', { name: 'Kind' }).element() as HTMLSelectElement;
	expect(kind.value).toBe('newznab');
	expect(kind.getAttribute('aria-invalid')).toBeNull();
});

test('removing a configured row asks first and then deletes it', async () => {
	api.indexers.mockResolvedValue([structuredClone(configured)]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	api.deleteIndexer.mockResolvedValue(undefined);
	await render(Settings, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Remove News' }));
	expect(api.deleteIndexer).not.toHaveBeenCalled();
	await userEvent.click(page.getByRole('button', { name: 'Confirm removing News' }));
	await expect.element(page.getByText('Removed News.')).toBeVisible();
	expect(api.deleteIndexer).toHaveBeenCalledWith(1);
	expect(page.getByRole('heading', { name: 'News' }).query()).toBeNull();
	await vi.waitFor(() => {
		expect(document.activeElement).toBe(
			page.getByRole('heading', { name: 'Add indexer' }).element()
		);
	});
});

test('a torznab source explains torrent-only evidence and unknown seed state', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	await render(Settings, { props: { editable: true } });
	const note =
		'Torznab results carry torrent seeders, peers, infohash and seed goals only when the provider reports them. A missing value stays unknown, and this form sets no seed policy.';
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Kind' }), 'torznab');
	await expect.element(page.getByText(note)).toBeVisible();
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Kind' }), 'newznab');
	expect(page.getByText(note).query()).toBeNull();
});

test('removing a row focuses the next row remove action', async () => {
	const second = { ...structuredClone(configured), id: 2, key: 'other', name: 'Other' };
	api.indexers.mockResolvedValue([structuredClone(configured), second]);
	api.indexerSettings.mockResolvedValue(structuredClone(settings));
	api.deleteIndexer.mockResolvedValue(undefined);
	await render(Settings, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Remove News' }));
	await userEvent.click(page.getByRole('button', { name: 'Confirm removing News' }));
	await expect.element(page.getByText('Removed News.')).toBeVisible();
	await vi.waitFor(() => {
		expect(document.activeElement).toBe(
			page.getByRole('button', { name: 'Remove Other' }).element()
		);
	});
});
