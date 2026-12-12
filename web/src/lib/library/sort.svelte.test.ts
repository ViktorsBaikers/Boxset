import { expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import Sort, { LIBRARY_SORTS } from './sort.svelte';

test('the menu carries all 26 sorts', async () => {
	render(Sort, { props: { onchange: vi.fn() } });
	await expect.element(page.getByLabelText('Sort')).toBeVisible();
	expect(document.querySelectorAll('option').length).toBe(28);
	expect(LIBRARY_SORTS).toHaveLength(26);
});

test('picking a sort and direction reports both', async () => {
	const onchange = vi.fn();
	render(Sort, { props: { onchange } });
	await userEvent.selectOptions(page.getByLabelText('Sort'), 'year');
	expect(onchange).toHaveBeenCalledWith('year', false);
	await userEvent.selectOptions(page.getByLabelText('Direction'), 'desc');
	expect(onchange).toHaveBeenLastCalledWith('title', true);
});
