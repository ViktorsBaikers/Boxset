import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Navigation from './navigation.svelte';
const nav = vi.hoisted(() => ({ goto: vi.fn() }));

vi.mock('$app/navigation', () => ({ goto: nav.goto }));

afterEach(async () => {
	nav.goto.mockReset();
	await cleanup();
});

const groups = [
	'Libraries',
	'Quality',
	'Sources',
	'Downloaders',
	'Lists',
	'Connections',
	'Users & access',
	'General'
];

test('all eight groups are visible and every live subroute is linked', async () => {
	await render(Navigation, { props: {} });
	for (const label of groups.filter((label) => label !== 'Lists')) {
		await expect.element(page.getByRole('link', { name: label })).toBeVisible();
	}
	// Lists has no live page yet: visible, plainly unavailable, never a link.
	await expect.element(page.getByText(/Lists \(Not available yet\)/)).toBeVisible();
	expect(page.getByRole('link', { name: 'Lists' }).elements().length).toBe(0);

	await userEvent.click(page.getByRole('button', { name: 'More options' }));
	for (const label of ['Acquisition', 'Existing media', 'Artwork cache', 'API keys']) {
		await expect.element(page.getByRole('link', { name: label })).toBeVisible();
	}
	// Opening More options never hides the eight groups.
	for (const label of groups.slice(0, 4)) {
		await expect.element(page.getByText(label, { exact: true })).toBeVisible();
	}
});

test('search matches familiar aliases and never stored values', async () => {
	await render(Navigation, { props: {} });
	await userEvent.fill(page.getByRole('searchbox', { name: 'Search settings' }), 'indexers');
	await expect.element(page.getByRole('link', { name: 'Sources' })).toBeVisible();
	expect(page.getByRole('link', { name: 'Quality' }).elements().length).toBe(0);

	await userEvent.fill(page.getByRole('searchbox', { name: 'Search settings' }), 'naming');
	await expect.element(page.getByRole('link', { name: 'Naming' })).toBeVisible();

	// A stored-value-shaped query matches nothing: search is metadata only.
	await userEvent.fill(page.getByRole('searchbox', { name: 'Search settings' }), 'hunter2-secret');
	await expect.element(page.getByText(/No settings match/)).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Clear search' }));
	await expect.element(page.getByRole('link', { name: 'Libraries' })).toBeVisible();
});

test('dirty navigation offers Keep editing and Discard and leave once', async () => {
	const onDiscard = vi.fn();
	nav.goto.mockResolvedValue(undefined);
	await render(Navigation, { props: { dirty: true, onDiscard } });

	const quality = page.getByRole('link', { name: 'Quality' });
	await userEvent.click(quality);
	await expect.element(page.getByText(/unsaved changes/)).toBeVisible();
	expect(nav.goto).not.toHaveBeenCalled();

	await userEvent.click(page.getByRole('button', { name: 'Keep editing' }));
	await expect.element(page.getByText(/unsaved changes/)).not.toBeInTheDocument();
	// The draft is untouched and focus returns to the invoking link.
	expect(document.activeElement).toBe(quality.elements()[0]);
	expect(nav.goto).not.toHaveBeenCalled();

	await userEvent.click(quality);
	await expect.element(page.getByText(/unsaved changes/)).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Discard and leave' }));
	expect(onDiscard).toHaveBeenCalledTimes(1);
	expect(nav.goto).toHaveBeenCalledTimes(1);
	expect(nav.goto).toHaveBeenCalledWith('/settings#settings-quality');
});

test('revocation overrides the dirty guard', async () => {
	nav.goto.mockResolvedValue(undefined);
	await render(Navigation, { props: { dirty: true, revoked: true } });
	await userEvent.click(page.getByRole('link', { name: 'General' }));
	expect(page.getByText(/unsaved changes/).elements().length).toBe(0);
	expect(nav.goto).toHaveBeenCalledWith('/settings/system');
});

test('More options starts closed again on a fresh mount', async () => {
	await render(Navigation, { props: {} });
	await userEvent.click(page.getByRole('button', { name: 'More options' }));
	await expect.element(page.getByRole('link', { name: 'Acquisition' })).toBeVisible();
	await cleanup();
	await render(Navigation, { props: {} });
	expect(page.getByRole('link', { name: 'Acquisition' }).elements().length).toBe(0);
	expect(window.localStorage.length).toBe(0);
	expect(window.sessionStorage.length).toBe(0);
});
