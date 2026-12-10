import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Search from './search.svelte';

afterEach(async () => {
	vi.useRealTimers();
	await cleanup();
});

test('the guard fires at 120 ms, not at 119 ms', async () => {
	vi.useFakeTimers();
	const onsearch = vi.fn();
	render(Search, { props: { onsearch } });
	await page.getByRole('searchbox').fill('up');
	await vi.advanceTimersByTimeAsync(119);
	expect(onsearch).not.toHaveBeenCalled();
	await vi.advanceTimersByTimeAsync(1);
	expect(onsearch).toHaveBeenCalledTimes(1);
	expect(onsearch).toHaveBeenCalledWith('up');
});

test('a second keystroke 100 ms later starts a new window', async () => {
	vi.useFakeTimers();
	const onsearch = vi.fn();
	render(Search, { props: { onsearch } });
	await page.getByRole('searchbox').fill('u');
	await vi.advanceTimersByTimeAsync(100);
	await page.getByRole('searchbox').fill('up');
	await vi.advanceTimersByTimeAsync(119);
	expect(onsearch).not.toHaveBeenCalled();
	await vi.advanceTimersByTimeAsync(1);
	expect(onsearch).toHaveBeenCalledTimes(1);
	expect(onsearch).toHaveBeenCalledWith('up');
});

test('IME composition stops a pending timer and searches once it ends', async () => {
	vi.useFakeTimers();
	const onsearch = vi.fn();
	render(Search, { props: { onsearch } });
	const input = page.getByRole('searchbox').element() as HTMLInputElement;
	input.value = 'に';
	input.dispatchEvent(new InputEvent('input', { bubbles: true }));
	input.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }));
	input.value = 'にほ';
	input.dispatchEvent(new InputEvent('input', { bubbles: true }));
	await vi.advanceTimersByTimeAsync(160);
	expect(onsearch).not.toHaveBeenCalled();
	input.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }));
	await vi.advanceTimersByTimeAsync(119);
	expect(onsearch).not.toHaveBeenCalled();
	await vi.advanceTimersByTimeAsync(1);
	expect(onsearch).toHaveBeenCalledTimes(1);
	expect(onsearch).toHaveBeenCalledWith('にほ');
});

test('whitespace-only input clears at once without a pending label', async () => {
	vi.useFakeTimers();
	const onsearch = vi.fn();
	render(Search, { props: { onsearch } });
	await page.getByRole('searchbox').fill('\u2003  ');
	expect(onsearch).toHaveBeenCalledWith('');
	await expect.element(page.getByText('Searching…')).not.toBeInTheDocument();
	await vi.advanceTimersByTimeAsync(160);
	expect(onsearch).toHaveBeenCalledTimes(1);
});

test('an in-flight request keeps the pending label visible', async () => {
	render(Search, { props: { onsearch: vi.fn(), searching: true } });
	await expect.element(page.getByText('Searching…')).toBeVisible();
});

test('invalid input is reported and never sent', async () => {
	vi.useFakeTimers();
	const onsearch = vi.fn();
	render(Search, { props: { onsearch } });
	await page.getByRole('searchbox').fill('x'.repeat(129));
	await vi.advanceTimersByTimeAsync(160);
	expect(onsearch).toHaveBeenLastCalledWith('');
	await expect.element(page.getByText(/at most 128 bytes/)).toBeVisible();
});

test('Enter searches without waiting for the guard', async () => {
	const onsearch = vi.fn();
	render(Search, { props: { onsearch } });
	await page.getByRole('searchbox').fill('é');
	await userEvent.keyboard('{Enter}');
	expect(onsearch).toHaveBeenCalledWith('é');
});
