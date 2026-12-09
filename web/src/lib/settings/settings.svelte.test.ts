import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Profiles from './profiles.svelte';
import Indexers from './indexers.svelte';
import { ApiError } from '../api';

const nav = vi.hoisted(() => ({
	beforeNavigate: vi.fn(),
	goto: vi.fn(),
	callback: null as
		| ((navigation: {
				cancel: () => void;
				willUnload?: boolean;
				to?: { url: URL; route?: { id: string | null } | null } | null;
		  }) => void)
		| null
}));

vi.mock('$app/navigation', () => ({
	beforeNavigate: (
		callback: (navigation: {
			cancel: () => void;
			willUnload?: boolean;
			to?: { url: URL; route?: { id: string | null } | null } | null;
		}) => void
	) => {
		nav.callback = callback;
		nav.beforeNavigate(callback);
	},
	goto: nav.goto
}));

const api = vi.hoisted(() => ({
	profiles: vi.fn(),
	updateProfile: vi.fn(),
	indexers: vi.fn(),
	createIndexer: vi.fn(),
	updateIndexer: vi.fn(),
	testIndexer: vi.fn(),
	pullIndexers: vi.fn(),
	indexerSettings: vi.fn(),
	saveIndexerSettings: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		profiles: api.profiles,
		updateProfile: api.updateProfile,
		indexers: api.indexers,
		createIndexer: api.createIndexer,
		updateIndexer: api.updateIndexer,
		testIndexer: api.testIndexer,
		pullIndexers: api.pullIndexers,
		indexerSettings: api.indexerSettings,
		saveIndexerSettings: api.saveIndexerSettings
	};
});

afterEach(async () => {
	api.profiles.mockReset();
	api.updateProfile.mockReset();
	api.indexers.mockReset();
	api.createIndexer.mockReset();
	api.updateIndexer.mockReset();
	api.testIndexer.mockReset();
	api.pullIndexers.mockReset();
	api.indexerSettings.mockReset();
	api.saveIndexerSettings.mockReset();
	nav.beforeNavigate.mockReset();
	nav.goto.mockReset();
	nav.callback = null;
	await cleanup();
});

const seeded = [
	{
		name: 'HD-1080p',
		cutoff: 'bluray-1080p',
		sizeMinMiB: 500,
		sizeMaxMiB: 20000,
		revision: 1,
		items: [
			{ quality: 'web-dl-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 }
		]
	}
];

function renderedOrder(): string[] {
	return Array.from(document.querySelectorAll('ol li span')).map((node) => node.textContent ?? '');
}

test('profiles load, edit order, cutoff and sizes, then save the exact patch', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockImplementation(async (_name: string, patch: unknown) => ({
		...structuredClone(seeded[0]),
		revision: 2,
		...(patch as object)
	}));

	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('Revision 1')).toBeVisible();
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-720p', 'bluray-1080p']);

	await userEvent.selectOptions(page.getByRole('combobox'), 'bluray-720p');
	await userEvent.click(page.getByRole('button', { name: 'Move bluray-1080p up' }));
	await userEvent.click(page.getByRole('checkbox').first());
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Minimum size (MiB)' }), '650');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Maximum size (MiB)' }), '18000');
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-1080p', 'bluray-720p']);

	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect.element(page.getByText('Saved HD-1080p.')).toBeVisible();
	expect(api.updateProfile).toHaveBeenCalledWith('HD-1080p', {
		expectedRevision: 1,
		cutoff: 'bluray-720p',
		sizeMinMiB: 650,
		sizeMaxMiB: 18000,
		items: [
			{ quality: 'web-dl-720p', allowed: true, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 },
			{ quality: 'bluray-720p', allowed: false, customFormatScore: 0 }
		]
	});
	await expect.element(page.getByText('Revision 2')).toBeVisible();
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-1080p', 'bluray-720p']);
});

test('a stale save after a move reports the conflict and keeps the order', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(409, 'revision_conflict'));

	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Move bluray-1080p up' }));
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect
		.element(page.getByText('This profile changed elsewhere. Reload before saving again.'))
		.toBeVisible();
	await expect.element(page.getByText('Revision 1')).toBeVisible();
	expect(renderedOrder()).toEqual(['web-dl-720p', 'bluray-1080p', 'bluray-720p']);
});

test('a denied load and a denied save both name the permission refusal', async () => {
	api.profiles.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();

	await cleanup();
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
});

test('empty, other load errors and other save errors stay localized', async () => {
	api.profiles.mockResolvedValue([]);
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByText('No quality profile is installed yet.')).toBeVisible();

	await cleanup();
	api.profiles.mockRejectedValue(new ApiError(500, 'internal_error'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
	expect(document.body.textContent).not.toContain('internal_error');

	await cleanup();
	api.profiles.mockResolvedValue(structuredClone(seeded));
	api.updateProfile.mockRejectedValue(new ApiError(500, 'internal_error'));
	await render(Profiles, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Save profile' }));
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
	expect(document.body.textContent).not.toContain('internal_error');
});

test('a reader sees the profiles without edit controls', async () => {
	api.profiles.mockResolvedValue(structuredClone(seeded));
	await render(Profiles, { props: { editable: false } });
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Save profile' }).query()).toBeNull();
	expect(page.getByRole('combobox').element()).toBeDisabled();
});

const indexerSettings = {
	fields: [
		{ name: 'key', label: 'Key', kind: 'text', required: true },
		{ name: 'name', label: 'Name', kind: 'text', required: true },
		{ name: 'kind', label: 'Kind', kind: 'text', required: true },
		{ name: 'baseUrl', label: 'Base URL', kind: 'text', required: true },
		{ name: 'apiPath', label: 'API path', kind: 'text', required: false },
		{ name: 'apiKey', label: 'API key', kind: 'secret', required: true },
		{ name: 'enabled', label: 'Enabled', kind: 'boolean', required: false },
		{ name: 'apiLimit', label: 'API limit', kind: 'number', required: true },
		{ name: 'apiWindowSeconds', label: 'API window', kind: 'number', required: true },
		{ name: 'grabLimit', label: 'Grab limit', kind: 'number', required: true },
		{ name: 'grabWindowSeconds', label: 'Grab window', kind: 'number', required: true }
	],
	rss: { minutes: 30, clamped: 30, enabled: true, revision: 1 }
};

const configuredIndexer = {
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

test('an indexer test shows pending, success and the source failure reason', async () => {
	api.indexers.mockResolvedValue([structuredClone(configuredIndexer)]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	let resolveTest!: (value: unknown) => void;
	api.testIndexer.mockReturnValue(
		new Promise((resolve) => {
			resolveTest = resolve;
		})
	);
	await render(Indexers, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'News' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Test News' }));
	await expect.element(page.getByText('Testing News…')).toBeVisible();
	resolveTest({
		capabilities: { protocol: 'usenet', representation: 'newznab', searchModes: ['movie'] },
		status: { state: 'ok', reason: '', configRevision: 2, capabilityRevision: 1, revision: 2 }
	});
	await expect.element(page.getByText('News answered: usenet newznab.')).toBeVisible();

	await cleanup();
	api.testIndexer.mockRejectedValue(new ApiError(422, 'indexer_test_failed'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Test News' }));
	await expect.element(page.getByText('News failed: indexer_test_failed.')).toBeVisible();
});

test('enabling a failed indexer names the test failure', async () => {
	api.indexers.mockResolvedValue([{ ...structuredClone(configuredIndexer), enabled: false }]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockRejectedValue(new ApiError(422, 'indexer_test_failed'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable News' }));
	await expect.element(page.getByText('News failed: indexer_test_failed.')).toBeVisible();
});

test('a stale RSS save names the revision conflict', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue({
		fields: [],
		rss: { minutes: 30, clamped: 30, enabled: true, revision: 1 }
	});
	api.saveIndexerSettings.mockRejectedValue(new ApiError(409, 'revision_conflict'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Save RSS setting' }));
	await expect
		.element(page.getByText('This indexer changed elsewhere. Reload before saving again.'))
		.toBeVisible();
});

test('the RSS setting echoes the stored clamp and its disabled state', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue({
		fields: [],
		rss: { minutes: 5, clamped: 10, enabled: true, revision: 1 }
	});
	api.saveIndexerSettings.mockResolvedValue({
		fields: [],
		rss: { minutes: 5, clamped: 10, enabled: true, revision: 2 }
	});
	await render(Indexers, { props: { editable: true } });
	await expect.element(page.getByText('No indexer is configured yet.')).toBeVisible();
	await userEvent.fill(page.getByRole('spinbutton', { name: 'RSS sync interval (minutes)' }), '5');
	await userEvent.click(page.getByRole('button', { name: 'Save RSS setting' }));
	await expect.element(page.getByText('Saved RSS interval 10 min.')).toBeVisible();
	expect(api.saveIndexerSettings).toHaveBeenCalledWith(5, 1);

	await cleanup();
	api.saveIndexerSettings.mockResolvedValue({
		fields: [],
		rss: { minutes: 0, clamped: 0, enabled: false, revision: 2 }
	});
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(page.getByRole('spinbutton', { name: 'RSS sync interval (minutes)' }), '0');
	await userEvent.click(page.getByRole('button', { name: 'Save RSS setting' }));
	await expect
		.element(page.getByText('RSS is disabled while the interval is zero or below.').first())
		.toBeVisible();
});

test('the generated indexer form submits the key and an expected revision', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.createIndexer.mockResolvedValue({
		...structuredClone(configuredIndexer),
		id: 2,
		key: 'news'
	});
	await render(Indexers, { props: { editable: true } });
	await expect.element(page.getByRole('button', { name: 'Add indexer' })).toBeVisible();
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect.element(page.getByText('Saved News.')).toBeVisible();
	expect(api.createIndexer).toHaveBeenCalledWith(
		expect.objectContaining({ key: 'news', expectedRevision: 0, apiKey: 'secret-key' })
	);
});

test('a duplicate create names the existing key, not a revision conflict', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.createIndexer.mockRejectedValue(new ApiError(409, 'indexer_exists'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect.element(page.getByText('An indexer with that key already exists.')).toBeVisible();
	expect(document.body.textContent).not.toContain('changed elsewhere');

	await cleanup();
	api.createIndexer.mockRejectedValue(new ApiError(400, 'body_invalid'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect.element(page.getByText('Check the indexer fields and try again.')).toBeVisible();
});

test('a Prowlarr pull submits the credential and reloads the sources', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.pullIndexers.mockResolvedValue({
		added: 2,
		skipped: 1,
		sources: [structuredClone(configuredIndexer)]
	});
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(
		page.getByRole('textbox', { name: 'Prowlarr base URL' }),
		'http://prowlarr.test'
	);
	await userEvent.fill(page.getByLabelText('Prowlarr API key'), 'pull-key');
	await userEvent.click(page.getByRole('button', { name: 'Pull indexers' }));
	await expect.element(page.getByText('Pulled 2 indexers, skipped 1.')).toBeVisible();
	expect(api.pullIndexers).toHaveBeenCalledWith({
		baseUrl: 'http://prowlarr.test',
		apiKey: 'pull-key'
	});
	expect(api.indexers).toHaveBeenCalledTimes(2);
});

test('a denied indexer load names the permission and hides edit controls', async () => {
	api.indexers.mockRejectedValue(new ApiError(403, 'forbidden'));
	api.indexerSettings.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Indexers, { props: { editable: false } });
	await expect.element(page.getByText('This account cannot manage indexers.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Add indexer' }).query()).toBeNull();
});

	const created = api.createClientConfig.mock.calls[0]?.[0] as { requestId?: string };
	expect(created.requestId).toMatch(/^[0-9a-f]{32}$/);
test('client Test failures never echo problem codes and the secret hint names the action', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	api.clientConfig.mockResolvedValue(structuredClone(clientViewFixture));
	api.testClientConfig.mockRejectedValue(new ApiError(422, 'client_test_failed'));
	await render(Clients, { props: { clientId: 'cinema' } });
	await expect
		.element(page.getByText('Leave blank to keep the stored credential.').first())
		.toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Test Cinema' }));
	await expect
		.element(
			page.getByText(
				'Cinema failed: The client refused the test. Check its address and credentials.'
			)
		)
		.toBeVisible();
	expect(document.body.textContent).not.toContain('client_test_failed');

	await cleanup();
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	await render(Clients, {});
	await expect.element(page.getByText('Enter the required credential.').first()).toBeVisible();
});

test('a client kind switch with unsaved edits keeps the draft', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	await render(Clients, {});
	const host = page.getByRole('textbox', { name: 'Host' });
	await userEvent.fill(host, '127.0.0.1');
	const select = page.getByRole('combobox', { name: 'Client type' });
	await userEvent.selectOptions(select, 'sabnzbd');
	await expect
		.element(page.getByText('You have unsaved changes to this download client.'))
		.toBeVisible();
	expect(api.clientSchema).toHaveBeenCalledTimes(1);
	expect((select.element() as HTMLSelectElement).value).toBe('qbittorrent');
	await expect.element(host).toHaveValue('127.0.0.1');
});

test('unsaved client edits keep the form or leave only on the explicit discard', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	api.clientConfig.mockResolvedValue(structuredClone(clientViewFixture));
	await render(Clients, { props: { clientId: 'cinema' } });
	await userEvent.fill(page.getByLabelText(/Password/), 'secret-2');
	const cancel = vi.fn();
	const navigation = {
		cancel,
		willUnload: false,
		to: { url: new URL('http://localhost/library'), route: { id: '/library' } }
	};
	nav.callback?.(navigation);
	expect(cancel).toHaveBeenCalledOnce();
	await expect
		.element(page.getByText('You have unsaved changes to this download client.'))
		.toBeVisible();
	expect(nav.goto).not.toHaveBeenCalled();
	await userEvent.click(page.getByRole('button', { name: 'Keep editing' }));
	expect(page.getByText('You have unsaved changes to this download client.').query()).toBeNull();
	expect(nav.goto).not.toHaveBeenCalled();

	nav.callback?.(navigation);
	await userEvent.click(page.getByRole('button', { name: 'Discard and leave' }));
	expect(nav.goto).toHaveBeenCalledTimes(1);
	expect(nav.goto).toHaveBeenCalledWith('/library');
});
