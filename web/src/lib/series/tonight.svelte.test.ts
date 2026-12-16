import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { CalendarItem, SeriesCalendarPage } from '../api';
import Tonight from './Tonight.svelte';

afterEach(async () => {
	await cleanup();
	vi.restoreAllMocks();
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
		displayTime: '20:00',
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

function tonightPage(items: CalendarItem[], startDate = '2024-03-10'): SeriesCalendarPage {
	return {
		items,
		total: items.length,
		unknownTotal: 0,
		interval: {
			startDate,
			endDateExclusive: '2024-03-11',
			zone: 'America/New_York',
			startUtc: 1710046800,
			endUtcExcl: 1710133200
		},
		evaluatedAt: 1710046800
	};
}

// 2024-03-10T22:00:00Z is 18:00 in America/New_York (EDT after spring-forward).
const NOW = new Date('2024-03-10T22:00:00Z');

test('ready list shows grabbing word and outline; date-only never takes a ruler slot', async () => {
	const grabbing = item({ state: 'grabbing' });
	const dateOnly = item({
		titleId: 2,
		episodeId: 2,
		number: 2,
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
	render(Tonight, {
		props: {
			status: 'ready',
			pages: [tonightPage([grabbing, dateOnly])],
			today: '2024-03-10',
			now: NOW
		}
	});
	await vi.waitFor(() => expect(document.body.textContent).toContain('Wanted Show'));
	const rows = [...document.querySelectorAll('[data-testid="tonight-item"]')];
	expect(rows).toHaveLength(2);
	expect(rows[0].textContent).toContain('Downloading');
	expect(rows[0].getAttribute('data-grabbing')).toBe('true');
	expect(rows[0].className).toContain('outline-live');
	expect(rows[1].textContent).toContain('Date only');
	expect(rows[1].textContent).toContain('Asia/Tokyo');
	expect(rows[1].textContent).not.toContain('20:00');
	const ruler = document.querySelector('[data-testid="tonight-ruler"]');
	expect(ruler?.getAttribute('aria-hidden')).toBe('true');
	// Only the timed row ticks; 20:00 is 83.33% of the day.
	const ticks = ruler?.querySelectorAll('[data-testid="tonight-tick"]') ?? [];
	expect(ticks).toHaveLength(1);
	expect(ticks[0].getAttribute('style')).toContain('left: 83.33%');
	const marker = document.querySelector('[data-testid="tonight-now-marker"]');
	expect(marker?.getAttribute('style')).toContain('left: 75%');
	expect(document.body.textContent).toContain('Today');
});

test('artwork ink is the producer descriptor verbatim for random colours, never recomputed', async () => {
	let seed = 42;
	const rand = () => {
		seed = (seed * 1103515245 + 12345) & 0x7fffffff;
		return seed % 256;
	};
	const items: CalendarItem[] = [];
	const artwork: Record<number, { fill?: number[]; ink?: number[] }> = {};
	for (let i = 0; i < 24; i++) {
		const titleId = 100 + i;
		items.push(item({ titleId, episodeId: i + 1, number: i + 1 }));
		artwork[titleId] = { fill: [rand(), rand(), rand()], ink: [rand(), rand(), rand()] };
	}
	// Invalid descriptor falls back to tokens: no custom properties at all.
	items.push(item({ titleId: 999, episodeId: 99, number: 99 }));
	artwork[999] = { fill: [300, -1], ink: [] };
	render(Tonight, {
		props: { status: 'ready', pages: [tonightPage(items)], today: '2024-03-10', now: NOW, artwork }
	});
	await vi.waitFor(() => expect(document.body.textContent).toContain('Wanted Show'));
	const rows = [...document.querySelectorAll('[data-testid="tonight-item"]')];
	expect(rows).toHaveLength(25);
	for (let i = 0; i < 24; i++) {
		const d = artwork[100 + i];
		const css = (c: number[] | undefined) => `rgb(${c?.join(', ')})`;
		expect(rows[i].getAttribute('style')).toContain(`--tonight-fill: ${css(d.fill)}`);
		expect(rows[i].getAttribute('style')).toContain(`--tonight-ink: ${css(d.ink)}`);
	}
	expect(rows[24].getAttribute('style') ?? '').not.toContain('--tonight-');
});

test('loading, outage retry, denied and empty states are distinct', async () => {
	render(Tonight, { props: { status: 'loading', pages: [], today: '2024-03-10' } });
	await expect.element(page.getByText(/Loading tonight/)).toBeVisible();
	await cleanup();
	const onRetry = vi.fn();
	render(Tonight, { props: { status: 'error', pages: [], today: '2024-03-10', onRetry } });
	await expect.element(page.getByText(/Tonight could not be loaded/)).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Retry' }));
	expect(onRetry).toHaveBeenCalledTimes(1);
	await cleanup();
	render(Tonight, { props: { status: 'denied', pages: [], today: '2024-03-10' } });
	await expect.element(page.getByText(/cannot read tonight/)).toBeVisible();
	await cleanup();
	render(Tonight, {
		props: { status: 'ready', pages: [tonightPage([])], today: '2024-03-10', now: NOW }
	});
	await expect.element(page.getByText(/No series airings today/)).toBeVisible();
});

test('held result for another day cannot paint; other-day rows are out of the list', async () => {
	render(Tonight, {
		props: {
			status: 'ready',
			pages: [tonightPage([item()], '2024-03-09')],
			today: '2024-03-10',
			now: NOW
		}
	});
	await expect.element(page.getByText(/Loading tonight/)).toBeVisible();
	expect(document.body.textContent).not.toContain('data-testid');
	await cleanup();
	const otherDay = item({ titleId: 7, episodeId: 7, displayDay: '2024-03-11' });
	render(Tonight, {
		props: { status: 'ready', pages: [tonightPage([otherDay])], today: '2024-03-10', now: NOW }
	});
	await expect.element(page.getByText(/No series airings today/)).toBeVisible();
	expect(document.querySelectorAll('[data-testid="tonight-item"]')).toHaveLength(0);
});

test('unknown airings stay an unplaced section, never in the list or ruler', async () => {
	const unknown = item({
		titleId: 5,
		episodeId: 5,
		number: 5,
		air: { precision: 'unknown', evidencePresent: false },
		displayDay: '',
		displayTime: '',
		group: 'unknown'
	});
	render(Tonight, {
		props: {
			status: 'ready',
			pages: [tonightPage([item()])],
			unknownItems: [unknown],
			unknownTotal: 1,
			today: '2024-03-10',
			now: NOW
		}
	});
	await vi.waitFor(() => expect(document.body.textContent).toContain('Dates not yet known'));
	expect(document.querySelectorAll('[data-testid="tonight-item"]')).toHaveLength(1);
	expect(document.querySelector('[data-testid="tonight-unknown"]')?.textContent).toContain(
		'Air date unknown'
	);
	expect(document.querySelector('[data-testid="tonight-ruler"]')?.textContent).not.toContain(
		'20:00'
	);
});

test('focusing a list item scrolls it into view', async () => {
	const spy = vi.spyOn(HTMLElement.prototype, 'scrollIntoView').mockImplementation(() => {});
	render(Tonight, {
		props: { status: 'ready', pages: [tonightPage([item()])], today: '2024-03-10', now: NOW }
	});
	await vi.waitFor(() => expect(document.body.textContent).toContain('Wanted Show'));
	document.querySelector<HTMLElement>('[data-testid="tonight-item-line"]')?.focus();
	expect(spy).toHaveBeenCalled();
});
