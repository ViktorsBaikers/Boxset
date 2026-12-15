import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import { page, userEvent } from 'vitest/browser';
import Problem from './problem.svelte';
import type { Request, Symptom } from '../api';

afterEach(async () => {
	await cleanup();
});

function request(overrides: Partial<Request> = {}): Request {
	return {
		id: 1,
		revision: 1,
		titleId: 10,
		slotId: 20,
		status: 'requested',
		reason: 'awaiting_admin_review',
		scopeText: 'movie',
		available: false,
		createdAt: 1700000000,
		...overrides
	};
}

function symptom(overrides: Partial<Symptom> = {}): Symptom {
	return {
		id: 9,
		revision: 1,
		titleId: 10,
		requestId: 1,
		reporterId: 3,
		status: 'unresolved',
		unknownVersion: true,
		note: 'picture stops halfway',
		createdAt: 1,
		updatedAt: 1,
		...overrides
	};
}

test('no check yet reads unchecked, never as an empty list or a report form', async () => {
	await render(Problem, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('have not been checked yet');
	expect(text).not.toContain('Report problem');
});

test('denied and unavailable stay distinct and offer no form', async () => {
	await render(Problem, { props: { denied: true, symptoms: [] } });
	let text = document.body.textContent ?? '';
	expect(text).toContain('needs an account that can make requests');
	expect(text).not.toContain('Report problem');
	await cleanup();
	await render(Problem, { props: { unavailable: true } });
	text = document.body.textContent ?? '';
	expect(text).toContain('not available right now');
	expect(text).not.toContain('Report problem');
});

test('unknown report stays unknown and open; resolve is explicit', async () => {
	const onResolve = vi.fn();
	await render(Problem, {
		props: {
			symptoms: [symptom()],
			requests: [request()],
			editable: true,
			onReport: vi.fn(),
			onResolve,
			onReopen: vi.fn()
		}
	});
	await expect.element(page.getByText('Which copy is affected is not known yet.')).toBeVisible();
	await expect.element(page.getByText('Open')).toBeVisible();
	const button = page.getByRole('button', { name: 'Mark resolved' });
	await userEvent.click(button.element());
	expect(onResolve).toHaveBeenCalledWith(symptom());
});

test('report links the note to the selected own request only', async () => {
	const onReport = vi.fn();
	await render(Problem, {
		props: {
			symptoms: [],
			requests: [request(), request({ id: 2, titleId: 11, scopeText: 'season=2' })],
			editable: true,
			onReport,
			onResolve: vi.fn(),
			onReopen: vi.fn()
		}
	});
	await userEvent.type(page.getByLabelText('What went wrong?').element(), 'wrong cut');
	await userEvent.click(page.getByRole('button', { name: 'Report problem' }).element());
	expect(onReport).toHaveBeenCalledWith(1, 'wrong cut');
});

test('only an admin names the affected copy, as a separate fact', async () => {
	const onIdentify = vi.fn();
	await render(Problem, {
		props: {
			symptoms: [symptom()],
			requests: [request()],
			editable: true,
			canIdentify: true,
			onReport: vi.fn(),
			onResolve: vi.fn(),
			onReopen: vi.fn(),
			onIdentify
		}
	});
	const identify = page.getByRole('button', { name: 'Name affected copy' });
	await expect.element(identify).toBeDisabled();
	await userEvent.type(page.getByLabelText('Affected copy (file ID)').element(), '77');
	await userEvent.click(identify.element());
	expect(onIdentify).toHaveBeenCalledWith(symptom(), 77);
});

test('non-admin sees no identify affordance; identified report keeps its fact', async () => {
	await render(Problem, {
		props: {
			symptoms: [symptom({ unknownVersion: false, identifiedFileId: 77 })],
			requests: [request()],
			editable: true,
			canIdentify: true,
			onReport: vi.fn(),
			onResolve: vi.fn(),
			onReopen: vi.fn(),
			onIdentify: vi.fn()
		}
	});
	await expect.element(page.getByText(/An admin has identified the affected copy/)).toBeVisible();
	expect(document.body.textContent ?? '').not.toContain('Name affected copy');
});

test('read-only account sees own reports with no report or resolve form', async () => {
	await render(Problem, { props: { symptoms: [symptom()] } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('picture stops halfway');
	expect(text).not.toContain('Report problem');
	expect(text).not.toContain('Mark resolved');
	expect(text).not.toContain('Name affected copy');
});
