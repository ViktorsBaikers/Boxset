import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import { createRawSnippet } from 'svelte';
import { resolve } from '$app/paths';
import TonightVisibility from './TonightVisibility.svelte';
import { tonightVisibilityKey } from './tonight-preference';

const KEY = tonightVisibilityKey(resolve('/').replace(/\/$/, ''));
const panel = createRawSnippet(() => ({ render: () => '<p>Tonight panel</p>' }));

afterEach(async () => {
	await cleanup();
	vi.restoreAllMocks();
	localStorage.removeItem(KEY);
});

function storedRecord() {
	const raw = localStorage.getItem(KEY);
	return raw ? (JSON.parse(raw) as { visibility: string; revision: number; writer: string }) : null;
}

function storageEvent(record: { visibility: string; revision: number; writer: string }) {
	window.dispatchEvent(new StorageEvent('storage', { key: KEY, newValue: JSON.stringify(record) }));
	// Keep the backing store consistent with what another tab wrote.
	localStorage.setItem(KEY, JSON.stringify(record));
}

test('Hide shows the toast naming the Settings path, focus lands on Undo, Undo restores focus to Hide', async () => {
	render(TonightVisibility, { props: { children: panel } });
	await expect.element(page.getByText('Tonight panel')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Hide Tonight' }));

	await expect.element(page.getByTestId('tonight-hidden-toast')).toBeVisible();
	expect(document.body.textContent).not.toContain('Tonight panel');
	expect(storedRecord()).toMatchObject({ visibility: 'hidden' });
	const link = document.querySelector('[data-testid="tonight-settings-link"]');
	expect(link?.getAttribute('href')).toContain('/settings/library');
	expect(document.body.textContent).toContain('Settings → Library');
	await vi.waitFor(() =>
		expect(document.activeElement?.getAttribute('data-testid')).toBe('tonight-undo')
	);

	await userEvent.click(page.getByRole('button', { name: 'Undo' }));
	await expect.element(page.getByText('Tonight panel')).toBeVisible();
	expect(storedRecord()).toMatchObject({ visibility: 'visible' });
	await vi.waitFor(() =>
		expect(document.activeElement?.getAttribute('data-testid')).toBe('tonight-hide')
	);
});

test('a hidden choice preset in storage stays hidden on mount (reload)', async () => {
	localStorage.setItem(
		KEY,
		JSON.stringify({ visibility: 'hidden', revision: 5, writer: 'earlier-tab' })
	);
	render(TonightVisibility, { props: { children: panel } });
	await expect.element(page.getByTestId('tonight-hidden-toast')).toBeVisible();
	expect(document.body.textContent).not.toContain('Tonight panel');
});

test('a later cross-tab choice supersedes Undo: no Undo button remains to overwrite it', async () => {
	render(TonightVisibility, { props: { children: panel } });
	await userEvent.click(page.getByRole('button', { name: 'Hide Tonight' }));
	await expect.element(page.getByTestId('tonight-hidden-toast')).toBeVisible();
	const mine = storedRecord();
	expect(mine).not.toBeNull();

	storageEvent({
		visibility: 'hidden',
		revision: (mine?.revision ?? 0) + 100_000,
		writer: 'other-tab'
	});
	await vi.waitFor(() => expect(document.querySelector('[data-testid="tonight-undo"]')).toBeNull());
	expect(document.body.textContent).toContain('Tonight is hidden.');
	expect(storedRecord()).toMatchObject({ visibility: 'hidden', writer: 'other-tab' });

	// And a later cross-tab visible choice brings the panel back here.
	storageEvent({
		visibility: 'visible',
		revision: (mine?.revision ?? 0) + 200_000,
		writer: 'other-tab'
	});
	await expect.element(page.getByText('Tonight panel')).toBeVisible();
});

test('storage denied on write: choice applies in memory and the save failure is truthful', async () => {
	const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
		throw new Error('denied');
	});
	render(TonightVisibility, { props: { children: panel } });
	await userEvent.click(page.getByRole('button', { name: 'Hide Tonight' }));
	await expect.element(page.getByTestId('tonight-hidden-toast')).toBeVisible();
	expect(document.body.textContent).toContain('could not be saved');
	expect(localStorage.getItem(KEY)).toBeNull();
	spy.mockRestore();

	await userEvent.click(page.getByRole('button', { name: 'Undo' }));
	await expect.element(page.getByText('Tonight panel')).toBeVisible();
	expect(storedRecord()).toMatchObject({ visibility: 'visible' });
});

test('standalone Settings control toggles and persists, starting from the stored choice', async () => {
	localStorage.setItem(
		KEY,
		JSON.stringify({ visibility: 'hidden', revision: 5, writer: 'earlier-tab' })
	);
	render(TonightVisibility, { props: { standalone: true } });
	const toggle = page.getByTestId('tonight-visibility-toggle');
	await expect.element(toggle).toBeVisible();
	expect(toggle.element().getAttribute('aria-checked')).toBe('false');
	expect(toggle.element().textContent).toContain('Hidden');

	await userEvent.click(toggle);
	await vi.waitFor(() => expect(toggle.element().getAttribute('aria-checked')).toBe('true'));
	expect(storedRecord()).toMatchObject({ visibility: 'visible' });
	// The control itself never unmounts, so focus stays on it.
	expect(document.activeElement).toBe(toggle.element());
});
