<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import type { Snippet } from 'svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import HealthChip from './HealthChip.svelte';
	import SearchStub from './SearchStub.svelte';
	import ThemeControl from './ThemeControl.svelte';

	let { open, children }: { open: boolean; children: Snippet } = $props();

	const destinations = ['home', 'library', 'search', 'activity', 'more'] as const;
	const seriesHref = resolve('/series');
	type Destination = (typeof destinations)[number];
	const seriesActive = $derived(page.url.pathname === seriesHref);
	const destinationHrefs: Record<Destination, string> = {
		home: resolve('/'),
		library: resolve('/library'),
		search: '/search',
		activity: resolve('/activity'),
		more: '/more'
	};
	const currentDestination = $derived(
		destinations.find((value) => page.url.pathname === destinationHrefs[value])
	);
	const labels: Record<Destination, string> = {
		home: m.shell_tab_home(),
		library: m.shell_tab_library(),
		search: m.shell_tab_search(),
		activity: m.shell_tab_activity(),
		more: m.shell_tab_more()
	};
	let destination = $state<Destination>('home');
	$effect(() => {
		if (!open) destination = 'home';
	});

	// DESIGN.md fixes the rail at 232px and 72px compact: 58 and 18 steps of the 4px grid.
	// @theme exposes no rail token, so derive the widths from the grid step.
	const railWidth = 'calc(var(--spacing-1) * 58)';
	const railCompactWidth = 'calc(var(--spacing-1) * 18)';
	// DESIGN.md Layout: the rail compacts at 1100px and the phone tab bar replaces it at 720px.
	const compactQuery = matchMedia('(max-width: 1100px)');
	const phoneQuery = matchMedia('(max-width: 720px)');
	let compact = $state(compactQuery.matches);
	let phone = $state(phoneQuery.matches);
	$effect(() => {
		const update = () => {
			compact = compactQuery.matches;
			phone = phoneQuery.matches;
		};
		compactQuery.addEventListener('change', update);
		phoneQuery.addEventListener('change', update);
		return () => {
			compactQuery.removeEventListener('change', update);
			phoneQuery.removeEventListener('change', update);
		};
	});
</script>

{#snippet icon(value: Destination)}
	<svg
		aria-hidden="true"
		focusable="false"
		viewBox="0 0 24 24"
		class="size-4 shrink-0 fill-none stroke-current stroke-2"
		stroke-linecap="round"
		stroke-linejoin="round"
	>
		{#if value === 'home'}
			<path d="M15 21v-8a1 1 0 0 0-1-1h-4a1 1 0 0 0-1 1v8" />
			<path
				d="M3 10a2 2 0 0 1 .709-1.528l7-6a2 2 0 0 1 2.582 0l7 6A2 2 0 0 1 21 10v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"
			/>
		{:else if value === 'library'}
			<rect width="8" height="18" x="3" y="3" rx="1" />
			<path d="M7 3v18" />
			<path
				d="M20.4 18.9c.2.5-.1 1.1-.6 1.3l-1.9.7c-.5.2-1.1-.1-1.3-.6L11.1 5.1c-.2-.5.1-1.1.6-1.3l1.9-.7c.5-.2 1.1.1 1.3.6Z"
			/>
		{:else if value === 'search'}
			{@render searchIcon()}
		{:else if value === 'activity'}
			<path
				d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"
			/>
		{:else}
			<circle cx="12" cy="12" r="1" />
			<circle cx="19" cy="12" r="1" />
			<circle cx="5" cy="12" r="1" />
		{/if}
	</svg>
{/snippet}

{#snippet searchIcon()}
	<path d="m21 21-4.34-4.34" />
	<circle cx="11" cy="11" r="8" />
{/snippet}

{#snippet seriesIcon()}
	<rect x="3" y="5" width="18" height="14" rx="2" />
	<path d="m10 9 5 3-5 3V9Z" stroke-linejoin="round" />
{/snippet}

<div class={open ? 'flex min-h-dvh' : undefined}>
	{#if open}
		<a
			href="#shell-content"
			class="sr-only focus:not-sr-only focus:fixed focus:top-4 focus:left-4 focus:z-50 focus:rounded-control focus:bg-board focus:px-3 focus:py-2 focus:text-control focus:text-ink"
			>{m.shell_skip_to_content()}</a
		>
		<aside
			aria-label={m.shell_rail_label()}
			class={[
				'sticky flex h-dvh shrink-0 flex-col gap-5 overflow-y-auto bg-rail py-5 text-rail-ink',
				phone ? 'hidden' : compact ? 'items-center px-2' : 'px-3'
			]}
			style:top="calc(var(--spacing-1) * 0)"
			style:width={compact ? railCompactWidth : railWidth}
		>
			<button
				type="button"
				data-boxset-region="rail-lockup"
				aria-label={m.shell_lockup_label()}
				onclick={() => (destination = 'home')}
				class="flex items-center gap-2 rounded-control px-2 text-rail-ink focus-visible:[outline-color:var(--color-focus-on-rail)]"
			>
				<svg aria-hidden="true" focusable="false" viewBox="0 0 64 64" class="size-6 fill-current">
					<rect x="4" y="55" width="56" height="4" rx="2" />
					<rect x="7" y="17" width="9" height="38" rx="1.5" transform="rotate(17 7 55)" />
					<path fill-rule="evenodd" d="M27.5 14h9v41h-9zM27.5 20h9v1.8h-9z" />
					<path fill-rule="evenodd" d="M38.5 9h9v46h-9zM38.5 15h9v1.8h-9z" />
					<path fill-rule="evenodd" d="M49.5 18h9v37h-9zM49.5 24h9v1.8h-9z" />
				</svg>
				<span class={['wordmark text-wordmark uppercase', compact && 'sr-only']}
					>{m.app_name()}</span
				>
			</button>
			<nav
				aria-label={m.shell_nav_label()}
				data-boxset-region="rail-nav"
				class="flex flex-col gap-1"
			>
				{#each destinations as value (value)}
					<button
						type="button"
						aria-current={currentDestination === value ? 'page' : undefined}
						title={compact ? labels[value] : undefined}
						onclick={() => (destination = value)}
						class={[
							'flex items-center gap-3 rounded-control px-3 py-2 text-control font-medium text-rail-muted',
							'transition-colors motion-reduce:transition-none hover:bg-rail-hi hover:text-rail-ink',
							'aria-[current=page]:bg-rail-hi aria-[current=page]:text-rail-ink',
							'focus-visible:[outline-color:var(--color-focus-on-rail)]',
							compact && 'justify-center px-2.5 py-2.5'
						]}
					>
						{@render icon(value)}
						<span class={compact ? 'sr-only' : undefined}>{labels[value]}</span>
					</button>
				{/each}
				<a
					href={seriesHref}
					aria-current={seriesActive ? 'page' : undefined}
					title={compact ? m.series_title() : undefined}
					class={[
						'flex items-center gap-3 rounded-control px-3 py-2 text-control font-medium text-rail-muted',
						'transition-colors motion-reduce:transition-none hover:bg-rail-hi hover:text-rail-ink',
						'focus-visible:[outline-color:var(--color-focus-on-rail)]',
						'aria-[current=page]:bg-rail-hi aria-[current=page]:text-rail-ink',
						compact && 'justify-center px-2.5 py-2.5'
					]}
				>
					<svg
						aria-hidden="true"
						focusable="false"
						viewBox="0 0 24 24"
						class="size-5 shrink-0"
						fill="none"
						stroke="currentColor"
						stroke-width="1.5"
					>
						{@render seriesIcon()}
					</svg>
					<span class={compact ? 'sr-only' : undefined}>{m.series_title()}</span>
				</a>
			</nav>
			<div class="mt-auto" data-boxset-region="health-chip">
				<HealthChip {compact} />
			</div>
		</aside>
	{/if}
	<div id="shell-content" tabindex="-1" class={open ? 'flex min-w-0 flex-1 flex-col' : undefined}>
		{#if open}
			<header
				data-boxset-region="top-bar"
				class={[
					'sticky z-10 flex items-center gap-4 border-b border-rule bg-ground py-3',
					phone ? 'px-4' : 'px-7'
				]}
				style:top="calc(var(--spacing-1) * 0)"
			>
				<div class="flex min-w-0 flex-1" data-boxset-region="search-stub">
					<SearchStub icon={searchIcon} />
				</div>
				<ThemeControl />
			</header>
		{/if}
		<div hidden={open && destination !== 'home'}>{@render children()}</div>
		{#if open && destination !== 'home'}
			<main
				aria-labelledby="shell-unavailable-title"
				class={['flex flex-col gap-3 py-5', phone ? 'px-4' : 'px-7']}
			>
				<h1 id="shell-unavailable-title" class="text-headline">
					{m.shell_unavailable_title({ destination: labels[destination] })}
				</h1>
				<p class="text-body text-ink-muted">{m.shell_unavailable_message()}</p>
			</main>
		{/if}
		{#if open}
			<nav
				data-boxset-region="phone-tabs"
				aria-label={m.shell_sections_label()}
				class={[
					'sticky mt-auto z-10 grid-cols-6 bg-rail px-1 pt-1.5 text-rail-muted',
					phone ? 'grid' : 'hidden'
				]}
				style:bottom="calc(var(--spacing-1) * 0)"
				style:padding-bottom="calc(var(--spacing-1.5) + env(safe-area-inset-bottom))"
			>
				{#each destinations as value (value)}
					<button
						type="button"
						aria-current={currentDestination === value ? 'page' : undefined}
						onclick={() => (destination = value)}
						class="flex flex-col items-center gap-1 px-1 py-1.5 text-label-tag font-semibold text-rail-muted transition-colors motion-reduce:transition-none hover:text-rail-ink focus-visible:[outline-color:var(--color-focus-on-rail)] aria-[current=page]:text-rail-ink"
					>
						{@render icon(value)}
						{labels[value]}
					</button>
				{/each}
				<a
					href={seriesHref}
					aria-current={seriesActive ? 'page' : undefined}
					class="flex flex-col items-center gap-1 px-1 py-1.5 text-label-tag font-semibold text-rail-muted transition-colors motion-reduce:transition-none hover:text-rail-ink focus-visible:[outline-color:var(--color-focus-on-rail)] aria-[current=page]:text-rail-ink"
				>
					<svg
						aria-hidden="true"
						focusable="false"
						viewBox="0 0 24 24"
						class="size-5 shrink-0"
						fill="none"
						stroke="currentColor"
						stroke-width="1.5"
					>
						{@render seriesIcon()}
					</svg>
					{m.series_title()}
				</a>
			</nav>
		{/if}
	</div>
</div>
