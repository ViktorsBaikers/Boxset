// The theme contract: this browser defaults to dark, Light and Follow system survive
// a reload, Follow system tracks the OS scheme without a reload, an unknown stored
// value falls back to dark, the stored value is the enum alone, and the last writer
// wins. Theme labels come from the English catalogue; setup keeps its English text.
import axe from 'axe-core';
import { createRawSnippet, tick } from 'svelte';
import { afterAll, afterEach, beforeEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import '../app.css';
import Shell from './shell/Shell.svelte';
import { readThemeChoice, writeThemeChoice } from './theme';
import { m } from '../../.svelte-kit/paraglide/messages.js';
import en from '../../messages/en.json';
import type * as Messages from '../../.svelte-kit/paraglide/messages.js';

const catalogueOverrides = vi.hoisted(() => ({}) as Record<string, string>);

// Pass-through to the real catalogue; the perturbation case overrides one key and a
// fresh Shell instance reads it, proving the control renders keys rather than literals.
vi.mock('../../.svelte-kit/paraglide/messages.js', async (importOriginal) => {
	const actual = await importOriginal<typeof Messages>();
	return {
		m: new Proxy(actual.m, {
			get: (target, key) => {
				const name = String(key);
				if (name in catalogueOverrides) return () => catalogueOverrides[name];
				return target[name as keyof typeof target];
			}
		})
	};
});

// The OS scheme is the one input the test document cannot receive from the host, so
// the scheme query is a stub the test flips; every other query stays native.
const scheme = vi.hoisted(() => {
	const native = window.matchMedia.bind(window);
	const state = { dark: false };
	const listeners = new Set<EventListener>();
	const stub = {
		media: '(prefers-color-scheme: dark)',
		get matches() {
			return state.dark;
		},
		addEventListener: (_type: string, listener: EventListener) => listeners.add(listener),
		removeEventListener: (_type: string, listener: EventListener) => listeners.delete(listener)
	};
	window.matchMedia = (query: string) =>
		query === '(prefers-color-scheme: dark)' ? (stub as unknown as MediaQueryList) : native(query);
	return {
		state,
		change(dark: boolean) {
			state.dark = dark;
			for (const listener of listeners) listener(new Event('change'));
		},
		restore() {
			window.matchMedia = native;
		}
	};
});

// The gate lines print only when every test in this file passed.
let everyTestPassed = true;
beforeEach(async () => {
	localStorage.removeItem('boxset.theme');
	delete document.documentElement.dataset.theme;
	scheme.state.dark = false;
	await page.viewport(1280, 720);
});
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
	localStorage.removeItem('boxset.theme');
	delete document.documentElement.dataset.theme;
	for (const key of Object.keys(catalogueOverrides)) delete catalogueOverrides[key];
});
afterAll(() => {
	scheme.restore();
	if (everyTestPassed) {
		console.log('GATE AC-003 dark');
		console.log('GATE AC-004 reload');
	}
});

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: WCAG_TAGS }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

const children = createRawSnippet(() => ({ render: () => '<p>Home panel</p>' }));

async function renderShell() {
	await render(Shell, { props: { open: true, children } });
}

// DESIGN.md ground token: light-dark(#f6f5f2, #111015).
const DARK_GROUND = 'rgb(17, 16, 21)';
const LIGHT_GROUND = 'rgb(246, 245, 242)';

function expectApplied(theme: 'dark' | 'light') {
	expect(document.documentElement.dataset.theme).toBe(theme);
	expect(getComputedStyle(document.documentElement).colorScheme).toBe(theme);
	expect(getComputedStyle(document.body).backgroundColor).toBe(
		theme === 'dark' ? DARK_GROUND : LIGHT_GROUND
	);
}

function themeTrigger() {
	return page.getByRole('combobox', { name: 'Theme', exact: false });
}

async function choose(label: string) {
	await userEvent.click(themeTrigger());
	await userEvent.click(page.getByRole('option', { name: label, exact: true }));
}

test('a browser with no stored theme renders the shell dark', async () => {
	await renderShell();
	expect(localStorage.getItem('boxset.theme')).toBeNull();
	expectApplied('dark');
	expect(
		page.getByRole('banner').getByRole('combobox', { name: 'Theme', exact: false }).elements()
	).toHaveLength(1);
	await expectNoAxeViolation();
});

test('Light survives a reload on this browser', async () => {
	await renderShell();
	await choose('Light');
	expect(localStorage.getItem('boxset.theme')).toBe('light');
	expectApplied('light');
	await cleanup();
	await renderShell();
	expectApplied('light');
	expect(themeTrigger().element().textContent).toContain('Light');
});

test('Follow system tracks the OS scheme without a reload', async () => {
	await renderShell();
	await choose('Follow system');
	expect(localStorage.getItem('boxset.theme')).toBe('system');
	expectApplied('light');
	scheme.change(true);
	await tick();
	expectApplied('dark');
	scheme.change(false);
	await tick();
	expectApplied('light');
});

test('Dark returns when selected', async () => {
	await renderShell();
	await choose('Light');
	expectApplied('light');
	await choose('Dark');
	expect(localStorage.getItem('boxset.theme')).toBe('dark');
	expectApplied('dark');
});

test('an unknown stored value renders dark', async () => {
	localStorage.setItem('boxset.theme', 'neon');
	await renderShell();
	expect(readThemeChoice()).toBe('dark');
	expectApplied('dark');
});

test('the stored value is the theme enum alone', async () => {
	await renderShell();
	await choose('Light');
	expect(localStorage.getItem('boxset.theme')).toBe('light');
	expect(Object.keys(localStorage)).toEqual(['boxset.theme']);
	await choose('Follow system');
	expect(localStorage.getItem('boxset.theme')).toBe('system');
	expect(Object.keys(localStorage)).toEqual(['boxset.theme']);
});

test('two writers leave the last enum', async () => {
	writeThemeChoice('light');
	writeThemeChoice('dark');
	expect(readThemeChoice()).toBe('dark');
	expect(localStorage.getItem('boxset.theme')).toBe('dark');
	await renderShell();
	expectApplied('dark');
});

test('the theme control is keyboard operable', async () => {
	await renderShell();
	themeTrigger().element().focus();
	await userEvent.keyboard('{Enter}');
	await expect.element(page.getByRole('listbox')).toBeVisible();
	await userEvent.keyboard('{ArrowDown}{Enter}');
	expect(localStorage.getItem('boxset.theme')).toBe('light');
	expectApplied('light');
	await userEvent.keyboard('{Enter}');
	await expect.element(page.getByRole('listbox')).toBeVisible();
	await userEvent.keyboard('{Escape}');
	await expect.element(page.getByRole('listbox')).not.toBeInTheDocument();
	await expectNoAxeViolation();
});

test('the theme control stays reachable at phone width', async () => {
	await page.viewport(390, 844);
	await renderShell();
	await expect.element(themeTrigger()).toBeVisible();
	await choose('Light');
	expectApplied('light');
});

test('every theme string renders its catalogue value', async () => {
	await renderShell();
	expect(themeTrigger().element().textContent).toContain(en.shell_theme_dark);
	expect(themeTrigger().element().getAttribute('aria-label')).toBe(
		`${en.shell_theme_label}: ${en.shell_theme_dark}`
	);
	await userEvent.click(themeTrigger());
	for (const key of ['shell_theme_dark', 'shell_theme_light', 'shell_theme_system'] as const) {
		expect(page.getByRole('option', { name: en[key], exact: true }).elements()).toHaveLength(1);
		expect(m[key]()).toBe(en[key]);
	}
	expect(m.shell_theme_label()).toBe(en.shell_theme_label);
});

test('a changed catalogue value changes the theme labels', async () => {
	const sentinel = (key: string) => `perturbed-${key}`;
	const keys = [
		'shell_theme_label',
		'shell_theme_dark',
		'shell_theme_light',
		'shell_theme_system'
	] as const;
	for (const key of keys) catalogueOverrides[key] = sentinel(key);
	await renderShell();
	const trigger = page.getByRole('combobox', {
		name: sentinel('shell_theme_label'),
		exact: false
	});
	expect(trigger.element().textContent).toContain(sentinel('shell_theme_dark'));
	expect(trigger.element().getAttribute('aria-label')).toBe(
		`${sentinel('shell_theme_label')}: ${sentinel('shell_theme_dark')}`
	);
	await userEvent.click(trigger);
	for (const key of keys.slice(1)) {
		expect(page.getByRole('option', { name: sentinel(key), exact: true }).elements()).toHaveLength(
			1
		);
	}
	await userEvent.click(page.getByRole('option', { name: sentinel('shell_theme_light') }));
	expect(localStorage.getItem('boxset.theme')).toBe('light');
	expectApplied('light');
});

test('a storage read failure still renders dark without an unhandled error', async () => {
	const getItem = Storage.prototype.getItem;
	Storage.prototype.getItem = () => {
		throw new Error('storage unavailable');
	};
	try {
		await renderShell();
		expectApplied('dark');
		expect(readThemeChoice()).toBe('dark');
	} finally {
		Storage.prototype.getItem = getItem;
	}
});

test('the light-theme focus ring stays visible on the rail', async () => {
	await renderShell();
	await choose('Light');
	(document.activeElement as HTMLElement | null)?.blur();
	await userEvent.tab();
	await userEvent.tab();
	const rail = page.getByRole('complementary', { name: 'Main navigation' });
	const lockup = page.getByRole('button', { name: 'Boxset home' });
	await expect.element(lockup).toHaveFocus();
	const ring = getComputedStyle(lockup.element()).outlineColor;
	expect(ring).not.toBe(getComputedStyle(rail.element()).backgroundColor);
	expect(ring).toBe('rgb(246, 245, 242)');
});

test('setup and sign-in keep their English catalogue text', () => {
	const preserved: Record<string, string> = {
		app_name: 'Boxset',
		loading_status: 'Loading Boxset…',
		setup_title: 'Create the first admin',
		setup_submit: 'Create admin',
		setup_token_label: 'Setup token',
		setup_username_label: 'Username',
		setup_password_label: 'Password',
		setup_credential_invalid:
			'That setup token is not valid. Print it again with the command above and paste the whole token.',
		session_sign_in: 'Sign in',
		session_wrong_credentials: 'The username or password is incorrect. Try again.',
		session_required: 'Sign in to check this Boxset.',
		session_denied: 'You do not have permission to view this information.',
		session_ready: 'Boxset is ready.',
		session_starting: 'Boxset is starting. Wait a moment, then retry.',
		session_recovering: 'Boxset is recovering. Check the server before trying again.',
		session_draining: 'Boxset is stopping. Wait for it to restart before signing in.'
	};
	const catalogue = m as unknown as Record<string, (params?: Record<string, string>) => string>;
	for (const [key, text] of Object.entries(preserved)) {
		expect(en[key as keyof typeof en], key).toBe(text);
		expect(catalogue[key](), key).toBe(text);
	}
	for (const [key, value] of Object.entries(en)) {
		if (value.includes('{')) continue;
		expect(catalogue[key](), key).toBe(value);
	}
	expect(catalogue.setup_created_message({ username: 'owner' })).toBe(
		'owner is the admin of this Boxset. Sign in with this username and password.'
	);
});
