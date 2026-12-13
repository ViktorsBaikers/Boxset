<script lang="ts">
	import { SvelteDate, SvelteMap } from 'svelte/reactivity';
	import { createQuery } from '@tanstack/svelte-query';
	import {
		ApiError,
		getCalendarZone,
		listCalendar,
		patchCalendarZone,
		session,
		type CalendarEvent,
		type CalendarZone
	} from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canRead = $derived((current.data?.rights ?? []).includes('library:read'));

	const zoneQuery = createQuery(() => ({
		queryKey: ['calendar-zone'],
		queryFn: () => getCalendarZone(),
		enabled: canRead,
		networkMode: 'always',
		retry: false
	}));
	const savedZone = $derived(
		zoneQuery.data?.state === 'configured' ? zoneQuery.data.calendarZone : undefined
	);
	const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
	let zoneInput = $state('');
	const zone = $derived(zoneInput || savedZone || browserZone);

	function civilToday(z: string): string {
		const parts = new Intl.DateTimeFormat('en-CA', {
			timeZone: z,
			year: 'numeric',
			month: '2-digit',
			day: '2-digit'
		}).format(new Date());
		return parts;
	}
	function plusDays(date: string, days: number): string {
		const d = new SvelteDate(`${date}T00:00:00Z`);
		d.setUTCDate(d.getUTCDate() + days);
		return d.toISOString().slice(0, 10);
	}
	const from = $derived(civilToday(zone));
	const to = $derived(plusDays(from, 30));

	let cursor = $state('');
	const calendarQuery = createQuery(() => ({
		queryKey: ['calendar', from, to, zone, cursor],
		queryFn: () => listCalendar({ from, to, zone, limit: 50, cursor: cursor || undefined }),
		enabled: canRead && zoneQuery.isSuccess,
		networkMode: 'always',
		retry: false
	}));

	let saving = $state(false);
	let saveError = $state(false);
	let savedNote = $state(false);
	async function saveZone() {
		saving = true;
		saveError = false;
		savedNote = false;
		try {
			const pref: CalendarZone = zoneQuery.data ?? {
				state: 'absent',
				revision: null,
				calendarZone: null
			};
			await patchCalendarZone({
				zone,
				expectedRevision: pref.state === 'configured' ? pref.revision : null,
				requestId: crypto.randomUUID()
			});
			cursor = '';
			await zoneQuery.refetch();
			savedNote = true;
		} catch {
			saveError = true;
		} finally {
			saving = false;
		}
	}

	const events = $derived(calendarQuery.data?.events ?? []);
	const dated = $derived(events.filter((e) => e.precision !== 'unknown'));
	const unknown = $derived(events.filter((e) => e.precision === 'unknown'));
	const groups = $derived.by(() => {
		const map = new SvelteMap<string, CalendarEvent[]>();
		for (const e of dated) {
			const key = e.civilDate || e.sourceDate || '';
			map.set(key, [...(map.get(key) ?? []), e]);
		}
		return [...map.entries()].sort(([a], [b]) => a.localeCompare(b));
	});
	const denied = $derived(current.isSuccess && !canRead);
	const failure = $derived.by(() => {
		const err = calendarQuery.error;
		return err instanceof ApiError ? err.code : 'offline';
	});
	function badge(e: CalendarEvent): string[] {
		const out: string[] = [];
		if (e.premiere === true || e.premiereFact === 'known_true') out.push(m.calendar_premiere());
		if (e.finale === true || e.finaleFact === 'known_true') out.push(m.calendar_finale());
		if (e.special === true) out.push(m.calendar_special());
		return out;
	}
	function label(e: CalendarEvent): string {
		if (e.kind === 'series') return `${e.titleName} S${e.season}E${e.number}`;
		return `${e.titleName} (${e.releaseType ?? ''})`;
	}
</script>

<section class="flex flex-col gap-6" aria-label={m.calendar_title()}>
	{#if current.isPending || zoneQuery.isPending}
		<Status>{m.calendar_loading()}</Status>
	{:else if denied || current.isError || zoneQuery.isError}
		<Status tone="fault">{m.calendar_error()}</Status>
		<Button variant="ghost" onclick={() => void current.refetch()}>{m.calendar_retry()}</Button>
	{:else}
		<form
			class="flex flex-wrap items-end gap-3"
			onsubmit={(event) => {
				event.preventDefault();
				void saveZone();
			}}
		>
			<label class="flex flex-col gap-1 text-label text-ink-muted">
				{m.calendar_zone_label()}
				<input
					class="rounded-control bg-surface px-3 py-2 text-body text-ink"
					type="text"
					bind:value={zoneInput}
					placeholder={zone}
					aria-label={m.calendar_zone_label()}
				/>
			</label>
			<Button type="submit" disabled={saving}>{m.calendar_zone_save()}</Button>
			{#if savedNote}<Status tone="done">{m.calendar_zone_saved()}</Status>{/if}
			{#if saveError}<Status tone="fault">{m.calendar_error()}</Status>{/if}
		</form>

		{#if calendarQuery.isPending}
			<Status>{m.calendar_loading()}</Status>
		{:else if calendarQuery.isError}
			<Status tone="fault">{m.calendar_error()} ({failure})</Status>
			<Button variant="ghost" onclick={() => void calendarQuery.refetch()}
				>{m.calendar_retry()}</Button
			>
		{:else if events.length === 0}
			<Status>{m.calendar_empty()}</Status>
		{:else}
			{#each groups as [day, items] (day)}
				<section aria-label={day}>
					<h2 class="pb-2 text-label text-ink-muted">{day}</h2>
					<ul class="flex flex-col gap-2">
						{#each items as e (`${e.kind}-${e.titleId}-${e.episodeId ?? e.releaseType ?? ''}-${e.utcSeconds ?? e.sourceDate ?? ''}`)}
							<li class="rounded-cover bg-surface px-4 py-3">
								<span class="text-body text-ink">{label(e)}</span>
								{#each badge(e) as b (b)}
									<span class="ps-2 text-label text-ink-muted">{b}</span>
								{/each}
								<span class="ps-2 text-label text-ink-muted">{e.precision}</span>
							</li>
						{/each}
					</ul>
				</section>
			{/each}
			{#if unknown.length > 0}
				<section aria-label={m.calendar_unknown()}>
					<h2 class="pb-2 text-label text-ink-muted">
						{m.calendar_unknown()} ({calendarQuery.data?.unknownTotal ?? unknown.length})
					</h2>
					<ul class="flex flex-col gap-2">
						{#each unknown as e (`${e.kind}-${e.titleId}-${e.episodeId ?? e.releaseType ?? ''}`)}
							<li class="rounded-cover bg-surface px-4 py-3 text-body text-ink-muted">
								{label(e)}
								<span class="ps-2 text-label">{e.precision}</span>
							</li>
						{/each}
					</ul>
				</section>
			{/if}
			{#if calendarQuery.data?.nextCursor}
				<Button
					variant="ghost"
					onclick={() => {
						cursor = calendarQuery.data?.nextCursor ?? '';
					}}>{m.calendar_next_page()}</Button
				>
			{/if}
		{/if}
	{/if}
</section>
