// Week consumer contract: the same authorized roster as Month/Agenda,
// presented per selected-zone civil week through Calendar's shared
// display options. Fallback-hour pair (equal wall time, distinct
// instants) and spring-gap pair (no 02:30 wall time exists) must both
// survive, in server instant order, with no invented event between.
import { QueryClient } from '@tanstack/svelte-query';
import { SvelteDate } from 'svelte/reactivity';
import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Calendar from './calendar.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import type { CalendarEvent } from '../api';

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

function iso(d: SvelteDate): string {
	return d.toISOString().slice(0, 10);
}
function addDays(date: string, days: number): string {
	const d = new SvelteDate(`${date}T12:00:00Z`);
	d.setUTCDate(d.getUTCDate() + days);
	return iso(d);
}
function weekStart(anchor: string): string {
	const d = new SvelteDate(`${anchor}T12:00:00Z`);
	d.setUTCDate(d.getUTCDate() - d.getUTCDay());
	return iso(d);
}
const today = iso(new SvelteDate());
const thisWeek = weekStart(today);

function ev(p: Partial<CalendarEvent>): CalendarEvent {
	return {
		kind: 'series',
		titleId: 900,
		titleName: 'Calendar Show',
		precision: 'date',
		...p
	} as CalendarEvent;
}
function weekEvents(from: string): CalendarEvent[] {
	const repeatDay = addDays(from, 1);
	const gapDay = addDays(from, 2);
	const repeatFirst = Date.parse(`${repeatDay}T05:30:00Z`) / 1000;
	const gapFirst = Date.parse(`${gapDay}T06:30:00Z`) / 1000;
	return [
		// Fallback repeat: 01:30 EDT then 01:30 EST. Equal wall time,
		// instants one hour apart; neither may merge or vanish.
		ev({
			episodeId: 911,
			season: 1,
			number: 1,
			precision: 'instant',
			civilDate: repeatDay,
			sourceDate: repeatDay,
			finaleFact: 'known_true',
			utcSeconds: repeatFirst
		}),
		ev({
			episodeId: 912,
			season: 1,
			number: 2,
			precision: 'instant',
			civilDate: repeatDay,
			sourceDate: repeatDay,
			special: true,
			utcSeconds: repeatFirst + 3600
		}),
		// Spring gap: 01:30 EST then 03:30 EDT. No 02:30 event exists
		// and none may be invented between the pair.
		ev({
			episodeId: 913,
			season: 1,
			number: 3,
			precision: 'instant',
			civilDate: gapDay,
			sourceDate: gapDay,
			utcSeconds: gapFirst
		}),
		ev({
			episodeId: 914,
			season: 1,
			number: 4,
			precision: 'instant',
			civilDate: gapDay,
			sourceDate: gapDay,
			utcSeconds: gapFirst + 3600
		}),
		// Date-only stays untimed: no synthetic midnight instant.
		ev({
			episodeId: 915,
			season: 1,
			number: 5,
			precision: 'date',
			civilDate: addDays(from, 3),
			sourceDate: addDays(from, 3)
		}),
		ev({
			titleId: 603,
			titleName: 'The Matrix',
			kind: 'movie',
			releaseType: 'digital',
			precision: 'date',
			civilDate: addDays(from, 4),
			sourceDate: addDays(from, 4)
		}),
		ev({
			titleId: 910,
			titleName: 'Other Show',
			episodeId: 910,
			season: 2,
			number: 5,
			precision: 'date',
			civilDate: addDays(from, 4),
			sourceDate: addDays(from, 4)
		}),
		ev({ episodeId: 903, season: 1, number: 6, precision: 'unknown' }),
		ev({
			titleId: 603,
			titleName: 'The Matrix',
			kind: 'movie',
			releaseType: 'physical',
			precision: 'unknown'
		})
	];
}
function pageFor(from: string, to: string) {
	const all = weekEvents(from);
	const dated = all.filter(
		(e) => e.precision !== 'unknown' && (e.civilDate ?? '') >= from && (e.civilDate ?? '') <= to
	);
	const unknown = all.filter((e) => e.precision === 'unknown');
	const dayCounts: Record<string, number> = {};
	for (const e of dated) dayCounts[e.civilDate ?? ''] = (dayCounts[e.civilDate ?? ''] ?? 0) + 1;
	return {
		from,
		to,
		zone: 'UTC',
		total: dated.length,
		unknownTotal: unknown.length,
		dayCounts,
		events: [...dated, ...unknown]
	};
}

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

function setup(granted = true) {
	api.session.mockResolvedValue(granted ? { rights: ['library:read'] } : { rights: [] });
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
	api.listCalendar.mockImplementation(async (q: { from: string; to: string }) =>
		pageFor(q.from, q.to)
	);
	render(Calendar, {
		props: {
			queryClient: new QueryClient({
				defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
			})
		}
	});
}
async function openWeek() {
	await expect.element(page.getByRole('button', { name: m.calendar_layout_week() })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.calendar_layout_week() }));
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
}
async function toggle(label: string) {
	await userEvent.click(page.getByLabelText(label));
}

test('layout_week renders the authorized roster in instant order across gap and repeat days', async () => {
	setup();
	await openWeek();
	// The week query is exactly seven civil days from the Sunday start.
	const calls = api.listCalendar.mock.calls.map((c) => c[0]);
	expect(calls.some((q) => q.from === thisWeek && q.to === addDays(thisWeek, 6))).toBe(true);
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	await expect.element(page.getByText(m.calendar_finale(), { exact: true })).toBeVisible();
	await expect.element(page.getByText(m.calendar_special(), { exact: true })).toBeVisible();
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
	await expect.element(page.getByText('Other Show S2E5', { exact: false })).toBeVisible();
	// Repeat pair: both members present, first instant before second.
	const first = page.getByText('Calendar Show S1E1', { exact: false }).element();
	const second = page.getByText('Calendar Show S1E2', { exact: false }).element();
	expect(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	// Gap pair: exactly the two real instants, in order, nothing between.
	const gapSection = page.getByRole('region', { name: addDays(thisWeek, 2) }).element();
	expect(gapSection.textContent).toContain('Calendar Show S1E3');
	expect(gapSection.textContent).toContain('Calendar Show S1E4');
	expect(gapSection.textContent).not.toContain('S1E5');
	const gapFirst = [...gapSection.querySelectorAll('li')].find((li) =>
		li.textContent?.includes('Calendar Show S1E3')
	);
	const gapSecond = [...gapSection.querySelectorAll('li')].find((li) =>
		li.textContent?.includes('Calendar Show S1E4')
	);
	expect(gapFirst).toBeDefined();
	expect(gapSecond).toBeDefined();
	expect(
		gapFirst!.compareDocumentPosition(gapSecond!) & Node.DOCUMENT_POSITION_FOLLOWING
	).toBeTruthy();
	// Date-only stays untimed on its own day.
	const dateSection = page.getByRole('region', { name: addDays(thisWeek, 3) }).element();
	expect(dateSection.textContent).toContain('Calendar Show S1E5');
	expect(dateSection.textContent).toContain('date');
	// Unknowns stay in their own section, never placed on a day.
	await expect.element(page.getByText(m.calendar_unknown(), { exact: false })).toBeVisible();
	await expect.element(page.getByText('Calendar Show S1E6', { exact: false })).toBeVisible();
});

test('stale prior-week response never paints and focus survives navigation', async () => {
	setup();
	await openWeek();
	const nextWeek = addDays(thisWeek, 7);
	const gate = Promise.withResolvers<unknown>();
	api.listCalendar.mockImplementation(async (q: { from: string; to: string }) => {
		if (q.from === nextWeek) await gate.promise;
		return pageFor(q.from, q.to);
	});
	const nextBtn = page.getByRole('button', { name: m.calendar_week_next() });
	await nextBtn.element()?.focus();
	await userEvent.click(nextBtn);
	await userEvent.click(page.getByRole('button', { name: m.calendar_week_prev() }));
	await expect
		.element(page.getByText(`${thisWeek} – ${addDays(thisWeek, 6)}`, { exact: true }))
		.toBeVisible();
	await userEvent.click(nextBtn);
	await expect
		.element(page.getByText(`${nextWeek} – ${addDays(nextWeek, 6)}`, { exact: true }))
		.toBeVisible();
	const focused = page.getByRole('button', { name: m.calendar_week_next() });
	gate.resolve(undefined);
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	expect(document.activeElement).toBe(focused.element());
});

test('collapseMultipleEpisodes groups only same title and season, keeping both repeat members', async () => {
	setup();
	await openWeek();
	await toggle(m.calendar_option_collapse());
	await expect
		.element(page.getByRole('button', { name: 'Calendar Show S1' }).first())
		.toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Calendar Show S1' }).first());
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	// Different title/season controls never merge.
	await expect.element(page.getByText('Other Show S2E5', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_collapse());
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
});

test('showCoverArt toggles artwork fallback per title without changing roster', async () => {
	setup();
	await openWeek();
	await expect.element(page.getByText('TM')).toBeVisible();
	await toggle(m.calendar_option_cover());
	expect(page.getByText('TM').query()).toBeNull();
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_cover());
	await expect.element(page.getByText('TM')).toBeVisible();
});

test('showEpisodeInformation hides and restores episode info for both members', async () => {
	setup();
	await openWeek();
	await toggle(m.calendar_option_episode_info());
	expect(page.getByText('Calendar Show S1E1', { exact: false }).query()).toBeNull();
	expect(page.getByText('Calendar Show S1E2', { exact: false }).query()).toBeNull();
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_episode_info());
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
});

test('showMovieInformation hides and restores movie info only', async () => {
	setup();
	await openWeek();
	await toggle(m.calendar_option_movie_info());
	expect(page.getByText('The Matrix (digital)', { exact: false }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_movie_info());
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
});

test('showFinaleIcons gates only known-finale presentation', async () => {
	setup();
	await openWeek();
	await expect.element(page.getByText(m.calendar_finale(), { exact: true })).toBeVisible();
	await toggle(m.calendar_option_finale());
	expect(page.getByText(m.calendar_finale(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_finale());
	await expect.element(page.getByText(m.calendar_finale(), { exact: true })).toBeVisible();
});

test('showSpecialIcons gates only verified-special presentation', async () => {
	setup();
	await openWeek();
	await expect.element(page.getByText(m.calendar_special(), { exact: true })).toBeVisible();
	await toggle(m.calendar_option_special());
	expect(page.getByText(m.calendar_special(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_special());
	await expect.element(page.getByText(m.calendar_special(), { exact: true })).toBeVisible();
});

test('showCutoffIcons never invents cutoff marks without qualified evidence', async () => {
	setup();
	await openWeek();
	expect(page.getByText(m.calendar_cutoff_unmet(), { exact: true }).query()).toBeNull();
	await toggle(m.calendar_option_cutoff());
	expect(page.getByText(m.calendar_cutoff_unmet(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_cutoff());
	expect(page.getByText(m.calendar_cutoff_unmet(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
});

test('fullColorEvents changes event presentation without changing text or roster', async () => {
	setup();
	await openWeek();
	const item = page.getByText('Calendar Show S1E1', { exact: false });
	await expect.element(item).toBeVisible();
	await toggle(m.calendar_option_full_color());
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	const cls = item.element()?.closest('li')?.className ?? '';
	expect(cls).toContain('bg-rail');
	await toggle(m.calendar_option_full_color());
	const cls2 = item.element()?.closest('li')?.className ?? '';
	expect(cls2).not.toContain('bg-rail');
});

test('denied account sees no week list', async () => {
	setup(false);
	await expect.element(page.getByText(m.calendar_error(), { exact: false })).toBeVisible();
	expect(page.getByRole('button', { name: m.calendar_layout_week() }).query()).toBeNull();
});
