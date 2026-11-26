// The chip's contract: the lifecycle word rendered is the canonical OpenAPI enum, a
// failed or unauthorized read is a fault and never ready, a later successful read
// replaces that fault, and every visible word comes from the English catalogue.
import { QueryClient } from '@tanstack/svelte-query';
import axe from 'axe-core';
import { createRawSnippet, type Snippet } from 'svelte';
import { afterAll, afterEach, beforeEach, expect, test, vi } from 'vitest';
import { commands, page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Layout from '../../routes/+layout.svelte';
import Page from '../../routes/+page.svelte';
import HealthChip from './HealthChip.svelte';
import Shell from './Shell.svelte';
import { m } from '../../../.svelte-kit/paraglide/messages.js';
import en from '../../../messages/en.json';
import type { Session, Status } from '../api';
import { access, type Access } from '../session';
import type * as Messages from '../../../.svelte-kit/paraglide/messages.js';
import type * as TanStack from '@tanstack/svelte-query';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

const catalogueOverrides = vi.hoisted(() => ({}) as Record<string, string>);
// The layout builds its own QueryClient. Capture that exact instance so the provider
// test can seed its cache without reaching into the component.
const sharedClient = vi.hoisted(() => ({ client: undefined as unknown }));

vi.mock('@tanstack/svelte-query', async (importOriginal) => {
	const actual = await importOriginal<typeof TanStack>();
	class CapturedQueryClient extends actual.QueryClient {
		constructor(config?: ConstructorParameters<typeof actual.QueryClient>[0]) {
			super(config);
			sharedClient.client = this;
		}
	}
	return { ...actual, QueryClient: CapturedQueryClient };
});

// Pass-through to the real catalogue; a test overrides one key to prove the chip renders
// keys rather than literals.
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
	const fixture: { handle?: typeof fetch; calls: string[] } = { calls: [] };
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && (path === '/ping' || path.includes('/api/'))) {
			fixture.calls.push(path);
			return fixture.handle(...args);
		}
		return original(...args);
	};
	return {
		fixture,
		restore: () => {
			globalThis.fetch = original;
		}
	};
});

// The gate lines print only when every test in this file passed.
let everyTestPassed = true;
beforeEach(() => {
	http.fixture.handle = undefined;
	http.fixture.calls.length = 0;
	Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => true });
	Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
});
afterEach(async ({ task }) => {
	if (task.result?.state !== 'pass') everyTestPassed = false;
	await cleanup();
	http.fixture.handle = undefined;
	http.fixture.calls.length = 0;
	Reflect.deleteProperty(navigator, 'onLine');
	Reflect.deleteProperty(document, 'visibilityState');
});
afterAll(() => {
	http.restore();
	if (everyTestPassed) {
		console.log('GATE AC-005 enum-word');
		console.log('GATE AC-006 fault');
	}
});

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

function statusBody(state: string | undefined, unknownField: boolean): Record<string, unknown> {
	const body: Record<string, unknown> = {
		version: 'test',
		schemaVersion: 4,
		restoreEpoch: 1,
		startedAt: '2026-10-24T00:00:00Z',
		timings: { migrationMs: 0, recoveryMs: 0 },
		goMemLimitBytes: 1048576,
		goroutines: 1
	};
	if (state !== undefined) body.state = state;
	if (unknownField) body.unknownField = 'ignored by the client';
	return body;
}

type ResponseCase = { refuse?: boolean; fail?: boolean; unknown?: boolean };

function respond(state: string | undefined, options: ResponseCase = {}): typeof fetch {
	return async (input: RequestInfo | URL) => {
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (path === '/ping')
			return new Response('ok', {
				headers: { 'X-Boxset-State': 'ready', 'Cache-Control': 'no-store' }
			});
		if (path === '/api/v1/session')
			return Response.json(session, { headers: { 'Cache-Control': 'no-store' } });
		if (path === '/api/v1/system/status') {
			if (options.refuse)
				return Response.json({ status: 401, code: 'unauthenticated' }, { status: 401 });
			if (options.fail) throw new Error('network unavailable');
			return Response.json(statusBody(state, options.unknown === true));
		}
		throw new Error(`unexpected request: ${path}`);
	};
}

// The shell's client is the only server-state owner; this test client stands in for it
// with the same access query key.
function newClient() {
	return new QueryClient({
		defaultOptions: {
			queries: { retry: false, staleTime: 0, gcTime: Infinity },
			mutations: { retry: false, gcTime: Infinity }
		}
	});
}

function readAccess(client: QueryClient) {
	return client.fetchQuery({ queryKey: ['access', 0], queryFn: ({ signal }) => access(signal) });
}

const readyAccess: Access = {
	state: 'ready',
	session,
	status: statusBody('ready', false) as Status
};

// Seeds one access read with an explicit time so cache ordering is deterministic.
function seedAccess(client: QueryClient, key: number, kind: 'error' | 'ready', updatedAt: number) {
	const query = client
		.getQueryCache()
		.build(client, { queryKey: ['access', key], gcTime: Infinity });
	if (kind === 'error') {
		query.setState({
			status: 'error',
			error: new Error('unauthorized'),
			errorUpdatedAt: updatedAt
		});
		return;
	}
	query.setData(readyAccess, { updatedAt, manual: false });
}

async function statusWords(): Promise<string[]> {
	const doc = await commands.statusContract();
	const { components } = doc as {
		components?: { schemas?: { Status?: { properties?: { state?: { enum?: unknown } } } } };
	};
	const words = components?.schemas?.Status?.properties?.state?.enum;
	expect(Array.isArray(words)).toBe(true);
	expect((words as string[]).length).toBeGreaterThan(0);
	return words as string[];
}

function chip() {
	return page.getByRole('status', { name: m.shell_health_label() });
}

function wordText(element: Element): string | undefined {
	return element.querySelector('[data-health-word]')?.textContent?.trim();
}

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'] }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

test('every canonical status word renders its catalogue word as text', async () => {
	const words = await statusWords();
	for (const [index, word] of words.entries()) {
		// The extra field is not in the schema; the chip must ignore it.
		http.fixture.handle = respond(word, { unknown: true });
		const client = newClient();
		await readAccess(client);
		await render(HealthChip, { props: { queryClient: client } });
		const element = chip();
		await expect.element(element).toBeVisible();
		expect(element.element().getAttribute('role'), word).toBe('status');
		expect((en as Record<string, string>)[`shell_health_${word}`], word).toBe(word);
		await expect.element(element).toHaveTextContent(word);
		expect(wordText(element.element())).toBe(word);
		if (index === 0) await expectNoAxeViolation();
		await cleanup();
	}
});

test('a refused, absent or failed status read shows the fault word and never ready', async () => {
	const cases: Array<[string, string | undefined, ResponseCase]> = [
		['unauthorized', 'ready', { refuse: true }],
		['absent state', undefined, {}],
		['failed fetch', 'ready', { fail: true }]
	];
	for (const [index, [name, state, options]] of cases.entries()) {
		http.fixture.handle = respond(state, options);
		const client = newClient();
		await readAccess(client).catch(() => undefined);
		await render(HealthChip, { props: { queryClient: client } });
		const element = chip();
		await expect.element(element).toHaveTextContent(m.shell_health_fault());
		expect(wordText(element.element()), name).toBe(m.shell_health_fault());
		expect(element.element().textContent, name).not.toContain(m.shell_health_ready());
		if (index === 0) await expectNoAxeViolation();
		await cleanup();
	}
});

test('a changed catalogue value changes the fault word', async () => {
	http.fixture.handle = respond('ready', { refuse: true });
	const client = newClient();
	await readAccess(client).catch(() => undefined);
	catalogueOverrides.shell_health_fault = 'perturbed-fault';
	try {
		await render(HealthChip, { props: { queryClient: client } });
		const element = chip();
		await expect.element(element).toHaveTextContent('perturbed-fault');
		expect(wordText(element.element())).toBe('perturbed-fault');
	} finally {
		delete catalogueOverrides.shell_health_fault;
		await cleanup();
	}
});

test('a changed catalogue value changes the chip label', async () => {
	http.fixture.handle = respond('ready');
	const client = newClient();
	await readAccess(client);
	catalogueOverrides.shell_health_label = 'perturbed-label';
	try {
		await render(HealthChip, { props: { queryClient: client } });
		const element = page.getByRole('status', { name: 'perturbed-label' });
		await expect.element(element).toBeVisible();
		expect(wordText(element.element())).toBe(m.shell_health_ready());
		expect(document.getElementById('shell-health-label')?.textContent).toBe('perturbed-label');
	} finally {
		delete catalogueOverrides.shell_health_label;
		await cleanup();
	}
});

test('the newest access read decides the chip', async () => {
	const client = newClient();
	seedAccess(client, 1, 'error', Date.now());
	seedAccess(client, 2, 'ready', Date.now() + 60_000);
	await render(HealthChip, { props: { queryClient: client } });
	const element = chip();
	await expect.element(element).toHaveTextContent(m.shell_health_ready());
	expect(element.element().textContent).not.toContain(m.shell_health_fault());
});

test('a later successful authorized read replaces the fault', async () => {
	http.fixture.handle = respond('ready', { refuse: true });
	const client = newClient();
	await readAccess(client).catch(() => undefined);
	await render(HealthChip, { props: { queryClient: client } });
	const element = chip();
	await expect.element(element).toHaveTextContent(m.shell_health_fault());

	// The same shared access query succeeds on its next read while the chip stays mounted.
	http.fixture.handle = respond('ready');
	await readAccess(client);
	await expect.element(element).toHaveTextContent(m.shell_health_ready());
	expect(wordText(element.element())).toBe(m.shell_health_ready());
});

test('a changed catalogue value changes each lifecycle word and the pending word', async () => {
	const words = await statusWords();
	for (const word of words) {
		http.fixture.handle = respond(word);
		const client = newClient();
		await readAccess(client);
		const sentinel = `perturbed-${word}`;
		catalogueOverrides[`shell_health_${word}`] = sentinel;
		try {
			await render(HealthChip, { props: { queryClient: client } });
			const element = chip();
			await expect.element(element).toHaveTextContent(sentinel);
			expect(wordText(element.element())).toBe(sentinel);
		} finally {
			delete catalogueOverrides[`shell_health_${word}`];
			await cleanup();
		}
	}

	const pending = newClient();
	await render(HealthChip, { props: { queryClient: pending } });
	await expect.element(chip()).toHaveTextContent(m.loading_status());
	await cleanup();
	catalogueOverrides.loading_status = 'perturbed-pending';
	try {
		await render(HealthChip, { props: { queryClient: pending } });
		await expect.element(chip()).toHaveTextContent('perturbed-pending');
	} finally {
		delete catalogueOverrides.loading_status;
		await cleanup();
	}
});

test('the chip is mounted in the rail with the ready word', async () => {
	http.fixture.handle = respond('ready');
	await page.viewport(1280, 720);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<p>Home panel</p>' }))
		}
	});
	const rail = page.getByRole('complementary', { name: m.shell_rail_label() });
	await expect.element(rail).toBeVisible();
	const element = rail.getByRole('status', { name: m.shell_health_label() });
	await expect.element(element).toHaveTextContent(m.shell_health_ready());
	expect(wordText(element.element())).toBe(m.shell_health_ready());
});

test('the rail chip follows the layout provider cache from fault to success', async () => {
	const NativeWorker = globalThis.SharedWorker;
	class StubWorker {
		port = new MessageChannel().port1;
	}
	globalThis.SharedWorker = StubWorker as unknown as typeof SharedWorker;
	try {
		http.fixture.handle = respond('ready');
		sharedClient.client = undefined;
		await page.viewport(1440, 900);
		await render(Layout, { props: { children: Page as unknown as Snippet } });
		const rail = page.getByRole('complementary', { name: m.shell_rail_label() });
		await expect.element(rail).toBeVisible();
		const element = rail.getByRole('status', { name: m.shell_health_label() });
		await expect.element(element).toHaveTextContent(m.shell_health_ready());

		const client = sharedClient.client as QueryClient;
		expect(client).toBeInstanceOf(QueryClient);
		const statusReads = http.fixture.calls.filter((path) =>
			path.endsWith('/api/v1/system/status')
		).length;

		// The same provider client holds an older failure and then a newer success.
		seedAccess(client, 901, 'error', Date.now());
		await expect.element(element).toHaveTextContent(m.shell_health_fault());
		seedAccess(client, 902, 'ready', Date.now() + 60_000);
		await expect.element(element).toHaveTextContent(m.shell_health_ready());
		expect(wordText(element.element())).toBe(m.shell_health_ready());
		expect(http.fixture.calls.filter((path) => path.endsWith('/api/v1/system/status')).length).toBe(
			statusReads
		);
	} finally {
		globalThis.SharedWorker = NativeWorker;
	}
});

test('at 1440x900 a refused status shows the visible rail fault word', async () => {
	http.fixture.handle = respond('ready', { refuse: true });
	await page.viewport(1440, 900);
	await render(Shell, {
		props: {
			open: true,
			children: createRawSnippet(() => ({ render: () => '<p>Home panel</p>' }))
		}
	});
	const rail = page.getByRole('complementary', { name: m.shell_rail_label() });
	await expect.element(rail).toBeVisible();
	const element = rail.getByRole('status', { name: m.shell_health_label() });
	await expect.element(element).toBeVisible();
	await expect.element(element).toHaveTextContent(m.shell_health_fault());
	expect(wordText(element.element())).toBe(m.shell_health_fault());
	expect(element.element().textContent).not.toContain(m.shell_health_ready());
	await expectNoAxeViolation();
});
