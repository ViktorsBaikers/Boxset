// The revision gate and focus resolver behind the live Library: a stale or
// duplicate committed revision never invalidates again, and a removed focused
// row lands on the next surviving row, else the previous, else the list control.
import { QueryClient } from '@tanstack/svelte-query';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import { RevisionGate, LIVE_REFETCH_WINDOW_MS } from './live';
import { resolveFocusTarget } from './focus';
import Views from './Views.svelte';
import { DEFAULT_VIEW_OPTIONS, type ViewOptions } from './display.svelte';
import type { LibraryRow } from './query';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (path.includes('/api/v1/artwork/')) {
			return Promise.resolve(Response.json({ code: 'not_found' }, { status: 404 }));
		}
		return original(...args);
	};
	return { restore: () => (globalThis.fetch = original) };
});

afterAll(() => http.restore());
afterEach(async () => cleanup());

test('the revision gate accepts only a strictly newer collection revision', () => {
	const gate = new RevisionGate();
	expect(gate.accept(3)).toBe(true);
	expect(gate.accept(3)).toBe(false);
	expect(gate.accept(2)).toBe(false);
	expect(gate.accept(4)).toBe(true);
	// A reset (identity loss) forgets the seen revision, never the ordering rule.
	gate.reset();
	expect(gate.accept(1)).toBe(true);
	expect(LIVE_REFETCH_WINDOW_MS).toBe(250);
});

test('focus resolves to the surviving row, then next, then previous, then the control', () => {
	expect(resolveFocusTarget([1, 2, 3], 2, [1, 2, 3])).toEqual({ kind: 'id', id: 2 });
	expect(resolveFocusTarget([1, 2, 3], 2, [1, 3])).toEqual({ kind: 'next', id: 3 });
	expect(resolveFocusTarget([1, 2, 3], 2, [1])).toEqual({ kind: 'previous', id: 1 });
	expect(resolveFocusTarget([1, 2, 3], 2, [])).toEqual({ kind: 'control' });
	// A row focused outside the previous window has no neighbours to inherit.
	expect(resolveFocusTarget([1, 2, 3], 9, [9])).toEqual({ kind: 'id', id: 9 });
	expect(resolveFocusTarget([1, 2, 3], 9, [1])).toEqual({ kind: 'control' });
});

function row(id: number, name: string): LibraryRow {
	return {
		id,
		name,
		kind: 'movie',
		slotId: id,
		revision: 1,
		monitored: true,
		profile: 'HD-1080p',
		mediaState: 'on_disk',
		sizeBytes: id * 100,
		spine: { fullCount: 1, omittedCount: 0, marks: [{ id: `slot:${id}:0`, state: 'on_disk' }] }
	} as LibraryRow;
}

function viewOptions(): ViewOptions {
	return {
		...DEFAULT_VIEW_OPTIONS,
		columns: DEFAULT_VIEW_OPTIONS.columns.map((column) => ({ ...column }))
	};
}

// A focused title whose row leaves the window under a live refetch lands on
// the next surviving row, once the new window has mounted.
test('a removed focused row moves focus to the next surviving link', async () => {
	const props = {
		items: [row(1, 'Alpha'), row(2, 'Bravo'), row(3, 'Charlie')],
		resolvedLanguage: 'en',
		options: viewOptions(),
		queryClient: new QueryClient({
			defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
		})
	};
	const view = await render(Views, { props });
	await expect
		.poll(() => document.querySelector<HTMLAnchorElement>('a[href$="/movies/2"]'))
		.not.toBeNull();
	const bravo = document.querySelector<HTMLAnchorElement>('a[href$="/movies/2"]');
	bravo?.focus();
	expect(document.activeElement).toBe(bravo);
	await view.rerender({ ...props, items: [row(1, 'Alpha'), row(3, 'Charlie')] });
	await expect.poll(() => document.activeElement?.getAttribute('href')).toMatch(/\/movies\/3$/);
});
