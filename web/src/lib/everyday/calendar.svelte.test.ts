// Clock-only refresh contract: midnight rollover moves the civil
// range of the already-delivered layouts without resetting any
// explicit display option, losing the second event, or writing.
// Deterministic injected wall clock and timer census throughout.
import { QueryClient } from '@tanstack/svelte-query';
import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Calendar from './calendar.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import type { CalendarEvent } from '../api';
import type { CalendarClockTimers } from '../series/calendar-clock.svelte';

const api = vi.hoisted(() => ({
	session: vi.fn(),
	getCalendarZone: vi.fn(),
	listCalendar: vi.fn(),
	patchCalendarZone: vi.fn(),
	artwork: vi.fn()
}));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});

function ev(p: Partial<CalendarEvent>): CalendarEvent {
	return {
		kind: 'series',
		titleId: 900,
		titleName: 'Calendar Show',
		precision: 'date',
		...p
	} as CalendarEvent;
}

function pageFor(q: { from: string; to: string; zone: string }) {
	const day = q.from;
	const events = [
		ev({
			episodeId: 901,
			season: 1,
			number: 1,
			precision: 'instant',
			civilDate: day,
			sourceDate: day,
			utcSeconds: 111
		}),
		ev({
			episodeId: 902,
			season: 1,
			number: 2,
			precision: 'date',
			civilDate: day,
			sourceDate: day
		}),
		ev({
			titleId: 603,
			titleName: 'The Matrix',
			kind: 'movie',
			releaseType: 'digital',
			precision: 'date',
			civilDate: day,
			sourceDate: day
		}),
		ev({ episodeId: 903, season: 1, number: 3, precision: 'unknown' })
	];
	return {
		from: q.from,
		to: q.to,
		zone: q.zone,
		total: 3,
		unknownTotal: 1,
		dayCounts: { [day]: 3 },
		events
	};
}

type Pending = { fn: () => void; ms: number };

function fakeTimers() {
	const pending = new Map<number, Pending>();
	let seq = 0;
	const timers: CalendarClockTimers = {
		set: (fn, ms) => {
			const id = ++seq;
			pending.set(id, { fn, ms: ms as number });
			return id;
		},
		clear: (handle) => {
			pending.delete(handle as number);
		}
	};
	return {
		timers,
		count: () => pending.size,
		fire: () => {
			const entry = [...pending.entries()].at(-1);
			if (!entry) throw new Error('no pending timer');
			pending.delete(entry[0]);
			entry[1].fn();
		}
	};
}

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const optionLabels = () => [
	m.calendar_option_collapse(),
	m.calendar_option_cover(),
	m.calendar_option_episode_info(),
	m.calendar_option_movie_info(),
	m.calendar_option_finale(),
	m.calendar_option_special(),
	m.calendar_option_cutoff(),
	m.calendar_option_full_color()
];

async function checkedStates(): Promise<boolean[]> {
	const states: boolean[] = [];
	for (const label of optionLabels()) {
		const box = page.getByLabelText(label).element() as HTMLInputElement;
		states.push(box.checked);
	}
	return states;
}

async function flipAllOptions() {
	for (const label of optionLabels()) {
		await userEvent.click(page.getByLabelText(label));
	}
}

test('clock_preserves_display_options across midnight for every delivered layout and both option values', async () => {
	let now = Date.parse('2024-06-30T23:00:00Z');
	const clock = fakeTimers();
	api.session.mockResolvedValue({ rights: ['library:read'] });
	api.getCalendarZone.mockResolvedValue({
		state: 'configured',
		revision: '1',
		calendarZone: 'UTC'
	});
	api.patchCalendarZone.mockResolvedValue({
		state: 'configured',
		revision: '2',
		calendarZone: 'UTC'
	});
	api.artwork.mockRejectedValue(new Error('no artwork'));
	api.listCalendar.mockImplementation(async (q: { from: string; to: string; zone: string }) =>
		pageFor(q)
	);
	render(Calendar, {
		props: {
			queryClient: new QueryClient({
				defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
			}),
			clockNow: () => new Date(now),
			clockTimers: clock.timers
		}
	});
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	expect(clock.count()).toBe(1);

	const layouts = [m.calendar_layout_agenda(), m.calendar_layout_month(), m.calendar_layout_week()];
	for (const layoutName of layouts) {
		await userEvent.click(page.getByRole('button', { name: layoutName }));
		await expect.element(page.getByText('Calendar Show', { exact: false }).first()).toBeVisible();

		// First explicit value set: flip every option from its default.
		await flipAllOptions();
		const flipped = await checkedStates();
		now = Date.parse('2024-07-01T00:30:00Z');
		clock.fire();
		// Episode/movie info are flipped off in this value set, so the
		// title is the surviving roster spearhead; checked states below
		// are the position-independent proof nothing reset.
		await expect.element(page.getByText('Calendar Show', { exact: false }).first()).toBeVisible();
		expect(await checkedStates()).toEqual(flipped);
		expect(clock.count()).toBe(1);

		// Second explicit value set: flip back, roll over again.
		await flipAllOptions();
		const restored = await checkedStates();
		now = Date.parse('2024-07-02T00:30:00Z');
		clock.fire();
		await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
		await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
		expect(await checkedStates()).toEqual(restored);
		expect(clock.count()).toBe(1);
		now = Date.parse('2024-07-02T23:00:00Z');
		clock.fire();
	}
	// Rollover is clock-only: no domain write, exactly the zone read.
	expect(api.patchCalendarZone).not.toHaveBeenCalled();
});

test('held pre-rollover response cannot paint after the tick', async () => {
	let now = Date.parse('2024-06-30T23:00:00Z');
	const clock = fakeTimers();
	const gate = Promise.withResolvers<void>();
	let held = false;
	api.session.mockResolvedValue({ rights: ['library:read'] });
	api.getCalendarZone.mockResolvedValue({
		state: 'configured',
		revision: '1',
		calendarZone: 'UTC'
	});
	api.patchCalendarZone.mockResolvedValue({
		state: 'configured',
		revision: '2',
		calendarZone: 'UTC'
	});
	api.artwork.mockRejectedValue(new Error('no artwork'));
	api.listCalendar.mockImplementation(async (q: { from: string; to: string; zone: string }) => {
		if (held && q.from === '2024-07-01') await gate.promise;
		return pageFor(q);
	});
	render(Calendar, {
		props: {
			queryClient: new QueryClient({
				defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
			}),
			clockNow: () => new Date(now),
			clockTimers: clock.timers
		}
	});
	await expect.element(page.getByText('2024-06-30', { exact: true })).toBeVisible();
	held = true;
	now = Date.parse('2024-07-01T00:30:00Z');
	clock.fire();
	// The Jul 1 response is held; roll over again to Jul 2.
	now = Date.parse('2024-07-02T00:30:00Z');
	clock.fire();
	await expect.element(page.getByText('2024-07-02', { exact: true })).toBeVisible();
	gate.resolve();
	// Releasing the stale Jul 1 response must not repaint it.
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	expect(page.getByText('2024-07-01', { exact: true }).query()).toBeNull();
	expect(api.patchCalendarZone).not.toHaveBeenCalled();
	expect(clock.count()).toBe(1);
});
