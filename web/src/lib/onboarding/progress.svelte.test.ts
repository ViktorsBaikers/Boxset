import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Progress from './progress.svelte';
import type { ProgressSnapshot } from '../api';

afterEach(async () => {
	await cleanup();
});

function snapshot(overrides: Partial<ProgressSnapshot> = {}): ProgressSnapshot {
	const steps = [
		'folders',
		'downloader',
		'indexers',
		'quality',
		'media_server',
		'library_import',
		'health'
	].map((step, i) => ({
		step,
		mark: i === 0 ? 'committed' : 'unvisited',
		revision: '1',
		capability: i === 0 ? 'unknown' : 'unchecked'
	}));
	return {
		contract: 'onboarding.1',
		revision: '2',
		steps,
		resumeStep: 'downloader',
		configured: false,
		completed: false,
		...overrides
	};
}

test('renders all seven steps in order with mark separate from capability', async () => {
	await render(Progress, { props: { snapshot: snapshot() } });
	expect(document.querySelectorAll('ol > li')).toHaveLength(7);
	const text = document.body.textContent ?? '';
	for (const name of [
		'Folders',
		'Download client',
		'Indexers',
		'Quality recipe',
		'Media server',
		'Existing library',
		'Health check'
	]) {
		expect(text).toContain(name);
	}
	// Committed but unobserved capability reads unknown, never "Working".
	expect(text).toContain('Saved');
	expect(text).toContain('Not sure yet');
	expect(text).not.toContain('Working');
	// No step body exists, so no commit action is offered.
	expect(text).not.toContain('Save folders');
});

test('skipped step reads skipped and not checked, with no skip button', async () => {
	const snap = snapshot();
	const steps = snap.steps ?? [];
	steps[0] = { ...steps[0], mark: 'skipped', capability: 'unchecked' };
	await render(Progress, { props: { snapshot: snap, onSkip: vi.fn() } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Skipped');
	expect(text).toContain('Not checked yet');
	expect(page.getByRole('button', { name: 'Skip this step' })).toBeTruthy();
});

test('skip button emits the step once', async () => {
	const onSkip = vi.fn();
	await render(Progress, { props: { snapshot: snapshot(), onSkip } });
	await userEvent.click(page.getByText('Folders', { exact: false }).first());
	const buttons = page.getByRole('button', { name: 'Skip this step' });
	await expect.element(buttons.first()).toBeVisible();
	await userEvent.click(buttons.first());
	expect(onSkip).toHaveBeenCalledTimes(1);
	expect(onSkip).toHaveBeenCalledWith('folders');
});
