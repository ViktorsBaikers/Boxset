import { afterAll, afterEach, expect, test } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import SpikePage from '../../routes/spike/+page.svelte';
import {
	ACTIVE_KEYS,
	SPIKE_POSTERS,
	SPIKE_ROWS,
	avifPosterUrl,
	createRefetchScheduler,
	eventKey,
	spikePosters,
	spikeRows,
	type Clock
} from './fixture';

// The gate line prints only when every test in this file passed.
let everyTestPassed = true;
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	window.fetch = originalFetch;
	await cleanup();
});
afterAll(() => {
	if (everyTestPassed) console.log('GATE AC-011 position');
});

const originalFetch = window.fetch;
const apiCalls: string[] = [];
window.fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
	apiCalls.push(String(input));
	return originalFetch(input, init);
}) as typeof window.fetch;

// A clock the test drives by hand: the coalescing windows are proven at their
// exact edges, never against the wall clock.
function fakeClock() {
	let now = 0;
	let nextId = 1;
	const timers = new Map<number, { at: number; fn: () => void }>();
	const clock: Clock = {
		now: () => now,
		setTimeout: (fn, ms) => {
			const id = nextId++;
			// The platform converts the delay to integer ms (truncation).
			timers.set(id, { at: now + Math.floor(ms), fn });
			return id;
		},
		clearTimeout: (id) => {
			timers.delete(id);
		}
	};
	return {
		clock,
		advance(to: number) {
			for (;;) {
				let due: { id: number; at: number; fn: () => void } | undefined;
				for (const [id, timer] of timers) {
					if (timer.at <= to && (!due || timer.at < due.at)) due = { id, ...timer };
				}
				if (!due) break;
				timers.delete(due.id);
				now = due.at;
				due.fn();
			}
			now = to;
		},
		// Move now without running due timers: a synchronous burst loop blocks
		// the event loop past a timer's edge.
		pass(to: number) {
			now = to;
		}
	};
}

test('fixture is deterministic at the recorded scale', () => {
	const rows = spikeRows();
	const posters = spikePosters();
	expect(rows).toHaveLength(SPIKE_ROWS);
	expect(posters).toHaveLength(SPIKE_POSTERS);
	expect(rows[0]).toEqual({ id: 0, title: 'Row 0' });
	expect(rows[SPIKE_ROWS - 1]).toEqual({ id: 99999, title: 'Row 99999' });
	expect(posters[7]).toEqual({ id: 7, title: 'Poster 7', hue: 252 });
	expect(spikeRows()[123]).toEqual(rows[123]);
	expect(eventKey(0)).toBe(0);
	expect(eventKey(1001)).toBe(1);
});

test('overlapping events coalesce to one refetch per key per 250 ms window', () => {
	const { clock, advance } = fakeClock();
	const log: { key: number; at: number }[] = [];
	const scheduler = createRefetchScheduler(clock, (key, at) => log.push({ key, at }));
	// Exactly 1000 events across one 1000 ms interval, round-robin over the fixed
	// active-key population: 250 overlapping events per key.
	for (let i = 0; i < 1000; i++) {
		advance(i);
		scheduler.emit(eventKey(i));
	}
	advance(1250);
	scheduler.dispose();
	for (const key of ACTIVE_KEYS) {
		const times = log.filter((entry) => entry.key === key).map((entry) => entry.at);
		expect(times).toEqual([key, key + 250, key + 500, key + 750, key + 1000]);
		for (let i = 1; i < times.length; i++) {
			expect(times[i] - times[i - 1]).toBeGreaterThanOrEqual(250);
		}
	}
	expect(log).toHaveLength(20);
});

test('a second event at 249 ms stays coalesced; the 250 ms edge refetches', () => {
	const { clock, advance } = fakeClock();
	const log: number[] = [];
	const scheduler = createRefetchScheduler(clock, (_key, at) => log.push(at));
	scheduler.emit(0);
	advance(249);
	scheduler.emit(0);
	expect(log).toEqual([0]);
	advance(250);
	expect(log).toEqual([0, 250]);
	// The next event exactly one full window later refetches at once: the cap
	// is at most one per 250 ms, not one per more-than-250 ms.
	advance(500);
	scheduler.emit(0);
	expect(log).toEqual([0, 250, 500]);
	scheduler.dispose();
});

test('a fractional trailing edge never fires before the full 250 ms window', () => {
	const { clock, advance } = fakeClock();
	const log: number[] = [];
	const scheduler = createRefetchScheduler(clock, (_key, at) => log.push(at));
	advance(0.6);
	scheduler.emit(0);
	advance(1.2);
	scheduler.emit(0);
	advance(300);
	// The delay 249.4 ms truncates to 249 on the platform clock; the scheduler
	// ceils it so the trailing edge lands at or after 0.6 + 250.
	expect(log).toEqual([0.6, 251.2]);
	expect(log[1] - log[0]).toBeGreaterThanOrEqual(250);
	scheduler.dispose();
});

test('a due-but-unrun trailing timer is cancelled by the next immediate refetch', () => {
	const { clock, advance, pass } = fakeClock();
	const log: number[] = [];
	const scheduler = createRefetchScheduler(clock, (_key, at) => log.push(at));
	scheduler.emit(0);
	advance(1);
	scheduler.emit(0);
	// The dispatch loop outlasts the window: now passes the trailing edge at
	// 250 while the due timer cannot run inside the synchronous loop.
	pass(300);
	scheduler.emit(0);
	advance(1000);
	expect(log).toEqual([0, 300]);
	const times = [...log].sort((a, b) => a - b);
	for (let i = 1; i < times.length; i++) {
		expect(times[i] - times[i - 1]).toBeGreaterThanOrEqual(250);
	}
	scheduler.dispose();
});

test('the laboratory route exposes server totals and positions, and reads no API', async () => {
	apiCalls.length = 0;
	const { container } = await render(SpikePage);
	// The isolated render carries no app.css: size the scroll regions the way
	// the wrapper tests do, so virtua measures a real viewport.
	for (const el of container.querySelectorAll('[role="list"]')) {
		(el as HTMLElement).style.height = '320px';
	}
	const list = page.getByRole('list', { name: 'Spike rows' });
	const grid = page.getByRole('list', { name: 'Spike posters' });
	await expect.element(list).toHaveAttribute('tabindex', '0');
	await expect.element(grid).toHaveAttribute('tabindex', '0');

	const row = list.getByRole('listitem').first();
	await expect.element(row).toHaveAttribute('aria-setsize', '100000');
	await expect.element(row).toHaveAttribute('aria-posinset', '1');
	const poster = grid.getByRole('listitem').first();
	await expect.element(poster).toHaveAttribute('aria-setsize', '10000');
	await expect.element(poster).toHaveAttribute('aria-posinset', '1');

	// The AVIF poster path decodes, not merely loads.
	await expect
		.poll(() => (poster.element().querySelector('img') as HTMLImageElement | null)?.naturalWidth)
		.toBe(64);

	await userEvent.click(list);
	await userEvent.keyboard('{PageDown}');
	await expect
		.poll(() => Number(list.getByRole('listitem').first().element().getAttribute('aria-posinset')))
		.toBeGreaterThan(1);
	await expect
		.poll(() => list.getByRole('listitem').first().element().getAttribute('aria-setsize'))
		.toBe('100000');

	expect(apiCalls.filter((url) => url.includes('/api/'))).toEqual([]);
});

test('a 1000-event burst on the route refetches at most once per key per window', async () => {
	apiCalls.length = 0;
	const refetched: { key: number; at: number }[] = [];
	const onRefetch = (event: Event) => {
		refetched.push((event as CustomEvent<{ key: number; at: number }>).detail);
	};
	window.addEventListener('boxset-spike-refetch', onRefetch);
	try {
		const { container } = await render(SpikePage);
		const lab = container.querySelector('[data-testid="spike-lab"]') as HTMLElement;
		await expect.poll(() => lab.dataset.refetches).toBe('0');
		for (let i = 0; i < 1000; i++) {
			window.dispatchEvent(new CustomEvent('boxset-spike-event', { detail: { index: i } }));
		}
		// Per-key bounds, not an exact total: on a loaded runner the dispatch
		// loop itself can outlast one window and add a leading/trailing pair.
		// The cap is the gap invariant at the recorded fire times; wait for each
		// key's trailing window-edge refetch, never a guessed duration.
		await expect
			.poll(
				() =>
					ACTIVE_KEYS.every((key) => refetched.filter((entry) => entry.key === key).length >= 2),
				{ timeout: 2000 }
			)
			.toBe(true);
		for (const key of ACTIVE_KEYS) {
			const times = refetched
				.filter((entry) => entry.key === key)
				.map((entry) => entry.at)
				.sort((a, b) => a - b);
			for (let i = 1; i < times.length; i++) {
				// The wire records the scheduler's single clock read per refetch,
				// so the gap invariant holds at full precision on the real clock.
				expect(times[i] - times[i - 1]).toBeGreaterThanOrEqual(250);
			}
		}
		// A refetch storm (one per event) would reach 1000; coalescing keeps the
		// total far below the event count at any dispatch-loop duration.
		expect(refetched.length).toBeLessThan(100);
		expect(Number(lab.dataset.refetches)).toBe(refetched.length);
		expect(apiCalls.filter((url) => url.includes('/api/'))).toEqual([]);
	} finally {
		window.removeEventListener('boxset-spike-refetch', onRefetch);
	}
});

test('the AVIF fixture is a valid local image', async () => {
	const url = await avifPosterUrl();
	expect(url.startsWith('blob:')).toBe(true);
	const img = new Image();
	img.src = url;
	await img.decode();
	expect(img.naturalWidth).toBe(64);
	expect(img.naturalHeight).toBe(96);
});
