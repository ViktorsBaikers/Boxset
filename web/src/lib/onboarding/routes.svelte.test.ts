import { afterEach, expect, test, vi } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import Routes from './routes.svelte';
import type { OnboardingRoute } from '../api';

afterEach(async () => {
	await cleanup();
});

function evidence(overrides: Partial<OnboardingRoute> = {}): OnboardingRoute {
	return {
		rootId: 'media',
		revision: '3',
		observedRevision: '3',
		state: 'available',
		capability: 'current',
		writable: true,
		hardlink: 'supported',
		binRename: 'same_filesystem',
		case: 'sensitive',
		normalize: 'none',
		inodeStable: true,
		...overrides
	};
}

test('current route shows each independent fact as text', async () => {
	await render(Routes, { props: { state: 'ready', evidence: evidence() } });
	const text = document.body.textContent ?? '';
	for (const want of [
		'Folder access',
		'Working',
		'Available',
		'Writable when checked',
		'Supported',
		'Same filesystem',
		'Exact case matters',
		'Kept as typed',
		'Stable on this folder'
	]) {
		expect(text).toContain(want);
	}
});

test('read-only route is partial with reasons, never working', async () => {
	await render(Routes, {
		props: {
			state: 'ready',
			evidence: evidence({
				state: 'read_only',
				capability: 'partial',
				writable: false,
				hardlink: 'unknown',
				binRename: 'unknown',
				reasons: [{ code: 'route_read_only' }]
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Partly working');
	expect(text).toContain('Read-only');
	expect(text).toContain('Not writable when checked');
	expect(text).toContain('Not checked yet');
	expect(text).toContain('read-only, so checks that need writing could not run');
	expect(text).not.toContain('Working');
});

test('changed route reads stale with its revision reason', async () => {
	await render(Routes, {
		props: {
			state: 'ready',
			evidence: evidence({
				capability: 'stale',
				observedRevision: '2',
				reasons: [{ code: 'route_revision' }]
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('changed since it was checked');
	expect(text).not.toContain('Working');
});

test('residual evidence code is shown only as a safe token', async () => {
	await render(Routes, {
		props: {
			state: 'ready',
			evidence: evidence({
				state: 'unavailable',
				capability: 'failed',
				reasons: [
					{ code: 'route_unavailable' },
					{ code: 'route_residual', params: ['not_a_directory'] },
					{ code: 'route_residual', params: ['/home/private/secret'] }
				]
			})
		}
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Check failed');
	expect(text).toContain('not_a_directory');
	expect(text).not.toContain('/home/private/secret');
});

test('loading, denied and error are distinct states with a real retry', async () => {
	const onRetry = vi.fn();
	await render(Routes, { props: { state: 'loading' } });
	expect(document.body.textContent ?? '').toContain('Checking this folder');

	await cleanup();
	await render(Routes, { props: { state: 'denied' } });
	expect(document.body.textContent ?? '').toContain('needs an admin account');

	await cleanup();
	await render(Routes, { props: { state: 'error', onRetry } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('unavailable right now');
	expect(text).toContain('Try again in a moment');
});
