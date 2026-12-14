import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import { page, userEvent } from 'vitest/browser';
import Household from './household.svelte';
import type { Request } from '../api';

afterEach(async () => {
	await cleanup();
});

function request(overrides: Partial<Request> = {}): Request {
	return {
		id: 1,
		revision: 1,
		titleId: 10,
		slotId: 20,
		status: 'requested',
		reason: 'awaiting_admin_review',
		scopeText: 'exact season=2 episode=5 edition=directors-cut audio=en subtitle=de',
		available: false,
		createdAt: 1700000000,
		...overrides
	};
}

test('no check yet reads unchecked, never as an empty list or a success', async () => {
	await render(Household, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('have not been checked yet');
	expect(text).not.toContain('No requests yet');
	expect(text).not.toContain('Create request');
});

test('denied and unavailable stay distinct and offer no form', async () => {
	await render(Household, { props: { denied: true, requests: [] } });
	let text = document.body.textContent ?? '';
	expect(text).toContain('needs an account that can make requests');
	expect(text).not.toContain('Create request');
	await cleanup();
	await render(Household, { props: { unavailable: true } });
	text = document.body.textContent ?? '';
	expect(text).toContain('not available right now');
	expect(text).not.toContain('No requests yet');
});

test('empty own list reads empty, not unchecked', async () => {
	await render(Household, { props: { requests: [], editable: true } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('No requests yet');
	expect(text).not.toContain('have not been checked yet');
});

test('exact episode need keeps season, episode, edition and languages distinct and waiting', async () => {
	await render(Household, {
		props: {
			requests: [
				request({
					season: 2,
					episode: 5,
					edition: 'directors-cut',
					audioLanguage: 'en',
					subtitleLanguage: 'de',
					linked: 'created'
				})
			]
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Season 2, episode 5 only');
	expect(text).toContain('Edition: directors-cut');
	expect(text).toContain('Audio: en');
	expect(text).toContain('Subtitles: de');
	expect(text).toContain('You created this request');
	expect(text).toContain('does not start a download');
	// A saved waiting need is never shown as available.
	expect(text).not.toContain('Available — verified publication');
});

test('whole-season and whole-title needs read differently from exact episode', async () => {
	await render(Household, {
		props: {
			requests: [
				request({ id: 2, season: 3, linked: 'joined', scopeText: 'exact season=3' }),
				request({ id: 3, scopeText: 'movie' })
			]
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Whole season 3');
	expect(text).toContain('Whole title');
	expect(text).toContain('You joined this request');
	expect(text).not.toContain('episode 5 only');
});

test('denied request shows its private reason, never a download claim', async () => {
	await render(Household, {
		props: {
			requests: [request({ status: 'denied', decision: 'denied', decisionNote: 'Not this month' })]
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Denied');
	expect(text).toContain('Not this month');
	expect(text).not.toContain('does not start a download');
});

test('create sends the exact selected scope; join sends the same form as a join', async () => {
	const onCreate = vi.fn();
	const onJoin = vi.fn();
	await render(Household, { props: { requests: [], editable: true, onCreate, onJoin } });
	await userEvent.fill(page.getByLabelText(/Source ID/), 'tmdb:1399');
	await userEvent.fill(page.getByLabelText(/Title/), 'Example Series');
	await userEvent.selectOptions(page.getByLabelText(/Kind/), 'series');
	await userEvent.fill(page.getByLabelText(/Season/), '2');
	await userEvent.fill(page.getByLabelText(/Episode/), '5');
	await userEvent.fill(page.getByLabelText(/Edition/), 'directors-cut');
	await userEvent.fill(page.getByLabelText(/Audio language/), 'en');
	await userEvent.fill(page.getByLabelText(/Subtitle language/), 'de');
	await userEvent.click(page.getByRole('button', { name: 'Create request' }));
	expect(onCreate).toHaveBeenCalledTimes(1);
	const body = onCreate.mock.calls[0][0];
	expect(body).toMatchObject({
		metadataId: 'tmdb:1399',
		name: 'Example Series',
		kind: 'series',
		slotKey: 'default',
		season: 2,
		episode: 5,
		edition: 'directors-cut',
		audioLanguage: 'en',
		subtitleLanguage: 'de'
	});
	expect(typeof body.requestId).toBe('string');
	expect(body.requestId.length).toBeGreaterThan(0);

	await userEvent.click(page.getByRole('button', { name: 'Join existing request' }));
	expect(onJoin).toHaveBeenCalledTimes(1);
	const joined = onJoin.mock.calls[0][0];
	expect(joined).toMatchObject({ metadataId: 'tmdb:1399', season: 2, episode: 5 });
	// The spent client key rotates: a second attempt never replays
	// the first submission's identity.
	expect(joined.requestId).not.toBe(body.requestId);
});

test('read-only account sees own requests with no create or join form', async () => {
	await render(Household, { props: { requests: [request()] } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('your request, its status and its reason are private');
	expect(text).not.toContain('Create request');
	expect(text).not.toContain('Join existing request');
	expect(text).not.toContain('Source ID');
});
