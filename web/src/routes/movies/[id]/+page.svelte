<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		ApiError,
		importCorrection,
		importReview,
		movie,
		movieManagement,
		poster,
		renamePreview,
		session
	} from '../../../lib/api';
	import Review from '../../../lib/movies/review.svelte';
	import Button from '../../../lib/ui/Button.svelte';
	import Status from '../../../lib/ui/Status.svelte';
	import { m } from '../../../../.svelte-kit/paraglide/messages.js';

	const id = $derived(Number(page.params.id ?? 0));
	const validId = $derived(Number.isInteger(id) && id > 0);
	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const rights = $derived(current.data?.rights ?? []);
	const canRead = $derived(rights.includes('library:read'));
	const detail = createQuery(() => ({
		queryKey: ['movie', id],
		queryFn: ({ signal }) => movie(id, signal),
		enabled: canRead && validId,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canManage = $derived(rights.includes('library:manage'));
	const management = createQuery(() => ({
		queryKey: ['movie-management', id],
		queryFn: ({ signal }) => movieManagement(id, signal),
		enabled: canManage && validId,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const preview = createQuery(() => ({
		queryKey: ['movie-rename-preview', id],
		queryFn: ({ signal }) => renamePreview(id, signal),
		enabled: canManage && validId,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	// The import review is keyed by the selected operation. The page URL names
	// it explicitly; the management read is only a fallback for a current one.
	const reviewOperation = $derived(
		Number(page.url.searchParams.get('operationId') ?? '') ||
			management.data?.currentOperation?.id ||
			0
	);
	const correctionId = $derived(Number(page.url.searchParams.get('correctionId') ?? '') || 0);
	const correctionNamespace = $derived(
		page.url.searchParams.get('namespace') === 'removal' ? 'removal' : 'grab'
	);
	const review = createQuery(() => ({
		queryKey: ['movie-import-review', reviewOperation],
		queryFn: ({ signal }) => importReview(reviewOperation, 0, 50, signal),
		enabled: canManage && validId && reviewOperation > 0,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const correction = createQuery(() => ({
		queryKey: ['movie-import-correction', reviewOperation, correctionId, correctionNamespace],
		queryFn: ({ signal }) =>
			importCorrection(reviewOperation, correctionId, correctionNamespace, signal),
		enabled: canManage && validId && reviewOperation > 0 && correctionId > 0,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const reviewError = $derived.by(() => {
		if (!review.isError) return '';
		const status = review.error instanceof ApiError ? review.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 404) return m.review_import_empty();
		return m.review_error();
	});
	const correctionError = $derived.by(() => {
		if (!correction.isError) return '';
		const status = correction.error instanceof ApiError ? correction.error.status : 0;
		if (status === 401) return m.session_required();
		return m.review_error();
	});

	// A selected review row is inspection only; the accepted correction is
	// read by its own unique id from the URL, never by "latest".
	function selectCorrection(slotId: number) {
		const accepted = review.data?.correction;
		if (!accepted || reviewOperation <= 0) return;
		if (!accepted.members.some((member) => member.slotId === slotId)) return;
		const url = new URL(page.url.href);
		url.searchParams.set('operationId', String(reviewOperation));
		url.searchParams.set('correctionId', String(accepted.id));
		url.searchParams.set('namespace', accepted.namespace);
		void goto(url, { replace: true, reset: false });
	}
	const managementDenied = $derived(
		!canManage || (management.error instanceof ApiError && management.error.status === 403)
	);
	const managementError = $derived.by(() => {
		if (!management.isError || managementDenied) return '';
		const status = management.error instanceof ApiError ? management.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 404) return m.movie_detail_not_found();
		return m.review_error();
	});
	const previewError = $derived.by(() => {
		if (!preview.isError) return '';
		const status = preview.error instanceof ApiError ? preview.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 404) return m.movie_detail_not_found();
		if (status === 409) return m.review_preview_stale();
		return m.review_error();
	});
	const failure = $derived.by(() => {
		const status = detail.error instanceof ApiError ? detail.error.status : 0;
		if (status === 404) return m.movie_detail_not_found();
		if (status === 401) return m.session_required();
		if (status === 403) return m.library_denied();
		return m.movie_detail_error();
	});
	const sessionDenied = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		return status === 401 || status === 403;
	});
	const detailDenied = $derived.by(() => {
		const status = detail.error instanceof ApiError ? detail.error.status : 0;
		return status === 401 || status === 403;
	});
	const pageTitle = $derived.by(() => {
		if (detail.data?.name) return detail.data.name;
		if (sessionDenied || detailDenied) return m.movie_detail_denied();
		if (!current.isPending && current.isSuccess && !canRead) return m.movie_detail_denied();
		const status = detail.error instanceof ApiError ? detail.error.status : 0;
		if (!validId || status === 404) return m.movie_detail_not_found();
		return m.movie_detail_title();
	});
	function formatSize(bytes: number): string {
		const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
		let value = bytes;
		let unit = 0;
		while (value >= 1024 && unit < units.length - 1) {
			value /= 1024;
			unit++;
		}
		return unit === 0 ? `${value} ${units[unit]}` : `${value.toFixed(1)} ${units[unit]}`;
	}

	let detailPosterFailure = $state('');
	let detailPosterURL = $state('');

	function detailPosterReason(error: unknown): string {
		const code = error instanceof ApiError ? error.code : '';
		const status = error instanceof ApiError ? error.status : 0;
		const reason = error instanceof ApiError ? error.params?.reason : undefined;
		if (code === 'poster_corrupt') return m.poster_corrupt_reason();
		if (code === 'poster_oversize') return m.poster_oversize_reason();
		if (code === 'rights_unavailable' || reason === 'rights_unavailable')
			return m.poster_rights_reason();
		if (status === 0 || status === 429 || status === 502 || status === 503)
			return m.poster_outage_reason();
		return m.poster_unavailable_reason();
	}

	// The cover is fetched through the same authenticated client as every other
	// API read, so a failure has a reason and a changed revision retries the one
	// admitted size. Writes here stay out of the effect's dependencies.
	$effect(() => {
		const data = detail.data;
		detailPosterURL = '';
		detailPosterFailure = '';
		if (!data?.posterPath) return;
		let cancelled = false;
		let objectURL = '';
		void poster(id, 500)
			.then((blob) => {
				if (cancelled) return;
				objectURL = URL.createObjectURL(blob);
				detailPosterURL = objectURL;
			})
			.catch((error) => {
				if (!cancelled) detailPosterFailure = detailPosterReason(error);
			});
		return () => {
			cancelled = true;
			if (objectURL) URL.revokeObjectURL(objectURL);
		};
	});

	// languageOf names the script's own language so a browser picks per-script
	// fallbacks instead of synthesizing Latin glyphs for another script.
	function languageOf(text: string): string | undefined {
		if (!text || /^[\p{Script=Latin}\p{N}\p{P}\p{Zs}]*$/u.test(text)) return 'en';
		if (/[\p{Script=Hiragana}\p{Script=Katakana}]/u.test(text)) return 'ja';
		if (/\p{Script=Hangul}/u.test(text)) return 'ko';
		if (/\p{Script=Han}/u.test(text)) return 'zh';
		return undefined;
	}

	function stateLabel(mediaState: string): string {
		if (mediaState === 'on_disk') return m.library_on_disk();
		if (mediaState === 'upgrade') return m.library_upgrade();
		return m.library_missing();
	}

	function reasonLabel(reason: string): string {
		switch (reason) {
			case 'rights_unavailable':
				return m.movie_reason_rights_unavailable();
			case 'identity_conflict':
				return m.movie_reason_identity_conflict();
			case 'metadata_stale':
				return m.movie_reason_metadata_stale();
			case 'metadata_unavailable':
				return m.movie_reason_metadata_unavailable();
			case 'media_missing':
				return m.movie_reason_media_missing();
			default:
				return m.movie_reason_source_unavailable();
		}
	}
</script>

<svelte:head><title>{pageTitle} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-4xl flex-col gap-6 px-4 py-8">
	<a class="text-control text-ink underline decoration-rule" href={resolve('/library')}
		>{m.movie_detail_back()}</a
	>
	{#if !validId}
		<Status tone="fault">{m.movie_detail_not_found()}</Status>
	{:else if current.isPending}
		<Status>{m.movie_detail_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{m.movie_detail_error()}</Status>
		{#if sessionDenied}
			<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a
			>
		{:else}
			<Button variant="ghost" onclick={() => void current.refetch()}>{m.search_retry()}</Button>
		{/if}
	{:else if !canRead}
		<Status tone="fault">{m.library_denied()}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
	{:else if detail.isPending}
		<Status>{m.movie_detail_loading()}</Status>
	{:else if detail.isError}
		<Status tone="fault">{failure}</Status>
		{#if detailDenied}
			<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a
			>
		{:else}
			<Button variant="ghost" onclick={() => void detail.refetch()}>{m.search_retry()}</Button>
		{/if}
	{:else if detail.data}
		{@const movie = detail.data}
		<header class="flex flex-col gap-4 sm:flex-row sm:items-start">
			{#if movie.posterPath && !detailPosterFailure}
				<div class="aspect-2/3 w-full rounded-cover border border-rule bg-board sm:w-40">
					{#if detailPosterURL}
						<img class="h-full w-full rounded-cover object-cover" src={detailPosterURL} alt="" />
					{/if}
				</div>
			{/if}
			<div class="flex min-w-0 flex-col gap-1">
				<h1 class="text-headline" lang={languageOf(movie.name)}>
					{movie.name || m.movie_name_unavailable()}{#if movie.year}
						({movie.year}){/if}
				</h1>
				<p class="text-body text-ink-muted">{movie.overview || m.movie_overview_unavailable()}</p>
				{#if detailPosterFailure}
					<p role="status" class="text-data text-ink-muted">{detailPosterFailure}</p>
				{/if}
			</div>
		</header>
		{#if movie.reasons.length > 0}
			<ul class="flex flex-col gap-1" aria-label={m.movie_detail_why()}>
				{#each movie.reasons as reason (reason)}
					<li class="text-data text-ink-muted">{reasonLabel(reason)}</li>
				{/each}
			</ul>
		{/if}
		<dl class="grid grid-cols-2 gap-3 text-control sm:grid-cols-3">
			<div>
				<dt class="text-label text-ink-muted">{m.movie_detail_state()}</dt>
				<dd class="text-ink">{stateLabel(movie.mediaState)}</dd>
			</div>
			<div>
				<dt class="text-label text-ink-muted">{m.movie_detail_profile()}</dt>
				<dd class="text-ink">{movie.profile || m.library_unavailable()}</dd>
			</div>
			<div>
				<dt class="text-label text-ink-muted">{m.movie_detail_size()}</dt>
				<dd class="text-ink">
					{movie.sizeBytes > 0 ? formatSize(movie.sizeBytes) : m.library_unavailable()}
				</dd>
			</div>
		</dl>
		<Review
			management={management.data}
			preview={preview.data}
			review={review.data}
			correction={correction.data}
			pending={canManage && management.isPending}
			previewPending={canManage && preview.isPending}
			reviewPending={canManage && review.isFetching}
			correctionPending={canManage && correction.isFetching}
			{previewError}
			{reviewError}
			{correctionError}
			denied={managementDenied}
			error={managementError}
			onCorrection={selectCorrection}
		/>
		<section class="flex flex-col gap-2">
			<h2 class="text-title">{m.movie_detail_files()}</h2>
			{#if movie.files.length === 0}
				<Status>{m.movie_detail_no_files()}</Status>
			{:else}
				<ul class="flex flex-col gap-2">
					{#each movie.files as file (file.id)}
						<li class="rounded-control border border-rule p-3 text-control text-ink">
							{file.relativePath}
							<span class="ms-2 text-data text-ink-muted"
								>{file.quality || m.movie_detail_unknown_quality()}</span
							>
						</li>
					{/each}
				</ul>
			{/if}
		</section>
		<section class="flex flex-col gap-2">
			<h2 class="text-title">{m.movie_detail_history()}</h2>
			{#if movie.history.length === 0}
				<Status>{m.movie_detail_no_history()}</Status>
			{:else}
				<ol class="flex flex-col gap-1">
					{#each movie.history as entry (entry.id)}
						<li class="text-data text-ink-muted">{entry.kind} · {entry.detail}</li>
					{/each}
				</ol>
			{/if}
		</section>
		<section class="flex flex-col gap-2">
			<h2 class="text-title">{m.movie_detail_tags()}</h2>
			{#if movie.tags.length === 0}
				<Status>{m.movie_detail_no_tags()}</Status>
			{:else}
				<ul class="flex flex-wrap gap-2">
					{#each movie.tags as tag (tag.id)}
						<li class="rounded-control border border-rule px-2 py-1 text-label text-ink">
							{tag.name}
						</li>
					{/each}
				</ul>
			{/if}
		</section>
	{/if}
</main>
