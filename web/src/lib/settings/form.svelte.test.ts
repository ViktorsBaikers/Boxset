import { afterEach, expect, test } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import { createRawSnippet } from 'svelte';
import MoreOptions from './form.svelte';

afterEach(async () => {
	await cleanup();
});

test('More options reveals its content temporarily and hides it again', async () => {
	const children = createRawSnippet(() => ({
		render: () => '<p>Advanced fields placeholder</p>'
	}));
	await render(MoreOptions, { props: { label: 'More options', children } });

	const toggle = page.getByRole('button', { name: 'More options' });
	expect(toggle.element().getAttribute('aria-expanded')).toBe('false');
	expect(page.getByText('Advanced fields placeholder').elements().length).toBe(0);

	await userEvent.click(toggle);
	expect(toggle.element().getAttribute('aria-expanded')).toBe('true');
	await expect.element(page.getByText('Advanced fields placeholder')).toBeVisible();

	await userEvent.click(toggle);
	expect(toggle.element().getAttribute('aria-expanded')).toBe('false');
	expect(page.getByText('Advanced fields placeholder').elements().length).toBe(0);
	expect(window.localStorage.length).toBe(0);
	expect(window.sessionStorage.length).toBe(0);
});
