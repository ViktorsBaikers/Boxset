<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import {
		ApiError,
		addSeries,
		applySeriesMapping,
		applySeriesScope,
		followSeries,
		libraries as listLibraries,
		prepareSeriesMapping,
		previewSeriesScope,
		refreshSeries,
		reviewSeriesMapping,
		seriesAuthority,
		seriesMappingResult,
		saveTVDBAccess,
		seriesWanted,
		wantedNextCursor,
		session,
		tvdbAccess,
		type MappingPreview,
		type ScopePreview,
		type ScopePreviewBody,
		type SeriesOperation,
		type SeriesWantedRow
	} from '../../lib/api';
	import SeriesAuthorityView from '../../lib/series/SeriesAuthority.svelte';
	import SeriesMapping from '../../lib/series/SeriesMapping.svelte';
	import SeriesScope from '../../lib/series/SeriesScope.svelte';
	import SeriesSearch from '../../lib/series/SeriesSearch.svelte';
	import TvdbAccess from '../../lib/series/TvdbAccess.svelte';
	import Button from '../../lib/ui/Button.svelte';
	import Field from '../../lib/ui/Field.svelte';
	import Status from '../../lib/ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	function requestId(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(16));
		return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
	}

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
	const canManage = $derived(rights.includes('library:manage'));

	const failure = $derived.by(() => {
		const status = current.error instanceof ApiError ? current.error.status : 0;
		if (status === 401) return m.session_required();
		if (status === 403) return m.series_denied();
		return m.series_error();
	});

	const libraries = createQuery(() => ({
		queryKey: ['libraries'],
		queryFn: ({ signal }) => listLibraries(signal),
		enabled: canRead,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const libraryList = $derived(libraries.data ?? []);
	let addLibraryId = $state<number | undefined>(undefined);
	let addName = $state('');
	let addProvider = $state<'tmdb' | 'tvdb'>('tmdb');
	let addProviderId = $state('');
	let addType = $state<'standard' | 'daily' | 'anime' | ''>('');
	let addBusy = $state(false);
	let addError = $state<string | null>(null);
	let addAttempted = $state(false);
	const addNameMissing = $derived(addAttempted && addName.trim() === '');
	const addIdMissing = $derived(addAttempted && addProviderId.trim() === '');

	let titleId = $state<number | undefined>(undefined);
	let titleText = $state('');
	let titleAttempted = $state(false);
	const titleInvalid = $derived(
		titleAttempted && (!Number.isSafeInteger(Number(titleText)) || Number(titleText) < 1)
	);
	let slotId = $state<number | undefined>(undefined);

	const authority = createQuery(() => ({
		queryKey: ['series', 'authority', titleId],
		queryFn: ({ signal }) => seriesAuthority(titleId ?? 0, signal),
		enabled: canRead && titleId !== undefined,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const slots = $derived(authority.data?.slots ?? []);
	const activeSlot = $derived(slotId ?? slots[0]?.slotId);

	const wanted = createQuery(() => ({
		queryKey: ['series', 'wanted', titleId, activeSlot],
		queryFn: ({ signal }) => seriesWanted(titleId ?? 0, { slotId: activeSlot ?? 0 }, signal),
		enabled: canRead && titleId !== undefined && activeSlot !== undefined,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	let extraRows = $state<SeriesWantedRow[]>([]);
	// null: no extra page fetched yet (first-page cursor stands).
	// { cursor }: last extra page's cursor; '' means exhausted, so the
	// first-page cursor never resurrects into another Load more.
	let extraState = $state<{ cursor: string } | null>(null);
	let loadMoreBusy = $state(false);
	const rows = $derived([...(wanted.data?.items ?? []), ...extraRows]);
	const nextCursor = $derived(wantedNextCursor(wanted.data?.nextCursor, extraState));

	let scopePreview = $state<ScopePreview | null>(null);
	let scopeBusy = $state(false);
	let scopeError = $state<string | null>(null);
	let lastScopeOperation = $state<SeriesOperation | null>(null);
	let mappingPreview = $state<MappingPreview | null>(null);
	let mappingBusy = $state(false);
	let mappingError = $state<string | null>(null);
	let operationText = $state('');
	const operationInvalid = $derived(
		operationText !== '' &&
			(!Number.isSafeInteger(Number(operationText)) || Number(operationText) < 1)
	);
	let notice = $state<string | null>(null);
	let noticeEl = $state<HTMLElement | undefined>(undefined);
	$effect(() => {
		if (notice) noticeEl?.focus();
	});

	function resetTransient() {
		scopePreview = null;
		lastScopeOperation = null;
		extraRows = [];
		extraState = null;
	}

	function deniedWord(error: unknown): string {
		if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
			return m.series_denied();
		}
		return m.series_error();
	}

	const tvdb = createQuery(() => ({
		queryKey: ['series', 'tvdb-access'],
		queryFn: ({ signal }) => tvdbAccess(signal),
		enabled: canRead && rights.includes('providers:manage'),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	let tvdbBusy = $state(false);
	let tvdbError = $state<string | null>(null);
	async function doSaveTVDB(mode: 'project' | 'subscriber', pin: string) {
		if (!tvdb.data) return;
		tvdbBusy = true;
		tvdbError = null;
		try {
			await saveTVDBAccess({
				mode,
				expectedRevision: tvdb.data.revision,
				...(mode === 'subscriber' && pin ? { pin } : {})
			});
			notice = m.tvdb_saved();
			void tvdb.refetch();
		} catch (error) {
			tvdbError = errorWord(error, m.series_error());
		} finally {
			tvdbBusy = false;
		}
	}
	async function doClearTVDB() {
		if (!tvdb.data) return;
		tvdbBusy = true;
		tvdbError = null;
		try {
			await saveTVDBAccess({
				mode: 'project',
				clearPin: true,
				expectedRevision: tvdb.data.revision
			});
			notice = m.tvdb_cleared();
			void tvdb.refetch();
		} catch (error) {
			tvdbError = errorWord(error, m.series_error());
		} finally {
			tvdbBusy = false;
		}
	}

	function errorWord(error: unknown, stale: string): string {
		if (error instanceof ApiError && error.status === 409) return stale;
		if (error instanceof ApiError && error.status === 403) return m.series_denied();
		return m.series_error();
	}

	async function submitAdd(event: SubmitEvent) {
		event.preventDefault();
		addAttempted = true;
		const libraryId = addLibraryId ?? libraryList[0]?.id;
		if (libraryId === undefined || addName.trim() === '' || addProviderId.trim() === '') return;
		addBusy = true;
		addError = null;
		try {
			const op = await addSeries({
				libraryId,
				title: addName.trim(),
				candidate: { provider: addProvider, id: addProviderId.trim() },
				...(addType ? { seriesType: addType } : {}),
				requestId: requestId()
			});
			titleId = op.titleId;
			titleText = String(op.titleId);
			slotId = undefined;
			resetTransient();
			notice = m.series_add_done();
			void authority.refetch();
		} catch (error) {
			addError = errorWord(error, m.series_error());
		} finally {
			addBusy = false;
		}
	}

	function openTitle(event: SubmitEvent) {
		event.preventDefault();
		titleAttempted = true;
		const parsed = Number(titleText);
		if (Number.isSafeInteger(parsed) && parsed >= 1) {
			titleId = parsed;
			slotId = undefined;
			resetTransient();
			mappingPreview = null;
			notice = null;
		}
	}

	async function refetchAll() {
		extraRows = [];
		extraState = null;
		await Promise.all([authority.refetch(), wanted.refetch()]);
	}

	async function loadMoreWanted() {
		if (loadMoreBusy || titleId === undefined || activeSlot === undefined || !nextCursor) return;
		loadMoreBusy = true;
		try {
			const page = await seriesWanted(titleId, {
				slotId: activeSlot,
				cursor: nextCursor
			});
			extraRows = [...extraRows, ...page.items];
			extraState = { cursor: page.nextCursor ?? '' };
		} catch (error) {
			scopeError = errorWord(error, m.series_error());
		} finally {
			loadMoreBusy = false;
		}
	}

	async function doRefresh() {
		if (titleId === undefined) return;
		scopeBusy = true;
		scopeError = null;
		try {
			await refreshSeries(titleId);
			notice = m.series_refresh_done();
			await refetchAll();
		} catch (error) {
			scopeError = errorWord(error, m.series_error());
		} finally {
			scopeBusy = false;
		}
	}

	async function doPreview(preset: ScopePreviewBody['preset']) {
		if (titleId === undefined || activeSlot === undefined) return;
		lastScopeOperation = null;
		scopeBusy = true;
		scopeError = null;
		try {
			scopePreview = await previewSeriesScope(titleId, {
				slotId: activeSlot,
				target: { kind: 'series', mappingRevision: 0 },
				preset,
				futureRule: { kind: 'none' },
				evaluationZone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
				expectedRevision: slots.find((s) => s.slotId === activeSlot)?.scope?.revision ?? 0,
				requestId: requestId()
			});
		} catch (error) {
			scopePreview = null;
			scopeError = errorWord(error, m.series_scope_stale());
		} finally {
			scopeBusy = false;
		}
	}

	async function doApplyScope() {
		if (titleId === undefined || !scopePreview) return;
		scopeBusy = true;
		scopeError = null;
		try {
			const op = await applySeriesScope(
				titleId,
				scopePreview.id,
				scopePreview.revision,
				requestId()
			);
			lastScopeOperation = op;
			scopePreview = null;
			notice = m.series_operation_done({
				action: op.action,
				applied: op.applied,
				total: op.total
			});
			await refetchAll();
		} catch (error) {
			scopeError = errorWord(error, m.series_scope_stale());
		} finally {
			scopeBusy = false;
		}
	}

	async function doFollow() {
		if (titleId === undefined || !lastScopeOperation) return;
		scopeBusy = true;
		scopeError = null;
		try {
			if (lastScopeOperation.scopeOperationId === undefined) return;
			const follow = await followSeries(titleId, lastScopeOperation.scopeOperationId);
			lastScopeOperation = null;
			notice = m.series_operation_done({
				action: follow.operation.action,
				applied: follow.operation.applied,
				total: follow.operation.total
			});
			await refetchAll();
		} catch (error) {
			scopeError = errorWord(error, m.series_error());
		} finally {
			scopeBusy = false;
		}
	}

	async function doPrepareMapping() {
		if (titleId === undefined) return;
		mappingBusy = true;
		mappingError = null;
		try {
			const prep = await prepareSeriesMapping(titleId, {
				provider: 'tmdb',
				order: 'tmdb_default',
				expectedRevision: 0,
				requestId: requestId()
			});
			operationText = String(prep.operation.id);
			mappingPreview = prep.preview;
		} catch (error) {
			mappingError = errorWord(error, m.series_error());
		} finally {
			mappingBusy = false;
		}
	}

	async function doResolveMapping() {
		const operationId = Number(operationText);
		if (titleId === undefined || !Number.isSafeInteger(operationId) || operationId < 1) return;
		mappingBusy = true;
		mappingError = null;
		try {
			mappingPreview = await seriesMappingResult(titleId, operationId);
		} catch (error) {
			mappingPreview = null;
			mappingError = errorWord(error, m.series_error());
		} finally {
			mappingBusy = false;
		}
	}

	async function doReview(
		decisions: { entryId: number; decision: 'pending' | 'accept' | 'retain' | 'reject' }[]
	) {
		if (titleId === undefined || !mappingPreview) return;
		if (decisions.length === 0) {
			mappingError = m.series_review_empty();
			return;
		}
		mappingBusy = true;
		mappingError = null;
		try {
			mappingPreview = await reviewSeriesMapping(
				titleId,
				mappingPreview.id,
				mappingPreview.revision,
				decisions
			);
		} catch (error) {
			mappingError = errorWord(error, m.series_scope_stale());
		} finally {
			mappingBusy = false;
		}
	}

	async function doApplyMapping() {
		if (titleId === undefined || !mappingPreview) return;
		mappingBusy = true;
		mappingError = null;
		try {
			const op = await applySeriesMapping(
				titleId,
				mappingPreview.id,
				mappingPreview.revision,
				requestId()
			);
			notice = m.series_operation_done({
				action: op.action,
				applied: op.applied,
				total: op.total
			});
			await refetchAll();
		} catch (error) {
			mappingError = errorWord(error, m.series_scope_stale());
		} finally {
			mappingBusy = false;
		}
	}

	function stateWord(row: SeriesWantedRow): string {
		switch (row.state) {
			case 'missing':
				return m.series_state_missing();
			case 'available':
				return m.series_state_available();
			case 'unaired':
				return m.series_state_unaired();
			case 'unknown_air':
				return m.series_state_unknown_air();
			case 'unmonitored':
				return m.series_state_unmonitored();
			case 'grabbing':
				return m.series_state_grabbing();
			case 'partial':
				return m.series_state_partial();
			case 'upgrade':
				return m.series_state_upgrade();
			case 'blocked':
				return m.series_state_blocked();
			default:
				return row.state;
		}
	}

	function airWord(row: SeriesWantedRow): string {
		if (row.air.precision === 'date' && row.air.sourceDate) {
			return m.series_air_date({ date: row.air.sourceDate });
		}
		if (row.air.precision === 'instant' && row.air.sourceUtc) {
			let zone: string | undefined;
			try {
				if (row.air.sourceZone) {
					zone = new Intl.DateTimeFormat(undefined, {
						timeZone: row.air.sourceZone
					}).resolvedOptions().timeZone;
				}
			} catch {
				zone = undefined;
			}
			return m.series_air_instant({
				when: new Intl.DateTimeFormat(undefined, {
					dateStyle: 'medium',
					timeStyle: 'short',
					timeZone: zone
				}).format(new Date(row.air.sourceUtc * 1000))
			});
		}
		return m.series_air_unknown();
	}
</script>

<svelte:head><title>{m.series_title()} · {m.app_name()}</title></svelte:head>

<main class="mx-auto flex w-full max-w-5xl flex-col gap-6 px-4 py-8">
	<header class="flex flex-wrap items-end justify-between gap-4">
		<h1 class="text-title text-ink">{m.series_title()}</h1>
		{#if titleId !== undefined && canManage}
			<Button disabled={scopeBusy} onclick={() => void doRefresh()}>
				{m.series_refresh()}
			</Button>
		{/if}
	</header>

	{#if current.isPending}
		<Status>{m.series_loading()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
		<Button variant="ghost" onclick={() => void current.refetch()}>{m.series_retry()}</Button>
	{:else if !canRead}
		<Status tone="fault">{m.series_denied()}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
		<Button variant="ghost" onclick={() => void current.refetch()}>{m.series_retry()}</Button>
	{:else}
		{#if canManage && libraries.isPending}
			<Status>{m.series_loading()}</Status>
		{:else if canManage && libraries.isError}
			<Status tone="fault">{deniedWord(libraries.error)}</Status>
			<Button variant="ghost" onclick={() => void libraries.refetch()}>{m.series_retry()}</Button>
		{:else if canManage && libraryList.length === 0}
			<a class="text-control text-ink underline" href={resolve('/settings')}
				>{m.series_libraries_empty()}</a
			>
		{:else if canManage}
			<form onsubmit={submitAdd} class="flex flex-wrap items-end gap-3">
				<label class="flex flex-col gap-1 text-control text-ink">
					{m.series_add_library()}
					<select
						bind:value={addLibraryId}
						class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
					>
						{#each libraryList as library (library.id)}
							<option value={library.id}>{library.name}</option>
						{/each}
					</select>
				</label>
				<Field
					id="series-add-name"
					label={m.series_add_name()}
					value={addName}
					error={addNameMissing ? m.series_field_required() : undefined}
					oninput={(event) => (addName = event.currentTarget.value)}
				/>
				<label class="flex flex-col gap-1 text-control text-ink">
					{m.series_add_provider()}
					<select
						bind:value={addProvider}
						class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
					>
						<option value="tmdb">TMDB</option>
						<option value="tvdb">TVDB</option>
					</select>
				</label>
				<Field
					id="series-add-provider-id"
					label={m.series_add_provider_id()}
					value={addProviderId}
					error={addIdMissing ? m.series_field_required() : undefined}
					oninput={(event) => (addProviderId = event.currentTarget.value)}
					inputmode="numeric"
				/>
				<label class="flex flex-col gap-1 text-control text-ink">
					{m.series_add_type()}
					<select
						bind:value={addType}
						class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
					>
						<option value="">{m.series_add_type_unknown()}</option>
						<option value="standard">{m.series_type_standard()}</option>
						<option value="daily">{m.series_type_daily()}</option>
						<option value="anime">{m.series_type_anime()}</option>
					</select>
				</label>
				<Button
					variant="primary"
					type="submit"
					disabled={addBusy || addNameMissing || addIdMissing}
				>
					{m.series_add_submit()}
				</Button>
			</form>
			{#if addError}
				<Status tone="fault">{addError}</Status>
			{/if}
		{/if}

		<form onsubmit={openTitle} class="flex flex-wrap items-end gap-3">
			<Field
				id="series-open-title"
				label={m.series_open_title()}
				value={titleText}
				error={titleInvalid ? m.series_title_invalid() : undefined}
				oninput={(event) => (titleText = event.currentTarget.value)}
				inputmode="numeric"
			/>
			<Button type="submit" disabled={titleInvalid}>{m.series_open_submit()}</Button>
		</form>

		{#if notice}
			<div tabindex="-1" bind:this={noticeEl}>
				<Status tone="done">{notice}</Status>
			</div>
		{/if}

		{#if titleId !== undefined}
			{#if authority.isPending}
				<Status>{m.series_loading()}</Status>
			{:else if authority.isError}
				<Status tone="fault">{deniedWord(authority.error)}</Status>
				<Button variant="ghost" onclick={() => void authority.refetch()}>{m.series_retry()}</Button>
			{:else if authority.data}
				{#if authority.isFetching}
					<Status>{m.series_showing_previous()}</Status>
				{/if}
				<SeriesAuthorityView authority={authority.data} />

				{#if slots.length > 1}
					<label class="flex flex-col gap-1 text-control text-ink">
						{m.series_slot_version()}
						<select
							bind:value={slotId}
							onchange={() => resetTransient()}
							class="rounded-control border border-rule bg-board px-2 py-2 text-body text-ink"
						>
							{#each slots as slot (slot.slotId)}
								<option value={slot.slotId}>{slot.label || slot.profile} #{slot.slotId}</option>
							{/each}
						</select>
					</label>
				{/if}

				<SeriesScope
					preview={scopePreview}
					busy={scopeBusy}
					error={scopeError}
					{canManage}
					canFollow={lastScopeOperation !== null &&
						lastScopeOperation.scopeOperationId !== undefined}
					onPreview={(preset) => void doPreview(preset)}
					onApply={() => void doApplyScope()}
					onFollow={() => void doFollow()}
					onPresetChange={() => {
						scopePreview = null;
						lastScopeOperation = null;
					}}
				/>

				<SeriesSearch
					{titleId}
					slotId={activeSlot}
					episodes={rows}
					{canManage}
					ongrabbed={() => void wanted.refetch()}
				/>

				<section aria-labelledby="series-wanted-heading" class="flex flex-col gap-3">
					<h2 id="series-wanted-heading" class="text-title text-ink">
						{m.series_wanted_heading()}
					</h2>
					{#if wanted.isPending}
						<Status>{m.series_loading()}</Status>
					{:else if wanted.isError}
						<Status tone="fault">{deniedWord(wanted.error)}</Status>
						<Button variant="ghost" onclick={() => void wanted.refetch()}>{m.series_retry()}</Button
						>
					{:else if wanted.data}
						{#if wanted.isFetching}
							<Status>{m.series_showing_previous()}</Status>
						{/if}
						<p class="text-data text-ink-muted">
							{m.series_counts({
								desired: wanted.data.counts.desired,
								available: wanted.data.counts.available,
								remaining: wanted.data.counts.remaining
							})}
						</p>
						{#if rows.length === 0}
							<Status>{m.series_empty()}</Status>
							<p class="text-data text-ink-muted">{m.series_empty_hint()}</p>
						{:else}
							<ul class="flex flex-col gap-2">
								{#each rows as row (row.episodeId)}
									<li class="rounded-cover border border-rule bg-board px-3 py-2">
										{#if row.headerDenied}
											<p class="text-body text-ink">S{row.season} E{row.number}</p>
											<Status tone="fault">{m.series_header_denied()}</Status>
										{:else}
											<p class="text-body text-ink">
												S{row.season} E{row.number} · {stateWord(row)}
											</p>
											<p class="text-data text-ink-muted">{airWord(row)}</p>
										{/if}
									</li>
								{/each}
							</ul>
							<p class="text-data text-ink-muted">
								{m.series_showing_count({ shown: rows.length, total: wanted.data.total })}
							</p>
							{#if nextCursor}
								<Button disabled={scopeBusy || loadMoreBusy} onclick={() => void loadMoreWanted()}>
									{m.series_load_more()}
								</Button>
							{/if}
						{/if}
					{/if}
				</section>

				<section class="flex flex-col gap-3" aria-label={m.series_mapping_heading()}>
					<div class="flex flex-wrap items-end gap-2">
						<Field
							id="series-mapping-operation"
							label={m.series_mapping_operation()}
							value={operationText}
							error={operationInvalid ? m.series_operation_invalid() : undefined}
							oninput={(event) => (operationText = event.currentTarget.value)}
							inputmode="numeric"
						/>
						<Button
							disabled={mappingBusy || operationInvalid || operationText === ''}
							onclick={() => void doResolveMapping()}
						>
							{m.series_mapping_resolve()}
						</Button>
						{#if canManage}
							<Button disabled={mappingBusy} onclick={() => void doPrepareMapping()}>
								{m.series_mapping_prepare()}
							</Button>
						{/if}
					</div>
					<SeriesMapping
						preview={mappingPreview}
						busy={mappingBusy}
						error={mappingError}
						{canManage}
						onReview={(decisions) => void doReview(decisions)}
						onApply={() => void doApplyMapping()}
					/>
				</section>

				{#if tvdb.data}
					<TvdbAccess
						access={tvdb.data}
						busy={tvdbBusy}
						error={tvdbError}
						canManage={rights.includes('providers:manage')}
						onSave={(mode, pin) => void doSaveTVDB(mode, pin)}
						onClear={() => void doClearTVDB()}
					/>
				{:else if tvdb.isError}
					<Status tone="fault">{deniedWord(tvdb.error)}</Status>
				{/if}
			{/if}
		{/if}
	{/if}
</main>
