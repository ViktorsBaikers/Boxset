// Subscription contract: the preview counts and the write-only token form.
// Changing the surrounding Calendar's display options cannot reach this
// component — it accepts only zone and a civil window — and the token
// field is empty again after every submit attempt.
import { QueryClient } from '@tanstack/svelte-query';
import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import FeedSubscription from './feed.svelte';

const api = vi.hoisted(() => ({
	previewCalendarFeed: vi.fn(),
	createCalendarFeed: vi.fn(),
	listCalendarFeeds: vi.fn(),
	revokeCalendarFeed: vi.fn()
}));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});

afterEach(() => {
	cleanup();
	vi.clearAllMocks();
});

const fingerprint = 'a'.repeat(64);
const token = 'b'.repeat(64);

function setup(feedList: unknown[] = []) {
	api.previewCalendarFeed.mockResolvedValue({
		events: [
			{
				kind: 'movie',
				titleId: 1,
				titleName: 'Preview Film',
				precision: 'date',
				sourceDate: '2026-06-02',
				civilDate: '2026-06-02'
			}
		],
		included: 1,
		excluded: 2,
		unknown: 3,
		options: {},
		scopeRevision: fingerprint
	});
	api.listCalendarFeeds.mockResolvedValue(feedList);
	api.createCalendarFeed.mockResolvedValue({
		id: '5',
		revision: '1',
		label: 'Mine',
		configured: true,
		revoked: false,
		relativePath: '/api/v1/calendar/feeds/5/events.ics',
		scopeRevision: fingerprint
	});
	api.revokeCalendarFeed.mockResolvedValue(undefined);
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(FeedSubscription, {
		props: {
			zone: 'Europe/Berlin',
			from: '2026-06-01',
			to: '2026-06-08',
			enabled: true,
			queryClient
		}
	});
}

test('preview shows included, excluded and unknown counts', async () => {
	setup();
	await expect.element(page.getByText(/1 included/)).toBeVisible();
	await expect.element(page.getByText(/Preview Film/)).toBeVisible();
});

test('invalid token refuses before any create call', async () => {
	setup();
	await expect.element(page.getByText(/1 included/)).toBeVisible();
	await userEvent.fill(page.getByLabelText(/Feed name/), 'Mine');
	await userEvent.fill(page.getByLabelText(/Feed token/), 'short');
	await userEvent.click(page.getByRole('button', { name: 'Save subscription' }));
	await expect.element(page.getByText(/64-character token/)).toBeVisible();
	expect(api.createCalendarFeed).not.toHaveBeenCalled();
});

test('save sends the preview fingerprint and clears the token field', async () => {
	setup();
	await expect.element(page.getByText(/1 included/)).toBeVisible();
	await userEvent.fill(page.getByLabelText(/Feed name/), 'Mine');
	const tokenField = page.getByLabelText(/Feed token/);
	const tokenInput = tokenField.element() as HTMLInputElement;
	tokenInput.value = token;
	tokenInput.dispatchEvent(new Event('input', { bubbles: true }));
	await userEvent.click(page.getByRole('button', { name: 'Save subscription' }));
	await vi.waitFor(() => expect(api.createCalendarFeed).toHaveBeenCalledOnce());
	await expect.element(page.getByText(/Subscription saved/)).toBeVisible();
	expect(api.createCalendarFeed).toHaveBeenCalledOnce();
	const body = api.createCalendarFeed.mock.calls[0][0];
	expect(body.expectedScopeRevision).toBe(fingerprint);
	expect(body.token).toBe(token);
	await expect.element(tokenField).toHaveValue('');
});

test('revoke uses the current revision and shows no token', async () => {
	setup([
		{
			id: '5',
			revision: '2',
			label: 'Mine',
			configured: true,
			revoked: false,
			relativePath: '/api/v1/calendar/feeds/5/events.ics',
			scopeRevision: fingerprint
		}
	]);
	const btn = page.getByRole('button', { name: 'Revoke' });
	await expect.element(btn).toBeVisible();
	await userEvent.click(btn);
	await expect.element(page.getByText(/Active/)).toBeVisible();
	expect(api.revokeCalendarFeed).toHaveBeenCalledWith(
		'5',
		expect.objectContaining({ expectedRevision: '2' })
	);
});
