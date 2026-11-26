<script lang="ts">
	import { onMount } from 'svelte';
	import { getQueryClientContext, type QueryClient } from '@tanstack/svelte-query';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { status, type Status } from '../api';
	import type { Access } from '../session';

	let { compact = false, queryClient }: { compact?: boolean; queryClient?: QueryClient } = $props();

	type View = { kind: 'pending' } | { kind: 'state'; word: Status['state'] } | { kind: 'fault' };

	// The shell already owns one QueryClient. Outside that tree (a standalone component
	// test) there is no shared access query to follow.
	function contextClient(): QueryClient | undefined {
		try {
			return getQueryClientContext();
		} catch {
			return undefined;
		}
	}

	const context = contextClient();

	let view = $state<View>({ kind: 'pending' });

	function isLifecycle(value: unknown): value is Status['state'] {
		return (
			value === 'starting' || value === 'recovering' || value === 'ready' || value === 'draining'
		);
	}

	// The newest access read decides the chip. A refusal or failure is a fault; the next
	// successful authorized read replaces it because this follows the shared cache.
	function accessView(source: QueryClient): View {
		const queries = source.getQueryCache().findAll({ queryKey: ['access'] });
		let latest: (typeof queries)[number] | undefined;
		for (const query of queries) {
			const stamp = Math.max(query.state.dataUpdatedAt, query.state.errorUpdatedAt);
			const current = latest
				? Math.max(latest.state.dataUpdatedAt, latest.state.errorUpdatedAt)
				: -1;
			if (!latest || stamp >= current) latest = query;
		}
		if (!latest) return { kind: 'pending' };
		if (latest.state.status === 'error') return { kind: 'fault' };
		const data = latest.state.data as Access | undefined;
		const word = data?.status?.state ?? (data?.state === 'ready' ? undefined : data?.state);
		if (isLifecycle(word)) return { kind: 'state', word };
		return data ? { kind: 'fault' } : { kind: 'pending' };
	}

	onMount(() => {
		const client = queryClient ?? context;
		if (client) {
			const unsubscribe = client.getQueryCache().subscribe(() => (view = accessView(client)));
			view = accessView(client);
			return unsubscribe;
		}
		// Without the shell's QueryClient there is no access query to follow, so read the
		// status once. A failed, refused or shapeless answer is a fault, never ready.
		const controller = new AbortController();
		let live = true;
		status(controller.signal).then(
			(snapshot) => {
				if (!live) return;
				view = isLifecycle(snapshot.state)
					? { kind: 'state', word: snapshot.state }
					: { kind: 'fault' };
			},
			() => {
				if (live) view = { kind: 'fault' };
			}
		);
		return () => {
			live = false;
			controller.abort();
		};
	});

	const word = $derived.by(() => {
		if (view.kind === 'fault') return m.shell_health_fault();
		if (view.kind === 'pending') return m.loading_status();
		switch (view.word) {
			case 'starting':
				return m.shell_health_starting();
			case 'recovering':
				return m.shell_health_recovering();
			case 'ready':
				return m.shell_health_ready();
			case 'draining':
				return m.shell_health_draining();
		}
	});
	const faulty = $derived(view.kind === 'fault');
</script>

<!-- The word carries the status; the icon and colour only repeat it. The live
     region is named from a hidden prefix outside it, so the word stays its content. -->
<span id="shell-health-label" class="sr-only">{m.shell_health_label()}</span>
<p
	role="status"
	aria-labelledby="shell-health-label"
	class={[
		'health-chip flex rounded-control bg-rail-well py-2 text-control font-medium motion-reduce:transition-none',
		compact ? 'w-full flex-col gap-1 px-1' : 'items-center gap-2 px-3',
		faulty ? 'text-fault-on-rail' : 'text-rail-ink'
	]}
>
	<svg
		aria-hidden="true"
		focusable="false"
		viewBox="0 0 12 12"
		class="size-3 shrink-0"
		fill="none"
		stroke="currentColor"
		stroke-width="1.5"
	>
		{#if faulty}
			<path d="M6 1.5 11 10.5H1Z" stroke-linejoin="round" />
		{:else if view.kind === 'state' && view.word === 'ready'}
			<path d="M2 6.5 4.75 9.25 10 3" stroke-linecap="round" stroke-linejoin="round" />
		{:else}
			<circle cx="6" cy="6" r="4.25" stroke-dasharray="2 2" />
		{/if}
	</svg>
	<span
		data-health-word
		class={['text-center', compact && 'text-label-tag leading-tight break-words']}>{word}</span
	>
</p>
