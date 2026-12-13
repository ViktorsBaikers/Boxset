// Household request frames stay current scoped: a request frame refetches
// only the request projections its own audience holds, the worker hands it
// only to the port whose confirmed identity the stream hello names, and an
// identity change closes that scope so no later frame can paint it again.
import { afterEach, beforeEach, expect, test, vi } from 'vitest';
import { QueryClient } from '@tanstack/svelte-query';
import type { EventHello, EventsIdentity } from '../api';
import { startEvents, stopEvents } from './client';

const identity: EventsIdentity = { installId: 'aaaaaaaaaaaa', userId: 1, restoreEpoch: 1 };
const foreign: EventsIdentity = { installId: 'aaaaaaaaaaaa', userId: 2, restoreEpoch: 1 };
const hello: EventHello = {
	watermark: 7,
	installId: identity.installId,
	userId: identity.userId,
	restoreEpoch: identity.restoreEpoch,
	credential: 'cookie',
	rights: ['status:read', 'requests:read_own']
};

let queryClient: QueryClient;
let channel: MessageChannel;
let fetches: Record<string, number>;

type WorkerPort = {
	postMessage: (message: unknown) => void;
	onmessage: ((event: MessageEvent) => void) | null;
	start: () => void;
};

function workerPort(): WorkerPort & { received: unknown[] } {
	const port = {
		received: [] as unknown[],
		postMessage: (message: unknown) => {
			port.received.push(message);
		},
		onmessage: null as ((event: MessageEvent) => void) | null,
		start: () => {}
	};
	return port;
}

function confirmWith(port: WorkerPort, triple: EventsIdentity): void {
	port.onmessage?.({ data: { confirm: triple } } as MessageEvent);
}

async function readWorker(): Promise<(event: { ports: WorkerPort[] }) => void> {
	await import('./stream-worker');
	return (globalThis as unknown as { onconnect: (event: { ports: WorkerPort[] }) => void })
		.onconnect;
}

beforeEach(async () => {
	queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false, gcTime: Infinity }, mutations: { retry: false } }
	});
	fetches = { requests: 0, request: 0, access: 0 };
	for (const [name, queryKey] of [
		['requests', ['requests']],
		['request', ['request', 9]],
		['access', ['access', 0]]
	] as const) {
		await queryClient.fetchQuery({
			queryKey,
			queryFn: async () => {
				fetches[name] += 1;
				return name;
			}
		});
	}
	channel = new MessageChannel();
	channel.port2.start();
});

afterEach(() => {
	stopEvents();
	channel.port1.close();
	channel.port2.close();
	queryClient.clear();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

test('event stream frames stay current scoped and close on affected change', async () => {
	// Client half: a request frame refetches the request projections only.
	startEvents(identity, queryClient, channel.port1);
	channel.port2.postMessage({ type: 'hello', hello });
	await expect.poll(() => fetches.access).toBe(2);
	channel.port2.postMessage({
		type: 'frame',
		frame: { id: '1.boot.8', event: 'request', data: { requestId: 9, revision: 2 } }
	});
	await expect.poll(() => fetches).toMatchObject({ requests: 2, request: 2, access: 2 });

	// An identity change closes the scope: the protected request
	// projections reset and refetch from the tab's own fresh authority.
	channel.port2.postMessage({ type: 'identity-changed' });
	await expect.poll(() => fetches).toMatchObject({ requests: 3, request: 3 });

	// Worker half: the same request frame reaches only the confirmed port
	// the stream hello names; the foreign port receives none of it.
	const encoder = new TextEncoder();
	const frames = [
		`id: 1.boot.7\nevent: hello\ndata: ${JSON.stringify(hello)}\n\n`,
		'id: 1.boot.8\nevent: request\ndata: {"requestId":9,"revision":2}\n\n',
		'id: 1.boot.9\nevent: system\ndata: {"state":"ready"}\n\n'
	].join('');
	vi.stubGlobal(
		'fetch',
		vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
			const signal = init?.signal ?? undefined;
			const body = new ReadableStream<Uint8Array>({
				start(controller) {
					controller.enqueue(encoder.encode(frames));
					signal?.addEventListener('abort', () =>
						controller.error(new DOMException('aborted', 'AbortError'))
					);
				}
			});
			return new Response(body, { status: 200 });
		})
	);
	const onconnect = await readWorker();
	const own = workerPort();
	const other = workerPort();
	onconnect({ ports: [own] });
	onconnect({ ports: [other] });
	confirmWith(own, identity);
	confirmWith(other, foreign);
	await expect
		.poll(() => own.received)
		.toContainEqual({
			type: 'frame',
			frame: { id: '1.boot.8', event: 'request', data: { requestId: 9, revision: 2 } }
		});
	await new Promise((resolve) => setTimeout(resolve, 100));
	expect(
		other.received.some(
			(message) =>
				typeof message === 'object' &&
				message !== null &&
				(message as { type?: string }).type === 'frame' &&
				(message as { frame?: { event?: string } }).frame?.event === 'request'
		),
		'a foreign port received a private request frame'
	).toBe(false);
	own.onmessage?.({ data: { leave: true } } as MessageEvent);
	other.onmessage?.({ data: { leave: true } } as MessageEvent);
});
