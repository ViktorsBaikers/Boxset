// The owned decoder is proven against shared synthetic vectors derived from the
// reference encoder, not against its own round trip. Each vector names the
// reconstructed size and a digest of every RGBA byte, so alpha and aspect
// behaviour is checked rather than assumed.
import { expect, test } from 'vitest';
import vectors from '../../../../testdata/artwork/thumbhash-v1.json';
import { decodeThumbHash, decodeThumbHashBase64 } from './thumbhash';

async function digest(bytes: Uint8ClampedArray<ArrayBuffer>): Promise<string> {
	const hash = await crypto.subtle.digest('SHA-256', bytes);
	return [...new Uint8Array(hash)].map((byte) => byte.toString(16).padStart(2, '0')).join('');
}

test('shared vectors decode to their exact size and pixels', async () => {
	expect(vectors.valid.length).toBeGreaterThanOrEqual(3);
	for (const vector of vectors.valid) {
		const image = decodeThumbHashBase64(vector.hash);
		expect(image, vector.id).not.toBeNull();
		expect(image!.width, vector.id).toBe(vector.width);
		expect(image!.height, vector.id).toBe(vector.height);
		expect(image!.rgba.length, vector.id).toBe(vector.width * vector.height * 4);
		expect(await digest(image!.rgba), vector.id).toBe(vector.rgbaSha256);
	}
});

test('alpha and aspect vectors prove the bounded reconstruction', () => {
	const byId = new Map(vectors.valid.map((vector) => [vector.id, vector]));
	const portrait = decodeThumbHashBase64(byId.get('poster-portrait')!.hash)!;
	const landscape = decodeThumbHashBase64(byId.get('backdrop-landscape')!.hash)!;
	const square = decodeThumbHashBase64(byId.get('square-dark')!.hash)!;
	expect(portrait.height).toBeGreaterThan(portrait.width);
	expect(landscape.width).toBeGreaterThan(landscape.height);
	expect(square.width).toBe(square.height);
	for (const id of ['alpha-portrait', 'alpha-square']) {
		const alpha = decodeThumbHashBase64(byId.get(id)!.hash)!;
		const alphas = new Set<number>();
		for (let index = 3; index < alpha.rgba.length; index += 4) alphas.add(alpha.rgba[index]);
		expect(Math.max(...alphas), id).toBeGreaterThan(0);
		expect(
			[...alphas].some((value) => value < 255),
			id
		).toBe(true);
	}
	expect(byId.get('alpha-square')!.bytes).toBe(25);
});

test('malformed, truncated and oversize hashes are refused before decoding', () => {
	for (const vector of vectors.malformed) {
		expect(decodeThumbHashBase64(vector.hash), vector.id).toBeNull();
	}
	expect(decodeThumbHash(new Uint8Array(0))).toBeNull();
	expect(decodeThumbHash(new Uint8Array(4))).toBeNull();
	expect(decodeThumbHash(new Uint8Array(26))).toBeNull();
	expect(decodeThumbHashBase64('not base64!')).toBeNull();
	// A base64 body longer than 34 data characters is refused before atob.
	expect(decodeThumbHashBase64('A'.repeat(35))).toBeNull();
	expect(decodeThumbHashBase64('A'.repeat(35) + '===')).toBeNull();
});

// The Go encoder's output for a synthetic red→blue gradient, decoded by
// the shipped TS decoder: cross-implementation agreement, not a
// self-round-trip.
test('go-encoded gradient decodes red-left blue-right in the TS decoder', () => {
	const image = decodeThumbHashBase64('FfYC9Kh4eWePh4h3iIiPiPiIeA==');
	expect(image).not.toBeNull();
	expect(image!.width).toBeGreaterThan(image!.height);
	const row = Math.floor(image!.height / 2) * image!.width;
	const left = row * 4;
	const right = (row + image!.width - 1) * 4;
	expect(image!.rgba[left]).toBeGreaterThan(180);
	expect(image!.rgba[left + 2]).toBeLessThan(90);
	expect(image!.rgba[right + 2]).toBeGreaterThan(180);
	expect(image!.rgba[right]).toBeLessThan(90);
});
