// The artwork caller's contract: a published descriptor renders real srcset and
// codec identity with visible attribution, every absent state keeps the same
// geometry and a named status word, and a descriptor change removes the prior
// private identity instead of leaving it painted.
import { QueryClient } from '@tanstack/svelte-query';
import { afterAll, afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import vectors from '../../../../testdata/artwork/thumbhash-v1.json';
import Artwork from './Artwork.svelte';

const http = vi.hoisted(() => {
	const original = globalThis.fetch.bind(globalThis);
	const fixture: { handle?: typeof fetch; calls: number } = { calls: 0 };
	globalThis.fetch = (...args) => {
		const input = args[0];
		const path = new URL(input instanceof Request ? input.url : String(input), location.href)
			.pathname;
		if (fixture.handle && path.includes('/api/')) {
			fixture.calls++;
			return fixture.handle(...args);
		}
		return original(...args);
	};
	return { fixture, restore: () => (globalThis.fetch = original) };
});

afterAll(() => http.restore());

// A valid one-pixel GIF served from the document itself, so a mounted image
// really decodes and never depends on a server route the test does not own.
const IMAGE = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';
const BROKEN = '/missing-artwork.png';

function variant(width: number, codec: 'avif' | 'jpeg' = 'avif', url = IMAGE) {
	return {
		width,
		height: width * 1.5,
		codec,
		recipeVersion: 1,
		contentSha256: 'a'.repeat(64),
		url
	};
}

const attribution = {
	provider: 'tmdb',
	providerId: 'tmdb:603',
	sourceRevision: 'rev-1',
	attributionText: 'The Movie Database (TMDB)',
	attributionLinkId: 'tmdb'
};

function descriptor(state: string, variants: unknown[] = [], source?: unknown) {
	return {
		titleId: '1',
		kind: 'poster',
		revision: '1',
		clearEpoch: '1',
		state,
		variants,
		...(source ? { source } : {})
	};
}

function client(): QueryClient {
	return new QueryClient({
		defaultOptions: { queries: { retry: false, gcTime: 0, staleTime: 0 } }
	});
}

function serve(respond: () => Response) {
	http.fixture.calls = 0;
	http.fixture.handle = async () => respond();
}

afterEach(async () => {
	await cleanup();
	http.fixture.handle = undefined;
});

// Independent WCAG oracle for the custom-property pair.
function luminance([r, g, b]: [number, number, number]): number {
	const channel = (value: number) => {
		const c = value / 255;
		return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
	};
	return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
}

function contrast(a: [number, number, number], b: [number, number, number]): number {
	const first = luminance(a);
	const second = luminance(b);
	return (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05);
}

test('a final descriptor renders the 200/400 AVIF srcset with visible attribution', async () => {
	serve(() => Response.json(descriptor('final', [variant(200), variant(400)], attribution)));
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client() }
	});
	await expect.element(page.getByText('Artwork: The Movie Database (TMDB)')).toBeVisible();
	const source = document.querySelector('source[type="image/avif"]');
	expect(source?.getAttribute('srcset')).toContain(' 200w');
	expect(source?.getAttribute('srcset')).toContain(' 400w');
	expect(source?.getAttribute('sizes')).toBeTruthy();
	const image = document.querySelector('img');
	expect(image?.getAttribute('width')).toBe('400');
	expect(image?.getAttribute('height')).toBe('600');
	expect(image?.getAttribute('alt')).toBe('');
	expect(image?.closest('.aspect-2\\/3')).not.toBeNull();
});

test('a temporary JPEG keeps its own identity and a status word', async () => {
	serve(() => Response.json(descriptor('temporary', [variant(400, 'jpeg')])));
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client() }
	});
	await expect.element(page.getByText('Temporary image')).toBeVisible();
	expect(document.querySelector('img')?.getAttribute('src')).toBe(IMAGE);
});

test('pending, generated and unavailable states keep geometry and name a status', async () => {
	for (const [body, word] of [
		[descriptor('pending'), 'Artwork pending'],
		[descriptor('generated'), 'Generated artwork'],
		[descriptor('uncertain'), 'Artwork unconfirmed']
	] as const) {
		serve(() => Response.json(body));
		await render(Artwork, {
			props: { titleId: 1, name: 'The Matrix', queryClient: client() }
		});
		await expect.element(page.getByText(word)).toBeVisible();
		const placeholder = page.getByRole('img', { name: 'The Matrix artwork' }).element();
		expect(placeholder.className).toContain('absolute');
		expect(document.querySelector('.aspect-2\\/3')).not.toBeNull();
		expect(document.querySelector('img')).toBeNull();
		await cleanup();
	}
	serve(() => Response.json({ status: 404, code: 'artwork_unavailable' }, { status: 404 }));
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client() }
	});
	await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
});

test('session, refusal and invalid-descriptor answers keep their own words', async () => {
	for (const [status, code, word] of [
		[401, 'unauthenticated', 'Sign in again to load artwork.'],
		[403, 'forbidden', 'Artwork is not available to this account.'],
		[422, 'artwork_corrupt', 'Artwork could not be read.']
	] as const) {
		serve(() => Response.json({ status, code }, { status }));
		await render(Artwork, {
			props: { titleId: 1, name: 'The Matrix', queryClient: client() }
		});
		await expect.element(page.getByText(word)).toBeVisible();
		await cleanup();
	}
});

test('a 429 answer retries once and paints the recovered image', async () => {
	let calls = 0;
	serve(() => {
		calls++;
		return calls === 1
			? Response.json({ status: 429, code: 'read_cap' }, { status: 429 })
			: Response.json(descriptor('final', [variant(400)], attribution));
	});
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client() }
	});
	await expect.poll(() => document.querySelector('img')).not.toBeNull();
	expect(calls).toBe(2);
});

test('the ink pair enters only as custom properties and meets 4.5:1 independently', async () => {
	const fill: [number, number, number] = [96, 74, 58];
	const ink: [number, number, number] = [236, 230, 218];
	expect(contrast(fill, ink)).toBeGreaterThanOrEqual(4.5);
	serve(() => Response.json(descriptor('pending')));
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client(), palette: { fill, ink } }
	});
	const figure = document.querySelector('figure') as HTMLElement;
	expect(figure.style.getPropertyValue('--artwork-fill')).toBe('rgb(96 74 58)');
	expect(figure.style.getPropertyValue('--artwork-ink')).toBe('rgb(236 230 218)');
	const placeholder = page.getByRole('img', { name: 'The Matrix artwork' }).element();
	expect(getComputedStyle(placeholder).backgroundColor).toBe('rgb(96, 74, 58)');
	expect(getComputedStyle(placeholder).color).toBe('rgb(236, 230, 218)');
	// A swapped pair is applied verbatim, never re-derived by the consumer.
	await cleanup();
	const swappedFill: [number, number, number] = [236, 230, 218];
	const swappedInk: [number, number, number] = [23, 24, 29];
	await render(Artwork, {
		props: {
			titleId: 1,
			name: 'The Matrix',
			queryClient: client(),
			palette: { fill: swappedFill, ink: swappedInk }
		}
	});
	const swapped = document.querySelector('figure') as HTMLElement;
	expect(swapped.style.getPropertyValue('--artwork-fill')).toBe('rgb(236 230 218)');
	expect(swapped.style.getPropertyValue('--artwork-ink')).toBe('rgb(23 24 29)');
});

test('a supplied ThumbHash paints the shared vector and keeps its status word', async () => {
	const vector = vectors.valid.find((entry) => entry.id === 'alpha-square')!;
	expect(vector.bytes).toBe(25);
	serve(() => Response.json(descriptor('pending')));
	await render(Artwork, {
		props: {
			titleId: 1,
			name: 'The Matrix',
			queryClient: client(),
			thumbhash: vector.hash
		}
	});
	await expect.element(page.getByText('Artwork pending')).toBeVisible();
	await expect
		.poll(() => {
			const canvas = document.querySelector('canvas');
			if (!canvas) return false;
			const pixels = canvas.getContext('2d')?.getImageData(0, 0, 1, 1).data;
			return pixels !== undefined && pixels.some((value) => value !== 0);
		})
		.toBe(true);
	const canvas = document.querySelector('canvas')!;
	expect(canvas.width).toBe(vector.width);
});

test('a broken image byte shows the placeholder with the failed word', async () => {
	serve(() => Response.json(descriptor('final', [variant(400, 'avif', BROKEN)], attribution)));
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client() }
	});
	await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
	expect(document.querySelector('img')).toBeNull();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
	expect(document.querySelector('.aspect-2\\/3')).not.toBeNull();
});

test('a thumb caption stays outside the 28px image wrapper', async () => {
	serve(() => Response.json(descriptor('pending')));
	await render(Artwork, {
		props: { titleId: 1, name: 'The Matrix', queryClient: client(), variant: 'thumb' }
	});
	await expect.element(page.getByText('Artwork pending')).toBeVisible();
	const figure = document.querySelector('figure')!;
	expect(figure.className).toContain('inline-flex');
	const wrapper = figure.querySelector('.w-7')!;
	const caption = figure.querySelector('figcaption')!;
	expect(wrapper.contains(caption)).toBe(false);
	expect(figure.contains(caption)).toBe(true);
	expect(caption.className).toContain('min-h-4');
	expect(caption.getBoundingClientRect().right).toBeLessThanOrEqual(
		figure.getBoundingClientRect().right + 1
	);
});

test('a changed descriptor removes the prior image instead of repainting it', async () => {
	const state = { current: descriptor('final', [variant(400)], attribution) };
	serve(() => Response.json(state.current));
	const queryClient = client();
	await render(Artwork, { props: { titleId: 1, name: 'The Matrix', queryClient } });
	await expect.poll(() => document.querySelector('img')).not.toBeNull();
	state.current = descriptor('pending');
	await queryClient.invalidateQueries({ queryKey: ['artwork', 1, 'poster'] });
	await expect.element(page.getByText('Artwork pending')).toBeVisible();
	expect(document.querySelector('img')).toBeNull();
});

test('a failed refetch removes the prior final image', async () => {
	let failed = false;
	serve(() =>
		failed
			? Response.json({ status: 500, code: 'internal_error' }, { status: 500 })
			: Response.json(descriptor('final', [variant(400)], attribution))
	);
	const queryClient = client();
	await render(Artwork, { props: { titleId: 1, name: 'The Matrix', queryClient } });
	await expect.poll(() => document.querySelector('img')).not.toBeNull();
	failed = true;
	await queryClient.invalidateQueries({ queryKey: ['artwork', 1, 'poster'] });
	await expect.element(page.getByText('Artwork unavailable')).toBeVisible();
	expect(document.querySelector('img')).toBeNull();
	expect(page.getByRole('img', { name: 'The Matrix artwork' }).query()).not.toBeNull();
});
