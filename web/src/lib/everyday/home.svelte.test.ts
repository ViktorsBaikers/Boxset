import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Home from './home.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import type { EverydayHomePage } from '../api';

const api = vi.hoisted(() => ({
	getEverydayHome: vi.fn(),
	healthObservations: vi.fn()
}));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

function homePage(): EverydayHomePage {
	return {
		sections: [
			{
				kind: 'attention',
				attention: { kind: 'attention', state: 'unavailable', items: [] }
			},
			{
				kind: 'active',
				active: {
					kind: 'active',
					state: 'unavailable',
					count: 0,
					items: [],
					cursor: null,
					evidence: {
						producer: 'work',
						resourceId: 'work',
						revision: null,
						inputDigest: '',
						observedAt: 1,
						state: 'unavailable'
					}
				}
			},
			{
				kind: 'next',
				next: {
					kind: 'next',
					state: 'ready',
					count: 1,
					items: [
						{
							kind: 'movie',
							titleId: 9,
							titleName: 'Calendar Show',
							precision: 'date',
							sourceDate: '2026-03-09',
							civilDate: '2026-03-09'
						}
					],
					cursor: null,
					evidence: {
						producer: 'calendar',
						resourceId: 'calendar',
						revision: null,
						inputDigest: 'abc',
						observedAt: 1,
						state: 'current'
					}
				}
			},
			{
				kind: 'recent',
				recent: {
					kind: 'recent',
					state: 'unavailable',
					count: 0,
					items: [],
					cursor: null,
					evidence: {
						producer: 'publication',
						resourceId: 'publication',
						revision: null,
						inputDigest: '',
						observedAt: 1,
						state: 'unavailable'
					}
				}
			},
			{
				kind: 'health',
				health: {
					kind: 'health',
					state: 'ready',
					items: [{ state: 'ready', condition: 'none' }]
				}
			}
		]
	} as EverydayHomePage;
}

test('five sections render with unavailable said in words, not as empty', async () => {
	api.getEverydayHome.mockResolvedValue(homePage());
	render(Home, { props: { canManage: false } });
	await expect.element(page.getByText(m.home_active_title())).toBeVisible();
	await expect.element(page.getByText(m.home_state_unavailable()).first()).toBeVisible();
	await expect.element(page.getByText(/Calendar Show/)).toBeVisible();
	await expect.element(page.getByText(m.home_lifecycle_ready())).toBeVisible();
	// Management component stays unmounted for a shared reader.
	expect(page.getByText(m.home_management_title()).query()).toBeNull();
	expect(api.healthObservations).not.toHaveBeenCalled();
});

test('load failure is a visible error with retry, never empty sections', async () => {
	api.getEverydayHome.mockRejectedValue(new Error('offline'));
	render(Home, { props: { canManage: false } });
	await expect.element(page.getByText(m.home_error())).toBeVisible();
	await expect.element(page.getByRole('button', { name: m.home_retry() })).toBeVisible();
	expect(page.getByText(m.home_active_title()).query()).toBeNull();
});

test('manager mounts the separate management Health component', async () => {
	api.getEverydayHome.mockResolvedValue(homePage());
	api.healthObservations.mockResolvedValue({ items: [] });
	render(Home, { props: { canManage: true } });
	await expect.element(page.getByText(m.home_management_title())).toBeVisible();
	await expect.element(page.getByText(m.attention_none())).toBeVisible();
});
