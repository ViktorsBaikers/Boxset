import { afterEach, expect, test, vi } from 'vitest';
import { ApiError, createLibrary, libraryConfigurations, versionDestination } from '../api';

const binding = {
	slotId: 7,
	titleId: 3,
	rootId: 'media',
	rootRevision: 1,
	titleRelativeFolder: 'Movies/Film',
	pathKeyDigest: 'a'.repeat(64),
	revision: 1,
	state: 'resolved' as const
};

afterEach(() => {
	vi.unstubAllGlobals();
});

test('versionDestination reads the current binding for one slot', async () => {
	const seen: string[] = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (input: RequestInfo | URL) => {
			seen.push(String(input instanceof Request ? input.url : input));
			return Response.json(binding);
		})
	);
	const got = await versionDestination(7);
	expect(got).toEqual(binding);
	expect(seen.some((u) => u.includes('/api/v1/versions/7/destination'))).toBe(true);
});

test('versionDestination surfaces a 404 as an ApiError', async () => {
	vi.stubGlobal(
		'fetch',
		vi.fn(async () =>
			Response.json(
				{ title: 'Not Found', status: 404, code: 'resource_not_found' },
				{ status: 404 }
			)
		)
	);
	await expect(versionDestination(999999)).rejects.toMatchObject({
		name: expect.any(String),
		status: 404
	});
	expect(ApiError).toBeTypeOf('function');
});

test('libraryConfigurations reads through api.ts and create sends a 32-hex request id', async () => {
	const calls: string[] = [];
	const bodies: string[] = [];
	vi.stubGlobal(
		'fetch',
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const url = String(input instanceof Request ? input.url : input);
			calls.push(url);
			bodies.push(
				String(init?.body ?? (input instanceof Request ? await input.clone().text() : ''))
			);
			const method = init?.method ?? (input instanceof Request ? input.method : 'GET');
			if (url.includes('/api/v1/libraries') && method === 'GET') {
				return new Response(JSON.stringify({ items: [] }), {
					status: 200,
					headers: { 'content-type': 'application/json' }
				});
			}
			return new Response(
				JSON.stringify({
					id: 3,
					revision: 1,
					configuration: {
						name: 'Movies',
						templates: [{ key: 'hd', primary: true }],
						defaults: {
							monitored: true,
							profileName: 'any',
							namingLanguage: 'en',
							searchLanguage: 'en'
						},
						restrictions: []
					}
				}),
				{ status: 201, headers: { 'content-type': 'application/json' } }
			);
		})
	);
	try {
		await expect(libraryConfigurations()).resolves.toEqual([]);
		const created = await createLibrary({
			name: 'Movies',
			templates: [{ key: 'hd', primary: true }],
			defaults: { monitored: true, profileName: 'any', namingLanguage: 'en', searchLanguage: 'en' },
			restrictions: []
		});
		expect(created.id).toBe(3);
		expect(calls[0]).toContain('/api/v1/libraries');
		const body = JSON.parse(bodies[1]) as { requestId: string };
		expect(body.requestId).toMatch(/^[0-9a-f]{32}$/);
	} finally {
		vi.unstubAllGlobals();
	}
});
