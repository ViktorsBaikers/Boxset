// The cancel review's contract: it names the scoped effect in catalogue
// words, the button asks the owner exactly once per activation, a pending
// cancel cannot be re-asked, a failure is shown as a fault, and the
// surface passes axe.
import axe from 'axe-core';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import CancelReview from './CancelReview.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';

let everyTestPassed = true;
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
});
afterAll(() => {
	if (everyTestPassed) console.log('GATE cancel-review');
});

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'] }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

test('cancel review asks once, shows the scoped help and passes axe', async () => {
	const oncancel = vi.fn();
	await render(CancelReview, { props: { oncancel } });
	await expect.element(page.getByText(m.request_cancel_help())).toBeVisible();
	const button = page.getByRole('button', { name: m.request_cancel_action() });
	await expect.element(button).toBeVisible();
	await userEvent.click(button.element());
	expect(oncancel).toHaveBeenCalledTimes(1);
	await expectNoAxeViolation();
});

test('pending disables the ask and failure shows the fault word', async () => {
	const oncancel = vi.fn();
	await render(CancelReview, { props: { oncancel, pending: true, failed: true } });
	await expect.element(page.getByText(m.request_cancel_failed())).toBeVisible();
	const button = page.getByRole('button', { name: m.request_cancel_pending() });
	await expect.element(button).toBeDisabled();
	expect(oncancel).not.toHaveBeenCalled();
});
