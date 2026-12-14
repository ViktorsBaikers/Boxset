import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Profiles from './profiles.svelte';
import Indexers from './indexers.svelte';
import Clients from './clients.svelte';
import AcquisitionSettings from '../acquisition/Settings.svelte';
import Naming from './naming.svelte';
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
	previewIndexerPull: vi.fn(),
	applyIndexerPull: vi.fn(),
	indexerSettings: vi.fn(),
	saveIndexerSettings: vi.fn(),
	clientSchema: vi.fn(),
	clientConfig: vi.fn(),
	createClientConfig: vi.fn(),
	updateClientConfig: vi.fn(),
	testClientConfig: vi.fn()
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
		previewIndexerPull: api.previewIndexerPull,
		applyIndexerPull: api.applyIndexerPull,
		indexerSettings: api.indexerSettings,
		saveIndexerSettings: api.saveIndexerSettings,
		clientSchema: api.clientSchema,
		clientConfig: api.clientConfig,
		createClientConfig: api.createClientConfig,
		updateClientConfig: api.updateClientConfig,
		testClientConfig: api.testClientConfig
	};
});

afterEach(async () => {
	api.profiles.mockReset();
	api.updateProfile.mockReset();
	api.indexers.mockReset();
	api.createIndexer.mockReset();
	api.updateIndexer.mockReset();
	api.testIndexer.mockReset();
	api.previewIndexerPull.mockReset();
	api.applyIndexerPull.mockReset();
	api.indexerSettings.mockReset();
	api.saveIndexerSettings.mockReset();
	api.clientSchema.mockReset();
	api.clientConfig.mockReset();
	api.createClientConfig.mockReset();
	api.updateClientConfig.mockReset();
	api.testClientConfig.mockReset();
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
	await expect
		.element(page.getByText('News could not be tested. Check the connection and test again.'))
		.toBeVisible();
});

test('a test names the search modes the source does not offer', async () => {
	api.indexers.mockResolvedValue([structuredClone(configuredIndexer)]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.testIndexer.mockResolvedValue({
		capabilities: {
			protocol: 'usenet',
			representation: 'newznab',
			searchModes: ['movie'],
			unsupportedModes: ['audio', 'book']
		},
		status: { state: 'ok', reason: '', configRevision: 2, capabilityRevision: 1, revision: 2 }
	});
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Test News' }));
	await expect
		.element(page.getByText('News answered: usenet newznab. Not offered: audio, book.'))
		.toBeVisible();
});

test('a btn indexer keeps its kind on enable and names the quota refusal', async () => {
	const btnIndexer = {
		...structuredClone(configuredIndexer),
		kind: 'btn',
		name: 'BTN',
		enabled: false
	};
	api.indexers.mockResolvedValue([btnIndexer]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockResolvedValue({ ...btnIndexer, enabled: true });
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable BTN' }));
	await expect.element(page.getByText('Saved BTN.')).toBeVisible();
	const input = api.updateIndexer.mock.calls[0][1] as { kind: string };
	expect(input.kind).toBe('btn');

	await cleanup();
	api.indexers.mockResolvedValue([structuredClone(btnIndexer)]);
	api.testIndexer.mockRejectedValue(new ApiError(429, 'provider_quota_exceeded'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Test BTN' }));
	await expect
		.element(
			page.getByText(
				'BTN reached the provider call limit. Wait and test again; nothing was retried after the limit answer.'
			)
		)
		.toBeVisible();
});

test('a filelist indexer keeps its kind on enable', async () => {
	const filelistIndexer = {
		...structuredClone(configuredIndexer),
		kind: 'filelist',
		name: 'FileList',
		enabled: false
	};
	api.indexers.mockResolvedValue([filelistIndexer]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockResolvedValue({ ...filelistIndexer, enabled: true });
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable FileList' }));
	await expect.element(page.getByText('Saved FileList.')).toBeVisible();
	const input = api.updateIndexer.mock.calls[0][1] as { kind: string };
	expect(input.kind).toBe('filelist');
});

test('an hdbit indexer keeps its kind on enable', async () => {
	const hdbitIndexer = {
		...structuredClone(configuredIndexer),
		kind: 'hdbit',
		name: 'HDBits',
		enabled: false
	};
	api.indexers.mockResolvedValue([hdbitIndexer]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockResolvedValue({ ...hdbitIndexer, enabled: true });
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable HDBits' }));
	await expect.element(page.getByText('Saved HDBits.')).toBeVisible();
	const input = api.updateIndexer.mock.calls[0][1] as { kind: string };
	expect(input.kind).toBe('hdbit');
});

test('a ptp indexer keeps its kind on enable', async () => {
	const ptpIndexer = {
		...structuredClone(configuredIndexer),
		kind: 'ptp',
		name: 'PassThePopcorn',
		enabled: false
	};
	api.indexers.mockResolvedValue([ptpIndexer]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockResolvedValue({ ...ptpIndexer, enabled: true });
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable PassThePopcorn' }));
	await expect.element(page.getByText('Saved PassThePopcorn.')).toBeVisible();
	const input = api.updateIndexer.mock.calls[0][1] as { kind: string };
	expect(input.kind).toBe('ptp');
});

test('a torrentpotato indexer keeps its kind and profile on enable', async () => {
	const potatoIndexer = {
		...structuredClone(configuredIndexer),
		kind: 'torrentpotato',
		name: 'TorrentPotato',
		enabled: false,
		sizeUnit: 'binary_mebibytes',
		sourceContractDigest: '4c02087e22a490117ef9862b1a8342e87b7c9978'
	};
	api.indexers.mockResolvedValue([potatoIndexer]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockResolvedValue({ ...potatoIndexer, enabled: true });
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable TorrentPotato' }));
	await expect.element(page.getByText('Saved TorrentPotato.')).toBeVisible();
	const input = api.updateIndexer.mock.calls[0][1] as {
		kind: string;
		sizeUnit?: string;
		sourceContractDigest?: string;
	};
	expect(input.kind).toBe('torrentpotato');
	expect(input.sizeUnit).toBe('binary_mebibytes');
	expect(input.sourceContractDigest).toBe('4c02087e22a490117ef9862b1a8342e87b7c9978');
});

test('enabling a failed indexer names the test failure', async () => {
	api.indexers.mockResolvedValue([{ ...structuredClone(configuredIndexer), enabled: false }]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.updateIndexer.mockRejectedValue(new ApiError(422, 'indexer_test_failed'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.click(page.getByRole('button', { name: 'Enable News' }));
	await expect
		.element(page.getByText('News could not be tested. Check the connection and test again.'))
		.toBeVisible();
});

test('a 422 validation failure on add names the field problem', async () => {
	const failure = new ApiError(422, 'validation_failed', [], {}, [
		{ location: 'body.baseUrl', code: 'required', message: 'Base URL is required' }
	]);
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.createIndexer.mockRejectedValue(failure);
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await userEvent.click(page.getByRole('button', { name: 'Add indexer' }));
	await expect
		.element(
			page.getByText(
				'Check the indexer fields and try again. baseUrl: required: Base URL is required.'
			)
		)
		.toBeVisible();
	expect(document.body.textContent).not.toContain('could not be loaded');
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

test('a Prowlarr pull previews the manager and applies the same reviewed request', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	const preview = {
		id: 'a'.repeat(64),
		digest: 'a'.repeat(64),
		managerRevision: 'b'.repeat(64),
		localRevision: 'c'.repeat(64),
		schemaRevision: 1,
		targetCount: 2,
		targetRevision: 'e'.repeat(64),
		total: 2,
		actionable: 2,
		changes: [
			{
				sourceKey: 'neutral-a',
				sourceId: 3,
				sourceName: 'Neutral A',
				field: 'apiPath',
				action: 'set' as const,
				current: '/api',
				next: '/api/v2'
			},
			{
				sourceKey: 'neutral-new',
				sourceName: 'Neutral New',
				field: 'apiKey',
				action: 'add' as const,
				current: '',
				next: '••••'
			}
		],
		skipped: [{ name: 'Masked', reason: 'secret_masked' }]
	};
	api.previewIndexerPull.mockResolvedValue(preview);
	api.applyIndexerPull.mockResolvedValue({
		applied: 2,
		unchanged: 0,
		stopped: 1,
		sources: [structuredClone(configuredIndexer)]
	});
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(
		page.getByRole('textbox', { name: 'Prowlarr base URL' }),
		'http://prowlarr.test'
	);
	await userEvent.fill(page.getByLabelText('Prowlarr API key'), 'pull-key');
	await userEvent.click(page.getByRole('button', { name: 'Preview changes' }));
	await expect.element(page.getByText('Showing 2 of 2 reviewed field changes.')).toBeVisible();
	await expect.element(page.getByText('Neutral A')).toBeVisible();
	await expect
		.element(
			page.getByText(
				'Skipped Masked: the manager masked its key, so no replacement can be imported.'
			)
		)
		.toBeVisible();
	expect(document.body.textContent).not.toContain('pull-key');
	expect(api.previewIndexerPull).toHaveBeenCalledWith({
		baseUrl: 'http://prowlarr.test',
		apiKey: 'pull-key',
		cursor: ''
	});
	await userEvent.click(page.getByRole('button', { name: 'Apply reviewed changes' }));
	await expect
		.element(page.getByText('Applied 2 sources, 0 unchanged, 1 stopped until a new Test.'))
		.toBeVisible();
	expect(api.applyIndexerPull).toHaveBeenCalledWith(
		expect.objectContaining({
			baseUrl: 'http://prowlarr.test',
			apiKey: 'pull-key',
			previewId: preview.id,
			digest: preview.digest,
			managerRevision: preview.managerRevision,
			localRevision: preview.localRevision,
			schemaRevision: 1,
			targetCount: 2
		})
	);
	expect(api.indexers).toHaveBeenCalledTimes(2);
});

test('a paged preview blocks apply until every page is reviewed', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	const digest = 'a'.repeat(64);
	api.previewIndexerPull
		.mockResolvedValueOnce({
			id: digest,
			digest,
			managerRevision: 'b'.repeat(64),
			localRevision: 'c'.repeat(64),
			schemaRevision: 1,
			targetCount: 2,
			targetRevision: 'e'.repeat(64),
			cursor: 'next-page',
			total: 2,
			actionable: 2,
			changes: [
				{
					sourceKey: 'neutral-a',
					sourceName: 'Neutral A',
					field: 'apiPath',
					action: 'set' as const,
					current: '/api',
					next: '/api/v2'
				}
			]
		})
		.mockResolvedValueOnce({
			id: digest,
			digest,
			managerRevision: 'b'.repeat(64),
			localRevision: 'c'.repeat(64),
			schemaRevision: 1,
			targetCount: 2,
			targetRevision: 'e'.repeat(64),
			total: 2,
			actionable: 2,
			changes: [
				{
					sourceKey: 'neutral-new',
					sourceName: 'Neutral New',
					field: 'name',
					action: 'add' as const,
					current: '',
					next: 'Neutral New'
				}
			]
		});
	api.applyIndexerPull.mockResolvedValue({ applied: 2, unchanged: 0, stopped: 0, sources: [] });
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(
		page.getByRole('textbox', { name: 'Prowlarr base URL' }),
		'http://prowlarr.test'
	);
	await userEvent.fill(page.getByLabelText('Prowlarr API key'), 'pull-key');
	await userEvent.click(page.getByRole('button', { name: 'Preview changes' }));
	const apply = page.getByRole('button', { name: 'Apply reviewed changes' });
	await expect.element(apply).toBeDisabled();
	await expect.element(page.getByText('Neutral A')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Load more changes' }));
	await expect.element(page.getByText('Neutral New')).toBeVisible();
	await expect.element(page.getByText('Showing 2 of 2 reviewed field changes.')).toBeVisible();
	await expect.element(apply).toBeEnabled();
	expect(api.previewIndexerPull).toHaveBeenLastCalledWith({
		baseUrl: 'http://prowlarr.test',
		apiKey: 'pull-key',
		cursor: 'next-page'
	});
	await userEvent.click(apply);
	expect(api.applyIndexerPull).toHaveBeenCalledWith(
		expect.objectContaining({ previewId: digest, digest })
	);
});

test('a retained-only preview says nothing will apply and disables apply', async () => {
	api.indexers.mockResolvedValue([structuredClone(configuredIndexer)]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.previewIndexerPull.mockResolvedValue({
		id: 'a'.repeat(64),
		digest: 'a'.repeat(64),
		managerRevision: 'b'.repeat(64),
		localRevision: 'c'.repeat(64),
		schemaRevision: 1,
		targetCount: 1,
		targetRevision: 'e'.repeat(64),
		total: 1,
		actionable: 0,
		changes: [
			{
				sourceKey: 'news',
				sourceId: 1,
				sourceName: 'News',
				field: 'priority',
				action: 'retain' as const,
				current: '5',
				next: '5'
			}
		]
	});
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(
		page.getByRole('textbox', { name: 'Prowlarr base URL' }),
		'http://prowlarr.test'
	);
	await userEvent.fill(page.getByLabelText('Prowlarr API key'), 'pull-key');
	await userEvent.click(page.getByRole('button', { name: 'Preview changes' }));
	await expect
		.element(page.getByText('The manager matches this configuration. Nothing to apply.'))
		.toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Apply reviewed changes' })).toBeDisabled();
});

test('a changed manager answer is a visible conflict that needs a new preview', async () => {
	api.indexers.mockResolvedValue([]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	api.previewIndexerPull.mockResolvedValue({
		id: 'a'.repeat(64),
		digest: 'a'.repeat(64),
		managerRevision: 'b'.repeat(64),
		localRevision: 'c'.repeat(64),
		schemaRevision: 1,
		targetCount: 1,
		targetRevision: 'e'.repeat(64),
		total: 1,
		actionable: 1,
		changes: [
			{
				sourceKey: 'neutral-a',
				sourceName: 'Neutral A',
				field: 'apiPath',
				action: 'set' as const,
				current: '/api',
				next: '/api/v2'
			}
		]
	});
	api.applyIndexerPull.mockRejectedValue(new ApiError(409, 'pull_conflict'));
	await render(Indexers, { props: { editable: true } });
	await userEvent.fill(
		page.getByRole('textbox', { name: 'Prowlarr base URL' }),
		'http://prowlarr.test'
	);
	await userEvent.fill(page.getByLabelText('Prowlarr API key'), 'pull-key');
	await userEvent.click(page.getByRole('button', { name: 'Preview changes' }));
	await userEvent.click(page.getByRole('button', { name: 'Apply reviewed changes' }));
	await expect
		.element(
			page.getByText('The manager or a local source changed after this preview. Preview again.')
		)
		.toBeVisible();
	expect(api.applyIndexerPull).toHaveBeenCalledTimes(1);
	expect(page.getByRole('button', { name: 'Apply reviewed changes' }).query()).toBeNull();
});

test('a denied indexer load names the permission and hides edit controls', async () => {
	api.indexers.mockRejectedValue(new ApiError(403, 'forbidden'));
	api.indexerSettings.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Indexers, { props: { editable: false } });
	await expect.element(page.getByText('This account cannot manage indexers.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Add indexer' }).query()).toBeNull();
});

const clientSchemaFixture = {
	id: 'qbittorrent.qbittorrent',
	revision: 1,
	digest: 'a'.repeat(64),
	implementation: 'qbittorrent',
	version: '5.0.0',
	apiVersion: '2',
	fields: [
		{
			field: 'username',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'password',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'startPaused',
			type: 'boolean',
			required: false,
			masked: false,
			readOnly: false,
			nullable: false
		},
		{
			field: 'category',
			type: 'text',
			required: false,
			masked: false,
			readOnly: false,
			nullable: false,
			maxLength: 64
		},
		{
			field: 'removeCompletedDownloads',
			type: 'boolean',
			required: false,
			masked: false,
			readOnly: false,
			nullable: true
		},
		{
			field: 'removeFailedDownloads',
			type: 'boolean',
			required: false,
			masked: false,
			readOnly: false,
			nullable: true
		}
	]
};

const clientViewFixture = {
	id: 'cinema',
	revision: 1,
	kind: 'qbittorrent',
	name: 'Cinema',
	enabled: true,
	protocol: 'torrent',
	priority: 5,
	implementation: 'qbittorrent',
	version: '5.0.0',
	apiVersion: '2',
	originScheme: 'https',
	originHost: '127.0.0.1',
	originPort: 8443,
	category: 'movies',
	pinConfigured: true,
	credentials: ['password', 'username']
};

const sabSchemaFixture = {
	id: 'sabnzbd.sabnzbd',
	revision: 1,
	digest: 'b'.repeat(64),
	implementation: 'sabnzbd',
	version: '4.0.0',
	apiVersion: '2',
	fields: [
		{
			field: 'apiKey',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'category',
			type: 'text',
			required: false,
			masked: false,
			readOnly: false,
			nullable: false,
			maxLength: 64
		},
		{
			field: 'removeCompletedDownloads',
			type: 'boolean',
			required: false,
			masked: false,
			readOnly: false,
			nullable: true
		}
	]
};

const bridgeSchemaFixture = {
	id: 'qbittorrent.decypharr_qbit',
	revision: 1,
	digest: 'c'.repeat(64),
	implementation: 'decypharr_qbit',
	version: '2.7',
	apiVersion: '2.7',
	fields: [
		{
			field: 'username',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'password',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'category',
			type: 'text',
			required: false,
			masked: false,
			readOnly: false,
			nullable: false,
			maxLength: 64
		}
	]
};

const sabBridgeSchemaFixture = {
	id: 'sabnzbd.decypharr_sab',
	revision: 1,
	digest: 'd'.repeat(64),
	implementation: 'decypharr_sab',
	version: '2.7',
	apiVersion: '4.5.0',
	fields: [
		{
			field: 'apiKey',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'category',
			type: 'text',
			required: false,
			masked: false,
			readOnly: false,
			nullable: false,
			maxLength: 64
		}
	]
};

const rdtSabSchemaFixture = {
	id: 'sabnzbd.rdt_sab',
	revision: 1,
	digest: 'b'.repeat(64),
	implementation: 'rdt_sab',
	version: '2.0.142',
	apiVersion: '4.4.0',
	fields: [
		{
			field: 'apiKey',
			type: 'text',
			required: true,
			masked: true,
			readOnly: false,
			nullable: false,
			maxLength: 4096
		},
		{
			field: 'category',
			type: 'text',
			required: false,
			masked: false,
			readOnly: false,
			nullable: false,
			maxLength: 64
		}
	]
};

test('a client is added with a confirmed pin and then tested', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	api.createClientConfig.mockResolvedValue(structuredClone(clientViewFixture));
	api.testClientConfig.mockResolvedValue({ state: 'ok' });
	await render(Clients, {});
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'cinema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Cinema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8443');
	await userEvent.fill(page.getByLabelText(/Username/), 'owner');
	await userEvent.fill(page.getByLabelText(/Password/), 'secret-1');
	await userEvent.fill(page.getByLabelText('Certificate fingerprint (SPKI, base64)'), 'cGlucGlu');
	await userEvent.click(page.getByLabelText('I confirmed this fingerprint with the client owner.'));
	await userEvent.click(page.getByRole('button', { name: 'Add client' }));
	await expect.element(page.getByText('Saved Cinema.')).toBeVisible();
	const created = api.createClientConfig.mock.calls[0]?.[0] as { requestId?: string };
	expect(created.requestId).toMatch(/^[0-9a-f]{32}$/);
	expect(api.createClientConfig).toHaveBeenCalledWith(
		expect.objectContaining({
			clientId: 'cinema',
			kind: 'qbittorrent',
			values: expect.objectContaining({ tlsPinSPKI: 'cGlucGlu', originPort: 8443 }),
			secrets: expect.arrayContaining([
				{ field: 'username', action: 'replace', value: 'owner' },
				{ field: 'password', action: 'replace', value: 'secret-1' }
			])
		})
	);
	await userEvent.click(page.getByRole('button', { name: 'Test Cinema' }));
	await expect.element(page.getByText('Cinema answered.')).toBeVisible();
	expect(api.testClientConfig).toHaveBeenCalledWith('cinema');
});

test('switching to SABnzbd refetches its schema and creates that kind', async () => {
	api.clientSchema.mockImplementation(async (query: { kind?: string }) =>
		structuredClone(query.kind === 'sabnzbd' ? sabSchemaFixture : clientSchemaFixture)
	);
	api.createClientConfig.mockResolvedValue({
		...structuredClone(clientViewFixture),
		id: 'usenet',
		kind: 'sabnzbd',
		name: 'Usenet',
		implementation: 'sabnzbd'
	});
	await render(Clients, {});
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Client type' }), 'sabnzbd');
	expect(api.clientSchema).toHaveBeenLastCalledWith({ kind: 'sabnzbd' });
	await expect.element(page.getByLabelText(/API key/)).toBeVisible();
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'usenet');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Usenet');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8080');
	await userEvent.fill(page.getByLabelText(/API key/), 'sab-key');
	await userEvent.click(page.getByRole('button', { name: 'Add client' }));
	await expect.element(page.getByText('Saved Usenet.')).toBeVisible();
	expect(api.createClientConfig).toHaveBeenCalledWith(
		expect.objectContaining({
			clientId: 'usenet',
			kind: 'sabnzbd',
			implementation: 'sabnzbd',
			schemaDigest: 'b'.repeat(64),
			secrets: [{ field: 'apiKey', action: 'replace', value: 'sab-key' }]
		})
	);
});

test('the Decypharr profile refetches its schema without unsupported fields', async () => {
	api.clientSchema.mockImplementation(async (query: { implementation?: string }) =>
		structuredClone(
			query.implementation === 'decypharr_qbit' ? bridgeSchemaFixture : clientSchemaFixture
		)
	);
	api.createClientConfig.mockResolvedValue({
		...structuredClone(clientViewFixture),
		id: 'bridge',
		name: 'Bridge',
		implementation: 'decypharr_qbit',
		version: '2.7',
		apiVersion: '2.7'
	});
	await render(Clients, {});
	await userEvent.selectOptions(
		page.getByRole('combobox', { name: 'qBittorrent profile' }),
		'decypharr_qbit'
	);
	expect(api.clientSchema).toHaveBeenLastCalledWith({
		kind: 'qbittorrent',
		implementation: 'decypharr_qbit',
		version: '2.7',
		apiVersion: '2.7'
	});
	expect(page.getByLabelText(/Start paused/).query()).toBeNull();
	expect(page.getByLabelText(/Remove completed/).query()).toBeNull();
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'bridge');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Bridge');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8080');
	await userEvent.fill(page.getByLabelText(/Username/), 'owner');
	await userEvent.fill(page.getByLabelText(/Password/), 'secret-1');
	await userEvent.click(page.getByRole('button', { name: 'Add client' }));
	await expect.element(page.getByText('Saved Bridge.')).toBeVisible();
	expect(api.createClientConfig).toHaveBeenCalledWith(
		expect.objectContaining({
			clientId: 'bridge',
			kind: 'qbittorrent',
			implementation: 'decypharr_qbit',
			version: '2.7',
			apiVersion: '2.7',
			schemaDigest: 'c'.repeat(64)
		})
	);
});

test('the Decypharr SAB profile refetches its schema without removal fields', async () => {
	api.clientSchema.mockImplementation(async (query: { implementation?: string; kind?: string }) =>
		structuredClone(
			query.implementation === 'decypharr_sab'
				? sabBridgeSchemaFixture
				: query.kind === 'sabnzbd'
					? sabSchemaFixture
					: clientSchemaFixture
		)
	);
	api.createClientConfig.mockResolvedValue({
		...structuredClone(clientViewFixture),
		id: 'bridge-sab',
		kind: 'sabnzbd',
		name: 'Bridge SAB',
		implementation: 'decypharr_sab',
		version: '2.7',
		apiVersion: '4.5.0'
	});
	await render(Clients, {});
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Client type' }), 'sabnzbd');
	await userEvent.selectOptions(
		page.getByRole('combobox', { name: 'SABnzbd profile' }),
		'decypharr_sab'
	);
	expect(api.clientSchema).toHaveBeenLastCalledWith({
		kind: 'sabnzbd',
		implementation: 'decypharr_sab',
		version: '2.7',
		apiVersion: '4.5.0'
	});
	expect(page.getByLabelText(/Remove completed/).query()).toBeNull();
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'bridge-sab');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Bridge SAB');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8080');
	await userEvent.fill(page.getByLabelText(/API key/), 'sab-key');
	await userEvent.click(page.getByRole('button', { name: 'Add client' }));
	await expect.element(page.getByText('Saved Bridge SAB.')).toBeVisible();
	expect(api.createClientConfig).toHaveBeenCalledWith(
		expect.objectContaining({
			clientId: 'bridge-sab',
			kind: 'sabnzbd',
			implementation: 'decypharr_sab',
			version: '2.7',
			apiVersion: '4.5.0',
			schemaDigest: 'd'.repeat(64)
		})
	);
});

test('the rdt-client SAB profile refetches its schema without removal fields', async () => {
	api.clientSchema.mockImplementation(async (query: { implementation?: string; kind?: string }) =>
		structuredClone(
			query.implementation === 'rdt_sab'
				? rdtSabSchemaFixture
				: query.kind === 'sabnzbd'
					? sabSchemaFixture
					: clientSchemaFixture
		)
	);
	api.createClientConfig.mockResolvedValue({
		...structuredClone(clientViewFixture),
		id: 'rdt-sab',
		kind: 'sabnzbd',
		name: 'Rdt SAB',
		implementation: 'rdt_sab',
		version: '2.0.142',
		apiVersion: '4.4.0'
	});
	await render(Clients, {});
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Client type' }), 'sabnzbd');
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'SABnzbd profile' }), 'rdt_sab');
	expect(api.clientSchema).toHaveBeenLastCalledWith({
		kind: 'sabnzbd',
		implementation: 'rdt_sab',
		version: '2.0.142',
		apiVersion: '4.4.0'
	});
	expect(page.getByLabelText(/Remove completed/).query()).toBeNull();
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'rdt-sab');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Rdt SAB');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8080');
	await userEvent.fill(page.getByLabelText(/API key/), 'sab-key');
	await userEvent.click(page.getByRole('button', { name: 'Add client' }));
	await expect.element(page.getByText('Saved Rdt SAB.')).toBeVisible();
	expect(api.createClientConfig).toHaveBeenCalledWith(
		expect.objectContaining({
			clientId: 'rdt-sab',
			kind: 'sabnzbd',
			implementation: 'rdt_sab',
			version: '2.0.142',
			apiVersion: '4.4.0',
			schemaDigest: 'b'.repeat(64)
		})
	);
});

test('a failed kind switch restores the previous kind and disables saving', async () => {
	api.clientSchema
		.mockResolvedValueOnce(structuredClone(clientSchemaFixture))
		.mockRejectedValueOnce(new ApiError(503, 'recovering'))
		.mockResolvedValueOnce(structuredClone(sabSchemaFixture));
	await render(Clients, {});
	const select = page.getByRole('combobox', { name: 'Client type' });
	await userEvent.selectOptions(select, 'sabnzbd');
	await expect.element(page.getByText('The download clients could not be loaded.')).toBeVisible();
	expect((select.element() as HTMLSelectElement).value).toBe('qbittorrent');
	expect(page.getByRole('button', { name: 'Add client' }).query()).toHaveProperty('disabled', true);
	await userEvent.click(page.getByRole('button', { name: 'Retry' }));
	await expect.element(page.getByLabelText(/API key/)).toBeVisible();
	expect((select.element() as HTMLSelectElement).value).toBe('sabnzbd');
});

test('a pin without confirmation is refused before the save', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	await render(Clients, {});
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'cinema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'Cinema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8443');
	await userEvent.fill(page.getByLabelText(/Username/), 'owner');
	await userEvent.fill(page.getByLabelText(/Password/), 'secret-1');
	await userEvent.fill(page.getByLabelText('Certificate fingerprint (SPKI, base64)'), 'cGlucGlu');
	await userEvent.click(page.getByRole('button', { name: 'Add client' }));
	await expect.element(page.getByText('Confirm the fingerprint before saving it.')).toBeVisible();
	expect(api.createClientConfig).not.toHaveBeenCalled();
});

test('an existing client rotates one credential and reports a changed pin', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	api.clientConfig.mockResolvedValue(structuredClone(clientViewFixture));
	api.updateClientConfig.mockResolvedValue({ ...structuredClone(clientViewFixture), revision: 2 });
	await render(Clients, { props: { clientId: 'cinema' } });
	await expect
		.element(page.getByText('A certificate fingerprint is confirmed for this client.'))
		.toBeVisible();
	await userEvent.fill(page.getByLabelText(/Password/), 'secret-2');
	await userEvent.click(page.getByRole('button', { name: 'Save client' }));
	await expect.element(page.getByText('Saved Cinema.')).toBeVisible();
	expect(api.updateClientConfig).toHaveBeenCalledWith(
		'cinema',
		expect.objectContaining({
			expectedRevision: 1,
			secrets: [
				{ field: 'username', action: 'keep' },
				{ field: 'password', action: 'replace', value: 'secret-2' }
			]
		})
	);

	await cleanup();
	api.clientConfig.mockResolvedValue(structuredClone(clientViewFixture));
	api.testClientConfig.mockRejectedValue(new ApiError(409, 'client_pin_mismatch'));
	await render(Clients, { props: { clientId: 'cinema' } });
	await userEvent.click(page.getByRole('button', { name: 'Test Cinema' }));
	await expect
		.element(
			page.getByText(
				'The client certificate changed. Confirm the new fingerprint before testing again.'
			)
		)
		.toBeVisible();
});

test('a denied client load hides the surface', async () => {
	api.clientSchema.mockRejectedValue(new ApiError(403, 'forbidden'));
	api.clientConfig.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Clients, { props: { clientId: 'cinema' } });
	await expect
		.element(page.getByText('This account cannot manage download clients.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Add client' }).query()).toBeNull();
});

test('stored settings arrive as checked boxes and keep their values', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	api.clientConfig.mockResolvedValue({
		...structuredClone(clientViewFixture),
		settings: { startPaused: 'true' },
		removeCompletedDownloads: true,
		removeFailedDownloads: false
	});
	api.updateClientConfig.mockResolvedValue({ ...structuredClone(clientViewFixture), revision: 2 });
	await render(Clients, { props: { clientId: 'cinema' } });
	await expect.element(page.getByRole('checkbox', { name: 'Start paused' })).toBeChecked();
	await expect
		.element(page.getByRole('checkbox', { name: 'Remove completed downloads' }))
		.toBeChecked();
	await expect
		.element(page.getByRole('checkbox', { name: 'Remove failed downloads' }))
		.not.toBeChecked();
	await userEvent.click(page.getByRole('button', { name: 'Save client' }));
	expect(api.updateClientConfig).toHaveBeenCalledWith(
		'cinema',
		expect.objectContaining({
			values: expect.objectContaining({
				removeCompletedDownloads: true,
				removeFailedDownloads: false,
				settings: expect.objectContaining({ startPaused: 'true' })
			})
		})
	);
});

test('a failed client load retries', async () => {
	api.clientSchema.mockRejectedValueOnce(new ApiError(500, 'internal_error'));
	await render(Clients, {});
	await expect.element(page.getByText('The download clients could not be loaded.')).toBeVisible();
	api.clientSchema.mockResolvedValueOnce(structuredClone(clientSchemaFixture));
	await userEvent.click(page.getByRole('button', { name: 'Retry' }));
	await expect.element(page.getByRole('button', { name: 'Add client' })).toBeVisible();
	expect(api.clientSchema).toHaveBeenCalledTimes(2);
});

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

test('the acquisition composition mounts the same indexer schema and save path', async () => {
	api.indexers.mockResolvedValue([structuredClone(configuredIndexer)]);
	api.indexerSettings.mockResolvedValue(structuredClone(indexerSettings));
	await render(AcquisitionSettings, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'News' })).toBeVisible();
	await expect.element(page.getByText('••••-key')).toBeVisible();
	expect(api.indexers).toHaveBeenCalledTimes(1);
	expect(api.indexerSettings).toHaveBeenCalledTimes(1);
	await cleanup();
});

const namingView = {
	config: {
		id: 1,
		revision: 1,
		movie: {
			rename: false,
			file: '{Movie Title} ({Release Year}) {Quality Full}',
			folder: '{Movie Title} ({Release Year})'
		},
		wait_for_title: false
	},
	readOnly: true,
	examples: [
		{
			field: 'movie.file' as const,
			component: 'Example Movie (2026) webdl-1080p',
			configRevision: 1,
			rootRevision: 1,
			basis: 'synthetic' as const
		},
		{
			field: 'movie.folder' as const,
			component: 'Example Movie (2026)',
			configRevision: 1,
			rootRevision: 1,
			basis: 'synthetic' as const
		}
	]
};

test('naming stays read-only with the default templates and rendered examples', async () => {
	await render(Naming, { props: { view: namingView } });
	await expect.element(page.getByText('RenameMovies is off. No file is renamed.')).toBeVisible();
	await expect
		.element(page.getByText('{Movie Title} ({Release Year}) {Quality Full}'))
		.toBeVisible();
	await expect.element(page.getByText('Example Movie (2026) webdl-1080p')).toBeVisible();
	expect(page.getByRole('textbox').query()).toBeNull();
	expect(page.getByRole('button').query()).toBeNull();
});

test('naming reports a required root without inventing examples', async () => {
	await render(Naming, {
		props: { view: { ...namingView, examples: [], unavailableReason: 'root_required' } }
	});
	await expect
		.element(
			page.getByText(
				'No media root is configured. Add one in the deployment settings to preview examples.'
			)
		)
		.toBeVisible();
	expect(page.getByText('Example Movie (2026) webdl-1080p').query()).toBeNull();
});

test('naming names the configured root beside its examples', async () => {
	await render(Naming, { props: { view: { ...namingView, rootId: 'media' } } });
	await expect.element(page.getByText('media', { exact: true })).toBeVisible();
});

test('naming renders denied and unavailable states as text, never colour alone', async () => {
	await render(Naming, { props: { denied: true } });
	await expect.element(page.getByText('You do not have permission to view naming.')).toBeVisible();
	await cleanup();
	await render(Naming, {
		props: { view: { ...namingView, examples: [], unavailableReason: 'root_unavailable' } }
	});
	await expect.element(page.getByText('The selected media root is unavailable.')).toBeVisible();
});
