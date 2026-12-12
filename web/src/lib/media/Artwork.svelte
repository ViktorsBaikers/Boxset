<script lang="ts">
	import { createQuery, useQueryClient, type QueryClient } from '@tanstack/svelte-query';
	import { artwork, ApiError, type ArtworkKind, type ArtworkVariant } from '../api';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { decodeThumbHashBase64, type ThumbHashImage } from './thumbhash';

	type Colour = [number, number, number];

	type Props = {
		titleId: number;
		name: string;
		kind?: ArtworkKind;
		variant?: 'grid' | 'thumb';
		sizes?: string;
		thumbhash?: string;
		palette?: { fill: Colour; ink: Colour };
		queryClient?: QueryClient;
	};

	let {
		titleId,
		name,
		kind = 'poster',
		variant = 'grid',
		sizes,
		thumbhash,
		palette,
		queryClient
	}: Props = $props();

	function validColour(colour: Colour): boolean {
		return (
			Array.isArray(colour) &&
			colour.length === 3 &&
			colour.every((value) => Number.isInteger(value) && value >= 0 && value <= 255)
		);
	}

	// The precomputed pair is applied whole or not at all; a caller can never
	// repaint one half from its own derivation.
	const contextClient = (() => {
		try {
			return useQueryClient();
		} catch {
			return undefined;
		}
	})();
	const query = createQuery(
		() => ({
			queryKey: ['artwork', titleId, kind],
			queryFn: ({ signal }: { signal?: AbortSignal }) => artwork(String(titleId), kind, signal),
			networkMode: 'always' as const,
			retry: (failureCount: number, error: unknown) => {
				if (failureCount >= 1) return false;
				const status = error instanceof ApiError ? error.status : 0;
				return status === 0 || status === 429 || status === 503;
			},
			retryDelay: () => 200,
			gcTime: 0,
			staleTime: 0
		}),
		() => queryClient ?? (contextClient as QueryClient)
	);

	const descriptor = $derived(query.isError ? undefined : query.data);
	// Explicit props win; otherwise the descriptor's published evidence is
	// the same whole pair, applied through the same custom properties.
	const effectivePalette = $derived.by(() => {
		if (palette) return palette;
		if (descriptor?.fill?.length === 3 && descriptor?.ink?.length === 3) {
			return { fill: descriptor.fill as Colour, ink: descriptor.ink as Colour };
		}
		return undefined;
	});
	const paletteStyle = $derived.by(() => {
		if (
			!effectivePalette ||
			!validColour(effectivePalette.fill) ||
			!validColour(effectivePalette.ink)
		)
			return '';
		return `--artwork-fill: rgb(${effectivePalette.fill.join(' ')}); --artwork-ink: rgb(${effectivePalette.ink.join(' ')})`;
	});
	const finalVariants = $derived<ArtworkVariant[]>(
		descriptor?.state === 'final' ? descriptor.variants : []
	);
	const avif = $derived(finalVariants.filter((variant) => variant.codec === 'avif'));
	const jpeg = $derived(finalVariants.filter((variant) => variant.codec === 'jpeg'));
	const largest = $derived(
		finalVariants.reduce<ArtworkVariant | undefined>(
			(best, variant) => (!best || variant.width > best.width ? variant : best),
			undefined
		)
	);
	const temporary = $derived(
		descriptor?.state === 'temporary' ? descriptor.variants[0] : undefined
	);
	const effectiveThumbhash = $derived(thumbhash ?? descriptor?.thumbhash);
	const thumb = $derived<ThumbHashImage | null>(
		effectiveThumbhash ? decodeThumbHashBase64(effectiveThumbhash) : null
	);
	const initials = $derived(
		name
			.trim()
			.split(/\s+/)
			.filter(Boolean)
			.slice(0, 2)
			.map((part) => [...part][0]?.toUpperCase() ?? '')
			.join('')
	);
	const aspect = $derived(
		kind === 'backdrop' || kind === 'still'
			? 'aspect-16/9'
			: kind === 'logo'
				? 'aspect-3/1'
				: 'aspect-2/3'
	);
	const fit = $derived(kind === 'logo' ? 'object-contain' : 'object-cover');
	const imageSizes = $derived(
		sizes ??
			(variant === 'thumb' ? '28px' : '(min-width: 64rem) 25vw, (min-width: 40rem) 33vw, 50vw')
	);
	const identity = $derived(
		descriptor
			? `${descriptor.revision}:${descriptor.clearEpoch}:${descriptor.state}:${descriptor.variants
					.map((value) => value.contentSha256)
					.join(',')}`
			: 'absent'
	);
	const attribution = $derived(descriptor?.source?.attributionText ?? '');

	// A byte failure is tied to the descriptor identity that produced the URL: a
	// later generation clears it without keeping the broken paint.
	let failedIdentity = $state('');
	const imageFailed = $derived(failedIdentity !== '' && failedIdentity === identity);

	const statusWord = $derived.by(() => {
		if (imageFailed) return m.artwork_failed();
		if (query.isError) {
			const status = query.error instanceof ApiError ? query.error.status : 0;
			if (status === 401) return m.artwork_session();
			if (status === 403) return m.artwork_denied();
			if (status === 422) return m.artwork_invalid();
			if (status === 409) return m.artwork_uncertain();
			return m.artwork_failed();
		}
		if (!descriptor) return m.artwork_loading();
		switch (descriptor.state) {
			case 'final':
				return finalVariants.length > 0 ? '' : m.artwork_failed();
			case 'temporary':
				return temporary ? m.artwork_temporary() : m.artwork_failed();
			case 'generated':
				return m.artwork_generated();
			case 'pending':
				return m.artwork_pending();
			case 'uncertain':
				return m.artwork_uncertain();
			default:
				return m.artwork_failed();
		}
	});
	const showStatusWord = $derived(
		statusWord !== '' && !(variant === 'grid' && !descriptor && !query.isError && !imageFailed)
	);

	let canvas = $state<HTMLCanvasElement>();

	$effect(() => {
		const image = thumb;
		if (!canvas || !image) return;
		const context = canvas.getContext('2d');
		if (!context) return;
		context.putImageData(new ImageData(image.rgba, image.width, image.height), 0, 0);
	});

	function srcset(variants: ArtworkVariant[]): string {
		return variants.map((variant) => `${variant.url} ${variant.width}w`).join(', ');
	}

	const fallback = $derived(largest ?? avif[0]);
	const showFinal = $derived(finalVariants.length > 0 && fallback !== undefined && !imageFailed);
	const showTemporary = $derived(temporary !== undefined && !imageFailed);
</script>

<figure
	class={variant === 'thumb'
		? 'me-2 inline-flex max-w-full items-start gap-2 align-middle'
		: 'mb-2 w-full'}
	style={paletteStyle || undefined}
>
	<div
		class={[
			'relative overflow-hidden rounded-cover border border-rule bg-board',
			variant === 'thumb' ? 'h-10 w-7 shrink-0' : aspect
		]}
	>
		{#key identity}
			{#if showFinal && fallback}
				<picture>
					{#if avif.length > 0}
						<source type="image/avif" srcset={srcset(avif)} sizes={imageSizes} />
					{/if}
					<img
						src={fallback.url}
						srcset={jpeg.length > 0 ? srcset(jpeg) : undefined}
						sizes={jpeg.length > 0 ? imageSizes : undefined}
						width={fallback.width}
						height={fallback.height}
						alt=""
						decoding="async"
						loading="lazy"
						class="absolute inset-0 size-full {fit}"
						onerror={() => (failedIdentity = identity)}
					/>
				</picture>
			{:else if showTemporary && temporary}
				<img
					src={temporary.url}
					width={temporary.width}
					height={temporary.height}
					alt=""
					decoding="async"
					loading="lazy"
					class="absolute inset-0 size-full {fit}"
					onerror={() => (failedIdentity = identity)}
				/>
			{:else}
				<div
					role="img"
					aria-label={m.artwork_placeholder_label({ name })}
					class="absolute inset-0 flex items-center justify-center"
					style:background-color="var(--artwork-fill, var(--color-board))"
					style:color="var(--artwork-ink, var(--color-ink))"
				>
					{#if thumb}
						<canvas
							bind:this={canvas}
							width={thumb.width}
							height={thumb.height}
							aria-hidden="true"
							class="size-full {fit}"
						></canvas>
					{:else}
						<span aria-hidden="true" class="text-title">{initials}</span>
					{/if}
				</div>
			{/if}
		{/key}
	</div>
	{#if showStatusWord || attribution}
		<figcaption
			class={variant === 'thumb'
				? 'min-h-4 min-w-0 text-data text-ink-muted'
				: 'mt-1 min-h-4 text-data text-ink-muted'}
		>
			{#if showStatusWord}<span class="block">{statusWord}</span>{/if}
			{#if attribution}<span class="block">{m.artwork_attribution({ source: attribution })}</span
				>{/if}
		</figcaption>
	{/if}
</figure>
