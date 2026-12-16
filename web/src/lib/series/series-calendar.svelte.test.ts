import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { CalendarItem, SeriesCalendarPage } from '../api';
import SeriesCalendar from './SeriesCalendar.svelte';

afterEach(async () => {
	await cleanup();
});

function item(overrides: Partial<CalendarItem> = {}): CalendarItem {
	return {
		titleId: 1,
		titleName: 'Wanted Show',
		slotId: 10,
		episodeId: 1,
		rowRevision: 1,
		season: 1,
		number: 1,
		air: { precision: 'instant', sourceUtc: 1710055800, evidencePresent: false },
		displayDay: '2024-03-10',
		displayTime: '01:30',
		displayZone: 'America/New_York',
		group: 'timed',
		desired: true,
		available: false,
		remaining: true,
		state: 'missing',
		headerDenied: false,
		...overrides
	};
}

function calPage(
	items: CalendarItem[],
	overrides: Partial<SeriesCalendarPage> = {}
): SeriesCalendarPage {
	return {
		items,
		total: items.length,
		unknownTotal: 0,
		interval: {
			startDate: '2024-03-10',
			endDateExclusive: '2024-03-17',
			zone: 'America/New_York',
			startUtc: 1710046800,
			endUtcExcl: 1710657600
		},
		evaluatedAt: 1710046800,
		...overrides
	};
}

test('agenda shows timed instant in viewer zone and date-only with source zone, never a fake time', async () => {
	const timed = item();
	const dateOnly = item({
		episodeId: 3,
		number: 3,
		air: {
			precision: 'date',
			sourceDate: '2024-03-10',
			sourceZone: 'Asia/Tokyo',
			evidencePresent: false
		},
		displayTime: '',
		displayZone: 'Asia/Tokyo',
		group: 'date_only'
	});
	render(SeriesCalendar, {
		props: {
			status: 'ready',
			pages: [calPage([timed, dateOnly])],
			today: '2024-03-10',
			view: 'agenda'
		}
	});
	await vi.waitFor(() => expect(document.body.textContent).toContain('01:30'));
	expect(document.body.textContent).toContain('Date only');
	expect(document.body.textContent).toContain('Asia/Tokyo');
	expect(document.body.textContent).toContain('Today');
	// Date-only row must not gain the timed row's viewer time/day shift.
	const rows = [...document.querySelectorAll('[data-testid="series-calendar-item"]')];
	expect(rows[1].textContent).not.toContain('01:30');
});

test('week groups by display day and unknown stays a separate unplaced section', async () => {
	const timed = item();
	const unknown = item({
		episodeId: 4,
		number: 4,
		air: { precision: 'unknown', evidencePresent: false },
		displayDay: '',
		displayTime: '',
		group: 'unknown'
	});
	render(SeriesCalendar, {
		props: {
			status: 'ready',
			pages: [calPage([timed], { unknownTotal: 1 })],
			unknownItems: [unknown],
			today: '2024-03-10',
			view: 'week'
		}
	});
	await vi.waitFor(() => expect(document.body.textContent).toContain('Dates not yet known'));
	expect(document.body.textContent).toContain('1 episodes have no known air date');
	expect(document.querySelector('[data-testid="series-calendar-unknown"]')?.textContent).toContain(
		'Air date unknown'
	);
	expect(
		document.querySelector('[data-testid="series-calendar-unknown"]')?.textContent
	).not.toContain('2024-03-10');
});

test('loading, error retry, denied and empty states are distinct', async () => {
	render(SeriesCalendar, { props: { status: 'loading', pages: [] } });
	await expect.element(page.getByText(/Loading the series calendar/)).toBeVisible();
	await cleanup();
	const onRetry = vi.fn();
	render(SeriesCalendar, { props: { status: 'error', pages: [], onRetry } });
	await expect.element(page.getByText(/could not be loaded/)).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Retry' }));
	expect(onRetry).toHaveBeenCalledTimes(1);
	await cleanup();
	render(SeriesCalendar, { props: { status: 'denied', pages: [] } });
	await expect.element(page.getByText(/cannot read the series calendar/)).toBeVisible();
	await cleanup();
	render(SeriesCalendar, { props: { status: 'ready', pages: [calPage([])] } });
	await expect.element(page.getByText(/No series airings in this window/)).toBeVisible();
});

test('load more fires only when a next cursor exists', async () => {
	const onLoadMore = vi.fn();
	render(SeriesCalendar, {
		props: {
			status: 'ready',
			pages: [calPage([item()], { nextCursor: 'abc' })],
			today: '2024-03-10',
			onLoadMore
		}
	});
	await userEvent.click(page.getByRole('button', { name: 'Show more' }));
	expect(onLoadMore).toHaveBeenCalledOnce();
});
