import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Adoption from './adoption.svelte';
import type { AssignmentOutcome, Catalogue } from '../api';

afterEach(async () => {
	await cleanup();
});

function catalogue(overrides: Partial<Catalogue> = {}): Catalogue {
	return {
		generation: {
			id: 3,
			rootPath: '/media',
			state: 'complete',
			entryCount: 4,
			candidateCount: 3,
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
				rawRelativePath: 'Movies/Film/Film.srt',
				sizeBytes: 40,
				mtimeNs: 1,
				kind: 'subtitle',
				classification: 'candidate',
				observedAt: 1705028645
			},
			{
				id: 3,
				generationId: 3,
				rawRelativePath: 'Other/Unrelated.mkv',
				sizeBytes: 99,
				mtimeNs: 1,
				kind: 'media',
				classification: 'candidate',
				observedAt: 1705028645
			},
			{
				id: 4,
				generationId: 3,
				rawRelativePath: 'Movies/Film/poster.jpg',
				sizeBytes: 55,
				mtimeNs: 1,
				kind: 'image',
				classification: 'unmatched',
				observedAt: 1705028645
			}
		],
		...overrides
	};
}

test('no check yet reads unchecked, never as an empty folder or a success', async () => {
	await render(Adoption, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('have not been checked yet');
	expect(text).not.toContain('Confirmed in place');
});

test('unavailable check reads as unknown, never empty', async () => {
	await render(Adoption, { props: { unavailable: true } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('never reads as an empty one');
	expect(text).not.toContain('Confirm this file');
});

test('non-complete generation pauses review instead of confirming from it', async () => {
	const view = catalogue();
	view.generation = { ...view.generation!, state: 'partial' };
	await render(Adoption, { props: { catalogue: view, rootKey: 'media', editable: true } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('not the latest complete one');
	expect(text).not.toContain('Confirm this file');
});

test('complete nested preview lists candidates and keeps unmatched unadoptable', async () => {
	await render(Adoption, { props: { catalogue: catalogue(), rootKey: 'media', editable: true } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Movies/Film/Film.mkv');
	expect(text).toContain('Subtitle sidecar');
	expect(text).toContain('Movies/Film/Film.srt');
	expect(text).toContain('Present, but not adoptable');
	expect(text).toContain('Movies/Film/poster.jpg');
	expect(text).toContain('never adopted from here');
	expect(text).toContain('stay in place');
});

test('assigned outcome shows its receipt and offers no second confirm', async () => {
	const outcomes: AssignmentOutcome[] = [
		{
			state: 'assigned',
			slotId: 7,
			relativePath: 'Movies/Film/Film.mkv',
			fileId: 11,
			receipt: 'media/Movies/Film/Film.mkv'
		}
	];
	await render(Adoption, {
		props: { catalogue: catalogue(), rootKey: 'media', editable: true, outcomes }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Confirmed in place. Receipt media/Movies/Film/Film.mkv');
	const buttons = [...document.querySelectorAll('button')].filter((b) =>
		(b.textContent ?? '').includes('Confirm this file')
	);
	// The other two candidates still offer confirmation; the confirmed
	// file does not.
	expect(buttons.length).toBe(2);
});

test('ambiguous and blocked outcomes refuse with their cause and no receipt', async () => {
	const outcomes: AssignmentOutcome[] = [
		{
			state: 'ambiguous',
			reason: 'correspondence_unverified',
			slotId: 7,
			relativePath: 'Other/Unrelated.mkv'
		},
		{
			state: 'blocked',
			reason: 'file_identity_changed',
			slotId: 7,
			relativePath: 'Movies/Film/Film.srt'
		}
	];
	await render(Adoption, {
		props: { catalogue: catalogue(), rootKey: 'media', editable: true, outcomes }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('stays in review. Nothing was recorded.');
	expect(text).toContain('was not overwritten');
	expect(text).not.toContain('Confirmed in place');
});

test('read-only review shows the preview with no confirm controls', async () => {
	await render(Adoption, { props: { catalogue: catalogue(), rootKey: 'media' } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Movies/Film/Film.mkv');
	expect(text).not.toContain('Confirm this file');
	expect(text).not.toContain('Verified match reference');
});
