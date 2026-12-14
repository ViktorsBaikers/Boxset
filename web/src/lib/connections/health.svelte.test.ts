// The health surface in words, not colour: a degraded overall label,
// the failed destination's own state, a usable local inventory and
// advancing independent work are all named in text.
import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Health from './health.svelte';
import type { ConnectionHealth } from '../api';

const api = vi.hoisted(() => ({
	connectionsHealth: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		connectionsHealth: api.connectionsHealth
	};
});

afterEach(async () => {
	await cleanup();
	api.connectionsHealth.mockReset();
});

const degraded: ConnectionHealth = {
	overall: 'degraded',
	localInventoryUsable: true,
	independentWorkAdvances: true,
	failedDestinations: 1,
	dependencies: [
		{ key: 'local-inventory', kind: 'local-inventory', state: 'available' },
		{ key: 'destination:1', name: 'Front desk', kind: 'destination', state: 'available' },
		{
			key: 'destination:2',
			name: 'Cellar hook',
			kind: 'destination',
			state: 'failed',
			reason: 'http_500'
		}
	]
};

test('degraded health names the failed destination and usable inventory', async () => {
	api.connectionsHealth.mockResolvedValue(degraded);
	await render(Health);
	await expect.element(page.getByText(/Degraded/)).toBeVisible();
	await expect.element(page.getByText('Cellar hook')).toBeVisible();
	await expect.element(page.getByText('Failed')).toBeVisible();
	await expect.element(page.getByText(/Local inventory usable/)).toBeVisible();
	await expect.element(page.getByText(/Independent work advancing/)).toBeVisible();
	await expect.element(page.getByText(/Failed destinations: 1/)).toBeVisible();
});

test('operational health says so plainly', async () => {
	api.connectionsHealth.mockResolvedValue({
		...degraded,
		overall: 'operational',
		failedDestinations: 0,
		dependencies: degraded.dependencies.slice(0, 2)
	});
	await render(Health);
	await expect.element(page.getByText('All destinations operational')).toBeVisible();
	await expect.element(page.getByText('Available').first()).toBeVisible();
});
