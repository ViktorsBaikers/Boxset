<script lang="ts">
	import {
		ApiError,
		getEverydaySearch,
		type EverydaySearchPage,
		type EverydaySearchResult
	} from '../api';
	import { everydaySearchQueryKey, normalizeSearchTerm } from '../library/query';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Four-kind global search over the one combined page. Every request
	// carries its canonical key; a response paints only while it is still
	// the latest request for the current term, so a stale answer arriving
	// after the user kept typing can never overwrite newer results.
	let { language = 'en' }: { language?: string } = $props();

	const kindOrder = ['title', 'person', 'setting', 'action'] as const;
	type Kind = (typeof kindOrder)[number];

	let raw = $state('');
	let status = $state<'idle' | 'loading' | 'ready' | 'error' | 'denied'>('idle');
	let page = $state<EverydaySearchPage | null>(null);
	let extraItems = $state<EverydaySearchResult[]>([]);
	let nextCursor = $state<string | null>(null);
	let requestSeq = 0;
	let controller: AbortController | null = null;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let currentKey = '';

	function kindLabel(kind: string): string {
		switch (kind) {
			case 'title':
				return m.global_search_kind_title();
			case 'person':
				return m.global_search_kind_person();
			case 'setting':
				return m.global_search_kind_setting();
			default:
				return m.global_search_kind_action();
		}
	}

	function grouped(items: EverydaySearchResult[]): { kind: Kind; items: EverydaySearchResult[] }[] {
		const out: { kind: Kind; items: EverydaySearchResult[] }[] = [];
		for (const kind of kindOrder) {
			const group = items.filter((i) => i.kind === kind);
			if (group.length) out.push({ kind, items: group });
		}
		return out;
	}

	async function fetchPage(term: string, cursor?: string) {
		const key = JSON.stringify(everydaySearchQueryKey('search', term, language, cursor));
		currentKey = key;
		const seq = ++requestSeq;
		controller?.abort();
		controller = new AbortController();
		if (!cursor) {
			status = 'loading';
			page = null;
			extraItems = [];
			nextCursor = null;
		}
		try {
			const result = await getEverydaySearch(
				{ q: term, language, limit: 20, ...(cursor ? { cursor } : {}) },
				controller.signal
			);
			// Stale guard: only the latest request for the current term paints.
			if (seq !== requestSeq) return;
			if (normalizeSearchTerm(raw) !== term) return;
			if (key !== currentKey) return;
			if (cursor) {
				const seen = new Set([...(page?.items ?? []), ...extraItems].map((i) => i.id));
				extraItems = [...extraItems, ...(result.items ?? []).filter((i) => !seen.has(i.id))];
				nextCursor = result.nextCursor ?? null;
			} else {
				page = result;
				nextCursor = result.nextCursor ?? null;
			}
			status = 'ready';
		} catch (err) {
			if (seq !== requestSeq) return;
			if (err instanceof DOMException && err.name === 'AbortError') return;
			status = err instanceof ApiError && err.status === 403 ? 'denied' : 'error';
		}
	}

	function schedule() {
		if (timer !== undefined) clearTimeout(timer);
		const term = normalizeSearchTerm(raw);
		if (term === '') {
			requestSeq++;
			controller?.abort();
			status = 'idle';
			page = null;
			extraItems = [];
			nextCursor = null;
			return;
		}
		timer = setTimeout(() => void fetchPage(term), 120);
	}

	function retry() {
		const term = normalizeSearchTerm(raw);
		if (term) void fetchPage(term);
	}

	function showMore() {
		const term = normalizeSearchTerm(raw);
		if (term && nextCursor) void fetchPage(term, nextCursor);
	}

	function onInput(event: Event) {
		raw = (event.currentTarget as HTMLInputElement).value;
		schedule();
	}

	function onKeydown(event: KeyboardEvent) {
		if (event.key === 'Escape') {
			raw = '';
			schedule();
		}
	}

	$effect(() => () => {
		if (timer !== undefined) clearTimeout(timer);
		controller?.abort();
	});
</script>

<section aria-labelledby="global-search-title" class="flex flex-col gap-4">
	<h2 id="global-search-title">{m.global_search_title()}</h2>
	<label class="flex flex-col gap-1">
		<span>{m.global_search_label()}</span>
		<input
			type="search"
			value={raw}
			placeholder={m.global_search_placeholder()}
			oninput={onInput}
			onkeydown={onKeydown}
			class="rounded-panel border border-rule bg-board px-3 py-2 text-body text-ink"
		/>
	</label>

	{#if status === 'loading'}
		<p role="status">{m.global_search_loading()}</p>
	{:else if status === 'denied'}
		<Status tone="fault">{m.global_search_denied()}</Status>
	{:else if status === 'error'}
		<Status tone="fault">{m.global_search_error()}</Status>
		<Button variant="ghost" onclick={retry}>{m.global_search_retry()}</Button>
	{:else if status === 'ready' && page}
		{#if page.kinds?.some((k) => k.kind === 'person' && k.state === 'unavailable')}
			<Status tone="neutral">{m.global_search_people_unavailable()}</Status>
		{/if}
		{@const all = [...(page.items ?? []), ...extraItems]}
		{#if all.length === 0}
			<Status>{m.global_search_empty()}</Status>
		{:else}
			{#each grouped(all) as group (group.kind)}
				<section aria-labelledby={`global-search-${group.kind}`}>
					<h3 id={`global-search-${group.kind}`}>{kindLabel(group.kind)}</h3>
					<ul class="flex flex-col gap-1">
						{#each group.items as item (item.id)}
							<li class="text-control">
								{#if item.href}
									<a
										class="underline"
										href={item.href}
										aria-label={`${m.global_search_open({ label: item.label ?? item.id })}`}
									>
										<span class="break-words">{item.label || item.id}</span>
									</a>
								{:else}
									<span class="break-words">{item.label || item.id}</span>
								{/if}
								{#if item.detail}
									<span class="text-ink-muted"> · {item.detail}</span>
								{/if}
							</li>
						{/each}
					</ul>
				</section>
			{/each}
		{/if}
		{#if nextCursor}
			<Button variant="ghost" onclick={showMore}>{m.global_search_more()}</Button>
		{/if}
	{/if}
</section>
