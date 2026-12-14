// The history surface in words, not colour: delivered and uncertain
// outcomes name their state, correlation reads unknown when absent, a
// replacement never claims the symptom fixed, and every row's link is a
// plain navigational anchor that changes nothing.
import { afterEach, expect, test } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import OutcomeHistory from './outcome.svelte';
import type { Outcome } from '../api';

afterEach(async () => {
	await cleanup();
});

const base: Outcome = {
	id: 9,
	identity: 'connection-attempt:9',
	kind: 'test',
	state: 'unknown',
	destinationId: 3,
	destinationName: 'Front desk',
	selected: 1,
	completed: 0,
	skipped: 0,
	remaining: 1,
	correlationKnown: false,
	symptomClosed: false,
	deepLink: '/notifications?outcome=connection-attempt%3A9',
	at: '2026-12-14T12:00:00Z'
};

test('uncertain outcome names its state and unknown correlation', async () => {
	await render(OutcomeHistory, { props: { outcomes: [base] } });
	await expect.element(page.getByText('Outcome unknown')).toBeVisible();
	await expect.element(page.getByText('Original problem unknown')).toBeVisible();
	const link = page.getByRole('link', { name: 'Open this outcome' });
	await expect.element(link).toBeVisible();
	expect(link.element().getAttribute('href')).toBe(base.deepLink);
	await expect.element(page.getByText('Opening this link changes nothing.')).toBeVisible();
});

test('replacement keeps the original problem open with its context', async () => {
	await render(OutcomeHistory, {
		props: {
			outcomes: [
				{
					...base,
					kind: 'replacement',
					state: 'delivered',
					replacementAdded: true,
					correlationKnown: true,
					problemRef: 'problem:41',
					reportRef: 'report:9',
					artifactRef: 'artifact:file-77'
				}
			]
		}
	});
	await expect.element(page.getByText('Delivered')).toBeVisible();
	await expect.element(page.getByText(/Original problem problem:41/)).toBeVisible();
	await expect.element(page.getByText(/Report report:9/)).toBeVisible();
	await expect.element(page.getByText(/stays open/)).toBeVisible();
});

test('empty history says so and names what will appear', async () => {
	await render(OutcomeHistory, { props: { outcomes: [] } });
	await expect.element(page.getByText(/No notifications yet/)).toBeVisible();
});
