import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Downloader from './downloader.svelte';
import type { PathMappingDecision } from '../api';

const api = vi.hoisted(() => ({
	clientSchema: vi.fn(),
	clientConfig: vi.fn(),
	createClientConfig: vi.fn(),
	updateClientConfig: vi.fn(),
	testClientConfig: vi.fn()
}));

vi.mock('$app/navigation', () => ({ beforeNavigate: vi.fn(), goto: vi.fn() }));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		clientSchema: api.clientSchema,
		clientConfig: api.clientConfig,
		createClientConfig: api.createClientConfig,
		updateClientConfig: api.updateClientConfig,
		testClientConfig: api.testClientConfig
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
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

function mapping(overrides: Partial<PathMappingDecision> = {}): PathMappingDecision {
	return {
		state: 'conflict',
		verified: false,
		transferable: false,
		remotePrefix: '/downloads',
		remotePath: '/downloads/movie.mkv',
		source: { root: 'media', path: '/downloads/movie.mkv', revision: 1 },
		destination: { root: 'media', path: '/media/movie.mkv', revision: 1 },
		sourceIdentity: {
			root: 'media',
			relative: 'movie.mkv',
			sizeBytes: 0,
			mTimeNS: 0,
			device: 0,
			inode: 0,
			inodeStable: false,
			sha256: ''
		},
		requiredBytes: 0,
		freeBytes: 0,
		databaseHeadroom: 'unknown',
		observedAt: '2026-12-14T12:00:00Z',
		reasons: [{ code: 'remote_path_invalid', field: 'remotePath' }],
		...overrides
	} as PathMappingDecision;
}

test('good connection fields stay editable when the path mapping mismatches', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	await render(Downloader, { props: { mapping: mapping() } });

	// The actual schema-driven client form is mounted with its own fields.
	await expect.element(page.getByLabelText(/Username/)).toBeVisible();
	await expect.element(page.getByLabelText(/Category/)).toBeVisible();
	// The mismatch names only the affected work; saved settings survive.
	await expect.element(page.getByText(/Only work that uses those paths is blocked/)).toBeVisible();
	await expect.element(page.getByText(/remote_path_invalid/)).toBeVisible();
	expect(document.body.textContent ?? '').not.toContain('Download paths line up');
});

test('verified mapping lines up and is distinct from unchecked', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	await render(Downloader, {
		props: {
			mapping: mapping({ state: 'verified', verified: true, transferable: true, reasons: [] })
		}
	});
	await expect.element(page.getByText('Download paths line up with your folders.')).toBeVisible();
});

test('no mapping decision reads unchecked, never as a mismatch or a pass', async () => {
	api.clientSchema.mockResolvedValue(structuredClone(clientSchemaFixture));
	await render(Downloader, { props: { routeCapability: 'stale' } });
	await expect.element(page.getByText(/Download paths have not been checked yet/)).toBeVisible();
	await expect.element(page.getByText(/folder check is not current/)).toBeVisible();
	const text = document.body.textContent ?? '';
	expect(text).not.toContain('do not land in your folders');
	expect(text).not.toContain('Download paths line up');
});
