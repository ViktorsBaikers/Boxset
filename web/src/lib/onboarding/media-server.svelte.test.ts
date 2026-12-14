import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import MediaServer from './media-server.svelte';
import type { MediaServerEvidence } from './media-server.svelte';

afterEach(async () => {
	await cleanup();
});

function evidence(overrides: Partial<MediaServerEvidence> = {}): MediaServerEvidence {
	return { state: 'connected', kind: 'plex', ...overrides };
}

async function text(): Promise<string> {
	return document.body.textContent ?? '';
}

test('no evidence reads unconfigured, never connected', async () => {
	await render(MediaServer, { props: {} });
	const body = await text();
	expect(body).toContain('No media server is connected yet.');
	expect(body).not.toContain('Media server connected.');
});

test('connected is distinct from configured and still certifies no visibility or playback', async () => {
	await render(MediaServer, { props: { evidence: evidence() } });
	let body = await text();
	expect(body).toContain('Media server connected.');
	expect(body).toContain('Server type: Plex');
	expect(body).toContain('never proves the server can see your files');
	expect(body).not.toContain('Media server saved, but not connected yet.');

	await cleanup();
	await render(MediaServer, { props: { evidence: evidence({ state: 'configured' }) } });
	body = await text();
	expect(body).toContain('Media server saved, but not connected yet.');
	expect(body).not.toContain('Media server connected.');
});

test('an acknowledgement without a catalogue sighting stays partly set up', async () => {
	await render(MediaServer, {
		props: { evidence: evidence({ state: 'acknowledged_unobserved' }) }
	});
	const body = await text();
	expect(body).toContain('has not confirmed your files yet');
	expect(body).not.toContain('Media server connected.');
	expect(body).not.toContain('reported this file in its catalogue');
});

test('pending, denied, unavailable, expired and revoked each keep their own words', async () => {
	const cases: Array<[string, string]> = [
		['connecting', 'Still connecting. Not connected yet.'],
		['denied', 'The media server refused this connection.'],
		['unavailable', 'The media server could not be reached.'],
		['expired', 'This connection expired before it finished.'],
		['revoked', 'This connection was revoked.'],
		['unsupported', 'is not supported']
	];
	for (const [state, words] of cases) {
		await cleanup();
		await render(MediaServer, { props: { evidence: evidence({ state }) } });
		const body = await text();
		expect(body).toContain(words);
		expect(body).not.toContain('Media server connected.');
	}
});

test('lost-ack unknown reconciles instead of reading as connected or failed', async () => {
	await render(MediaServer, {
		props: { evidence: evidence({ state: 'unknown', reason: 'lost_ack' }) }
	});
	const body = await text();
	expect(body).toContain('Not sure whether this connected.');
	expect(body).toContain('checked, not resent');
	expect(body).not.toContain('Media server connected.');
	expect(body).not.toContain('Connecting the media server failed.');
});

test('an unrecognised state reads unknown, never connected', async () => {
	await render(MediaServer, { props: { evidence: evidence({ state: 'surprise' }) } });
	const body = await text();
	expect(body).toContain('Not sure whether this connected.');
	expect(body).not.toContain('Media server connected.');
});
