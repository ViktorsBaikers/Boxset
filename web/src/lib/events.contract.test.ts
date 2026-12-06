import { afterEach, expect, test, vi } from 'vitest';
import { QueryClient } from '@tanstack/svelte-query';
import { ApiError, eventsStream } from './api';
import { leaveEvents, startEvents } from './events/client';

afterEach(() => {
	leaveEvents();
	vi.restoreAllMocks();
});

function stream(...events: string[]): Response {
	const encoder = new TextEncoder();
	return new Response(
		new ReadableStream({
			start(controller) {
				for (const event of events) controller.enqueue(encoder.encode(event));
				controller.close();
			}
		}),
		{ status: 200, headers: { 'Content-Type': 'text/event-stream' } }
	);
}

function movieFrame(revision: string): string {
	return `id: 1\nevent: movie\ndata: {"id":7,"collectionRevision":${revision}}\n\n`;
}

async function read(response: Response) {
	vi.stubGlobal('fetch', () => Promise.resolve(response));
	const frames: string[] = [];
	try {
		for await (const frame of eventsStream()) frames.push(frame.event);
	} catch (error) {
		return { frames, error };
	}
	return { frames, error: undefined };
}

test('a movie frame with a collection revision reaches the tab', async () => {
	const { frames } = await read(stream(movieFrame('3')));
	expect(frames).toEqual(['movie']);
});

test('a movie frame without a revision is refused, never applied partially', async () => {
	const { frames, error } = await read(stream(`id: 1\nevent: movie\ndata: {"id":7}\n\n`));
	expect(frames).toEqual([]);
	expect(error).toBeInstanceOf(ApiError);
	expect((error as ApiError).code).toBe('malformed_frame');
});

test('a movie frame invalidates the library projection', async () => {
	const client = new QueryClient();
	client.setQueryData(['library', 'page', 0], { items: [], total: 0 });
	const invalidated = vi.spyOn(client, 'invalidateQueries');
	const port = {
		onmessage: undefined as ((event: MessageEvent) => void) | undefined,
		start() {},
		postMessage() {}
	};
	startEvents({ installId: '123456abcdef', userId: 1, restoreEpoch: 1 }, client, port as never);
	port.onmessage?.(
		new MessageEvent('message', {
			data: {
				type: 'frame',
				frame: { id: '1', event: 'movie', data: { id: 7, collectionRevision: 3 } }
			}
		})
	);
	expect(invalidated).toHaveBeenCalledWith({
		queryKey: ['library', 'page', 0],
		refetchType: 'all'
	});
});
