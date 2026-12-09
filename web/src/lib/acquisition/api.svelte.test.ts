// The acquisition settings client: the indexer calls go through the one
// generated openapi-fetch client, submit the secret only in the request body and
// read only the masked credential back. No second fetch wrapper is allowed.
import { afterEach, expect, test } from 'vitest';
import { createIndexer, indexers, testIndexer } from '../api';

const original = globalThis.fetch;

afterEach(() => {
	globalThis.fetch = original;
});

function record(): { method: string; path: string; body: string }[] {
	const calls: { method: string; path: string; body: string }[] = [];
	globalThis.fetch = (async (input, init) => {
		const request = input instanceof Request ? input : new Request(input, init);
		calls.push({
			method: request.method,
			path: new URL(request.url, location.href).pathname,
			body: await request.text()
		});
		return new Response('[]', { status: 200, headers: { 'content-type': 'application/json' } });
	}) as typeof fetch;
	return calls;
}

test('the indexer list and Test use the generated routes', async () => {
	const calls = record();
	await indexers();
	expect(calls[0]).toMatchObject({ method: 'GET', path: '/api/v1/indexers' });
	await testIndexer(3);
	expect(calls[1]).toMatchObject({ method: 'POST', path: '/api/v1/indexers/3/test' });
});

test('a create submits the credential only in the request body', async () => {
	const calls = record();
	await createIndexer({
		key: 'news',
		name: 'News',
		kind: 'newznab',
		baseUrl: 'http://indexer.test',
		apiPath: '/api',
		apiKey: 'secret-key',
		enabled: false,
		apiLimit: 1,
		apiWindowSeconds: 60,
		grabLimit: 1,
		grabWindowSeconds: 60,
		expectedRevision: 0
	});
	expect(calls[0].method).toBe('POST');
	expect(calls[0].path).toBe('/api/v1/indexers');
	expect(JSON.parse(calls[0].body)).toMatchObject({ key: 'news', apiKey: 'secret-key' });
});
