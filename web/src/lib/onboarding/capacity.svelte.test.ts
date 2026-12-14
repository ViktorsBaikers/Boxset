import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Capacity from './capacity.svelte';
import type { TransferEvidence } from './capacity.svelte';

afterEach(async () => {
	await cleanup();
});

function evidence(overrides: Partial<TransferEvidence> = {}): TransferEvidence {
	return {
		state: 'sufficient',
		mode: 'hardlink',
		requestedMode: 'auto',
		hardlinkOnly: false,
		sizeBytes: 830512414,
		requiredBytes: 0,
		freeBytes: 0,
		sufficient: true,
		sufficientKnown: true,
		hardlinkSupported: true,
		observedAt: 1700000000,
		demandPreserved: false,
		...overrides
	};
}

test('no evidence reads unchecked, never enough space', async () => {
	await render(Capacity, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('has not been checked yet');
	expect(text).not.toContain('Enough space');
});

test('sufficient hardlink carries zero extra space verbatim', async () => {
	await render(Capacity, { props: { evidence: evidence() } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Enough space for this transfer.');
	expect(text).toContain('hardlink');
	expect(text).toContain('830512414');
});

test('sufficient copy carries the producer charge and copy truth', async () => {
	await render(Capacity, {
		props: {
			evidence: evidence({
				mode: 'copy',
				reason: 'copied_not_linked',
				requiredBytes: 831560710,
				freeBytes: 831560710
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Enough space for this transfer.');
	expect(text).toContain('runs as a copy, not a hardlink');
	expect(text).toContain('831560710');
});

test('unknown free space waits and is never shown as zero or enough', async () => {
	await render(Capacity, {
		props: {
			evidence: evidence({
				state: 'waiting',
				mode: 'none',
				reason: 'capacity_unknown',
				requiredBytes: 831560710,
				freeBytes: null,
				sufficient: false,
				sufficientKnown: false,
				demandPreserved: true
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Not enough known space yet');
	expect(text).toContain('unknown is never treated as enough');
	expect(text).toContain('Waiting work and original files are preserved');
	expect(text).toContain('Not checked yet');
	expect(text).not.toContain('Enough space for this transfer.');
});

test('insufficient space waits with demand preserved', async () => {
	await render(Capacity, {
		props: {
			evidence: evidence({
				state: 'waiting',
				mode: 'none',
				reason: 'insufficient_capacity',
				requiredBytes: 831560710,
				freeBytes: 830512414,
				sufficient: false,
				sufficientKnown: true,
				demandPreserved: true
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('not enough free space');
	expect(text).toContain('831560710');
	expect(text).toContain('only this transfer waits');
	expect(text).not.toContain('Enough space');
});

test('hardlink-only refusal never reads as a copy fallback', async () => {
	await render(Capacity, {
		props: {
			evidence: evidence({
				state: 'refused',
				mode: 'none',
				reason: 'hardlink_unavailable',
				hardlinkOnly: true,
				requiredBytes: 0,
				freeBytes: 1099511627776,
				sufficient: false,
				sufficientKnown: false,
				demandPreserved: true
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('cannot run as asked');
	expect(text).toContain('will not silently become a copy');
	expect(text).toContain('a copy will not be substituted');
	expect(text).not.toContain('Enough space');
});

test('stale evidence never reads as sufficient, even when once sufficient', async () => {
	await render(Capacity, {
		props: {
			evidence: evidence({ state: 'stale', reason: 'root_changed', demandPreserved: true })
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('out of date, or the folder changed');
	expect(text).toContain('checked again before anything moves');
	expect(text).not.toContain('Enough space');
});

test('sufficient rename notes the fallback recheck before any move', async () => {
	await render(Capacity, {
		props: { evidence: evidence({ mode: 'rename', requestedMode: 'rename' }) }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Enough space for this transfer.');
	expect(text).toContain('move within one folder system');
	expect(text).toContain('checked again before any file moves');
});
