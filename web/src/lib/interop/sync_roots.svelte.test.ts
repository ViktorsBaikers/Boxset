// Root sync section contract: without the right it shows the denied
// state and no form; editable rendering is preview-first with an
// explicit mode choice and no apply control before a preview.
import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import Roots from './sync_roots.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';

test('denied account sees no roots form', async () => {
	await render(Roots, { props: { editable: false } });
	await expect.element(page.getByText(m.interop_denied())).toBeVisible();
	expect(page.getByLabelText(m.interop_roots_instance()).query()).toBeNull();
});

test('editable account previews first, applies only after preview', async () => {
	await render(Roots, { props: { editable: true } });
	await expect.element(page.getByText(m.interop_roots_title())).toBeVisible();
	await expect.element(page.getByLabelText(m.interop_roots_mode())).toBeVisible();
	await expect.element(page.getByRole('button', { name: m.interop_roots_preview() })).toBeVisible();
	expect(page.getByRole('button', { name: m.interop_roots_execute() }).query()).toBeNull();
});
