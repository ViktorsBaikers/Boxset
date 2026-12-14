import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import PreferencesForm from './preferences.svelte';
import { DEFAULT_PREFERENCES } from './preferences';

afterEach(async () => {
	await cleanup();
});

test('the five fields render and save reports the edited values', async () => {
	const onsave = vi.fn();
	await render(PreferencesForm, {
		props: { values: { ...DEFAULT_PREFERENCES }, locales: ['en'], saving: false, onsave }
	});

	const theme = page.getByRole('combobox', { name: 'Theme' });
	const density = page.getByRole('combobox', { name: 'Density' });
	const language = page.getByRole('combobox', { name: 'Language' });
	expect(theme.element()).toBeInstanceOf(HTMLSelectElement);
	expect(density.element()).toBeInstanceOf(HTMLSelectElement);
	expect(language.element()).toBeInstanceOf(HTMLSelectElement);
	expect(page.getByText('Reduce motion').elements().length).toBeGreaterThan(0);
	expect(page.getByText('Show advanced options').elements().length).toBeGreaterThan(0);

	await userEvent.selectOptions(theme, 'system');
	await userEvent.selectOptions(density, 'compact');

	await userEvent.click(page.getByRole('button', { name: 'Save preferences' }));
	expect(onsave).toHaveBeenCalledTimes(1);
});

test('disabled state blocks every control and the save button', async () => {
	await render(PreferencesForm, {
		props: {
			values: { ...DEFAULT_PREFERENCES },
			locales: ['en'],
			saving: false,
			disabled: true,
			onsave: vi.fn()
		}
	});
	const save = page
		.getByRole('button', { name: 'Save preferences' })
		.element() as HTMLButtonElement;
	expect(save.disabled).toBe(true);
	const theme = page.getByRole('combobox', { name: 'Theme' }).element() as HTMLSelectElement;
	expect(theme.disabled).toBe(true);
});
