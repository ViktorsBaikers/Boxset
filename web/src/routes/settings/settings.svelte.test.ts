import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { Snippet } from 'svelte';
import Layout from '../+layout.svelte';
import Page from './+page.svelte';
import type { Session } from '../../lib/api';

const route = vi.hoisted(() => ({ root: '' }));

vi.mock('$app/state', () => ({
	page: {
		get url() {
			const query = route.root ? `?root=${route.root}` : '';
			return new URL(`http://localhost/settings${query}`);
		}
	}
}));

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch } = {};
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && path.includes('/api/')) return fixture.handle(...args);
		return original(...args);
	};
	return {
		fixture,
		restore: () => {
			globalThis.fetch = original;
		}
	};
});

afterAll(() => http.restore());

const seeds = [
	{
		name: 'HD-1080p',
		cutoff: 'bluray-1080p',
		sizeMinMiB: 500,
		sizeMaxMiB: 20000,
		revision: 1,
		items: [
			{ quality: 'web-dl-720p', allowed: false, customFormatScore: 0 },
			{ quality: 'bluray-1080p', allowed: true, customFormatScore: 0 }
		]
	}
];

function confirmedSession(rights: string[]): Session {
	return {
		user: {
			id: 1,
			username: 'private-owner',
			role: 'admin',
			revision: 1,
			disabled: false,
			createdAt: '2026-10-24T00:00:00Z'
		},
		rights,
		credential: 'cookie',
		restoreEpoch: 1,
		expiresAt: '2026-11-23T00:00:00Z',
		localBypassEnabled: false,
		canLogout: true
	};
}

type Phase = {
	session?: Session;
	sessionStatus?: number;
	profiles?: unknown[];
	profilesStatus?: number;
	metadata?: () => Response;
	saveMetadata?: () => Response;
	indexers?: unknown[];
	indexerSettings?: unknown;
	saveIndexerSettings?: () => Response;
	testIndexer?: () => Response;
	denyIndexers?: boolean;
	createIndexer?: (body: unknown) => Response;
	updateIndexer?: (body: unknown) => Response;
	clientSchema?: () => Response;
	createClient?: (body: unknown) => Response;
	testClient?: () => Response;
	denyClients?: boolean;
	clientView?: unknown;
	naming?: unknown;
	denyNaming?: boolean;
};
const calls: string[] = [];

const defaultIndexerSettings = {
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

const defaultNaming = {
	config: {
		id: 1,
		revision: 1,
		movie: {
			rename: false,
			file: '{Movie Title} ({Release Year}) {Quality Full}',
			folder: '{Movie Title} ({Release Year})'
		}
	},
	readOnly: true,
	examples: [
		{
			field: 'movie.file',
			component: 'Example Movie (2026) webdl-1080p',
			configRevision: 1,
			rootRevision: 1,
			basis: 'synthetic'
		},
		{
			field: 'movie.folder',
			component: 'Example Movie (2026)',
			configRevision: 1,
			rootRevision: 1,
			basis: 'synthetic'
		}
	]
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

function fixture(phase: Phase) {
	http.fixture.handle = async (input, init) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), location.href), init);
		const path = new URL(request.url).pathname;
		calls.push(path);
		if (path === '/api/v1/session') {
			const status = phase.sessionStatus ?? 200;
			return status === 200
				? Response.json(phase.session)
				: Response.json({ status, code: 'forbidden' }, { status });
		}
		if (path === '/api/v1/settings/profiles') {
			const status = phase.profilesStatus ?? 200;
			return status === 200
				? Response.json(phase.profiles ?? seeds)
				: Response.json({ status, code: 'forbidden' }, { status });
		}
		if (path === '/api/v1/settings/naming') {
			if (phase.denyNaming)
				return Response.json({ status: 403, code: 'forbidden' }, { status: 403 });
			return Response.json(phase.naming ?? defaultNaming);
		}
		if (path === '/api/v1/settings/metadata') {
			if (request.method === 'PATCH') {
				return phase.saveMetadata
					? phase.saveMetadata()
					: Response.json({ configured: true, masked: '••••abcd', source: 'stored' });
			}
			return phase.metadata
				? phase.metadata()
				: Response.json({ configured: true, masked: '••••abcd', source: 'stored' });
		}
		if (path === '/api/v1/settings/clients/schema') {
			if (phase.denyClients || !phase.clientSchema)
				return Response.json({ status: 403, code: 'forbidden' }, { status: 403 });
			return phase.clientSchema();
		}
		if (path === '/api/v1/settings/clients' && request.method === 'POST') {
			return phase.createClient
				? phase.createClient(await request.json())
				: Response.json({ status: 403, code: 'forbidden' }, { status: 403 });
		}
		if (path.startsWith('/api/v1/settings/clients/')) {
			if (path.endsWith('/test')) {
				return phase.testClient
					? phase.testClient()
					: Response.json({ status: 403, code: 'forbidden' }, { status: 403 });
			}
			return phase.clientView
				? Response.json(phase.clientView)
				: Response.json({ status: 403, code: 'forbidden' }, { status: 403 });
		}
		if (
			path === '/api/v1/indexers' ||
			path.startsWith('/api/v1/indexers/') ||
			path === '/api/v1/settings/indexers' ||
			path.endsWith('/test')
		) {
			if (phase.denyIndexers)
				return Response.json({ status: 403, code: 'forbidden' }, { status: 403 });
			if (path === '/api/v1/settings/indexers') {
				if (request.method === 'PATCH') {
					return phase.saveIndexerSettings
						? phase.saveIndexerSettings()
						: Response.json(phase.indexerSettings ?? defaultIndexerSettings);
				}
				return Response.json(phase.indexerSettings ?? defaultIndexerSettings);
			}
			if (path.endsWith('/test')) {
				return phase.testIndexer
					? phase.testIndexer()
					: Response.json({
							capabilities: {
								protocol: 'usenet',
								representation: 'newznab',
								searchModes: ['movie']
							},
							status: {
								state: 'ok',
								reason: '',
								configRevision: 2,
								capabilityRevision: 1,
								revision: 2
							}
						});
			}
			if (request.method === 'POST') {
				return phase.createIndexer
					? phase.createIndexer(await request.json())
					: Response.json(structuredClone(configuredIndexer), { status: 201 });
			}
			if (path.startsWith('/api/v1/indexers/') && request.method === 'PATCH') {
				return phase.updateIndexer
					? phase.updateIndexer(await request.json())
					: Response.json(structuredClone(configuredIndexer));
			}
			return Response.json(phase.indexers ?? []);
		}
		throw new Error(`unexpected request: ${path}`);
	};
}

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
	calls.length = 0;
	route.root = '';
	vi.restoreAllMocks();
});

test('an admin sees the mounted profile surface with edit controls', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage', 'users:read'])
	});
	await renderPage();
	await expect
		.element(page.getByRole('heading', { level: 1, name: 'Quality profiles' }))
		.toBeVisible();
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Save profile' })).toBeVisible();
	expect(calls).toContain('/api/v1/settings/profiles');
});

test('a reader sees the profiles without edit controls', async () => {
	fixture({ session: confirmedSession(['status:read', 'library:read']) });
	await renderPage();
	await expect.element(page.getByRole('heading', { name: 'HD-1080p' })).toBeVisible();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Save profile' }).query()).toBeNull();
});

test('a session without library read never asks for profiles', async () => {
	fixture({ session: confirmedSession(['status:read']) });
	await renderPage();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');
	expect(document.body.textContent).not.toContain('private-owner');
});

test('an unauthenticated session paints no profile data', async () => {
	fixture({ sessionStatus: 401 });
	await renderPage();
	await expect.element(page.getByText('Sign in to check this Boxset.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');
	expect(document.body.textContent).not.toContain('HD-1080p');
});

test('a denied session and a failed session get their own message', async () => {
	fixture({ sessionStatus: 403 });
	await renderPage();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');

	await cleanup();
	calls.length = 0;
	fixture({ sessionStatus: 500 });
	await renderPage();
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/profiles');
});

test('empty, denied and failed profile loads keep their own state', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		profiles: []
	});
	await renderPage();
	await expect.element(page.getByText('No quality profile is installed yet.')).toBeVisible();

	await cleanup();
	calls.length = 0;
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		profilesStatus: 403
	});
	await renderPage();
	await expect.element(page.getByText('This account cannot edit quality profiles.')).toBeVisible();

	await cleanup();
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		profilesStatus: 500
	});
	await renderPage();
	await expect.element(page.getByText('The quality profiles could not be loaded.')).toBeVisible();
});

test('a provider manager sees the stored key and its refusal messages', async () => {
	const rights = ['status:read', 'library:read', 'library:manage', 'providers:manage'];
	fixture({ session: confirmedSession(rights) });
	await renderPage();
	await expect.element(page.getByText('A key is configured: ••••abcd')).toBeVisible();
	await page.getByRole('textbox', { name: 'TMDB API key' }).fill('0123456789abcdef');
	await cleanup();

	fixture({
		session: confirmedSession(rights),
		saveMetadata: () =>
			Response.json({ status: 422, code: 'metadata_key_invalid' }, { status: 422 })
	});
	await renderPage();
	await page.getByRole('textbox', { name: 'TMDB API key' }).fill('0123456789abcdef');
	await page.getByRole('button', { name: 'Save key' }).click();
	await expect
		.element(page.getByText('That key was refused by TMDB. Check it and try again.'))
		.toBeVisible();
});

test('an unreadable stored key asks the owner to re-enter it', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'providers:manage']),
		metadata: () => Response.json({ configured: true, source: 'stored', unreadable: true })
	});
	await renderPage();
	await expect
		.element(page.getByText('The stored key cannot be opened. Re-enter it.'))
		.toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Save key' })).toBeVisible();
});

test('an account without provider management never asks for the metadata key', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage'])
	});
	await renderPage();
	await expect
		.element(page.getByText('This account cannot change metadata settings.'))
		.toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/metadata');
});

test('the settings route mounts the generated indexer form with its test states', async () => {
	fixture({
		session: confirmedSession([
			'status:read',
			'library:read',
			'library:manage',
			'providers:manage'
		]),
		indexers: [structuredClone(configuredIndexer)],
		indexerSettings: {
			fields: [],
			rss: { minutes: 5, clamped: 10, enabled: true, revision: 1 }
		}
	});
	await renderPage();
	await expect.element(page.getByRole('heading', { name: 'Indexers' })).toBeVisible();
	await expect.element(page.getByRole('heading', { name: 'News' })).toBeVisible();
	await expect.element(page.getByText('Stored interval 5 min, served as 10 min.')).toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Add indexer' })).toBeVisible();
	await page.getByRole('button', { name: 'Test News' }).click();
	await expect.element(page.getByText('News answered: usenet newznab.')).toBeVisible();
	expect(calls).toContain('/api/v1/settings/indexers');
});

test('the mounted route renders the backend-served fields including an unknown one', async () => {
	fixture({
		session: confirmedSession([
			'status:read',
			'library:read',
			'library:manage',
			'providers:manage'
		]),
		indexers: [],
		indexerSettings: {
			fields: [
				{ name: 'key', label: 'Key', kind: 'text', required: true },
				{ name: 'customThing', label: 'Custom Thing', kind: 'text', required: false }
			],
			rss: { minutes: 30, clamped: 30, enabled: true, revision: 1 }
		}
	});
	await renderPage();
	await expect.element(page.getByRole('textbox', { name: 'Key' })).toBeVisible();
	await expect.element(page.getByRole('textbox', { name: 'Custom Thing' })).toBeVisible();
});

test('a refused indexer test keeps its own reason and a zero RSS interval stays disabled', async () => {
	const rights = ['status:read', 'library:read', 'library:manage', 'providers:manage'];
	fixture({
		session: confirmedSession(rights),
		indexers: [structuredClone(configuredIndexer)],
		indexerSettings: {
			fields: [],
			rss: { minutes: 0, clamped: 0, enabled: false, revision: 1 }
		},
		testIndexer: () => Response.json({ status: 422, code: 'indexer_test_failed' }, { status: 422 })
	});
	await renderPage();
	await expect
		.element(page.getByText('RSS is disabled while the interval is zero or below.'))
		.toBeVisible();
	await page.getByRole('button', { name: 'Test News' }).click();
	await expect
		.element(page.getByText('News could not be tested. Check the connection and test again.'))
		.toBeVisible();
});

test('an account without provider management sees the indexer refusal, never the form', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		denyIndexers: true
	});
	await renderPage();
	await expect.element(page.getByText('This account cannot manage indexers.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Add indexer' }).query()).toBeNull();
	expect(calls).toContain('/api/v1/indexers');
});

test('the mounted form posts the required key and reports a refused create', async () => {
	let body: unknown;
	fixture({
		session: confirmedSession([
			'status:read',
			'library:read',
			'library:manage',
			'providers:manage'
		]),
		createIndexer: (posted) => {
			body = posted;
			return Response.json(structuredClone(configuredIndexer), { status: 201 });
		}
	});
	await renderPage();
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await page.getByRole('button', { name: 'Add indexer' }).click();
	await expect.element(page.getByText('Saved News.')).toBeVisible();
	expect(body).toMatchObject({ key: 'news', expectedRevision: 0 });

	await cleanup();
	calls.length = 0;
	fixture({
		session: confirmedSession([
			'status:read',
			'library:read',
			'library:manage',
			'providers:manage'
		]),
		createIndexer: () => Response.json({ status: 400, code: 'body_invalid' }, { status: 400 })
	});
	await renderPage();
	await userEvent.fill(page.getByRole('textbox', { name: 'Key' }), 'news');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }), 'News');
	await userEvent.fill(page.getByRole('textbox', { name: 'Base URL' }), 'http://indexer.test');
	await userEvent.fill(page.getByLabelText('API key'), 'secret-key');
	await page.getByRole('button', { name: 'Add indexer' }).click();
	await expect.element(page.getByText('Check the indexer fields and try again.')).toBeVisible();
});

test('an indexer can be enabled after its Test', async () => {
	let patched: unknown;
	fixture({
		session: confirmedSession([
			'status:read',
			'library:read',
			'library:manage',
			'providers:manage'
		]),
		indexers: [{ ...structuredClone(configuredIndexer), enabled: false }],
		updateIndexer: (body) => {
			patched = body;
			return Response.json({ ...structuredClone(configuredIndexer), enabled: true });
		}
	});
	await renderPage();
	expect(page.getByRole('checkbox', { name: 'Enabled' }).query()).toBeNull();
	await expect.element(page.getByRole('button', { name: 'Enable News' })).toBeVisible();
	await page.getByRole('button', { name: 'Enable News' }).click();
	await expect.element(page.getByText('Saved News.')).toBeVisible();
	expect(patched).toMatchObject({ enabled: true, key: 'news', expectedRevision: 2 });
	await expect.element(page.getByText('Enabled')).toBeVisible();
	expect(page.getByRole('button', { name: 'Enable News' }).query()).toBeNull();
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

test('the settings route mounts the download client surface with add, Test and pin', async () => {
	let created: unknown;
	fixture({
		session: confirmedSession([
			'status:read',
			'library:read',
			'library:manage',
			'providers:manage'
		]),
		clientSchema: () => Response.json(structuredClone(clientSchemaFixture)),
		createClient: (body) => {
			created = body;
			return Response.json(structuredClone(clientViewFixture), { status: 201 });
		},
		testClient: () => Response.json({ state: 'ok' })
	});
	await renderPage();
	await expect.element(page.getByRole('textbox', { name: 'Client ID' })).toBeVisible();
	expect(calls).toContain('/api/v1/settings/clients/schema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Client ID' }), 'cinema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Name' }).nth(1), 'Cinema');
	await userEvent.fill(page.getByRole('textbox', { name: 'Host' }), '127.0.0.1');
	await userEvent.fill(page.getByRole('spinbutton', { name: 'Port' }), '8443');
	await userEvent.fill(page.getByLabelText(/Username/), 'owner');
	await userEvent.fill(page.getByLabelText(/Password/), 'secret-1');
	await userEvent.fill(page.getByLabelText('Certificate fingerprint (SPKI, base64)'), 'cGlucGlu');
	await userEvent.click(page.getByLabelText('I confirmed this fingerprint with the client owner.'));
	await page.getByRole('button', { name: 'Add client' }).click();
	await expect.element(page.getByText('Saved Cinema.')).toBeVisible();
	expect(created).toMatchObject({
		clientId: 'cinema',
		values: expect.objectContaining({ tlsPinSPKI: 'cGlucGlu' })
	});
	await page.getByRole('button', { name: 'Test Cinema' }).click();
	await expect.element(page.getByText('Cinema answered.')).toBeVisible();
	expect(calls).toContain('/api/v1/settings/clients/cinema/test');
	expect(document.body.textContent).not.toContain('secret-1');
});

test('an account without provider management sees the client denial', async () => {
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage']),
		denyClients: true
	});
	await renderPage();
	await expect
		.element(page.getByText('This account cannot manage download clients.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Add client' }).query()).toBeNull();
});

test('a manager sees the read-only naming surface and its rendered examples', async () => {
	route.root = 'media';
	fixture({
		session: confirmedSession(['status:read', 'library:read', 'library:manage'])
	});
	await renderPage();
	await expect.element(page.getByRole('heading', { name: 'Naming' })).toBeVisible();
	await expect.element(page.getByText('RenameMovies is off. No file is renamed.')).toBeVisible();
	await expect
		.element(page.getByText('{Movie Title} ({Release Year}) {Quality Full}'))
		.toBeVisible();
	await expect.element(page.getByText('Example Movie (2026) webdl-1080p')).toBeVisible();
	expect(calls).toContain('/api/v1/settings/naming');
	const namingHeading = await page.getByRole('heading', { name: 'Naming' }).element();
	expect(namingHeading.closest('section')?.querySelector('input') ?? null).toBeNull();
});

test('a reader is told naming is denied and no naming request is made', async () => {
	fixture({ session: confirmedSession(['status:read', 'library:read']) });
	await renderPage();
	await expect.element(page.getByText('You do not have permission to view naming.')).toBeVisible();
	expect(calls).not.toContain('/api/v1/settings/naming');
});
