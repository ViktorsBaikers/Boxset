<script lang="ts">
	import { SvelteMap } from 'svelte/reactivity';
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { libraryScope } from '../../lib/session';
	import { onboardingRouteOptions } from '../../lib/library/query';
	import Routes from '../../lib/onboarding/routes.svelte';
	import Downloader from '../../lib/onboarding/downloader.svelte';
	import Capacity from '../../lib/onboarding/capacity.svelte';
	import Indexers from '../../lib/onboarding/indexers.svelte';
	import Quality from '../../lib/onboarding/quality.svelte';
	import MediaServer from '../../lib/onboarding/media-server.svelte';
	import Adoption from '../../lib/onboarding/adoption.svelte';
	import ConfigImport from '../../lib/onboarding/config-import.svelte';
	import ImportRecovery from '../../lib/onboarding/import-recovery.svelte';
	import Household from '../../lib/onboarding/household.svelte';
	import { canPaintRequests, requestsQueryKey } from '../../lib/requests/cache';
	import {
		ApiError,
		assignVersions,
		catalogue,
		createRequest,
		joinRequest,
		listRequests,
		interopConnections,
		onboardingProgress,
		onboardingTransition,
		previewInterop,
		session,
		type AssignmentCandidate,
		type AssignmentOutcome,
		type RequestBody
	} from '../../lib/api';
	import Progress from '../../lib/onboarding/progress.svelte';
	import Button from '../../lib/ui/Button.svelte';
	import Status from '../../lib/ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// Seven-step setup progress plus the mounted original-owner steps. The
	// page reads the server snapshot and paints nothing protected from
	// itself: loading, denied and unavailable are distinct states, and an
	// unavailable answer never renders as unvisited steps. Skip is the
	// only progress mutation this page offers — step bodies live in their
	// original owner components — so no action here claims a save of its own.
	const queryClient = useQueryClient();
	const progress = createQuery(() => ({
		queryKey: ['onboarding-progress'],
		queryFn: ({ signal }) => onboardingProgress(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));

	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const foldersRootId = $derived(
		progress.data?.steps
			?.find((step) => step.step === 'folders')
			?.bindings?.find((binding) => binding.kind === 'root')?.id
	);
	const downloaderClientId = $derived(
		progress.data?.steps
			?.find((step) => step.step === 'downloader')
			?.bindings?.find((binding) => binding.kind === 'client')?.id
	);
	const canProviders = $derived((current.data?.rights ?? []).includes('providers:manage'));
	const canManage = $derived((current.data?.rights ?? []).includes('library:manage'));
	const routeScope = $derived(current.data ? libraryScope(current.data) : undefined);
	const catalogueQuery = createQuery(() => ({
		queryKey: ['onboarding-adoption-catalogue', routeScope ?? 'unconfirmed'],
		queryFn: ({ signal }) => catalogue(signal),
		enabled: routeScope !== undefined,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const catalogueUnavailable = $derived.by(() => {
		if (!catalogueQuery.isError) return false;
		const error = catalogueQuery.error;
		return !(error instanceof ApiError) || (error.status !== 401 && error.status !== 403);
	});
	let adoptionOutcomes = $state<AssignmentOutcome[]>([]);
	const adopt = createMutation(() => ({
		mutationFn: (candidate: AssignmentCandidate) => assignVersions([candidate]),
		retry: false,
		onSuccess: (items) => {
			const byPath = new SvelteMap(adoptionOutcomes.map((o) => [o.relativePath ?? '', o]));
			// Keyed by path: a later verdict for one file replaces only
			// that file's outcome; sibling receipts stay as recorded.
			for (const item of items) byPath.set(item.relativePath ?? '', item);
			adoptionOutcomes = [...byPath.values()];
		}
	}));
	// Manager-configuration preview: the original connections list and
	// the original dry preview. A denied answer stays denied and any
	// other failure reads unavailable — never as an empty source list.
	// The preview mutation only reads the connected source; it imports
	// nothing, so repeating it converges on the same sealed report.
	const connectionsQuery = createQuery(() => ({
		queryKey: ['onboarding-manager-connections'],
		queryFn: ({ signal }) => interopConnections(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const connectionsDenied = $derived(
		connectionsQuery.isError &&
			connectionsQuery.error instanceof ApiError &&
			(connectionsQuery.error.status === 401 || connectionsQuery.error.status === 403)
	);
	const connectionsUnavailable = $derived(connectionsQuery.isError && !connectionsDenied);
	const managerPreview = createMutation(() => ({
		mutationFn: (connectionId: string) =>
			previewInterop({
				source: { connectionId },
				entities: ['library', 'tags', 'quality_profiles']
			}),
		retry: false
	}));
	// First private household need: the original own-requests list
	// behind the same paint fence as the requests pages, and the
	// original create/join operations. Nothing paints until the
	// live protected commit proves this exact session and scope,
	// so a held or late result from another identity never reaches
	// this surface. A denied answer stays denied and any other
	// failure reads unavailable — never as an empty list.
	const canRequest = $derived(
		(current.data?.rights.includes('requests:write_own') ?? false) &&
			(current.data?.rights.includes('requests:read_own') ?? false)
	);
	const householdPaint = $derived(canPaintRequests(current.data, routeScope));
	const householdQuery = createQuery(() => ({
		queryKey: routeScope ? requestsQueryKey(routeScope) : ['requests', 'pending'],
		queryFn: ({ signal }) => listRequests(signal),
		enabled: canRequest && householdPaint,
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const householdDenied = $derived(
		current.data !== undefined &&
			(!canRequest ||
				(householdQuery.isError &&
					householdQuery.error instanceof ApiError &&
					(householdQuery.error.status === 401 || householdQuery.error.status === 403)))
	);
	const householdUnavailable = $derived(householdQuery.isError && !householdDenied);
	const householdRequests = $derived(
		householdPaint && householdQuery.data ? householdQuery.data.items : null
	);
	let householdError = $state('');
	function householdFailure(error: unknown): string {
		if (error instanceof ApiError && error.code === 'request_no_candidate')
			return m.requests_no_candidate();
		if (
			error instanceof ApiError &&
			(error.code === 'request_conflict' || error.code === 'request_already_exists')
		)
			return m.onboarding_household_conflict();
		return m.requests_failed();
	}
	const householdDone = async () => {
		householdError = '';
		await queryClient.invalidateQueries({ queryKey: ['requests'] });
	};
	const householdCreate = createMutation(() => ({
		mutationFn: (body: RequestBody) => createRequest(body),
		retry: false,
		onSuccess: householdDone,
		onError: (error) => {
			householdError = householdFailure(error);
		}
	}));
	const householdJoin = createMutation(() => ({
		mutationFn: (body: RequestBody) => joinRequest(body),
		retry: false,
		onSuccess: householdDone,
		onError: (error) => {
			householdError = householdFailure(error);
		}
	}));
	const route = createQuery(() => ({
		...(routeScope && foldersRootId
			? onboardingRouteOptions(routeScope, foldersRootId)
			: {
					queryKey: ['m14-route', 'unconfirmed'],
					queryFn: () => Promise.reject(new Error('unconfirmed'))
				}),
		enabled: routeScope !== undefined && foldersRootId !== undefined
	}));
	const routeState = $derived(
		route.isPending
			? 'loading'
			: route.isError &&
				  route.error instanceof ApiError &&
				  (route.error.status === 401 || route.error.status === 403)
				? 'denied'
				: route.isError
					? 'error'
					: 'ready'
	);

	const denied = $derived(
		progress.isError &&
			progress.error instanceof ApiError &&
			(progress.error.status === 401 || progress.error.status === 403)
	);

	function requestId(): string {
		const bytes = new Uint8Array(16);
		crypto.getRandomValues(bytes);
		return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
	}

	const skip = createMutation(() => ({
		mutationFn: (step: string) => {
			const revision = progress.data?.revision;
			if (revision === undefined) return Promise.reject(new Error('no progress loaded'));
			return onboardingTransition(step, {
				requestId: requestId(),
				expectedRevision: revision,
				action: 'skip'
			});
		},
		retry: false,
		onSuccess: (snapshot) => {
			queryClient.setQueryData(['onboarding-progress'], snapshot);
		},
		onError: () => {
			// A conflict means newer accepted state exists; refetch it rather
			// than undoing or repeating anything.
			void queryClient.invalidateQueries({ queryKey: ['onboarding-progress'] });
		}
	}));

	const conflict = $derived(
		skip.isError &&
			skip.error instanceof ApiError &&
			(skip.error.status === 409 || skip.error.code === 'progress_conflict')
	);
</script>

{#if progress.isPending}
	<Status>{m.onboarding_loading()}</Status>
{:else if denied}
	<div class="flex flex-col gap-2">
		<Status tone="fault">{m.onboarding_denied()}</Status>
		<p class="text-ink-muted">{m.onboarding_denied_next()}</p>
	</div>
{:else if progress.isError || !progress.data}
	<div class="flex flex-col gap-2">
		<Status tone="fault">{m.onboarding_unavailable()}</Status>
		<p class="text-ink-muted">{m.onboarding_unavailable_next()}</p>
		<Button onclick={() => void progress.refetch()}>{m.onboarding_retry()}</Button>
	</div>
{:else}
	{#if conflict}
		<Status tone="fault">{m.onboarding_conflict()}</Status>
	{/if}
	<Progress
		snapshot={progress.data}
		busyStep={skip.isPending ? skip.variables : undefined}
		onSkip={(step: string) => skip.mutate(step)}
	/>
	{#if foldersRootId}
		<Routes state={routeState} evidence={route.data} onRetry={() => void route.refetch()} />
	{/if}
	<Downloader clientId={downloaderClientId} routeCapability={route.data?.capability} />
	<Capacity />
	<Indexers editable={canProviders} />
	<Quality editable={canManage} />
	<MediaServer />
	<Adoption
		catalogue={catalogueQuery.data ?? null}
		unavailable={catalogueUnavailable}
		rootKey={foldersRootId}
		editable={canManage}
		busy={adopt.isPending}
		outcomes={adoptionOutcomes}
		onConfirm={(candidate: AssignmentCandidate) => adopt.mutate(candidate)}
	/>
	<ConfigImport
		connections={connectionsQuery.data?.items ?? null}
		denied={connectionsDenied}
		unavailable={connectionsUnavailable}
		editable={canManage}
		busy={managerPreview.isPending}
		report={managerPreview.data ?? null}
		onPreview={(id: string) => managerPreview.mutate(id)}
	/>
	<ImportRecovery />
	<Household
		requests={householdRequests}
		denied={householdDenied}
		unavailable={householdUnavailable}
		editable={canRequest && householdPaint}
		busy={householdCreate.isPending || householdJoin.isPending}
		formError={householdError}
		onCreate={(body: RequestBody) => householdCreate.mutate(body)}
		onJoin={(body: RequestBody) => householdJoin.mutate(body)}
	/>
{/if}
