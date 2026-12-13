import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import MappingPreview from './MappingPreview.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({
	previewPathMapping: vi.fn(),
	verifyPathMapping: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		previewPathMapping: api.previewPathMapping,
		verifyPathMapping: api.verifyPathMapping
	};
});

afterEach(async () => {
	api.previewPathMapping.mockReset();
	api.verifyPathMapping.mockReset();
	await cleanup();
});

async function fillForm(client = '') {
	if (client) await userEvent.fill(page.getByLabelText('Download client (remote)'), client);
	await userEvent.fill(page.getByLabelText('Remote prefix'), '/downloads');
	await userEvent.fill(page.getByLabelText('Remote path'), '/downloads/incoming/Dune.mkv');
	await userEvent.fill(page.getByLabelText('Source root'), 'downloads');
	await userEvent.fill(page.getByLabelText('Destination root'), 'library');
	await userEvent.fill(page.getByLabelText('Destination path'), 'Library/Dune.mkv');
}

const base = {
	state: 'suggested',
	verified: false,
	transferable: false,
	remotePrefix: '/downloads',
	remotePath: '/downloads/incoming/Dune.mkv',
	relativePath: 'incoming/Dune.mkv',
	source: { rootId: 'downloads', rootRevision: 1, relativePath: 'incoming/Dune.mkv' },
	destination: { rootId: 'library', rootRevision: 1, relativePath: 'Library/Dune.mkv' },
	sourceIdentity: {
		root: 'downloads',
		relative: 'incoming/Dune.mkv',
		sizeBytes: 9,
		mtimeNs: 1,
		inodeStable: true
	},
	mode: '',
	requiredBytes: 0,
	freeBytes: 0,
	databaseHeadroom: 'unverified',
	observedAt: '2026-01-01T00:00:00Z'
};

test('preview suggests a relative path and transfers nothing', async () => {
	api.previewPathMapping.mockResolvedValue(structuredClone(base));
	render(MappingPreview, { props: { editable: true } });
	await fillForm();
	await userEvent.click(page.getByRole('button', { name: 'Preview mapping' }));
	await expect
		.element(page.getByText('Suggested only — not verified, transfers nothing'))
		.toBeVisible();
	await expect.element(page.getByText('incoming/Dune.mkv')).toBeVisible();
	await expect.element(page.getByText('unverified')).toBeVisible();
	expect(document.body.textContent).not.toContain('the placer can execute this mapping now');
	expect(api.previewPathMapping).toHaveBeenCalledWith({
		remotePrefix: '/downloads',
		remotePath: '/downloads/incoming/Dune.mkv',
		sourceRoot: 'downloads',
		destinationRoot: 'library',
		destinationPath: 'Library/Dune.mkv'
	});
});

test('a verified cross-root mapping is not transferable and headroom stays unverified', async () => {
	api.verifyPathMapping.mockResolvedValue({
		...structuredClone(base),
		state: 'verified',
		verified: true,
		transferable: false,
		mode: 'copy',
		requiredBytes: 9,
		freeBytes: 100
	});
	render(MappingPreview, { props: { editable: true } });
	await fillForm();
	await userEvent.click(page.getByRole('button', { name: 'Verify mapping' }));
	await expect.element(page.getByText('Verified against the current roots')).toBeVisible();
	await expect
		.element(
			page.getByText('Not transferable: verified, but the placer cannot execute it across roots.')
		)
		.toBeVisible();
	expect(document.body.textContent).not.toContain('Transferable: the placer can execute');
	await expect.element(page.getByText('unverified')).toBeVisible();
});

test('a remote custody claim is held with custody unavailable, never verified', async () => {
	api.verifyPathMapping.mockResolvedValue({
		...structuredClone(base),
		state: 'unavailable',
		clientId: 'cinema',
		reasons: [{ code: 'custody_unavailable', field: 'clientId' }]
	});
	render(MappingPreview, { props: { editable: true } });
	await fillForm('cinema');
	await userEvent.click(page.getByRole('button', { name: 'Verify mapping' }));
	await expect.element(page.getByText('Unavailable — held, not verified')).toBeVisible();
	await expect
		.element(
			page.getByText(
				'Remote client custody is unavailable: this mapping is held and cannot transfer.'
			)
		)
		.toBeVisible();
	expect(api.verifyPathMapping).toHaveBeenCalledWith(
		expect.objectContaining({ clientId: 'cinema' })
	);
});

test('recovering and denied accounts get their own messages', async () => {
	api.verifyPathMapping.mockRejectedValue(new ApiError(503, 'recovering'));
	render(MappingPreview, { props: { editable: true } });
	await fillForm();
	await userEvent.click(page.getByRole('button', { name: 'Verify mapping' }));
	await expect
		.element(page.getByText('Path mapping is unavailable while the installation recovers.'))
		.toBeVisible();
	expect(document.body.textContent).not.toContain('recovering');

	await cleanup();
	render(MappingPreview, { props: { editable: false } });
	await expect
		.element(page.getByText('You do not have permission to use path mapping.'))
		.toBeVisible();
	expect(page.getByRole('button', { name: 'Preview mapping' }).query()).toBeNull();
});
