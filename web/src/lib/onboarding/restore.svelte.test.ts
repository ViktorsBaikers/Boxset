import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Restore from './restore.svelte';
import type { RecoveryScope } from '../api';

afterEach(async () => {
	await cleanup();
});

function scope(overrides: Partial<RecoveryScope> = {}): RecoveryScope {
	const day = Date.UTC(2026, 0, 15) / 1000;
	const item = (id: number, status: string) => ({
		id,
		titleId: id * 10,
		status,
		reasonCode: '',
		bucket: 'checked' as const,
		createdAt: day,
		updatedAt: day
	});
	return {
		restoreEpoch: 1,
		mode: 'current',
		checked: [item(7, 'requested')],
		excluded: [item(8, 'cancelled')],
		unknown: [item(9, 'requested')],
		...overrides
	};
}

test('ordinary restart shows current scope with no choice and no renewed permission', async () => {
	const onChoose = vi.fn();
	await render(Restore, { props: { scope: scope(), onChoose } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Current requests — no restore choice needed. Nothing was renewed.');
	expect(text).toContain('2026-01-15');
	// No confirm button and no per-item toggle in current mode.
	const buttons = [...document.querySelectorAll('button')];
	expect(buttons).toHaveLength(0);
	expect(onChoose).not.toHaveBeenCalled();
});

test('historical restore offers dated choice; unknown stays unmovable', async () => {
	const onChoose = vi.fn();
	await render(Restore, {
		props: { scope: scope({ mode: 'historical', restoreEpoch: 2 }), onChoose }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Restored requests from before the latest restore.');
	// Exactly one toggle (the checked item) plus the confirm button.
	const buttons = [...document.querySelectorAll('button')];
	expect(buttons.map((b) => b.textContent?.trim())).toContain('Exclude from checked');
	expect(buttons.map((b) => b.textContent?.trim())).toContain('Confirm this scope');
	buttons.find((b) => b.textContent?.includes('Exclude from checked'))?.click();
	buttons.find((b) => b.textContent?.includes('Confirm this scope'))?.click();
	expect(onChoose).toHaveBeenCalledTimes(1);
	expect(onChoose).toHaveBeenCalledWith({
		restoreEpoch: 2,
		checkedIds: [],
		excludedIds: [8, 7],
		unknownIds: [9]
	});
});

test('denied and unavailable read as faults, never as an empty scope', async () => {
	await render(Restore, { props: { denied: true } });
	expect(document.body.textContent ?? '').toContain('Only an Admin can review household recovery.');
	await cleanup();
	await render(Restore, { props: { unavailable: true } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('The recovery scope could not be loaded.');
	expect(text).not.toContain('No requests to review.');
});

test('busy disables the historical confirm action', async () => {
	await render(Restore, {
		props: { scope: scope({ mode: 'historical', restoreEpoch: 2 }), busy: true, onChoose: () => {} }
	});
	const confirm = [...document.querySelectorAll('button')].find((b) =>
		b.textContent?.includes('Confirming')
	);
	expect((confirm as HTMLButtonElement).disabled).toBe(true);
});
