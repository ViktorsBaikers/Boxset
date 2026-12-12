import { expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import Filters from './filters.svelte';

test('the monitored preset applies one server predicate', async () => {
	const onfilter = vi.fn();
	render(Filters, { props: { onfilter } });
	await userEvent.click(page.getByRole('button', { name: 'Monitored' }));
	expect(onfilter).toHaveBeenCalledWith(
		JSON.stringify({ predicates: [{ property: 'monitored', operator: 'is', value: true }] })
	);
	await expect.element(page.getByText('1 active filters')).toBeVisible();
});

test('All clears the filter', async () => {
	const onfilter = vi.fn();
	render(Filters, { props: { onfilter } });
	await userEvent.click(page.getByRole('button', { name: 'Unmonitored' }));
	await userEvent.click(page.getByRole('button', { name: 'All' }));
	expect(onfilter).toHaveBeenLastCalledWith('');
});

test('a draft row applies its typed predicate', async () => {
	const onfilter = vi.fn();
	render(Filters, { props: { onfilter } });
	await userEvent.click(page.getByRole('button', { name: 'Add filter' }));
	await userEvent.selectOptions(page.getByLabelText('Property'), 'year');
	await userEvent.selectOptions(page.getByLabelText('Operator'), 'gte');
	await userEvent.fill(page.getByLabelText('Value'), '2000');
	await userEvent.click(page.getByRole('button', { name: 'Apply filters' }));
	expect(onfilter).toHaveBeenCalledWith(
		JSON.stringify({ predicates: [{ property: 'year', operator: 'gte', value: 2000 }] })
	);
});
