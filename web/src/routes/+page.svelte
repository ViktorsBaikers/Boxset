<script lang="ts">
	import { createQuery, createMutation, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { ApiError, logout, runtimeProfile, type RuntimeProfileName } from '../lib/api';
	import { leaveEvents, stopEvents } from '../lib/events/client';
	import { access } from '../lib/session';
	import Button from '../lib/ui/Button.svelte';
	import Updates from '../lib/operations/Updates.svelte';
	import Logs from '../lib/operations/Logs.svelte';
	import Tasks from '../lib/operations/Tasks.svelte';
	import Backups from '../lib/operations/Backups.svelte';
	import Recovery from '../lib/operations/Recovery.svelte';
	import Status from '../lib/ui/Status.svelte';
	import Home from '../lib/everyday/home.svelte';
	import Browse from '../lib/onboarding/browse.svelte';
	import { m } from '../../.svelte-kit/paraglide/messages.js';

	let online = $state(navigator.onLine);
	let visible = $state(document.visibilityState === 'visible');
	let confirmation = $state(0);
	let ending = $state(false);
	let profileKind = $state<RuntimeProfileName>('heap');
	let profileSeconds = $state('10');
	let profileBusy = $state(false);
	let profileNotice = $state<'done' | 'busy' | 'denied' | 'unavailable' | 'invalid' | 'error' | ''>(
		''
	);
	let profileController: AbortController | null = null;
	const profileKinds: RuntimeProfileName[] = [
		'heap',
		'allocs',
		'goroutine',
		'block',
		'mutex',
		'profile'
	];
	const profileMessage = $derived(
		profileNotice === 'done'
			? m.health_profile_done()
			: profileNotice === 'busy'
				? m.health_profile_busy()
				: profileNotice === 'denied'
					? m.health_profile_denied()
					: profileNotice === 'unavailable'
						? m.health_profile_unavailable()
						: profileNotice === 'invalid'
							? m.health_profile_invalid()
							: profileNotice === 'error'
								? m.health_profile_error()
								: ''
	);
	function profileLabel(kind: RuntimeProfileName) {
		switch (kind) {
			case 'heap':
				return m.health_profile_heap();
			case 'allocs':
				return m.health_profile_allocs();
			case 'goroutine':
				return m.health_profile_goroutine();
			case 'block':
				return m.health_profile_block();
			case 'mutex':
				return m.health_profile_mutex();
			case 'profile':
				return m.health_profile_cpu();
		}
	}
	async function collectProfile() {
		if (profileBusy) return;
		const seconds = Number(profileSeconds);
		if (
			profileKind === 'profile' &&
			(!Number.isInteger(seconds) ||
				seconds < 1 ||
				seconds > 30 ||
				String(seconds) !== profileSeconds.trim())
		) {
			profileNotice = 'invalid';
			return;
		}
		const controller = new AbortController();
		profileController = controller;
		profileBusy = true;
		profileNotice = '';
		try {
			const blob = await runtimeProfile(profileKind, seconds, controller.signal);
			if (controller.signal.aborted) return;
			const url = URL.createObjectURL(blob);
			const anchor = document.createElement('a');
			anchor.href = url;
			anchor.download = `boxset-${profileKind}-profile.pprof`;
			document.body.appendChild(anchor);
			anchor.click();
			anchor.remove();
			URL.revokeObjectURL(url);
			profileNotice = 'done';
		} catch (error) {
			if (error instanceof Error && error.name === 'AbortError') {
				profileNotice = '';
			} else if (error instanceof ApiError) {
				profileNotice =
					error.code === 'profile_busy'
						? 'busy'
						: error.code === 'forbidden' || error.code === 'profile_forbidden'
							? 'denied'
							: error.code === 'profile_invalid'
								? 'invalid'
								: error.code === 'profile_unavailable' ||
									  error.code === 'recovering' ||
									  error.code === 'draining' ||
									  error.code === 'offline'
									? 'unavailable'
									: 'error';
			} else {
				profileNotice = 'error';
			}
		} finally {
			if (profileController === controller) profileController = null;
			profileBusy = false;
			document.getElementById('health-profile-download')?.focus();
		}
	}
	function cancelProfile() {
		profileController?.abort();
	}
	// Sticky warning fact: a fresh authoritative session decides it, so it
	// survives pending, offline, restricted and logout-error states without
	// keeping any private user data.
	let localBypass = $state(false);
	const client = useQueryClient();
	const current = createQuery(() => ({
		queryKey: ['access', confirmation],
		queryFn: ({ signal }) => access(signal),
		enabled: online && visible && !ending,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0,
		refetchOnWindowFocus: 'always'
	}));
	const signOut = createMutation(() => ({
		mutationFn: logout,
		networkMode: 'always',
		onMutate: () => {
			ending = true;
			void client.cancelQueries({ queryKey: ['access'] });
		},
		onSuccess: () => {
			// The session is settled as ended, so every tab must stop reading the shared
			// stream; a failed attempt below leaves the other tabs alone.
			stopEvents();
			client.clear();
			return goto(resolve('/sign-in'));
		},
		onError: () => {
			leaveEvents();
		},
		retry: false
	}));
	const failure = $derived.by(() => {
		const code = current.error instanceof ApiError ? current.error.code : '';
		if (code === 'unauthenticated' || code === 'credential_invalid') return m.session_required();
		if (code === 'forbidden') return m.session_denied();
		return m.offline_message();
	});
	const lifecycleMessage = $derived.by(() => {
		switch (current.data?.state) {
			case 'starting':
				return m.session_starting();
			case 'recovering':
				return m.session_recovering();
			case 'draining':
				return m.session_draining();
			default:
				return m.loading_status();
		}
	});

	const bypassOnly = $derived(current.data?.session?.credential === 'local_bypass');
	$effect(() => {
		const confirmed = current.data?.session;
		if (confirmed) localBypass = confirmed.localBypassEnabled;
	});

	function retry() {
		online = navigator.onLine;
		void client.cancelQueries({ queryKey: ['access'] });
		confirmation++;
	}
	function visibility() {
		visible = document.visibilityState === 'visible';
		retry();
	}
</script>

<svelte:head>
	<title>{m.app_name()}</title>
</svelte:head>

<svelte:window ononline={retry} onoffline={retry} />
<svelte:document onvisibilitychange={visibility} />

<main class="mx-auto flex max-w-prose flex-col gap-6 px-4 py-8">
	<header class="flex items-center gap-3 text-ink">
		<svg aria-hidden="true" focusable="false" viewBox="0 0 64 64" class="size-8 fill-current">
			<rect x="4" y="55" width="56" height="4" rx="2" />
			<rect x="7" y="17" width="9" height="38" rx="1.5" transform="rotate(17 7 55)" />
			<path fill-rule="evenodd" d="M27.5 14h9v41h-9zM27.5 20h9v1.8h-9z" />
			<path fill-rule="evenodd" d="M38.5 9h9v46h-9zM38.5 15h9v1.8h-9z" />
			<path fill-rule="evenodd" d="M49.5 18h9v37h-9zM49.5 24h9v1.8h-9z" />
		</svg>
		<h1 class="wordmark text-wordmark uppercase">{m.app_name()}</h1>
	</header>

	{#if localBypass}
		<section class="flex flex-col items-start gap-2" aria-labelledby="local-access-title">
			<h2 id="local-access-title" class="text-title">{m.session_local_access_warning_title()}</h2>
			<p class="text-ink-muted">{m.session_local_access_warning()}</p>
		</section>
	{/if}

	{#if !online}
		<section class="flex flex-col items-start gap-3" aria-labelledby="offline-title">
			<h2 id="offline-title" class="text-title">{m.offline_title()}</h2>
			<Status tone="fault">{m.offline_message()}</Status>
			<Button variant="primary" onclick={retry}>{m.offline_retry()}</Button>
		</section>
	{:else if signOut.isError}
		<Status tone="fault">{m.session_sign_out_failed()}</Status>
		<Button onclick={() => signOut.mutate()}>{m.session_sign_out()}</Button>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
	{:else if !visible || ending || current.isPending}
		<Status>{m.loading_status()}</Status>
	{:else if current.isError}
		<Status tone="fault">{failure}</Status>
		<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a>
		<Button onclick={retry}>{m.offline_retry()}</Button>
	{:else if current.data?.state === 'ready' && current.data.session && current.data.status}
		<Status tone="done">{m.session_ready()}</Status>
		{#if current.data.session.user}
			<p class="wrap-anywhere text-ink-muted">{current.data.session.user.username}</p>
		{:else}
			<p class="text-ink-muted">{m.session_local_access()}</p>
		{/if}
		{#if current.data.session.user?.role === 'admin'}
			<p class="wrap-anywhere text-ink-muted">{m.health_metrics_guidance()}</p>
			<section class="flex flex-col gap-3" aria-labelledby="health-profile-title">
				<h2 id="health-profile-title" class="text-title text-ink">{m.health_profile_title()}</h2>
				<p class="wrap-anywhere text-body text-ink-muted">{m.health_profile_intro()}</p>
				<div class="flex flex-wrap items-end gap-2">
					<label class="flex flex-col gap-1 text-control text-ink">
						{m.health_profile_kind()}
						<select
							bind:value={profileKind}
							disabled={profileBusy}
							class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
						>
							{#each profileKinds as kind (kind)}
								<option value={kind}>{profileLabel(kind)}</option>
							{/each}
						</select>
					</label>
					{#if profileKind === 'profile'}
						<label class="flex flex-col gap-1 text-control text-ink">
							{m.health_profile_cpu_seconds()}
							<input
								type="text"
								inputmode="numeric"
								bind:value={profileSeconds}
								disabled={profileBusy}
								class="rounded-control border border-rule bg-ground px-3 py-2 text-control text-ink"
							/>
						</label>
					{/if}
					{#if profileBusy}
						<Button onclick={cancelProfile}>{m.health_profile_cancel()}</Button>
					{:else}
						<Button
							id="health-profile-download"
							variant="primary"
							onclick={() => void collectProfile()}>{m.health_profile_download()}</Button
						>
					{/if}
				</div>
				{#if profileBusy}
					<Status>{m.health_profile_collecting()}</Status>
				{:else if profileMessage}
					<Status tone={profileNotice === 'done' ? 'done' : 'fault'}>{profileMessage}</Status>
				{/if}
			</section>
		{/if}
		{#if current.data.session.canLogout}
			<Button onclick={() => signOut.mutate()} disabled={signOut.isPending}
				>{m.session_sign_out()}</Button
			>
		{/if}
		<Updates canCheck={Boolean(current.data.session.user)} />
		<Logs />
		<Tasks canRun={Boolean(current.data.session.user)} />
		<Backups canCreate={Boolean(current.data.session.user)} />
		<Recovery />
		<Home canManage={(current.data.session.rights ?? []).includes('library:manage')} />
		<Browse />
		{#if bypassOnly}
			<a class="text-control text-ink underline" href={resolve('/sign-in')}>{m.session_sign_in()}</a
			>
		{/if}
	{:else}
		<Status>{lifecycleMessage}</Status>
		<Button onclick={retry}>{m.offline_retry()}</Button>
	{/if}
</main>
