import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import ImportRecovery from './import-recovery.svelte';
import type { PublicationEvidence } from './import-recovery.svelte';

afterEach(async () => {
	await cleanup();
});

function evidence(overrides: Partial<PublicationEvidence> = {}): PublicationEvidence {
	return {
		state: 'verified',
		destinationPath: 'Movies/Film/Film.mkv',
		receiptId: 41,
		selectedCount: 1,
		publishedCount: 1,
		...overrides
	};
}

test('no evidence reads unchecked, never finished', async () => {
	await render(ImportRecovery, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('No publication has been checked yet');
	expect(text).not.toContain('Published and verified');
});

test('verified completion requires the retained receipt and destination', async () => {
	await render(ImportRecovery, { props: { evidence: evidence() } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Published and verified.');
	expect(text).toContain('Movies/Film/Film.mkv');
	expect(text).toContain('41');
});

test('a verified claim without a receipt reads not finished', async () => {
	await render(ImportRecovery, {
		props: { evidence: evidence({ receiptId: 0 }), onRecover: () => {} }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Not verified yet — not finished.');
	expect(text).not.toContain('Published and verified.');
});

test('partial scope names counts and blocker, one targeted action only', async () => {
	const onRecover = vi.fn();
	await render(ImportRecovery, {
		props: {
			evidence: evidence({
				state: 'partial',
				receiptId: undefined,
				selectedCount: 3,
				publishedCount: 1,
				blocker: 'space'
			}),
			onRecover
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Partly finished');
	expect(text).toContain('1 / 3');
	expect(text).toContain('space');
	const button = document.querySelector('button');
	expect(button?.textContent).toContain('Resume only the unfinished part');
	button?.click();
	// The component offers the action once per click; the owner
	// charges it exactly once for the exact scope.
	expect(onRecover).toHaveBeenCalledTimes(1);
});

test('busy disables the targeted action', async () => {
	await render(ImportRecovery, {
		props: {
			evidence: evidence({ state: 'reconciling', receiptId: undefined }),
			busy: true,
			onRecover: () => {}
		}
	});
	const button = document.querySelector('button');
	expect(button?.textContent).toContain('Resume only the unfinished part');
	expect((button as HTMLButtonElement).disabled).toBe(true);
	expect(document.body.textContent ?? '').toContain('Checking what already happened');
});
