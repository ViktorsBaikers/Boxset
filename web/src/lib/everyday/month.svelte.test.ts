// Month consumer contract: the same authorized roster as the agenda,
// presented per civil month through Calendar's shared display options.
// Every option is toggled here through the actual Calendar/Month mount.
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
function monthStart(anchor: string): string {
	return `${anchor.slice(0, 7)}-01`;
}
function monthEnd(anchor: string): string {
	const d = new SvelteDate(`${anchor.slice(0, 7)}-01T12:00:00Z`);
	d.setUTCMonth(d.getUTCMonth() + 1, 0);
	return iso(d);
}
function shiftMonth(anchor: string, delta: number): string {
	const d = new SvelteDate(`${monthStart(anchor)}T12:00:00Z`);
	d.setUTCMonth(d.getUTCMonth() + delta, 1);
	return iso(d);
}
const today = iso(new SvelteDate());
const thisMonth = monthStart(today);

function ev(p: Partial<CalendarEvent>): CalendarEvent {
	return {
		kind: 'series',
		titleId: 900,
		titleName: 'Calendar Show',
		precision: 'date',
		...p
	} as CalendarEvent;
}
function monthEvents(anchor: string): CalendarEvent[] {
	const ym = anchor.slice(0, 7);
	return [
		ev({
			episodeId: 901,
			season: 1,
			number: 1,
			precision: 'instant',
			civilDate: `${ym}-02`,
			sourceDate: `${ym}-02`,
			finaleFact: 'known_true',
			utcSeconds: 111
		}),
		ev({
			episodeId: 902,
			season: 1,
			number: 2,
			precision: 'date',
			civilDate: `${ym}-02`,
			sourceDate: `${ym}-02`,
			special: true
		}),
		ev({
			titleId: 603,
			titleName: 'The Matrix',
			kind: 'movie',
			releaseType: 'digital',
			precision: 'date',
			civilDate: `${ym}-03`,
			sourceDate: `${ym}-03`
		}),
		ev({
			titleId: 910,
			titleName: 'Other Show',
			episodeId: 910,
			season: 2,
			number: 5,
			precision: 'date',
			civilDate: `${ym}-03`,
			sourceDate: `${ym}-03`
		}),
		ev({
			titleId: 920,
			titleName: 'Overflow A',
			episodeId: 920,
			season: 1,
			number: 1,
			precision: 'date',
			civilDate: `${ym}-04`,
			sourceDate: `${ym}-04`
		}),
		ev({
			titleId: 921,
			titleName: 'Overflow B',
			episodeId: 921,
			season: 1,
			number: 2,
			precision: 'date',
			civilDate: `${ym}-04`,
			sourceDate: `${ym}-04`
		}),
		ev({
			titleId: 922,
			titleName: 'Overflow C',
			episodeId: 922,
			season: 1,
			number: 3,
			precision: 'date',
			civilDate: `${ym}-04`,
			sourceDate: `${ym}-04`
		}),
		ev({ episodeId: 903, season: 1, number: 3, precision: 'unknown' }),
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
	const all = monthEvents(from);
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
async function openMonth() {
	await expect.element(page.getByRole('button', { name: m.calendar_layout_month() })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.calendar_layout_month() }));
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
}
async function toggle(label: string) {
	await userEvent.click(page.getByLabelText(label));
}

test('layout_month renders the authorized roster with badges, counts, overflow and separated unknowns', async () => {
	setup();
	await openMonth();
	// The month query is exactly one civil month (<= 93 days), UTC here.
	const calls = api.listCalendar.mock.calls.map((c) => c[0]);
	expect(calls.some((q) => q.from === thisMonth && q.to === monthEnd(today))).toBe(true);
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
	await expect.element(page.getByText(m.calendar_finale(), { exact: true })).toBeVisible();
	await expect.element(page.getByText(m.calendar_special(), { exact: true })).toBeVisible();
	await expect.element(page.getByText('Other Show S2E5', { exact: false })).toBeVisible();
	// Day overflow: third event appears only after expanding the day.
	expect(page.getByText('Overflow C', { exact: false }).query()).toBeNull();
	await userEvent.click(
		page.getByRole('button', {
			name: new RegExp(
				m
					.calendar_month_more_on({ count: 1, date: `${thisMonth.slice(0, 7)}-04` })
					.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
			)
		})
	);
	await expect.element(page.getByText('Overflow C', { exact: false })).toBeVisible();
	// Unknowns stay in their own section, never placed on a day cell.
	await expect.element(page.getByText(m.calendar_unknown(), { exact: false })).toBeVisible();
	await expect.element(page.getByText('Calendar Show S1E3', { exact: false })).toBeVisible();
});

test('stale prior-month response never paints and focus survives navigation', async () => {
	setup();
	await openMonth();
	const nextMonth = shiftMonth(today, 1);
	const gate = Promise.withResolvers<unknown>();
	api.listCalendar.mockImplementation(async (q: { from: string; to: string }) => {
		if (q.from === monthStart(nextMonth)) await gate.promise;
		return pageFor(q.from, q.to);
	});
	const nextBtn = page.getByRole('button', { name: m.calendar_month_next() });
	await nextBtn.element()?.focus();
	await userEvent.click(nextBtn);
	// The next-month response is held; navigating back paints this month.
	await userEvent.click(page.getByRole('button', { name: m.calendar_month_prev() }));
	await expect.element(page.getByText(thisMonth.slice(0, 7), { exact: true })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: m.calendar_month_next() }));
	await expect.element(page.getByText(nextMonth.slice(0, 7), { exact: true })).toBeVisible();
	const focused = page.getByRole('button', { name: m.calendar_month_next() });
	// The held response resolves into its own month only; the nav button
	// that triggered the final navigation keeps focus.
	gate.resolve(undefined);
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	expect(document.activeElement).toBe(focused.element());
});

test('collapseMultipleEpisodes groups only same title and season, keeping both members', async () => {
	setup();
	await openMonth();
	await toggle(m.calendar_option_collapse());
	await expect.element(page.getByRole('button', { name: 'Calendar Show S1' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Calendar Show S1' }));
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	// Different title/season controls never merge.
	await expect.element(page.getByText('Other Show S2E5', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_collapse());
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
});

test('showCoverArt toggles artwork fallback per title without changing roster', async () => {
	setup();
	await openMonth();
	// The Matrix thumb fallback initials show while cover art is on.
	await expect.element(page.getByText('TM')).toBeVisible();
	await toggle(m.calendar_option_cover());
	expect(page.getByText('TM').query()).toBeNull();
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_cover());
	await expect.element(page.getByText('TM')).toBeVisible();
});

test('showEpisodeInformation hides and restores episode info for both members', async () => {
	setup();
	await openMonth();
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
	await openMonth();
	await toggle(m.calendar_option_movie_info());
	expect(page.getByText('The Matrix (digital)', { exact: false }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_movie_info());
	await expect.element(page.getByText('The Matrix (digital)', { exact: false })).toBeVisible();
});

test('showFinaleIcons gates only known-finale presentation', async () => {
	setup();
	await openMonth();
	await expect.element(page.getByText(m.calendar_finale(), { exact: true })).toBeVisible();
	await toggle(m.calendar_option_finale());
	expect(page.getByText(m.calendar_finale(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_finale());
	await expect.element(page.getByText(m.calendar_finale(), { exact: true })).toBeVisible();
});

test('showSpecialIcons gates only verified-special presentation', async () => {
	setup();
	await openMonth();
	await expect.element(page.getByText(m.calendar_special(), { exact: true })).toBeVisible();
	await toggle(m.calendar_option_special());
	expect(page.getByText(m.calendar_special(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_special());
	await expect.element(page.getByText(m.calendar_special(), { exact: true })).toBeVisible();
});

test('showCutoffIcons never invents cutoff marks without qualified evidence', async () => {
	setup();
	await openMonth();
	expect(page.getByText(m.calendar_cutoff_unmet(), { exact: true }).query()).toBeNull();
	await toggle(m.calendar_option_cutoff());
	expect(page.getByText(m.calendar_cutoff_unmet(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E1', { exact: false })).toBeVisible();
	await toggle(m.calendar_option_cutoff());
	expect(page.getByText(m.calendar_cutoff_unmet(), { exact: true }).query()).toBeNull();
	await expect.element(page.getByText('Calendar Show S1E2', { exact: false })).toBeVisible();
});

test('fullColorEvents changes event presentation without changing text or roster', async () => {
	setup();
	await openMonth();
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

test('denied account sees no month grid', async () => {
	setup(false);
	await expect.element(page.getByText(m.calendar_error(), { exact: false })).toBeVisible();
	expect(page.getByRole('button', { name: m.calendar_layout_month() }).query()).toBeNull();
});
