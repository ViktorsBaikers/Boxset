// Custom-format sync section contract: without the right it shows
// the denied state and no form; editable rendering is preview-first
// with an explicit mode choice and no apply control before a preview.
import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import Formats from './sync_formats.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';

test('denied account sees no formats form', async () => {
	await render(Formats, { props: { editable: false } });
	await expect.element(page.getByText(m.interop_denied())).toBeVisible();
	expect(page.getByLabelText(m.interop_formats_instance()).query()).toBeNull();
});

test('editable account previews first, applies only after preview', async () => {
	await render(Formats, { props: { editable: true } });
	await expect.element(page.getByText(m.interop_formats_title())).toBeVisible();
	await expect.element(page.getByLabelText(m.interop_formats_mode())).toBeVisible();
	await expect
		.element(page.getByRole('button', { name: m.interop_formats_preview() }))
		.toBeVisible();
	expect(page.getByRole('button', { name: m.interop_formats_execute() }).query()).toBeNull();
});
