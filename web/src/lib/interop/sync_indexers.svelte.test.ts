// Indexer sync section contract: without the right it shows the
// denied state and no form; editable rendering is preview-first with
// an explicit mode choice and no apply control before a preview.
import { expect, test } from 'vitest';
import { render } from 'vitest-browser-svelte';
import { page } from 'vitest/browser';
import Indexers from './sync_indexers.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';

test('denied account sees no indexer form', async () => {
	await render(Indexers, { props: { editable: false } });
	await expect.element(page.getByText(m.interop_denied())).toBeVisible();
	expect(page.getByLabelText(m.interop_indexers_instance()).query()).toBeNull();
});

test('editable account previews first, applies only after preview', async () => {
	await render(Indexers, { props: { editable: true } });
	await expect.element(page.getByText(m.interop_indexers_title())).toBeVisible();
	await expect.element(page.getByLabelText(m.interop_indexers_mode())).toBeVisible();
	await expect
		.element(page.getByRole('button', { name: m.interop_indexers_preview() }))
		.toBeVisible();
	expect(page.getByRole('button', { name: m.interop_indexers_execute() }).query()).toBeNull();
});
