// The shell's reduced-motion contract: the rail, phone tab, and health chip transitions
// are off when the user prefers reduced motion, the default motion stays, and the
// laboratory fling sample is never presented as this user's motion.
import { createRawSnippet } from 'svelte';
import { afterAll, afterEach, beforeEach, expect, test, vi } from 'vitest';
import { cdp, page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import '../../app.css';
import Shell from './Shell.svelte';

const motion = cdp();

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	globalThis.fetch = async (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (path === '/api/v1/system/status')
			return Response.json(
				{ version: 'test', schemaVersion: 4, restoreEpoch: 1, state: 'ready' },
				{ headers: { 'Cache-Control': 'no-store' } }
			);
		return original(...args);
	};
	return {
		restore: () => {
			globalThis.fetch = original;
		}
	};
});

// The gate line prints only when every test in this file passed.
let everyTestPassed = true;
beforeEach(() => {
	Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => true });
	Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
});
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
	await motion.send('Emulation.setEmulatedMedia', {
		features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }]
	});
	Reflect.deleteProperty(navigator, 'onLine');
	Reflect.deleteProperty(document, 'visibilityState');
});
afterAll(() => {
	http.restore();
	if (everyTestPassed) console.log('GATE AC-007 motion-none');
});

test('rail, phone tab, and chip transitions do not run under reduced motion', async () => {
	await motion.send('Emulation.setEmulatedMedia', {
		features: [{ name: 'prefers-reduced-motion', value: 'reduce' }]
	});
	await page.viewport(1280, 720);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div>Panel</div>' }))
		}
	});
	const railButtons = page.getByRole('navigation', { name: 'Primary' }).getByRole('button');
	expect(getComputedStyle(railButtons.first().element()).transitionProperty).toBe('none');
	const chip = document.querySelector('.health-chip');
	expect(chip).not.toBeNull();
	expect(getComputedStyle(chip!).transitionProperty).toBe('none');

	await cleanup();
	await page.viewport(390, 844);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div>Panel</div>' }))
		}
	});
	const tabs = page.getByRole('navigation', { name: 'Sections' });
	await expect.element(tabs).toBeVisible();
	expect(getComputedStyle(tabs.getByRole('button').first().element()).transitionProperty).toBe(
		'none'
	);
});

test('the default motion still transitions the rail and tabs', async () => {
	await motion.send('Emulation.setEmulatedMedia', {
		features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }]
	});
	await page.viewport(1280, 720);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div>Panel</div>' }))
		}
	});
	const railButtons = page.getByRole('navigation', { name: 'Primary' }).getByRole('button');
	expect(getComputedStyle(railButtons.first().element()).transitionProperty).not.toBe('none');

	await cleanup();
	await page.viewport(390, 844);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div>Panel</div>' }))
		}
	});
	const tabs = page.getByRole('navigation', { name: 'Sections' });
	await expect.element(tabs).toBeVisible();
	expect(getComputedStyle(tabs.getByRole('button').first().element()).transitionProperty).not.toBe(
		'none'
	);
});

test('the laboratory fling is never part of the shell', async () => {
	await motion.send('Emulation.setEmulatedMedia', {
		features: [{ name: 'prefers-reduced-motion', value: 'reduce' }]
	});
	await page.viewport(1280, 720);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div>Panel</div>' }))
		}
	});
	expect(document.querySelector('[data-testid="spike-lab"]')).toBeNull();
});
