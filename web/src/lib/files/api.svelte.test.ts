// The catalogue client: the read and scan calls go through the one
// generated openapi-fetch client to the files routes. No second fetch
// wrapper is allowed.
import { afterEach, expect, test } from 'vitest';
import {
	catalogue,
	diagnosePath,
	inspectFile,
	previewTransfer,
	resolveBinScope,
	scanCatalogue,
	verifyCatalogue
} from '../api';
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
		return new Response('{"observations":[]}', {
			status: 200,
			headers: { 'content-type': 'application/json' }
		});
	}) as typeof fetch;
	return calls;
}

test('catalogue read and scan use the generated files routes', async () => {
	const calls = record();
	await catalogue();
	expect(calls[0]).toMatchObject({ method: 'GET', path: '/api/v1/files/catalogue' });
	await scanCatalogue('/media');
	expect(calls[1]).toMatchObject({ method: 'POST', path: '/api/v1/files/catalogue/scan' });
	expect(JSON.parse(calls[1].body)).toEqual({ rootPath: '/media' });
});

test('diagnose posts the path to the generated diagnose route', async () => {
	const calls = record();
	await diagnosePath('/media');
	expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/files/path/diagnose' });
	expect(JSON.parse(calls[0].body)).toEqual({ rootPath: '/media' });
});

test('transfer preview posts the admission request to the generated route', async () => {
	const calls = record();
	await previewTransfer({
		rootPath: '/media',
		sourcePath: 'a.mkv',
		destinationPath: 'b.mkv',
		sizeBytes: 1234,
		mode: 'auto'
	});
	expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/files/transfer/preview' });
	expect(JSON.parse(calls[0].body)).toEqual({
		rootPath: '/media',
		sourcePath: 'a.mkv',
		destinationPath: 'b.mkv',
		sizeBytes: 1234,
		mode: 'auto'
	});
});

test('bin scope posts the configured route to the generated scope route', async () => {
	const calls = record();
	await resolveBinScope({ rootPath: '/media', candidates: ['.boxset-recycle/x.mkv'] });
	expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/files/bin/scope' });
	expect(JSON.parse(calls[0].body)).toEqual({
		rootPath: '/media',
		candidates: ['.boxset-recycle/x.mkv']
	});
});

test('verify posts the root path to the generated verify route', async () => {
	const calls = record();
	await verifyCatalogue('/media');
	expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/files/scan/verify' });
	expect(JSON.parse(calls[0].body)).toEqual({ rootPath: '/media' });
});

test('inspection posts root and relative path to the generated inspection route', async () => {
	const calls = record();
	await inspectFile('/media', 'Movie.2024.mkv');
	expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/files/inspection' });
	expect(JSON.parse(calls[0].body)).toEqual({ rootPath: '/media', relativePath: 'Movie.2024.mkv' });
});
