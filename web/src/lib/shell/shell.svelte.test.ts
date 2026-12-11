// The shell's contract: a ready session mounts the chrome, the search stub and the
// unbuilt destinations send no search or list request, every visible string comes
// from the English catalogue, and shell navigation never restarts the one shared
// stream. Setup and sign-in keep their current English outcomes.
import axe from 'axe-core';
import { createRawSnippet, type Snippet } from 'svelte';
import { afterAll, afterEach, beforeEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/+page.svelte';
import Shell from './Shell.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import en from '../../../messages/en.json';
import type { Session, Status } from '../api';
import { leaveEvents } from '../events/client';
import type * as Messages from '../../../.svelte-kit/paraglide/messages.js';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

const route = vi.hoisted(() => ({ url: new URL('http://localhost/') }));

vi.mock('$app/state', () => ({
	page: {
		params: {},
		get url() {
			return route.url;
		}
	}
}));

const catalogueOverrides = vi.hoisted(() => ({}) as Record<string, string>);

// Pass-through to the real catalogue; the perturbation case overrides one key and a
// fresh Shell instance reads it, proving the chrome renders keys rather than literals.
vi.mock('../../../.svelte-kit/paraglide/messages.js', async (importOriginal) => {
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

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch } = {};
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && (path.endsWith('/ping') || path.includes('/api/')))
			return fixture.handle(...args);
		return original(...args);
	};
	return {
		fixture,
		restore: () => {
			globalThis.fetch = original;
		}
	};
});

// The shared stream's transport, observed at the browser boundary: how many shared
// workers this tab builds, and the confirm/leave/stop messages it sends. The test
// document cannot start a real shared worker, so each construction hands back a
// MessageChannel port whose sends are recorded.
const stream = vi.hoisted(() => {
	const Native = globalThis.SharedWorker;
	const state = { workers: 0, messages: [] as unknown[], workerPorts: [] as MessagePort[] };
	class CountingWorker {
		port: MessagePort;
		constructor() {
			state.workers++;
			const channel = new MessageChannel();
			this.port = channel.port1;
			state.workerPorts.push(channel.port2);
			const post = this.port.postMessage.bind(this.port);
			this.port.postMessage = (message: unknown) => {
				state.messages.push(message);
				post(message);
			};
		}
	}
	return {
		state,
		install: () => {
			globalThis.SharedWorker = CountingWorker as unknown as typeof SharedWorker;
		},
		restore: () => {
			globalThis.SharedWorker = Native;
		}
	};
});

// The gate lines print only when every test in this file passed.
let everyTestPassed = true;
beforeEach(async () => {
	// The dev container is network-none, so Chromium reports this tab offline and the
	// access query stays disabled until it is told online and visible. The rail
	// assertions expect the desktop viewport, so start every case there.
	Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => true });
	Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
	await page.viewport(1280, 720);
	stream.install();
	// The stream client keeps one confirmation for the whole document; drop this tab's
	// prior confirmation so each case observes its own, then clear the recorded sends.
	leaveEvents();
	stream.state.messages.length = 0;
});
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
	stream.restore();
	http.fixture.handle = undefined;
	calls.length = 0;
	route.url = new URL('http://localhost/');
	Reflect.deleteProperty(navigator, 'onLine');
	Reflect.deleteProperty(document, 'visibilityState');
	await page.viewport(1280, 720);
});
afterAll(() => {
	http.restore();
	if (everyTestPassed) {
		console.log('GATE AC-008 catalogue');
		console.log('GATE AC-016 no-search');
		console.log('GATE AC-017 unavailable');
		console.log('GATE AC-018 setup-signin');
		console.log('GATE AC-019 one-client');
	}
});

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: WCAG_TAGS }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

const session: Session = {
	user: {
		id: 1,
		username: 'shelf-owner',
		role: 'admin',
		revision: 1,
		disabled: false,
		createdAt: '2026-10-24T00:00:00Z'
	},
	rights: ['status:read'],
	credential: 'cookie',
	installId: 'aaaaaaaaaaaa',
	restoreEpoch: 1,
	expiresAt: '2099-01-01T00:00:00Z',
	localBypassEnabled: false,
	canLogout: true
};
const snapshot: Status = {
	state: 'ready',
	version: 'test',
	schemaVersion: 4,
	restoreEpoch: 1,
	startedAt: '2026-10-24T00:00:00Z',
	timings: { migrationMs: 0, recoveryMs: 0 },
	goMemLimitBytes: 1048576,
	goroutines: 1
};

const calls: string[] = [];
const confirmationPaths = ['/ping', '/api/v1/session', '/api/v1/system/status'];

// Any request outside the confirmation trio throws, so a stub or tab that reaches
// for a list or search API fails the test instead of passing silently.
function readyHTTP() {
	http.fixture.handle = async (input) => {
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		calls.push(path);
		if (path === '/ping')
			return new Response('ok', {
				headers: { 'X-Boxset-State': 'ready', 'Cache-Control': 'no-store' }
			});
		if (path === '/api/v1/session')
			return Response.json(session, { headers: { 'Cache-Control': 'no-store' } });
		if (path === '/api/v1/system/status') return Response.json(snapshot);
		throw new Error(`unexpected request: ${path}`);
	};
}

async function renderShell() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect
		.element(page.getByRole('status').filter({ hasText: 'Boxset is ready.' }))
		.toHaveTextContent('Boxset is ready.');
}

function expectNoNewRequests(since: number) {
	expect(calls.length).toBe(since);
	expect(calls.every((path) => confirmationPaths.includes(path))).toBe(true);
}

function isConfirm(message: unknown): boolean {
	return typeof message === 'object' && message !== null && 'confirm' in message;
}

function isStreamLoss(message: unknown): boolean {
	if (typeof message !== 'object' || message === null) return false;
	return (
		('stop' in message && message.stop === true) || ('leave' in message && message.leave === true)
	);
}

test('a ready session shows the rail lockup, the search control and the five destinations', async () => {
	readyHTTP();
	await renderShell();
	await expect.element(page.getByRole('complementary', { name: 'Main navigation' })).toBeVisible();
	expect(
		getComputedStyle(page.getByRole('complementary', { name: 'Main navigation' }).element()).width
	).toBe('232px');
	await expect.element(page.getByRole('button', { name: 'Boxset home' })).toBeVisible();
	const nav = page.getByRole('navigation', { name: 'Primary' });
	await expect.element(nav).toBeVisible();
	for (const name of ['Home', 'Library', 'Search', 'Activity', 'More']) {
		await expect.element(nav.getByRole('button', { name, exact: true })).toBeVisible();
	}
	await expect.element(nav.getByRole('link', { name: 'Series', exact: true })).toBeVisible();
	await expect
		.element(nav.getByRole('link', { name: 'Series', exact: true }))
		.toHaveAttribute('href', '/series');
	await expect
		.element(page.getByRole('button', { name: 'Open search', exact: false }))
		.toBeVisible();
	await expectNoAxeViolation();
});

test('a refused session keeps the sign-in outcome outside the shell', async () => {
	http.fixture.handle = async (input) => {
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		calls.push(path);
		if (path === '/ping') return new Response('ok', { headers: { 'X-Boxset-State': 'ready' } });
		if (path === '/api/v1/session')
			return Response.json({ status: 401, code: 'unauthenticated' }, { status: 401 });
		throw new Error(`unexpected request: ${path}`);
	};
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect.element(page.getByRole('status')).toHaveTextContent('Sign in to check this Boxset.');
	await expect
		.element(page.getByRole('link', { name: 'Sign in' }))
		.toHaveAttribute('href', '/sign-in');
	expect(page.getByRole('complementary').elements()).toHaveLength(0);
	expect(page.getByRole('button', { name: 'Open search' }).elements()).toHaveLength(0);
	expect(calls).toEqual(['/ping', '/api/v1/session']);
});

test('a starting lifecycle keeps the public state outside the shell', async () => {
	http.fixture.handle = async (input) => {
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		calls.push(path);
		if (path === '/ping') return new Response('ok', { headers: { 'X-Boxset-State': 'starting' } });
		throw new Error(`unexpected request: ${path}`);
	};
	await render(Layout, { props: { children: Page as unknown as Snippet } });
	await expect
		.element(page.getByRole('status'))
		.toHaveTextContent('Boxset is starting. Wait a moment, then retry.');
	expect(page.getByRole('complementary').elements()).toHaveLength(0);
	expect(calls).toEqual(['/ping']);
});

test('the search control opens the stub and sends no search request', async () => {
	readyHTTP();
	await renderShell();
	const since = calls.length;
	const trigger = page.getByRole('button', { name: 'Open search', exact: false });
	await userEvent.click(trigger);
	const stub = page.getByRole('dialog', { name: 'Search' });
	await expect.element(stub).toBeVisible();
	await expect.element(stub.getByText(m.shell_stub_message())).toBeVisible();
	// The scrim must cover the viewport: a zero-step inset utility that never compiles
	// would leave it 0×0 with no click surface.
	const overlay = document.querySelector('.bg-scrim');
	expect(overlay).not.toBeNull();
	expect(getComputedStyle(overlay as HTMLElement).inset).toBe('0px');
	const box = (overlay as HTMLElement).getBoundingClientRect();
	expect(box.width).toBe(1280);
	expect(box.height).toBe(720);
	await expectNoAxeViolation();
	await userEvent.click(page.getByRole('button', { name: 'Close' }));
	await expect.element(stub).not.toBeInTheDocument();
	await expect.poll(() => document.activeElement).toBe(trigger.element());
	expectNoNewRequests(since);
});

test('the named key combination opens the stub and Escape closes it without a query', async () => {
	readyHTTP();
	await renderShell();
	const since = calls.length;
	await userEvent.keyboard('{Meta>}k{/Meta}');
	const stub = page.getByRole('dialog', { name: 'Search' });
	await expect.element(stub).toBeVisible();
	await userEvent.keyboard('{Escape}');
	await expect.element(stub).not.toBeInTheDocument();
	await userEvent.keyboard('{Control>}k{/Control}');
	await expect.element(stub).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Close' }));
	await expect.element(stub).not.toBeInTheDocument();
	await userEvent.keyboard('{Meta>}{Shift>}k{/Shift}{/Meta}');
	expect(page.getByRole('dialog', { name: 'Search' }).elements()).toHaveLength(0);
	await userEvent.keyboard('{Control>}{Shift>}k{/Shift}{/Control}');
	expect(page.getByRole('dialog', { name: 'Search' }).elements()).toHaveLength(0);
	expectNoNewRequests(since);
});

test('Library, Search, Activity and More keep the shell, explain themselves and call no API', async () => {
	readyHTTP();
	await renderShell();
	const since = calls.length;
	for (const name of ['Library', 'Search', 'Activity', 'More']) {
		await userEvent.click(
			page.getByRole('navigation', { name: 'Primary' }).getByRole('button', { name, exact: true })
		);
		await expect
			.element(page.getByRole('heading', { name: `${name} is not part of this version` }))
			.toBeVisible();
		await expect.element(page.getByText(m.shell_unavailable_message())).toBeVisible();
		await expect
			.element(page.getByRole('complementary', { name: 'Main navigation' }))
			.toBeVisible();
		await expect
			.element(page.getByRole('button', { name: 'Open search', exact: false }))
			.toBeVisible();
		expect(
			page.getByRole('status').filter({ hasText: 'Boxset is ready.' }).elements()
		).toHaveLength(0);
	}
	await expectNoAxeViolation();
	expectNoNewRequests(since);
	await userEvent.click(
		page.getByRole('navigation', { name: 'Primary' }).getByRole('button', {
			name: 'Home',
			exact: true
		})
	);
	await expect
		.element(page.getByRole('status').filter({ hasText: 'Boxset is ready.' }))
		.toHaveTextContent('Boxset is ready.');
	expect(
		page.getByRole('heading', { name: 'More is not part of this version' }).elements()
	).toHaveLength(0);
	expectNoNewRequests(since);
});

test('at 390×844 the rail is absent and the five tabs swap the panel without a request', async () => {
	await page.viewport(390, 844);
	readyHTTP();
	await renderShell();
	expect(page.getByRole('complementary').elements()).toHaveLength(0);
	const tabs = page.getByRole('navigation', { name: 'Sections' });
	await expect.element(tabs).toBeVisible();
	expect(tabs.element().getBoundingClientRect().bottom).toBeCloseTo(844, 0);
	for (const name of ['Home', 'Library', 'Search', 'Activity', 'More']) {
		await expect.element(tabs.getByRole('button', { name, exact: true })).toBeVisible();
	}
	const since = calls.length;
	await userEvent.click(tabs.getByRole('button', { name: 'Library', exact: true }));
	await expect
		.element(page.getByRole('heading', { name: 'Library is not part of this version' }))
		.toBeVisible();
	const trigger = page.getByRole('button', { name: 'Open search', exact: false });
	await expect.element(trigger).toBeVisible();
	// The hint is hidden at phone width but stays in the accessible name.
	expect(trigger.element().getAttribute('aria-label')).toContain(m.shell_search_hint());
	expect(
		(trigger.element().querySelector('kbd') as HTMLElement).getBoundingClientRect().width
	).toBe(0);
	await expectNoAxeViolation();
	expectNoNewRequests(since);
	await userEvent.click(tabs.getByRole('button', { name: 'Home', exact: true }));
	await expect
		.element(page.getByRole('status').filter({ hasText: 'Boxset is ready.' }))
		.toHaveTextContent('Boxset is ready.');
});

test('the first Tab focuses the skip link and Enter moves focus to the shell content', async () => {
	readyHTTP();
	await renderShell();
	const link = page.getByRole('link', { name: 'Skip to content' });
	// sr-only keeps a 1px box until focus reveals the link.
	expect(link.element().getBoundingClientRect().width).toBeLessThanOrEqual(1);
	await userEvent.tab();
	await expect.element(link).toHaveFocus();
	const box = link.element().getBoundingClientRect();
	expect(box.width).toBeGreaterThan(8);
	expect(box.height).toBeGreaterThan(8);
	await userEvent.keyboard('{Enter}');
	expect(document.activeElement?.id).toBe('shell-content');
});

test('at 834×1112 the rail compacts and keeps its accessible names', async () => {
	await page.viewport(834, 1112);
	readyHTTP();
	await renderShell();
	await expect.element(page.getByRole('complementary', { name: 'Main navigation' })).toBeVisible();
	expect(
		getComputedStyle(page.getByRole('complementary', { name: 'Main navigation' }).element()).width
	).toBe('72px');
	const chip = page.getByRole('status', { name: m.shell_health_label() });
	await expect.element(chip).toBeVisible();
	const word = chip.element().querySelector('[data-health-word]') as HTMLElement;
	expect(word.textContent?.trim()).toBe('ready');
	// Tailwind sr-only keeps a 1px box, so a non-zero width is no proof the
	// compact word is rendered visibly.
	expect(word.getBoundingClientRect().height).toBeGreaterThanOrEqual(8);
	await expect.element(page.getByRole('button', { name: 'Boxset home' })).toBeVisible();
	const nav = page.getByRole('navigation', { name: 'Primary' });
	for (const name of ['Home', 'Library', 'Search', 'Activity', 'More']) {
		await expect.element(nav.getByRole('button', { name, exact: true })).toBeVisible();
	}
	expect(page.getByRole('navigation', { name: 'Sections' }).elements()).toHaveLength(0);
	await expectNoAxeViolation();
});

test('the rail and header stay pinned while tall content scrolls', async () => {
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div id="tall-panel">Tall</div>' }))
		}
	});
	(document.getElementById('tall-panel') as HTMLElement).style.height = '2000px';
	const rail = page.getByRole('complementary', { name: 'Main navigation' });
	await expect.element(rail).toBeVisible();
	window.scrollTo(0, 500);
	expect(window.scrollY).toBe(500);
	expect(rail.element().getBoundingClientRect().top).toBe(0);
	expect(page.getByRole('banner').element().getBoundingClientRect().top).toBe(0);
});

test('at 390×844 the phone bar docks at the viewport bottom and stays pinned', async () => {
	await page.viewport(390, 844);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<div id="tall-panel">Tall</div>' }))
		}
	});
	(document.getElementById('tall-panel') as HTMLElement).style.height = '2000px';
	const tabs = page.getByRole('navigation', { name: 'Sections' });
	await expect.element(tabs).toBeVisible();
	expect(tabs.element().getBoundingClientRect().bottom).toBeCloseTo(844, 0);
	window.scrollTo(0, 500);
	expect(window.scrollY).toBe(500);
	expect(tabs.element().getBoundingClientRect().bottom).toBeCloseTo(844, 0);
});

test('every shell string renders its catalogue value', async () => {
	readyHTTP();
	await renderShell();
	expect(page.getByRole('complementary').element().getAttribute('aria-label')).toBe(
		m.shell_rail_label()
	);
	expect(
		page.getByRole('button', { name: 'Boxset home' }).element().getAttribute('aria-label')
	).toBe(m.shell_lockup_label());
	const nav = page.getByRole('navigation', { name: m.shell_nav_label() });
	await expect.element(nav).toBeVisible();
	const keys = [
		['Home', m.shell_tab_home()],
		['Library', m.shell_tab_library()],
		['Search', m.shell_tab_search()],
		['Activity', m.shell_tab_activity()],
		['More', m.shell_tab_more()]
	] as const;
	for (const [name, value] of keys) {
		expect(nav.getByRole('button', { name, exact: true }).element().textContent?.trim()).toBe(
			value
		);
	}
	const trigger = page.getByRole('button', { name: m.shell_search_opener(), exact: false });
	expect(trigger.element().getAttribute('aria-label')).toBe(
		`${m.shell_search_opener()} ${m.shell_search_hint()}`
	);
	expect(trigger.element().textContent).toContain(m.shell_search_hint());
	await userEvent.click(trigger);
	const stub = page.getByRole('dialog', { name: m.shell_stub_title() });
	await expect.element(stub).toBeVisible();
	expect(stub.getByRole('heading').element().textContent).toBe(m.shell_stub_title());
	expect(stub.getByText(m.shell_stub_message()).element().textContent).toBe(m.shell_stub_message());
	expect(page.getByRole('button', { name: 'Close' }).element().textContent).toBe(
		m.shell_stub_close()
	);
	await userEvent.click(page.getByRole('button', { name: 'Close' }));
	await userEvent.click(nav.getByRole('button', { name: 'Library', exact: true }));
	expect(page.getByRole('heading', { level: 1 }).element().textContent).toBe(
		m.shell_unavailable_title({ destination: m.shell_tab_library() })
	);
	expect(page.getByText(m.shell_unavailable_message()).element().textContent).toBe(
		m.shell_unavailable_message()
	);
});

test('a changed catalogue value changes the shell text', async () => {
	const sentinel = (key: string) => `perturbed-${key}`;
	const children = createRawSnippet(() => ({ render: () => '<p>Home panel</p>' }));
	const staticKeys = [
		'shell_rail_label',
		'shell_nav_label',
		'shell_lockup_label',
		'shell_tab_home',
		'shell_tab_library',
		'shell_tab_search',
		'shell_tab_activity',
		'shell_tab_more',
		'shell_search_opener',
		'shell_search_hint'
	] as const;
	try {
		for (const key of staticKeys) catalogueOverrides[key] = sentinel(key);
		await render(Shell, { props: { open: true, children } });
		expect(page.getByRole('complementary').element().getAttribute('aria-label')).toBe(
			sentinel('shell_rail_label')
		);
		expect(
			page.getByRole('navigation', { name: sentinel('shell_nav_label') }).elements()
		).toHaveLength(1);
		expect(
			page.getByRole('button', { name: sentinel('shell_lockup_label') }).elements()
		).toHaveLength(1);
		for (const key of staticKeys.slice(3, 8)) {
			expect(
				page.getByRole('button', { name: sentinel(key), exact: true }).elements()
			).toHaveLength(1);
		}
		const trigger = page.getByRole('button', {
			name: sentinel('shell_search_opener'),
			exact: false
		});
		expect(trigger.element().getAttribute('aria-label')).toBe(
			`${sentinel('shell_search_opener')} ${sentinel('shell_search_hint')}`
		);
		expect(trigger.element().textContent).toContain(sentinel('shell_search_hint'));

		catalogueOverrides.shell_stub_title = sentinel('shell_stub_title');
		catalogueOverrides.shell_stub_message = sentinel('shell_stub_message');
		catalogueOverrides.shell_stub_close = sentinel('shell_stub_close');
		await userEvent.click(trigger);
		const stub = page.getByRole('dialog', { name: sentinel('shell_stub_title') });
		await expect.element(stub).toBeVisible();
		expect(stub.getByRole('heading').element().textContent).toBe(sentinel('shell_stub_title'));
		expect(stub.getByText(sentinel('shell_stub_message')).element().textContent).toBe(
			sentinel('shell_stub_message')
		);
		expect(
			page.getByRole('button', { name: sentinel('shell_stub_close') }).element().textContent
		).toBe(sentinel('shell_stub_close'));
		await userEvent.click(page.getByRole('button', { name: sentinel('shell_stub_close') }));

		catalogueOverrides.shell_unavailable_title = sentinel('shell_unavailable_title');
		catalogueOverrides.shell_unavailable_message = sentinel('shell_unavailable_message');
		await userEvent.click(
			page.getByRole('button', { name: sentinel('shell_tab_library'), exact: true })
		);
		expect(page.getByRole('heading', { level: 1 }).element().textContent).toBe(
			sentinel('shell_unavailable_title')
		);
		expect(page.getByText(sentinel('shell_unavailable_message')).element().textContent).toBe(
			sentinel('shell_unavailable_message')
		);

		await cleanup();
		await page.viewport(390, 844);
		catalogueOverrides.shell_sections_label = sentinel('shell_sections_label');
		await render(Shell, { props: { open: true, children } });
		expect(
			page.getByRole('navigation', { name: sentinel('shell_sections_label') }).elements()
		).toHaveLength(1);
	} finally {
		for (const key of Object.keys(catalogueOverrides)) delete catalogueOverrides[key];
		await cleanup();
	}
});

test('setup and sign-in keep their English catalogue text', async () => {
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
	// Dynamic key iteration; every value is asserted against the catalogue below.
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
	expect(catalogue.shell_unavailable_title({ destination: 'Library' })).toBe(
		'Library is not part of this version'
	);
});

test('the ready session confirms one shared stream that shell navigation never restarts', async () => {
	readyHTTP();
	await renderShell();
	const confirms = stream.state.messages.filter(isConfirm);
	expect(confirms.length).toBeGreaterThan(0);
	expect(confirms[confirms.length - 1]).toEqual({
		confirm: { installId: 'aaaaaaaaaaaa', userId: 1, restoreEpoch: 1 }
	});
	const workers = stream.state.workers;
	const sent = stream.state.messages.length;
	const nav = page.getByRole('navigation', { name: 'Primary' });
	await userEvent.click(nav.getByRole('button', { name: 'Library', exact: true }));
	await userEvent.click(nav.getByRole('button', { name: 'More', exact: true }));
	await userEvent.click(nav.getByRole('button', { name: 'Home', exact: true }));
	await userEvent.keyboard('{Meta>}k{/Meta}');
	await userEvent.keyboard('{Escape}');
	expect(stream.state.workers).toBe(workers);
	const after = stream.state.messages.slice(sent);
	expect(after.some(isStreamLoss)).toBe(false);
});

test('signing out removes the chrome and stops the shared stream', async () => {
	readyHTTP();
	const ready = http.fixture.handle!;
	let signedOut = false;
	http.fixture.handle = async (input) => {
		const request = input instanceof Request ? input : new Request(input);
		const path = new URL(request.url, location.href).pathname;
		if (request.method === 'DELETE' && path === '/api/v1/session') {
			signedOut = true;
			calls.push(path);
			return new Response(null, { status: 204 });
		}
		// The real server refuses the session after logout, so a reader still
		// mounted in the layout settles refused instead of re-confirming.
		if (signedOut && path === '/api/v1/session') {
			calls.push(path);
			return Response.json({ status: 401, code: 'unauthenticated' }, { status: 401 });
		}
		return ready(input);
	};
	await renderShell();
	await expect.element(page.getByRole('complementary', { name: 'Main navigation' })).toBeVisible();
	const workers = stream.state.workers;
	const sent = stream.state.messages.length;
	await userEvent.click(page.getByRole('button', { name: 'Sign out' }));
	// The layout reader re-checks on resume; the ended session now answers refused.
	document.dispatchEvent(new Event('visibilitychange'));
	await expect.poll(() => page.getByRole('complementary').elements()).toHaveLength(0);
	expect(page.getByRole('button', { name: 'Open search' }).elements()).toHaveLength(0);
	expect(stream.state.workers).toBe(workers);
	expect(stream.state.messages.slice(sent)).toContainEqual({ stop: true });
	expect(calls.every((path) => confirmationPaths.includes(path))).toBe(true);
});

test('an identity loss from the stream removes the chrome until a fresh authority answers', async () => {
	readyHTTP();
	await renderShell();
	await expect.element(page.getByRole('complementary', { name: 'Main navigation' })).toBeVisible();
	const workers = stream.state.workers;
	const sent = stream.state.messages.length;
	// The worker no longer names this identity, so the next authoritative read is refused.
	http.fixture.handle = async (input) => {
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		calls.push(path);
		if (path === '/ping')
			return new Response('ok', {
				headers: { 'X-Boxset-State': 'ready', 'Cache-Control': 'no-store' }
			});
		if (path === '/api/v1/session')
			return Response.json({ status: 401, code: 'unauthenticated' }, { status: 401 });
		throw new Error(`unexpected request: ${path}`);
	};
	const workerPort = stream.state.workerPorts[stream.state.workerPorts.length - 1];
	workerPort.postMessage({ type: 'identity-lost' });
	await expect.poll(() => page.getByRole('complementary').elements()).toHaveLength(0);
	expect(page.getByRole('button', { name: 'Open search' }).elements()).toHaveLength(0);
	await expect.element(page.getByRole('status')).toHaveTextContent('Sign in to check this Boxset.');
	expect(stream.state.workers).toBe(workers);
	expect(stream.state.messages.slice(sent).some(isConfirm)).toBe(false);
});

test('the current destination follows the pathname, and no destination is current off-list', async () => {
	readyHTTP();
	await renderShell();
	const nav = page.getByRole('navigation', { name: 'Primary' });
	const home = nav.getByRole('button', { name: 'Home', exact: true }).element();
	expect(home.getAttribute('aria-current')).toBe('page');
	for (const name of ['Library', 'Search', 'Activity', 'More']) {
		expect(
			nav.getByRole('button', { name, exact: true }).element().getAttribute('aria-current')
		).toBeNull();
	}
	await cleanup();
	route.url = new URL('http://localhost/wanted');
	readyHTTP();
	await renderShell();
	const nav2 = page.getByRole('navigation', { name: 'Primary' });
	for (const name of ['Home', 'Library', 'Search', 'Activity', 'More']) {
		expect(
			nav2.getByRole('button', { name, exact: true }).element().getAttribute('aria-current')
		).toBeNull();
	}
});
