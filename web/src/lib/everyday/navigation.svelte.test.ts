import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Navigation from './navigation.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import { ApiError, type UserPreference } from '../api';

const api = vi.hoisted(() => ({
	getEverydayPreferences: vi.fn(),
	patchEverydayPreferences: vi.fn(),
	getEverydaySearch: vi.fn()
}));
const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return { ...actual, ...api };
});
vi.mock('$app/navigation', () => ({ goto: nav.goto }));

afterEach(async () => {
	api.getEverydayPreferences.mockReset();
	api.patchEverydayPreferences.mockReset();
	api.getEverydaySearch.mockReset();
	nav.goto.mockReset();
	await cleanup();
});

const absent: UserPreference = {
	state: 'absent',
	revision: null,
	displayLanguage: null,
	calendarZone: null,
	shortcuts: null,
	firstWeekday: null,
	weekHeaderKey: null
} as unknown as UserPreference;

function configuredWithKey(): UserPreference {
	return {
		state: 'configured',
		revision: '3',
		displayLanguage: null,
		calendarZone: null,
		shortcuts: {
			revision: '3',
			singleKeyEnabled: true,
			bindings: [{ command: 'library', key: 'l', modifiers: [], enabled: true }]
		},
		firstWeekday: null,
		weekHeaderKey: null
	} as UserPreference;
}

test('absent preferences show not-set hints; recording and saving persists the chord', async () => {
	api.getEverydayPreferences.mockResolvedValueOnce(absent).mockResolvedValue(configuredWithKey());
	api.patchEverydayPreferences.mockResolvedValue(configuredWithKey());
	render(Navigation, { props: { enabled: true } });
	await page.getByRole('button', { name: m.nav_open_palette() }).click();
	await expect.element(page.getByText(m.nav_shortcuts_title())).toBeVisible();
	await expect.element(page.getByText(m.nav_shortcut_not_set()).first()).toBeVisible();

	await page
		.getByRole('button', { name: m.nav_shortcut_record({ command: m.shell_tab_library() }) })
		.click();
	await expect
		.element(page.getByText(m.nav_shortcut_recording({ command: m.shell_tab_library() })))
		.toBeVisible();
	window.dispatchEvent(new KeyboardEvent('keydown', { key: 'l', bubbles: true }));
	await page.getByRole('checkbox', { name: m.nav_single_key() }).click();
	await page.getByRole('button', { name: m.nav_save_shortcuts() }).click();
	await vi.waitFor(() =>
		expect(api.patchEverydayPreferences).toHaveBeenCalledWith(
			expect.objectContaining({
				expectedRevision: null,
				shortcuts: {
					singleKeyEnabled: true,
					bindings: [
						expect.objectContaining({ command: 'library', key: 'l', modifiers: [], enabled: true })
					]
				}
			})
		)
	);
	// After save the current GET paints the hint: the saved chord shows.
	await expect.element(page.getByText('L', { exact: true })).toBeVisible();
});

test('single-key binding fires outside editable fields only, never on repeat or IME', async () => {
	api.getEverydayPreferences.mockResolvedValue(configuredWithKey());
	render(Navigation, { props: { enabled: true } });
	const opener = page.getByRole('button', { name: m.nav_open_palette() }).element() as HTMLElement;
	opener.focus();

	const input = document.createElement('input');
	document.body.appendChild(input);
	input.focus();
	await userEvent.keyboard('l');
	expect(nav.goto).not.toHaveBeenCalled();

	input.remove();
	opener.focus();
	window.dispatchEvent(new KeyboardEvent('keydown', { key: 'l', repeat: true, bubbles: true }));
	window.dispatchEvent(
		new KeyboardEvent('keydown', { key: 'l', isComposing: true, bubbles: true })
	);
	expect(nav.goto).not.toHaveBeenCalled();

	await userEvent.keyboard('l');
	expect(nav.goto).toHaveBeenCalledWith('/library');
});

test('conflict on save refetches the current preferences', async () => {
	api.getEverydayPreferences.mockResolvedValue(configuredWithKey());
	api.patchEverydayPreferences.mockRejectedValue(new ApiError(409, 'revision_conflict'));
	render(Navigation, { props: { enabled: true } });
	await page.getByRole('button', { name: m.nav_open_palette() }).click();
	await expect.element(page.getByText('L', { exact: true })).toBeVisible();
	await page.getByRole('button', { name: m.nav_save_shortcuts() }).click();
	await expect.element(page.getByText(m.nav_conflict())).toBeVisible();
	expect(api.getEverydayPreferences.mock.calls.length).toBeGreaterThan(1);
});
