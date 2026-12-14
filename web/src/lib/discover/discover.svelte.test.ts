import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Discover from './discover.svelte';
import type { DiscoverPage } from '../api';

afterEach(async () => {
	await cleanup();
});

function page(overrides: Partial<DiscoverPage> = {}): DiscoverPage {
	return {
		mode: 'trending',
		total: 2,
		items: [
			{
				key: 'trend-top',
				slotId: 1,
				title: 'Trending Top',
				kind: 'movie',
				trendScore: 90,
				popularity: 10,
				owned: false,
				requested: true
			},
			{
				key: 'quiet',
				slotId: 0,
				title: 'Quiet',
				kind: 'movie',
				trendScore: 1,
				popularity: 1,
				owned: false,
				requested: false
			}
		],
		...overrides
	};
}

test('ready page shows rows, this member badges as words and the count', async () => {
	await render(Discover, { props: { state: 'ready', page: page() } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Trending Top');
	expect(text).toContain('You requested this');
	expect(text).toContain('Titles shown for you: 2');
	// A sibling's request badge must not be paintable from this page's
	// data shape: only rows the server marked requested for this
	// member carry the word, and Quiet carries none.
	const quietRow = [...document.querySelectorAll('li')].find((li) =>
		li.textContent?.includes('Quiet')
	);
	expect(quietRow?.textContent).not.toContain('You requested this');
	expect(quietRow?.textContent).not.toContain('You have this');
});

test('empty mode is distinct from loading and error', async () => {
	await render(Discover, {
		props: { state: 'ready', page: page({ items: [], total: 0 }) }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Nothing here yet in this view.');
});

test('loading, denied and error are distinct, error retries', async () => {
	await render(Discover, { props: { state: 'loading' } });
	expect(document.body.textContent).toContain('Loading Discover…');
	await cleanup();

	await render(Discover, { props: { state: 'denied' } });
	expect(document.body.textContent).toContain(
		'Discover needs an account that can read the library.'
	);
	await cleanup();

	const onRetry = vi.fn();
	await render(Discover, { props: { state: 'error', onRetry } });
	expect(document.body.textContent).toContain('Discover is unavailable right now.');
	const button = [...document.querySelectorAll('button')].find(
		(b) => b.textContent === 'Try again'
	);
	button?.click();
	expect(onRetry).toHaveBeenCalled();
});
