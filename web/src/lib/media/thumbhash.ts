// A bounded ThumbHash decoder. The format is derived from evanw/thumbhash
// (MIT); see internal/media/placeholder.LICENSE. Only decoding is needed: the
// parent owns encoding, and a hash is at most 25 bytes and reconstructs to at
// most 32 CSS pixels.

export type ThumbHashImage = {
	width: number;
	height: number;
	rgba: Uint8ClampedArray<ArrayBuffer>;
};

const MAX_HASH_BYTES = 25;
const MAX_EDGE = 32;

// acCount is the packed coefficient count for one channel.
function acCount(nx: number, ny: number): number {
	let count = 0;
	for (let cy = 0; cy < ny; cy++) {
		for (let cx = cy ? 0 : 1; cx * ny < nx * (ny - cy); cx++) count++;
	}
	return count;
}

export function decodeThumbHash(hash: Uint8Array): ThumbHashImage | null {
	if (hash.length < 5 || hash.length > MAX_HASH_BYTES) return null;
	const header24 = hash[0] | (hash[1] << 8) | (hash[2] << 16);
	const header16 = hash[3] | (hash[4] << 8);
	const hasAlpha = (header24 >> 23) & 1;
	const isLandscape = header16 >> 15;
	const lx = Math.max(3, isLandscape ? (hasAlpha ? 5 : 7) : header16 & 7);
	const ly = Math.max(3, isLandscape ? header16 & 7 : hasAlpha ? 5 : 7);
	const acStart = hasAlpha ? 6 : 5;
	const expected =
		acStart + Math.ceil((acCount(lx, ly) + 5 + 5 + (hasAlpha ? acCount(5, 5) : 0)) / 2);
	if (hash.length !== expected) return null;

	const l_dc = (header24 & 63) / 63;
	const p_dc = ((header24 >> 6) & 63) / 31.5 - 1;
	const q_dc = ((header24 >> 12) & 63) / 31.5 - 1;
	const l_scale = ((header24 >> 18) & 31) / 31;
	const p_scale = ((header16 >> 3) & 63) / 63;
	const q_scale = ((header16 >> 9) & 63) / 63;
	const a_dc = hasAlpha ? (hash[5] & 15) / 15 : 1;
	const a_scale = (hash[5] >> 4) / 15;

	let acIndex = 0;
	const decodeChannel = (nx: number, ny: number, scale: number): number[] => {
		const ac: number[] = [];
		for (let cy = 0; cy < ny; cy++)
			for (let cx = cy ? 0 : 1; cx * ny < nx * (ny - cy); cx++)
				ac.push(
					(((hash[acStart + (acIndex >> 1)] >> ((acIndex++ & 1) << 2)) & 15) / 7.5 - 1) * scale
				);
		return ac;
	};
	const l_ac = decodeChannel(lx, ly, l_scale);
	const p_ac = decodeChannel(3, 3, p_scale * 1.25);
	const q_ac = decodeChannel(3, 3, q_scale * 1.25);
	const a_ac = hasAlpha ? decodeChannel(5, 5, a_scale) : [];

	const ratio = lx / ly;
	const width = Math.round(ratio > 1 ? MAX_EDGE : MAX_EDGE * ratio);
	const height = Math.round(ratio > 1 ? MAX_EDGE / ratio : MAX_EDGE);
	if (width < 1 || height < 1 || width > MAX_EDGE || height > MAX_EDGE) return null;

	const rgba = new Uint8Array(width * height * 4);
	const fx: number[] = [];
	const fy: number[] = [];
	for (let y = 0, i = 0; y < height; y++) {
		for (let x = 0; x < width; x++, i += 4) {
			let l = l_dc;
			let p = p_dc;
			let q = q_dc;
			let a = a_dc;
			for (let cx = 0, n = Math.max(lx, hasAlpha ? 5 : 3); cx < n; cx++)
				fx[cx] = Math.cos((Math.PI / width) * (x + 0.5) * cx);
			for (let cy = 0, n = Math.max(ly, hasAlpha ? 5 : 3); cy < n; cy++)
				fy[cy] = Math.cos((Math.PI / height) * (y + 0.5) * cy);

			for (let cy = 0, j = 0; cy < ly; cy++)
				for (let cx = cy ? 0 : 1, fy2 = fy[cy] * 2; cx * ly < lx * (ly - cy); cx++, j++)
					l += l_ac[j] * fx[cx] * fy2;

			for (let cy = 0, j = 0; cy < 3; cy++)
				for (let cx = cy ? 0 : 1, fy2 = fy[cy] * 2; cx < 3 - cy; cx++, j++) {
					const f = fx[cx] * fy2;
					p += p_ac[j] * f;
					q += q_ac[j] * f;
				}

			if (hasAlpha)
				for (let cy = 0, j = 0; cy < 5; cy++)
					for (let cx = cy ? 0 : 1, fy2 = fy[cy] * 2; cx < 5 - cy; cx++, j++)
						a += a_ac[j] * fx[cx] * fy2;

			const b = l - (2 / 3) * p;
			const r = (3 * l - b + q) / 2;
			const g = r - q;
			rgba[i] = 255 * Math.min(1, Math.max(0, r));
			rgba[i + 1] = 255 * Math.min(1, Math.max(0, g));
			rgba[i + 2] = 255 * Math.min(1, Math.max(0, b));
			rgba[i + 3] = 255 * Math.min(1, Math.max(0, a));
		}
	}
	return { width, height, rgba: new Uint8ClampedArray(rgba) };
}

export function decodeThumbHashBase64(value: string): ThumbHashImage | null {
	// A 25-byte hash is at most 34 base64 data characters; reject anything
	// longer before the decoded buffer is allocated.
	const packed = value.replace(/=+$/, '');
	if (packed.length > 34 || !/^[A-Za-z0-9+/]*$/.test(packed)) return null;
	let binary: string;
	try {
		binary = atob(packed);
	} catch {
		return null;
	}
	const bytes = new Uint8Array(binary.length);
	for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
	return decodeThumbHash(bytes);
}
