// The symptom review's contract: an unknown-copy report is shown
// as unknown and open, resolving is an explicit ask, a pending
// action cannot be re-asked, a failure shows as a fault, and the
// surface passes axe.
import axe from 'axe-core';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import SymptomReview from './SymptomReview.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import type { Symptom } from '../api';

let everyTestPassed = true;
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
});
afterAll(() => {
	if (everyTestPassed) console.log('GATE symptom-review');
});

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'] }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

const open: Symptom = {
	id: 9,
	revision: 1,
	titleId: 5,
	requestId: 7,
	reporterId: 3,
	status: 'unresolved',
	unknownVersion: true,
	note: 'picture stops halfway',
	createdAt: 1,
	updatedAt: 1
};

test('unknown open symptom stays unknown and asks explicitly to resolve', async () => {
	const onresolve = vi.fn();
	const onreopen = vi.fn();
	const onreport = vi.fn();
	await render(SymptomReview, {
		props: { symptoms: [open], onresolve, onreopen, onreport }
	});
	await expect.element(page.getByText(m.request_symptom_unknown())).toBeVisible();
	await expect.element(page.getByText(m.request_symptom_unresolved())).toBeVisible();
	const button = page.getByRole('button', { name: m.request_symptom_resolve_action() });
	await expect.element(button).toBeVisible();
	await userEvent.click(button.element());
	expect(onresolve).toHaveBeenCalledTimes(1);
	expect(onresolve).toHaveBeenCalledWith(open);
	expect(onreopen).not.toHaveBeenCalled();
	await expectNoAxeViolation();
});

test('pending disables the asks and failure shows the fault word', async () => {
	const onresolve = vi.fn();
	const onreport = vi.fn();
	await render(SymptomReview, {
		props: { symptoms: [open], pending: true, failed: true, onresolve, onreopen: vi.fn(), onreport }
	});
	await expect.element(page.getByText(m.request_symptom_failed())).toBeVisible();
	const resolveButton = page.getByRole('button', { name: m.request_symptom_resolve_pending() });
	await expect.element(resolveButton).toBeDisabled();
	expect(onresolve).not.toHaveBeenCalled();
});

test('resolved symptom offers reopen and keeps the identified wording', async () => {
	const onreopen = vi.fn();
	const resolved: Symptom = {
		...open,
		status: 'resolved',
		unknownVersion: false,
		identifiedFileId: 77
	};
	await render(SymptomReview, {
		props: { symptoms: [resolved], onresolve: vi.fn(), onreopen, onreport: vi.fn() }
	});
	await expect.element(page.getByText(m.request_symptom_identified())).toBeVisible();
	const button = page.getByRole('button', { name: m.request_symptom_reopen_action() });
	await userEvent.click(button.element());
	expect(onreopen).toHaveBeenCalledWith(resolved);
});
