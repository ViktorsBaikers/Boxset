// The manager section contract: without the providers right it shows the
// denied state and no form; editable rendering shows the preview-first flow
// with the durable edit location and no assign control before a preview.
import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import Manager from './manager.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';

test('denied account sees no manager form', async () => {
	await render(Manager, { props: { editable: false } });
	await expect.element(page.getByText(m.interop_denied())).toBeVisible();
	expect(page.getByLabelText(m.interop_manager_instance()).query()).toBeNull();
});

test('editable account sees preview first, assign only after preview', async () => {
	await render(Manager, { props: { editable: true } });
	await expect.element(page.getByText(m.interop_manager_title())).toBeVisible();
	await expect
		.element(page.getByRole('button', { name: m.interop_manager_preview() }))
		.toBeVisible();
	expect(page.getByRole('button', { name: m.interop_manager_assign() }).query()).toBeNull();
});
