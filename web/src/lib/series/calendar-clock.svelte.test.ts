// Clock contract: one civil-boundary timer, one generation marker.
// Deterministic injected wall clock and timers; hidden suspension,
// resume, zone change, and skipped/repeated civil days included.
import { expect, test, vi } from 'vitest';
import {
	civilTodayAt,
	createCalendarClock,
	msUntilCivilMidnight,
	type CalendarClockDocument
} from './calendar-clock.svelte';

type Pending = { fn: () => void; ms: number };

function fakeTimers() {
	const pending = new Map<number, Pending>();
	let seq = 0;
	return {
		set: (fn: () => void, ms: number) => {
			const id = ++seq;
			pending.set(id, { fn, ms });
			return id;
		},
		clear: (handle: unknown) => {
			pending.delete(handle as number);
		},
		count: () => pending.size,
		last: () => [...pending.values()].at(-1),
		fire: () => {
			const entry = [...pending.entries()].at(-1);
			if (!entry) throw new Error('no pending timer');
			pending.delete(entry[0]);
			entry[1].fn();
		}
	};
}

function fakeDoc(): CalendarClockDocument & { flip: (state: string) => void } {
	let listener: (() => void) | undefined;
	const doc = {
		visibilityState: 'visible',
		addEventListener: (_type: 'visibilitychange', fn: () => void) => {
			listener = fn;
		},
		removeEventListener: (_type: 'visibilitychange', fn: () => void) => {
			if (listener === fn) listener = undefined;
		},
		flip(state: string) {
			doc.visibilityState = state;
			listener?.();
		}
	};
	return doc;
}

test('civil math: spring gap, fallback repeat, and skipped date-line day end at their own midnight', () => {
	// 01:30 EST on the 23h spring day: 21.5h remain until Mar 11 00:00 EDT.
	expect(msUntilCivilMidnight(Date.parse('2024-03-10T06:30:00Z'), 'America/New_York')).toBe(
		21.5 * 3600_000
	);
	// 00:30 EDT on the 25h fallback day: 24.5h remain until Nov 4 00:00 EST.
	expect(msUntilCivilMidnight(Date.parse('2024-11-03T04:30:00Z'), 'America/New_York')).toBe(
		24.5 * 3600_000
	);
	// Apia skipped 2011-12-30: at Dec 29 10:00 (-10) the next civil
	// midnight is Dec 31 00:00 (+14) at the jump instant, 14h away.
	// No Dec 30 exists.
	expect(msUntilCivilMidnight(Date.parse('2011-12-29T20:00:00Z'), 'Pacific/Apia')).toBe(
		14 * 3600_000
	);
	expect(civilTodayAt(Date.parse('2011-12-30T10:00:00Z'), 'Pacific/Apia')).toBe('2011-12-31');
	expect(civilTodayAt(Date.parse('2024-01-01T02:00:00Z'), 'UTC')).toBe('2024-01-01');
	expect(civilTodayAt(Date.parse('2024-01-01T02:00:00Z'), 'America/New_York')).toBe('2023-12-31');
});

test('one timer only: repeated refresh in the same civil day never bumps or multiplies timers', () => {
	let now = Date.parse('2024-06-01T12:00:00Z');
	const timers = fakeTimers();
	const onTick = vi.fn();
	const clock = createCalendarClock({
		zone: () => 'UTC',
		now: () => new Date(now),
		timers,
		doc: fakeDoc(),
		onTick
	});
	clock.start();
	clock.start();
	expect(timers.count()).toBe(1);
	expect(timers.last()?.ms).toBe(12 * 3600_000);
	for (let i = 0; i < 5; i++) {
		now += 60_000;
		clock.refresh();
	}
	expect(clock.generation).toBe(0);
	expect(clock.today).toBe('2024-06-01');
	expect(onTick).not.toHaveBeenCalled();
	expect(timers.count()).toBe(1);
	clock.dispose();
	expect(timers.count()).toBe(0);
});

test('midnight fire bumps one generation, fences the old one, and reschedules exactly one timer', () => {
	let now = Date.parse('2024-06-01T23:59:00Z');
	const timers = fakeTimers();
	const onTick = vi.fn();
	const clock = createCalendarClock({
		zone: () => 'UTC',
		now: () => new Date(now),
		timers,
		doc: fakeDoc(),
		onTick
	});
	clock.start();
	const before = clock.generation;
	now = Date.parse('2024-06-02T00:00:01Z');
	timers.fire();
	expect(clock.today).toBe('2024-06-02');
	expect(clock.generation).toBe(before + 1);
	expect(clock.isCurrent(before)).toBe(false);
	expect(clock.isCurrent(clock.generation)).toBe(true);
	expect(onTick).toHaveBeenCalledTimes(1);
	expect(timers.count()).toBe(1);
	clock.dispose();
});

test('hidden suspension clears the timer; resume after days bumps once to the latest day', () => {
	let now = Date.parse('2024-06-01T12:00:00Z');
	const timers = fakeTimers();
	const doc = fakeDoc();
	const clock = createCalendarClock({
		zone: () => 'UTC',
		now: () => new Date(now),
		timers,
		doc
	});
	clock.start();
	expect(timers.count()).toBe(1);
	doc.flip('hidden');
	expect(timers.count()).toBe(0);
	now = Date.parse('2024-06-04T12:00:00Z');
	doc.flip('visible');
	expect(clock.today).toBe('2024-06-04');
	expect(clock.generation).toBe(1);
	expect(timers.count()).toBe(1);
	clock.dispose();
	expect(timers.count()).toBe(0);
});

test('zone change at the same instant bumps once; flapping back and forth within one day adds no extra generations beyond the change', () => {
	const now = Date.parse('2024-01-01T02:00:00Z');
	let zone = 'UTC';
	const timers = fakeTimers();
	const clock = createCalendarClock({
		zone: () => zone,
		now: () => new Date(now),
		timers,
		doc: fakeDoc()
	});
	clock.start();
	expect(clock.today).toBe('2024-01-01');
	zone = 'America/New_York';
	clock.refresh();
	expect(clock.today).toBe('2023-12-31');
	expect(clock.generation).toBe(1);
	clock.refresh();
	clock.refresh();
	expect(clock.generation).toBe(1);
	expect(timers.count()).toBe(1);
	clock.dispose();
});

test('resume across the skipped Apia day lands on Dec 31, never the invented Dec 30', () => {
	let now = Date.parse('2011-12-29T20:00:00Z'); // Dec 29 10:00 at -10... local Dec 29
	const timers = fakeTimers();
	const doc = fakeDoc();
	const clock = createCalendarClock({
		zone: () => 'Pacific/Apia',
		now: () => new Date(now),
		timers,
		doc
	});
	clock.start();
	expect(clock.today).toBe('2011-12-29');
	doc.flip('hidden');
	now = Date.parse('2011-12-30T12:00:00Z'); // Dec 31 02:00 at +14
	doc.flip('visible');
	expect(clock.today).toBe('2011-12-31');
	expect(clock.generation).toBe(1);
	clock.dispose();
});
