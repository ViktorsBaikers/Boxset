import { afterEach, expect, test } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Comparison from './comparison.svelte';
import type { CapturedComparison } from './comparison.svelte';

afterEach(async () => {
	await cleanup();
});

const captured: CapturedComparison = {
	capturedAt: '2026-12-14 12:00 UTC',
	scope: 'HD-1080p',
	rows: [
		{
			ref: 'release-a',
			current: { selected: true, reason: 'rank 2' },
			proposed: { selected: true, reason: 'rank 1' }
		},
		{
			ref: 'release-b',
			current: { selected: true, reason: 'rank 1' },
			proposed: { selected: false, reason: 'size_out_of_bounds' }
		},
		{
			ref: 'release-c',
			current: { selected: false, reason: 'unknown', state: 'unknown' },
			proposed: { selected: false, reason: 'unknown', state: 'unknown' }
		},
		{
			ref: 'future-release',
			current: { selected: false, reason: 'not tested', state: 'untested' },
			proposed: { selected: false, reason: 'not tested', state: 'untested' }
		}
	]
};

test('without a capture the comparison reads unavailable, never unchanged', async () => {
	await render(Comparison, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Comparison is not available yet');
	expect(text).not.toContain('Unchanged');
	expect(page.getByRole('button', { name: 'Discard comparison' }).query()).toBeNull();
});

test('identical capture shows age, scope and changed reasons on both sides', async () => {
	await render(Comparison, { props: { result: captured } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Captured sample from 2026-12-14 12:00 UTC, scope HD-1080p.');
	expect(text).toContain('release-a');
	expect(text).toContain('Changed');
	expect(text).toContain('rank 2');
	expect(text).toContain('rank 1');
	expect(text).toContain('size_out_of_bounds');
	expect(text).toContain('Unknown');
	expect(text).toContain('Not tested');
	expect(text).toContain('Unchanged');
});

test('a whole failure shows no usable row, even when rows were supplied', async () => {
	await render(Comparison, { props: { result: { ...captured, failed: true } } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Comparison failed as a whole');
	expect(text).not.toContain('release-a');
	expect(text).not.toContain('Captured sample from');
});

test('discard drops the local comparison and changes nothing else', async () => {
	await render(Comparison, { props: { result: captured } });
	await expect.element(page.getByText('release-a')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Discard comparison' }));
	await expect
		.element(page.getByText('Comparison discarded. Nothing was saved or changed.'))
		.toBeVisible();
	expect(document.body.textContent ?? '').not.toContain('release-a');
});
