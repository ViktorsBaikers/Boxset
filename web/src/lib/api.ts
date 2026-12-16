// The only way the SPA reaches the server: a typed client over the generated OpenAPI types
// (api.gen.ts, from internal/api/openapi.json).
import createClient from 'openapi-fetch';
import { resolve } from '$app/paths';
import type { components, paths } from './api.gen';

export type User = components['schemas']['User'];
export type Credentials = components['schemas']['Credentials'];
export type Problem = components['schemas']['Problem'];
export type Status = components['schemas']['Status'];
export type Session = components['schemas']['Session'];
export type Profile = components['schemas']['Profile'];
export type ProfilePatch = components['schemas']['ProfilePatch'];
export type Connection = components['schemas']['Connection'];
export type ConnectionCreate = components['schemas']['ConnectionCreate'];
export type ConnectionPatch = components['schemas']['ConnectionPatch'];
export type ConnectionTest = components['schemas']['ConnectionTest'];
export type InteropConnectionCreate = components['schemas']['InteropConnectionCreate'];
export type InteropConnectionMeta = components['schemas']['ConnectionMeta'];
export type InteropConnectionPage = components['schemas']['ConnectionPage'];
export type InteropSelectionInput = components['schemas']['SelectionInput'];
export type InteropImportReport = components['schemas']['ImportReport'];
export type InteropSyncInput = components['schemas']['SyncInput'];
export type InteropSyncPreview = components['schemas']['SyncPreview'];
export type InteropManagerScope = components['schemas']['ManagerScope'];
export type InteropManagerReassignment = components['schemas']['ManagerReassignment'];
export type InteropManagerFieldInput = components['schemas']['ManagerFieldInput'];
export type InteropMembershipPreviewInput = components['schemas']['MembershipPreviewInput'];
export type InteropMembershipPreview = components['schemas']['MembershipPreview'];
export type InteropMembershipExecuteInput = components['schemas']['MembershipExecuteInput'];
export type InteropMembershipOperation = components['schemas']['MembershipOperation'];
export type InteropMembershipDecision = components['schemas']['MembershipDecision'];
export type InteropTagsPreviewInput = components['schemas']['TagsPreviewInput'];
export type InteropTagsPreview = components['schemas']['TagsPreview'];
export type InteropTagsExecuteInput = components['schemas']['TagsExecuteInput'];
export type InteropTagsOperation = components['schemas']['TagsOperation'];
export type InteropTagsDecision = components['schemas']['TagsDecision'];
export type InteropProfilesPreviewInput = components['schemas']['ProfilesPreviewInput'];
export type InteropProfilesPreview = components['schemas']['ProfilesPreview'];
export type InteropProfilesExecuteInput = components['schemas']['ProfilesExecuteInput'];
export type InteropProfilesOperation = components['schemas']['ProfilesOperation'];
export type InteropProfilesDecision = components['schemas']['ProfilesDecision'];
export type InteropProfilesFieldDiff = components['schemas']['ProfilesFieldDiff'];
export type InteropDelayPreviewInput = components['schemas']['DelayReleasePreviewInput'];
export type InteropDelayPreview = components['schemas']['DelayReleasePreview'];
export type InteropDelayExecuteInput = components['schemas']['DelayReleaseExecuteInput'];
export type InteropDelayOperation = components['schemas']['DelayReleaseOperation'];
export type InteropDelayDecision = components['schemas']['DelayReleaseDecision'];
export type InteropDelayFieldDiff = components['schemas']['DelayReleaseFieldDiff'];
export type InteropRootsPreviewInput = components['schemas']['RootPreviewInput'];
export type InteropRootsPreview = components['schemas']['RootPreview'];
export type InteropRootsExecuteInput = components['schemas']['RootExecuteInput'];
export type InteropRootsOperation = components['schemas']['RootOperation'];
export type InteropRootsDecision = components['schemas']['RootDecision'];
export type InteropRootsFieldDiff = components['schemas']['RootFieldDiff'];
export type InteropIndexersPreviewInput = components['schemas']['IndexerPreviewInput'];
export type InteropIndexersPreview = components['schemas']['IndexersPreviewDTO'];
export type InteropIndexersExecuteInput = components['schemas']['IndexerExecuteInput'];
export type InteropIndexersOperation = components['schemas']['IndexerOperation'];
export type InteropIndexersDecision = components['schemas']['IndexerDecision'];
export type InteropIndexersDiff = components['schemas']['IndexersDiffDTO'];
export type InteropClientsPreviewInput = components['schemas']['ClientPreviewInput'];
export type InteropClientsPreview = components['schemas']['ClientsPreviewDTO'];
export type InteropClientsExecuteInput = components['schemas']['ClientExecuteInput'];
export type InteropClientsOperation = components['schemas']['ClientOperation'];
export type InteropClientsDecision = components['schemas']['ClientDecision'];
export type InteropClientsDiff = components['schemas']['ClientsDiffDTO'];
export type InteropFormatsPreviewInput = components['schemas']['FormatsPreviewInput'];
export type InteropFormatsPreview = components['schemas']['FormatsPreview'];
export type InteropFormatsExecuteInput = components['schemas']['FormatsExecuteInput'];
export type InteropFormatsOperation = components['schemas']['FormatsOperation'];
export type InteropFormatsDecision = components['schemas']['FormatsDecision'];
export type InteropFormatsFieldDiff = components['schemas']['FormatsFieldDiff'];
export type Movie = components['schemas']['Movie'];
export type MovieRefreshResult = components['schemas']['MovieRefreshResult'];
export type MovieDetail = components['schemas']['MovieDetail'];
export type MoviePage = components['schemas']['MoviePage'];
export type Library = components['schemas']['Library'];
export type LibraryTitlePage = components['schemas']['LibraryPage'];
export type LibraryTitleRow = components['schemas']['LibraryTitle'];
export type LibraryTitlesRequest = paths['/api/v1/library/titles']['get']['parameters']['query'];
export type MovieReason = components['schemas']['MovieDetail']['reasons'][number];
export type ArtworkDescriptor = components['schemas']['ArtworkDescriptor'];
export type ArtworkSource = components['schemas']['ArtworkSource'];
export type ArtworkVariant = components['schemas']['ArtworkVariant'];
export type ArtworkKind = ArtworkDescriptor['kind'];
export type MovieTag = components['schemas']['Tag'];
export type MetadataStatus = components['schemas']['MetadataStatus'];
export type Indexer = components['schemas']['Indexer'];
export type IndexerInput = components['schemas']['IndexerInput'];
export type IndexerField = components['schemas']['IndexerField'];
export type IndexerSettings = components['schemas']['IndexerSettings'];
export type IndexerCapability = components['schemas']['IndexerCapability'];
export type IndexerStatus = components['schemas']['IndexerStatus'];
export type IndexerTest = components['schemas']['IndexerTest'];
export type IndexerPull = components['schemas']['IndexerPull'];
export type IndexerPullChange = components['schemas']['IndexerPullChange'];
export type IndexerPullSkip = components['schemas']['IndexerPullSkip'];
export type IndexerPullPreview = components['schemas']['IndexerPullPreview'];
export type IndexerPullApply = components['schemas']['IndexerPullApply'];
export type IndexerPullApplyResult = components['schemas']['IndexerPullApplyResult'];
export type SearchResult = components['schemas']['SearchResult'];
export type ClientSchema = components['schemas']['ClientSchema'];
export type ClientField = components['schemas']['ClientField'];
export type ClientView = components['schemas']['ClientView'];
export type ClientTest = components['schemas']['ClientTest'];
export type ClientCreateBody = components['schemas']['ClientCreateBody'];
export type ClientPatchBody = components['schemas']['ClientPatchBody'];
export type SettingsSubject = components['schemas']['SettingsSubject'];
export type SettingsField = components['schemas']['SettingsField'];
export type SettingsSchema = components['schemas']['SettingsSchema'];
export type SettingsSafeValue = components['schemas']['SettingsSafeValue'];
export type SettingsSecretState = components['schemas']['SettingsSecretState'];
export type SettingsSnapshot = components['schemas']['SettingsSnapshot'];
export type SettingsResourceSummary = components['schemas']['SettingsResourceSummary'];
export type SettingsGroupDescriptor = components['schemas']['SettingsGroupDescriptor'];
export type SettingsCatalog = components['schemas']['SettingsCatalog'];
export type SettingsResourcePage = components['schemas']['SettingsResourcePage'];
export type SettingsValueInput = components['schemas']['SettingsValueInput'];
export type SettingsSaveBody = components['schemas']['SettingsSaveBody'];
export type SettingsDecision = components['schemas']['SettingsDecision'];
export type SettingsOperation = components['schemas']['SettingsOperation'];
export type SettingsResult = components['schemas']['SettingsResult'];
export type SettingsOperationPage = components['schemas']['SettingsOperationPage'];
export type Release = components['schemas']['Release'];
export type ReleaseSearchInput = components['schemas']['ReleaseSearchInput'];
export type ReleaseSearchResult = components['schemas']['ReleaseSearchResult'];
export type SearchCheckpoint = components['schemas']['SearchCheckpoint'];
export type SearchResultPage = components['schemas']['SearchResultPage'];
export type ReleaseSummary = components['schemas']['ReleaseSummary'];
export type SearchMovieInput =
	paths['/api/v1/movies/{id}/search']['post']['requestBody']['content']['application/json'];
export type GrabInput = components['schemas']['GrabInput'];
export type GrabResult = components['schemas']['GrabResult'];
export type MovieManagement = components['schemas']['MovieManagement'];
export type RenamePreview = components['schemas']['RenamePreview'];
export type ImportReviewPage = components['schemas']['ImportReviewPage'];
export type ImportReviewItem = components['schemas']['ImportReviewItem'];
export type AcceptedCorrection = components['schemas']['AcceptedCorrection'];
export type NamingView = components['schemas']['NamingView'];
export type QueueItem = components['schemas']['EverydayWorkRow'];
export type QueuePage = components['schemas']['EverydayWorkGroupPage'];
export type HistoryEntry = components['schemas']['EverydayHistoryRow'];
export type HistoryPage = components['schemas']['EverydayWorkGroupPage'];
export type BlocklistEntry = components['schemas']['EverydayBlocklistRow'];
export type BlocklistPage = components['schemas']['EverydayWorkGroupPage'];
export type SeriesOperation = components['schemas']['SeriesOperation'];
export type SeriesAuthority = components['schemas']['SeriesAuthority'];
export type SeriesScope = components['schemas']['SeriesScope'];
export type SeriesWantedPage = components['schemas']['SeriesWantedPage'];
export type SeriesWantedRow = components['schemas']['SeriesWantedRow'];
export type ScopePreview = components['schemas']['ScopePreview'];
export type MappingPreview = components['schemas']['MappingPreview'];
export type MappingEntry = components['schemas']['MappingEntry'];
export type MappingPreparation = components['schemas']['MappingPreparation'];
export type SeriesFollow = components['schemas']['SeriesFollow'];
export type SeriesRefreshResult = components['schemas']['SeriesRefreshResult'];
export type SeriesMetadataAccess = components['schemas']['MetadataAccess'];
export type SeriesSearchCheckpoint = components['schemas']['SeriesSearchCheckpoint'];
export type SeriesSearchPage = components['schemas']['SeriesSearchPage'];
export type SeriesReleaseSummary = components['schemas']['SeriesReleaseSummary'];
export type SeriesFulfillment = components['schemas']['Fulfillment'];
export type SeriesSelection = components['schemas']['SeriesSelectionView'];
export type SeriesSelectionMember = components['schemas']['SeriesMemberView'];
export type SeriesSelectionCompletion = components['schemas']['SeriesCompletionView'];
export type SeriesSkipBody =
	paths['/api/v1/series/{id}/selections/{workId}/members/{slotId}/skip']['post']['requestBody']['content']['application/json'];
export type SeriesCompleteBody =
	paths['/api/v1/series/{id}/selections/{workId}/complete']['post']['requestBody']['content']['application/json'];
export type SeriesSearchBody =
	paths['/api/v1/series/{id}/searches']['post']['requestBody']['content']['application/json'];
export type SeriesGrabBody =
	paths['/api/v1/series/{id}/searches/{searchId}/grabs']['post']['requestBody']['content']['application/json'];
export type AddSeriesBody =
	paths['/api/v1/series']['post']['requestBody']['content']['application/json'];
export type ScopePreviewBody =
	paths['/api/v1/series/{id}/scope/preview']['post']['requestBody']['content']['application/json'];
export type MappingPrepareBody =
	paths['/api/v1/series/{id}/mapping/preview']['post']['requestBody']['content']['application/json'];
export type Catalogue = components['schemas']['Catalogue'];
export type CatalogueGeneration = components['schemas']['Generation'];
export type CatalogueObservation = components['schemas']['Observation'];
export type PathReport = components['schemas']['PathReport'];
export type TransferPreview = components['schemas']['TransferPreview'];
export type BinScope = components['schemas']['BinScope'];
export type BinScopeReport = components['schemas']['BinScopeReport'];
export type ScanDelta = components['schemas']['ScanDelta'];
export type InspectionResult = components['schemas']['InspectionResult'];
export type ArtworkCacheInventory = components['schemas']['CacheInventory'];
export type ArtworkCacheCap = components['schemas']['CacheCap'];
export type ArtworkClearResult = components['schemas']['ClearResult'];
export type ArtworkEvictResult = components['schemas']['EvictResult'];
export type ValidationField = keyof Credentials;

// The runtime base, without a trailing slash ('' at the root).
const base = resolve('/').replace(/\/$/, '');

const client = createClient<paths>({
	baseUrl: base,
	// Resolve the runtime's fetch per request instead of binding it at import.
	fetch: (request) => globalThis.fetch(request)
});

// A failed call: the problem's code, or `offline` when no response arrived.
export class ApiError extends Error {
	constructor(
		readonly status: number,
		readonly code: string,
		readonly fields: readonly ValidationField[] = [],
		readonly params: Readonly<Record<string, string | number>> = {},
		readonly errors?: readonly { location?: string; code?: string; message?: string }[]
	) {
		super(code);
	}
}

function failure(response: Response, problem: Problem | undefined): ApiError {
	const fields = new Set<ValidationField>();
	let errors: { location?: string; code?: string; message?: string }[] | undefined;
	if (Array.isArray(problem?.errors)) {
		errors = [];
		for (const error of problem.errors) {
			const entry = {
				location: typeof error?.location === 'string' ? error.location : undefined,
				code: typeof error?.code === 'string' ? error.code : undefined,
				message: typeof error?.message === 'string' ? error.message : undefined
			};
			if (entry.location || entry.code || entry.message) {
				errors.push(entry);
				if (errors.length >= 32) break;
			}
		}
	}
	for (const error of errors ?? []) {
		if (error.location === 'body.username') fields.add('username');
		if (error.location === 'body.password') fields.add('password');
	}
	const params: Record<string, string | number> = {};
	for (const [name, value] of Object.entries(problem?.params ?? {})) {
		if (typeof value === 'string' || typeof value === 'number') params[name] = value;
	}
	return new ApiError(
		response.status,
		problem?.code ?? 'unexpected_response',
		[...fields],
		params,
		errors?.length ? errors : undefined
	);
}

// Creates the first admin with the setup token. The token travels only in the Authorization
// header and is never kept.
export async function setup(token: string, credentials: Credentials): Promise<User> {
	let result;
	try {
		result = await client.POST('/api/v1/setup', {
			body: credentials,
			headers: { Authorization: `Bearer ${token}` }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.user;
	throw failure(result.response, result.error);
}

export async function login(credentials: Credentials): Promise<void> {
	let result;
	try {
		result = await client.POST('/api/v1/session', { body: credentials });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (!result.data) throw failure(result.response, result.error);
}

export async function session(signal?: AbortSignal): Promise<Session> {
	let result;
	try {
		result = await client.GET('/api/v1/session', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type ProgressSnapshot = components['schemas']['ProgressSnapshotDTO'];
export type StepProgress = components['schemas']['StepProgressDTO'];
export type OnboardingTransitionInput = components['schemas']['OnboardingTransitionBody'];

export async function onboardingProgress(signal?: AbortSignal): Promise<ProgressSnapshot> {
	let result;
	try {
		result = await client.GET('/api/v1/onboarding', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function onboardingTransition(
	step: string,
	input: OnboardingTransitionInput
): Promise<ProgressSnapshot> {
	let result;
	try {
		result = await client.POST('/api/v1/onboarding/steps/{step}/transition', {
			params: { path: { step } },
			body: input,
			headers: { 'Content-Type': 'application/json' }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type OnboardingRoute = components['schemas']['OnboardingRouteDTO'];

export async function onboardingRoute(
	rootId: string,
	signal?: AbortSignal
): Promise<OnboardingRoute> {
	let result;
	try {
		result = await client.GET('/api/v1/onboarding/routes/{rootId}', {
			params: { path: { rootId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type DiscoverPage = components['schemas']['DiscoverPage'];
export type DiscoverItem = components['schemas']['DiscoverItem'];
export type DiscoverQuery = paths['/api/v1/discover']['get']['parameters']['query'];

export async function discover(query: DiscoverQuery, signal?: AbortSignal): Promise<DiscoverPage> {
	let result;
	try {
		result = await client.GET('/api/v1/discover', {
			params: { query },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type Outcome = components['schemas']['Outcome'];

// Reads the notification outcome history. A read only: opening a row's
// deep link performs no action.
export async function listOutcomes(signal?: AbortSignal): Promise<Outcome[]> {
	let result;
	try {
		result = await client.GET('/api/v1/connections/outcomes', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getOutcome(id: number, signal?: AbortSignal): Promise<Outcome> {
	let result;
	try {
		result = await client.GET('/api/v1/connections/outcomes/{id}', {
			params: { path: { id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type ConnectionHealth = components['schemas']['ConnectionHealth'];
export type ConnectionDependency = components['schemas']['ConnectionDependency'];

// Reads the degradation health snapshot. A read only: it sends
// nothing to any destination or provider.
export async function connectionsHealth(signal?: AbortSignal): Promise<ConnectionHealth> {
	let result;
	try {
		result = await client.GET('/api/v1/connections/health', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type UserCreate = components['schemas']['UserCreate'];
export type RequestBody = components['schemas']['RequestBody'];
export type Request = components['schemas']['Request'];
export type IdentityProvider = components['schemas']['IdentityProvider'];
export type IdentityProviderInput = components['schemas']['IdentityProviderInput'];
export type IdentityBinding = components['schemas']['IdentityBinding'];
export type IdentityGroupMapping = components['schemas']['IdentityGroupMapping'];
export type IdentityBindingObservation = components['schemas']['IdentityBindingObservation'];
export type IdentityPublicProvider = components['schemas']['IdentityPublicProvider'];
export type IdentityForward = components['schemas']['IdentityForward'];
export type IdentityForwardInput = components['schemas']['IdentityForwardInput'];
export type RequestPage = components['schemas']['RequestPage'];

export async function listUsers(signal?: AbortSignal): Promise<{ items: User[] }> {
	let result;
	try {
		result = await client.GET('/api/v1/users', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function createAccount(input: UserCreate): Promise<User> {
	let result;
	try {
		result = await client.POST('/api/v1/users', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type KeyMetadata = components['schemas']['KeyMetadata'];
export type KeyPatch = components['schemas']['KeyPatch'];
export type KeyRevoke = components['schemas']['KeyRevoke'];

export async function listKeyMetadata(
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<{ items: KeyMetadata[]; nextCursor?: string }> {
	let result;
	try {
		result = await client.GET('/api/v1/keys', {
			params: { query: { limit, cursor } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function patchKeyMetadata(id: number, input: KeyPatch): Promise<KeyMetadata> {
	let result;
	try {
		result = await client.PATCH('/api/v1/keys/{id}', {
			params: { path: { id } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function revokeKey(id: number, input: KeyRevoke): Promise<KeyMetadata> {
	let result;
	try {
		result = await client.POST('/api/v1/keys/{id}/revoke', {
			params: { path: { id } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function listIdentityProviders(
	signal?: AbortSignal
): Promise<{ items: IdentityProvider[] }> {
	let result;
	try {
		result = await client.GET('/api/v1/identity/providers', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function listPublicIdentityProviders(
	signal?: AbortSignal
): Promise<{ items: IdentityPublicProvider[] }> {
	let result;
	try {
		result = await client.GET('/api/v1/identity/providers/public', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function createIdentityProvider(
	input: IdentityProviderInput
): Promise<IdentityProvider> {
	let result;
	try {
		result = await client.POST('/api/v1/identity/providers', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function configureIdentityProvider(
	id: number,
	input: IdentityProviderInput
): Promise<IdentityProvider> {
	let result;
	try {
		result = await client.PATCH('/api/v1/identity/providers/{id}', {
			params: { path: { id } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function listIdentityBindings(
	userId: number,
	signal?: AbortSignal
): Promise<{ items: IdentityBinding[] }> {
	let result;
	try {
		result = await client.GET('/api/v1/identity/bindings', {
			params: { query: { userId } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function bindIdentity(input: {
	requestId: string;
	providerId?: number;
	forwardConfigId?: number;
	userId: number;
	subject: string;
}): Promise<IdentityBinding> {
	let result;
	try {
		result = await client.POST('/api/v1/identity/bindings', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function unbindIdentity(
	id: number,
	input: { requestId: string; expectedRevision: number }
): Promise<IdentityBinding> {
	let result;
	try {
		result = await client.POST('/api/v1/identity/bindings/{id}/unbind', {
			params: { path: { id } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function relinkIdentity(
	id: number,
	input: { requestId: string; expectedRevision: number; userId: number }
): Promise<IdentityBinding> {
	let result;
	try {
		result = await client.POST('/api/v1/identity/bindings/{id}/relink', {
			params: { path: { id } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function observeIdentityBinding(
	id: number,
	limit = 20,
	signal?: AbortSignal
): Promise<IdentityBindingObservation> {
	let result;
	try {
		result = await client.GET('/api/v1/identity/bindings/{id}/observation', {
			params: { path: { id }, query: { limit } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getIdentityForward(signal?: AbortSignal): Promise<IdentityForward> {
	let result;
	try {
		result = await client.GET('/api/v1/identity/forward', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function configureIdentityForward(
	input: IdentityForwardInput
): Promise<IdentityForward> {
	let result;
	try {
		result = await client.PUT('/api/v1/identity/forward', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function startIdentity(input: {
	providerId: number;
	returnPath: string;
}): Promise<{ authorizationUrl: string }> {
	let result;
	try {
		result = await client.POST('/api/v1/identity/start', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}
export async function createRequest(input: RequestBody): Promise<Request> {
	let result;
	try {
		result = await client.POST('/api/v1/requests', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function joinRequest(input: RequestBody): Promise<Request> {
	let result;
	try {
		result = await client.POST('/api/v1/requests/join', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function listRequests(signal?: AbortSignal): Promise<RequestPage> {
	let result;
	try {
		result = await client.GET('/api/v1/requests', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getRequest(id: number, signal?: AbortSignal): Promise<Request> {
	let result;
	try {
		result = await client.GET('/api/v1/requests/{id}', {
			params: { path: { id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type DecisionBody = components['schemas']['DecisionBody'];

export async function decideRequest(id: number, input: DecisionBody): Promise<Request> {
	let result;
	try {
		result = await client.POST('/api/v1/requests/{id}/decision', {
			params: { path: { id } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function cancelRequest(id: number): Promise<Request> {
	let result;
	try {
		result = await client.POST('/api/v1/requests/{id}/cancel', {
			params: { path: { id } }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type Symptom = components['schemas']['Symptom'];
export type SymptomBody = components['schemas']['SymptomBody'];
export type SymptomTransitionBody = components['schemas']['SymptomTransitionBody'];

export async function reportSymptom(input: SymptomBody): Promise<Symptom> {
	let result;
	try {
		result = await client.POST('/api/v1/request-symptoms', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function listSymptoms(signal?: AbortSignal): Promise<Symptom[]> {
	let result;
	try {
		result = await client.GET('/api/v1/request-symptoms', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

async function symptomTransition(
	id: number,
	action: 'resolve' | 'reopen' | 'identify',
	input: SymptomTransitionBody
): Promise<Symptom> {
	let result;
	try {
		result =
			action === 'resolve'
				? await client.POST('/api/v1/request-symptoms/{id}/resolve', {
						params: { path: { id } },
						body: input
					})
				: action === 'identify'
					? await client.POST('/api/v1/request-symptoms/{id}/identify', {
							params: { path: { id } },
							body: input
						})
					: await client.POST('/api/v1/request-symptoms/{id}/reopen', {
							params: { path: { id } },
							body: input
						});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type RecoveryScope = components['schemas']['RecoveryScope'];
export type RecoveryItem = components['schemas']['RecoveryItem'];
export type RecoveryChoiceBody = components['schemas']['RecoveryChoiceBody'];

export async function getHouseholdRecovery(signal?: AbortSignal): Promise<RecoveryScope> {
	let result;
	try {
		result = await client.GET('/api/v1/system/household-recovery', {
			signal,
			params: { query: { limit: 500 } }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function chooseHouseholdRecovery(input: RecoveryChoiceBody): Promise<RecoveryScope> {
	let result;
	try {
		result = await client.POST('/api/v1/system/household-recovery/choice', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type HouseholdModuleState = components['schemas']['HouseholdModuleState'];

export async function getHouseholdModule(signal?: AbortSignal): Promise<HouseholdModuleState> {
	let result;
	try {
		result = await client.GET('/api/v1/system/household-module', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function stopHouseholdModule(): Promise<HouseholdModuleState> {
	let result;
	try {
		result = await client.POST('/api/v1/system/household-module/stop');
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function enableHouseholdModule(): Promise<HouseholdModuleState> {
	let result;
	try {
		result = await client.POST('/api/v1/system/household-module/enable');
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}
export async function resolveSymptom(id: number, input: SymptomTransitionBody): Promise<Symptom> {
	return symptomTransition(id, 'resolve', input);
}

export async function reopenSymptom(id: number, input: SymptomTransitionBody): Promise<Symptom> {
	return symptomTransition(id, 'reopen', input);
}

export async function identifySymptom(id: number, input: SymptomTransitionBody): Promise<Symptom> {
	return symptomTransition(id, 'identify', input);
}

export type RequestLimitPolicy = components['schemas']['RequestLimitPolicy'];
export type ConfigureRequestPolicyBody = components['schemas']['ConfigureRequestPolicyBody'];

export async function getRequestPolicy(signal?: AbortSignal): Promise<RequestLimitPolicy> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/request-policy', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function configureRequestPolicy(
	input: ConfigureRequestPolicyBody
): Promise<RequestLimitPolicy> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/request-policy', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function logout(): Promise<void> {
	let result;
	try {
		result = await client.DELETE('/api/v1/session');
	} catch {
		throw new ApiError(0, 'offline');
	}
	// Before authority is attached, the guard also returns unauthenticated.
	if (result.response.status === 401 && result.error?.code === 'credential_invalid') return;
	if (result.response.status !== 204) throw failure(result.response, result.error);
}

export async function profiles(signal?: AbortSignal): Promise<Profile[]> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/profiles', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function updateProfile(name: string, patch: ProfilePatch): Promise<Profile> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/profiles/{name}', {
			params: { path: { name } },
			body: patch
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function connections(signal?: AbortSignal): Promise<Connection[]> {
	let result;
	try {
		result = await client.GET('/api/v1/connections', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function createConnection(input: ConnectionCreate): Promise<Connection> {
	let result;
	try {
		result = await client.POST('/api/v1/connections', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function updateConnection(id: number, patch: ConnectionPatch): Promise<Connection> {
	let result;
	try {
		result = await client.PATCH('/api/v1/connections/{id}', {
			params: { path: { id } },
			body: patch
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function deleteConnection(id: number): Promise<void> {
	let result;
	try {
		result = await client.DELETE('/api/v1/connections/{id}', { params: { path: { id } } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.response.status !== 204) throw failure(result.response, result.error);
}

export async function testConnection(id: number): Promise<ConnectionTest> {
	let result;
	try {
		result = await client.POST('/api/v1/connections/{id}/test', {
			params: { path: { id } }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function interopConnections(signal?: AbortSignal): Promise<InteropConnectionPage> {
	let result;
	try {
		result = await client.GET('/api/v1/interop/connections', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function connectInterop(
	input: InteropConnectionCreate
): Promise<InteropConnectionMeta> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/connections', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInterop(input: InteropSelectionInput): Promise<InteropImportReport> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/imports/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropSync(input: InteropSyncInput): Promise<InteropSyncPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropMembership(
	input: InteropMembershipPreviewInput
): Promise<InteropMembershipPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/membership/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropMembership(
	input: InteropMembershipExecuteInput
): Promise<InteropMembershipOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/membership', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropTags(
	input: InteropTagsPreviewInput
): Promise<InteropTagsPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/tags/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropTags(
	input: InteropTagsExecuteInput
): Promise<InteropTagsOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/tags', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropProfiles(
	input: InteropProfilesPreviewInput
): Promise<InteropProfilesPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/profiles/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropProfiles(
	input: InteropProfilesExecuteInput
): Promise<InteropProfilesOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/profiles', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropDelay(
	input: InteropDelayPreviewInput
): Promise<InteropDelayPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/delay/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropDelay(
	input: InteropDelayExecuteInput
): Promise<InteropDelayOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/delay', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropRoots(
	input: InteropRootsPreviewInput
): Promise<InteropRootsPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/roots/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropRoots(
	input: InteropRootsExecuteInput
): Promise<InteropRootsOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/roots', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}
export async function previewInteropIndexers(
	input: InteropIndexersPreviewInput
): Promise<InteropIndexersPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/indexers/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropIndexers(
	input: InteropIndexersExecuteInput
): Promise<InteropIndexersOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/indexers', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}
export async function previewInteropClients(
	input: InteropClientsPreviewInput
): Promise<InteropClientsPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/clients/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropClients(
	input: InteropClientsExecuteInput
): Promise<InteropClientsOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/clients', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewInteropFormats(
	input: InteropFormatsPreviewInput
): Promise<InteropFormatsPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/formats/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function executeInteropFormats(
	input: InteropFormatsExecuteInput
): Promise<InteropFormatsOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/sync/formats', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function reassignInteropManager(
	scopeId: string,
	input: InteropManagerReassignment
): Promise<InteropManagerScope> {
	let result;
	try {
		result = await client.POST('/api/v1/interop/managers/{id}/reassign', {
			params: { path: { id: scopeId } },
			body: input
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function catalogue(signal?: AbortSignal): Promise<Catalogue> {
	let result;
	try {
		result = await client.GET('/api/v1/files/catalogue', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function scanCatalogue(rootPath: string): Promise<CatalogueGeneration> {
	let result;
	try {
		result = await client.POST('/api/v1/files/catalogue/scan', { body: { rootPath } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function diagnosePath(rootPath: string): Promise<PathReport> {
	let result;
	try {
		result = await client.POST('/api/v1/files/path/diagnose', { body: { rootPath } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type TransferPreviewInput =
	paths['/api/v1/files/transfer/preview']['post']['requestBody']['content']['application/json'];

export async function previewTransfer(input: TransferPreviewInput): Promise<TransferPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/files/transfer/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function status(signal?: AbortSignal): Promise<Status> {
	let result;
	try {
		result = await client.GET('/api/v1/system/status', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type UpdateStatus = components['schemas']['UpdateStatus'];
export type UpdateCheck = components['schemas']['UpdateCheck'];
export type UpdateChannel = UpdateStatus['channel'];

// Reads one update channel's durable status. The server decides current
// private authority; this call only carries the channel.
export async function updateStatus(
	channel: UpdateChannel,
	signal?: AbortSignal
): Promise<UpdateStatus> {
	let result;
	try {
		result = await client.GET('/api/v1/system/updates', {
			params: { query: { channel } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Runs one attributed check. Checking never installs anything.
export async function checkUpdate(check: UpdateCheck): Promise<UpdateStatus> {
	let result;
	try {
		result = await client.POST('/api/v1/system/updates/check', { body: check });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type TaskKind = components['schemas']['TaskKind'];
export type TaskList = components['schemas']['TaskList'];
export type TaskRun = components['schemas']['TaskRun'];
export type TaskJob = components['schemas']['Job'];

// Reads the registered task kinds with their persisted schedule and newest
// job. The server decides current private-read authority; absence of a
// schedule or last job is reported, never invented here.
export async function listTasks(signal?: AbortSignal): Promise<TaskList> {
	let result;
	try {
		result = await client.GET('/api/v1/system/tasks', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Admits one on-demand run of a runnable kind. The server rechecks current
// Admin authority before admission; a kind that cannot run on demand is
// refused, and an open run answers with the same job.
export async function runTask(kind: string): Promise<TaskJob> {
	let result;
	try {
		result = await client.POST('/api/v1/system/tasks/run', { body: { kind } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type LogEntry = components['schemas']['LogEntry'];
export type LogPage = components['schemas']['LogPage'];
export type LogLevel = LogEntry['level'];

// Reads one bounded page of retained safe log records. The server decides
// current private-read authority and applies the level/search filter; this
// call only carries the bounds.
export async function logList(
	level?: LogLevel,
	q?: string,
	signal?: AbortSignal
): Promise<LogPage> {
	let result;
	try {
		result = await client.GET('/api/v1/system/logs', {
			params: { query: { level, q, limit: 100 } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Downloads the complete fixed diagnostics archive as one blob. The
// server assembles it whole before any byte is sent, so a refusal or a
// cancellation here never yields a partial archive to save. An abort
// propagates as the fetch AbortError so the caller can tell a cancel
// from a failure.
export async function diagnosticsExport(signal?: AbortSignal): Promise<Blob> {
	let response: Response;
	try {
		response = await globalThis.fetch(`${base}/api/v1/system/diagnostics`, {
			cache: 'no-store',
			credentials: 'same-origin',
			signal
		});
	} catch (error) {
		if (error instanceof Error && error.name === 'AbortError') throw error;
		throw new ApiError(0, 'offline');
	}
	if (response.ok) return response.blob();
	let problem: Problem | undefined;
	try {
		problem = (await response.json()) as Problem;
	} catch {
		problem = undefined;
	}
	throw failure(response, problem);
}

export type RuntimeProfileName = 'heap' | 'allocs' | 'goroutine' | 'block' | 'mutex' | 'profile';

// Downloads one bounded runtime profile as a blob. The server collects the
// whole profile under current Admin authority before any byte is sent, so a
// refusal or a cancellation never yields a partial profile to save. An abort
// propagates as the fetch AbortError so the caller can tell a cancel from a
// failure.
export async function runtimeProfile(
	name: RuntimeProfileName,
	seconds: number,
	signal?: AbortSignal
): Promise<Blob> {
	const query = name === 'profile' ? `?seconds=${seconds}` : '';
	let response: Response;
	try {
		response = await globalThis.fetch(`${base}/api/v1/system/profiles/${name}${query}`, {
			cache: 'no-store',
			credentials: 'same-origin',
			signal
		});
	} catch (error) {
		if (error instanceof Error && error.name === 'AbortError') throw error;
		throw new ApiError(0, 'offline');
	}
	if (response.ok) return response.blob();
	let problem: Problem | undefined;
	try {
		problem = (await response.json()) as Problem;
	} catch {
		problem = undefined;
	}
	throw failure(response, problem);
}

export type BackupRecord = components['schemas']['BackupRecord'];
export type BackupPage = components['schemas']['BackupPage'];
export type BackupCreated = components['schemas']['Job'];

// Lists published database backups, newest first. The server decides
// current private-read authority; this call only carries the page bounds.
export async function backupList(
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<BackupPage> {
	let result;
	try {
		result = await client.GET('/api/v1/system/backups', {
			params: { query: { limit, cursor } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Admits one manual database-backup job. Acceptance is not a finished
// backup: the copy appears in the list only after its job publishes it.
export async function createBackup(): Promise<BackupCreated> {
	let result;
	try {
		result = await client.POST('/api/v1/system/backups');
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Admits one isolated restore test of a published copy. Acceptance is not
// a result: the receipt reads passed or failed only when the job completes.
export async function testBackup(id: string): Promise<BackupCreated> {
	let result;
	try {
		result = await client.POST('/api/v1/system/backups/{id}/test', {
			params: { path: { id } }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type BackupRecovery = components['schemas']['BackupRecovery'];

// Reads encryption-key recovery guidance only. No key material travels
// over HTTP in either direction; recovery is the stopped local command.
export async function backupRecovery(signal?: AbortSignal): Promise<BackupRecovery> {
	let result;
	try {
		result = await client.GET('/api/v1/system/backup-recovery', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type ScopedRecovery = components['schemas']['ScopedRecovery'];
export type RecoveryGroup = components['schemas']['RecoveryGroup'];
export type RecoveryPendingItem = components['schemas']['RecoveryPendingItem'];

// Reads scoped restart readiness. Groups and counts arrive only for an
// administrator; a member's safe view carries readiness words only.
export async function scopedRecovery(signal?: AbortSignal): Promise<ScopedRecovery> {
	let result;
	try {
		result = await client.GET('/api/v1/system/recovery', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type Horizon = components['schemas']['Horizon'];

// Reads the dated recovery horizon. Administrators only: the partition
// is private detail, and unknown work stays unknown for review.
export async function historicalHorizon(signal?: AbortSignal): Promise<Horizon> {
	let result;
	try {
		result = await client.GET('/api/v1/system/recovery/horizon', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type RecoveryScopeChoice = components['schemas']['RecoveryScopeChoice'];
export type ScopeJob = components['schemas']['Job'];

// Activates exactly the dated checked recovery scope. Acceptance
// admits one legacy job that rechecks the scope; it is not a
// finished recovery. Stale, changed or unchecked evidence is
// refused by the server with a named problem.
export async function chooseRecoveryScope(choice: RecoveryScopeChoice): Promise<ScopeJob> {
	let result;
	try {
		result = await client.POST('/api/v1/system/recovery/scope', { body: choice });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type RestorePreview = components['schemas']['RestorePreview'];

// Previews one candidate copy for the stopped restore. The preview writes
// nothing here either: restoring stays the stopped local command.
export async function restorePreview(
	token?: string,
	signal?: AbortSignal
): Promise<RestorePreview> {
	let result;
	try {
		result = await client.GET('/api/v1/system/restore-preview', {
			params: { query: token ? { backup: token } : {} },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type BackupScheduleSettings = components['schemas']['BackupScheduleSettings'];
export type BackupScheduleSave = components['schemas']['BackupScheduleSave'];

// Reads the saved backup schedule. Unconfigured is the initial state; a
// disabled schedule keeps its rule but has no next due instant.
export async function backupSchedule(signal?: AbortSignal): Promise<BackupScheduleSettings> {
	let result;
	try {
		result = await client.GET('/api/v1/system/backup-schedule', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Saves the whole schedule under its expected revision. A stale revision
// answers revision_conflict; reload before saving again.
export async function saveBackupSchedule(
	body: BackupScheduleSave
): Promise<BackupScheduleSettings> {
	let result;
	try {
		result = await client.PUT('/api/v1/system/backup-schedule', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type BinScopeInput = {
	rootPath: string;
	centralBinPath?: string;
	nestedBinRel?: string;
	candidates?: string[];
};

export async function resolveBinScope(input: BinScopeInput): Promise<BinScopeReport> {
	let result;
	try {
		result = await client.POST('/api/v1/files/bin/scope', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function verifyCatalogue(rootPath: string): Promise<ScanDelta> {
	let result;
	try {
		result = await client.POST('/api/v1/files/scan/verify', { body: { rootPath } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function inspectFile(
	rootPath: string,
	relativePath: string
): Promise<InspectionResult> {
	let result;
	try {
		result = await client.POST('/api/v1/files/inspection', { body: { rootPath, relativePath } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function artworkCache(signal?: AbortSignal): Promise<ArtworkCacheInventory> {
	let result;
	try {
		result = await client.GET('/api/v1/artwork/cache', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function saveArtworkCacheCap(cap: ArtworkCacheCap): Promise<ArtworkCacheCap> {
	let result;
	try {
		result = await client.POST('/api/v1/artwork/cache/cap', { body: cap });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function clearArtworkCache(): Promise<ArtworkClearResult> {
	let result;
	try {
		result = await client.POST('/api/v1/artwork/cache/clear');
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function evictArtworkCache(): Promise<ArtworkEvictResult> {
	let result;
	try {
		result = await client.POST('/api/v1/artwork/cache/evict');
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function libraries(signal?: AbortSignal): Promise<Library[]> {
	let result;
	try {
		result = await client.GET('/api/v1/libraries', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function libraryTitles(
	request: LibraryTitlesRequest,
	signal?: AbortSignal
): Promise<LibraryTitlePage> {
	let result;
	try {
		result = await client.GET('/api/v1/library/titles', {
			params: { query: request },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// The native series surface: every call goes through the generated client
// above, never a bare fetch. Reads are no-store so a protected representation
// is revalidated against current authority on every use; mutations settle
// before events invalidations flush (the events client owns that rule).
export async function addSeries(body: AddSeriesBody): Promise<SeriesOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/series', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type SeriesDetail = components['schemas']['SeriesDetail'];
export type SeriesEpisodePage = components['schemas']['SeriesEpisodePage'];
export type SeriesDetailRequest = paths['/api/v1/series/{id}']['get']['parameters'];
export type SeriesEpisodesRequest = paths['/api/v1/series/{id}/episodes']['get']['parameters'];

export async function seriesDetail(
	request: SeriesDetailRequest,
	signal?: AbortSignal
): Promise<SeriesDetail> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}', {
			params: request,
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function seriesEpisodes(
	request: SeriesEpisodesRequest,
	signal?: AbortSignal
): Promise<SeriesEpisodePage> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/episodes', {
			params: request,
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type SeriesCalendarPage = components['schemas']['CalendarPage'];
export type CalendarItem = components['schemas']['CalendarItem'];
export type SeriesCalendarRequest = paths['/api/v1/calendar/series']['get']['parameters'];

export async function seriesCalendar(
	request: SeriesCalendarRequest,
	signal?: AbortSignal
): Promise<SeriesCalendarPage> {
	let result;
	try {
		result = await client.GET('/api/v1/calendar/series', {
			params: request,
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function seriesAuthority(id: number, signal?: AbortSignal): Promise<SeriesAuthority> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/authority', {
			params: { path: { id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// The explicit anime surface: decimal-string identities only; every read is
// revalidated against current authority.
export type AnimeView = components['schemas']['AnimeView'];
export type AnimeSourcePage = components['schemas']['AnimeSourcePage'];
export type AnimeDefaultsView = components['schemas']['AnimeDefaultsView'];
export type AnimeViewRequest = paths['/api/v1/series/{id}/anime']['get']['parameters'];
export type AnimeSourcesRequest = paths['/api/v1/anime/sources']['get']['parameters'];

export async function animeView(
	request: AnimeViewRequest,
	signal?: AbortSignal
): Promise<AnimeView> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/anime', {
			params: request,
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function animeSources(
	request: AnimeSourcesRequest,
	signal?: AbortSignal
): Promise<AnimeSourcePage> {
	let result;
	try {
		result = await client.GET('/api/v1/anime/sources', {
			params: request,
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type AnimeDisplayView = components['schemas']['AnimeDisplayView'];
export type AnimeDisplayPayload = components['schemas']['AnimeDisplayPayload'];

export async function patchAnimeDisplay(
	id: string,
	body: AnimeDisplayPayload
): Promise<AnimeDisplayView> {
	let result;
	try {
		result = await client.PATCH('/api/v1/series/{id}/anime/display', {
			params: { path: { id } },
			body,
			cache: 'no-store'
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// The next Wanted continuation: the first page's cursor until an extra page
// is fetched, then that page's own cursor. A fetched extra page with no
// cursor means the catalogue is exhausted — the first page's cursor must
// never resurrect into another Load more.
export function wantedNextCursor(
	first: string | undefined,
	extra: { cursor: string } | null
): string | undefined {
	if (extra) return extra.cursor || undefined;
	return first;
}

export type SeriesWantedQuery = {
	slotId: number;
	season?: string;
	desired?: 'true' | 'false';
	available?: 'true' | 'false';
	remaining?: 'true' | 'false';
	cutoff?: 'known_met' | 'known_unmet' | 'unknown';
	sort?: 'episode' | 'air';
	direction?: 'asc' | 'desc';
	limit?: number;
	cursor?: string;
};

export async function seriesWanted(
	id: number,
	query: SeriesWantedQuery,
	signal?: AbortSignal
): Promise<SeriesWantedPage> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/wanted', {
			params: { path: { id }, query },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function searchSeriesReleases(
	id: number,
	body: SeriesSearchBody,
	signal?: AbortSignal
): Promise<SeriesSearchCheckpoint> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/searches', {
			params: { path: { id } },
			body,
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getSeriesSearch(
	id: number,
	searchId: number,
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<SeriesSearchPage> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/searches/{searchId}', {
			params: { path: { id, searchId }, query: { limit, cursor } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function grabSeriesRelease(
	id: number,
	searchId: number,
	body: SeriesGrabBody
): Promise<GrabResult> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/searches/{searchId}/grabs', {
			params: { path: { id, searchId } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type SeriesFulfillmentQuery = {
	slotId: string;
	limit?: number;
	fileCursor?: string;
	historyCursor?: string;
};

export async function seriesFulfillment(
	id: string,
	episodeId: string,
	query: SeriesFulfillmentQuery,
	signal?: AbortSignal
): Promise<SeriesFulfillment> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/episodes/{episodeId}/fulfillment', {
			params: { path: { id, episodeId }, query },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getSeriesSelection(
	id: number,
	workId: number,
	signal?: AbortSignal
): Promise<SeriesSelection> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/selections/{workId}', {
			params: { path: { id, workId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function skipSeriesSelectionMember(
	id: number,
	workId: number,
	slotId: number,
	body: SeriesSkipBody
): Promise<SeriesSelection> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/selections/{workId}/members/{slotId}/skip', {
			params: { path: { id, workId, slotId } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function completeSeriesSelection(
	id: number,
	workId: number,
	body: SeriesCompleteBody
): Promise<SeriesSelectionCompletion> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/selections/{workId}/complete', {
			params: { path: { id, workId } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewSeriesScope(
	id: number,
	body: ScopePreviewBody
): Promise<ScopePreview> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/scope/preview', {
			params: { path: { id } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function applySeriesScope(
	id: number,
	previewId: number,
	expectedRevision: number,
	requestId: string
): Promise<SeriesOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/scope/apply', {
			params: { path: { id } },
			body: { previewId, expectedRevision, requestId }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function followSeries(id: number, scopeId: number): Promise<SeriesFollow> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/follow', {
			params: { path: { id } },
			body: { scopeId }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function prepareSeriesMapping(
	id: number,
	body: MappingPrepareBody
): Promise<MappingPreparation> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/mapping/preview', {
			params: { path: { id } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Resolves a preparation by its operation id. The returned preview carries
// its own independent id, which every later review/apply call must use.
export async function seriesMappingResult(
	id: number,
	operationId: number,
	signal?: AbortSignal
): Promise<MappingPreview> {
	let result;
	try {
		result = await client.GET('/api/v1/series/{id}/mapping/result', {
			params: { path: { id }, query: { operationId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function reviewSeriesMapping(
	id: number,
	previewId: number,
	expectedRevision: number,
	decisions: { entryId: number; decision: 'pending' | 'accept' | 'retain' | 'reject' }[]
): Promise<MappingPreview> {
	let result;
	try {
		result = await client.PATCH('/api/v1/series/{id}/mapping/{previewId}', {
			params: { path: { id, previewId } },
			body: { expectedRevision, decisions }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function applySeriesMapping(
	id: number,
	previewId: number,
	expectedRevision: number,
	requestId: string
): Promise<SeriesOperation> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/mapping/apply', {
			params: { path: { id } },
			body: { previewId, expectedRevision, requestId }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function refreshSeries(id: number): Promise<SeriesRefreshResult> {
	let result;
	try {
		result = await client.POST('/api/v1/series/{id}/refresh', {
			params: { path: { id } },
			body: {}
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function tvdbAccess(signal?: AbortSignal): Promise<SeriesMetadataAccess> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/metadata/tvdb', {
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function saveTVDBAccess(body: {
	mode: 'project' | 'subscriber';
	pin?: string;
	clearPin?: boolean;
	expectedRevision: number;
}): Promise<SeriesMetadataAccess> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/metadata/tvdb', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type MovieFilters = {
	monitored?: boolean;
	missing?: boolean;
	onDisk?: boolean;
	downloading?: boolean;
};

export async function movies(
	after = 0,
	limit = 50,
	libraryId = 0,
	filters: MovieFilters = {},
	signal?: AbortSignal
): Promise<MoviePage> {
	let result;
	try {
		result = await client.GET('/api/v1/movies', {
			params: { query: { after, limit, libraryId, ...filters } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type MovieWantedKind = 'missing' | 'cutoff_unmet';

export async function wantedMovies(
	libraryId: number,
	kind: MovieWantedKind,
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<MoviePage> {
	let result;
	try {
		result = await client.GET('/api/v1/movies/wanted', {
			params: { query: { libraryId, kind, limit, cursor } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function movie(id: number, signal?: AbortSignal): Promise<MovieDetail> {
	let result;
	try {
		result = await client.GET('/api/v1/movies/{id}', {
			params: { path: { id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Reads one title's current private artwork publication. The descriptor names
// the immutable image URLs; the image bytes are never fetched here.
export async function artwork(
	titleId: string,
	kind: ArtworkKind,
	signal?: AbortSignal
): Promise<ArtworkDescriptor> {
	let result;
	try {
		result = await client.GET('/api/v1/artwork/{titleId}/{kind}', {
			params: { path: { titleId, kind } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Refreshes one movie's provider facts. The server owns the source window and
// returns the accepted projection; no caller supplies rights or freshness.
export async function refreshMovie(
	id: number,
	expectedRevision?: number
): Promise<MovieRefreshResult> {
	let result;
	try {
		result = await client.POST('/api/v1/movies/{id}/refresh', {
			params: { path: { id } },
			body: { expectedRevision: expectedRevision ?? 0 }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Reads one pre-sized poster blob. The route is outside /api/v1 but stays the
// one client in this module; a refusal carries the poster reason as a Problem.
export async function poster(
	id: number,
	size: 342 | 500 = 342,
	signal?: AbortSignal
): Promise<Blob> {
	let response: Response;
	try {
		response = await globalThis.fetch(`${base}/img/${id}?size=${size}`, {
			cache: 'no-store',
			credentials: 'same-origin',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (response.ok) return response.blob();
	let problem: Problem | undefined;
	try {
		problem = (await response.json()) as Problem;
	} catch {
		problem = undefined;
	}
	throw failure(response, problem);
}

export async function movieManagement(id: number, signal?: AbortSignal): Promise<MovieManagement> {
	let result;
	try {
		result = await client.GET('/api/v1/movies/{id}/management', {
			params: { path: { id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function renamePreview(id: number, signal?: AbortSignal): Promise<RenamePreview> {
	let result;
	try {
		result = await client.POST('/api/v1/movies/{id}/rename', {
			params: { path: { id } },
			body: { action: 'preview' },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data?.preview) return result.data.preview;
	throw failure(result.response, result.error);
}

// Reads one page of the import review for a selected operation. The cursor is
// the last shown ordinal, so the caller pages until `nextCursor` is absent.
export async function importReview(
	operationId: number,
	after = 0,
	limit = 50,
	signal?: AbortSignal
): Promise<ImportReviewPage> {
	let result;
	try {
		result = await client.GET('/api/v1/import', {
			params: { query: { operationId, after, limit } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Reads exactly one accepted correction by its unique id. The original
// namespace and operation must match; the projection carries no cursor.
export async function importCorrection(
	operationId: number,
	correctionId: number,
	namespace: 'grab' | 'removal',
	signal?: AbortSignal
): Promise<AcceptedCorrection> {
	let result;
	try {
		result = await client.GET('/api/v1/import', {
			params: { query: { operationId, correctionId, namespace } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data?.correction) return result.data.correction;
	throw failure(result.response, result.error);
}

export async function namingSettings(rootId?: string, signal?: AbortSignal): Promise<NamingView> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/naming', {
			params: { query: rootId ? { rootId } : {} },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function addMovie(body: {
	tmdbId: number;
	libraryId: number;
	profile: string;
	monitored: boolean;
}): Promise<MovieDetail> {
	let result;
	try {
		result = await client.POST('/api/v1/movies', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function searchMovies(q: string, signal?: AbortSignal): Promise<SearchResult[]> {
	let result;
	try {
		result = await client.GET('/api/v1/metadata/search', {
			params: { query: { q } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function metadataStatus(signal?: AbortSignal): Promise<MetadataStatus> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/metadata', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function saveMetadataKey(key: string): Promise<MetadataStatus> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/metadata', { body: { key } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function tagMovie(id: number, name: string): Promise<MovieTag> {
	let result;
	try {
		result = await client.POST('/api/v1/movies/{id}/tags', {
			params: { path: { id } },
			body: { name }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function lifecycle(signal?: AbortSignal): Promise<Status['state']> {
	let response: Response;
	try {
		response = await fetch(`${base}/ping`, { cache: 'no-store', signal });
		await response.body?.cancel();
	} catch {
		throw new ApiError(0, 'offline');
	}
	const state = response.headers.get('X-Boxset-State');
	if (
		response.ok &&
		(state === 'starting' || state === 'recovering' || state === 'ready' || state === 'draining')
	)
		return state;
	throw new ApiError(response.status, 'unexpected_response');
}

export type EventHello = components['schemas']['EventHello'];
export type EventsFrame =
	| { id: string; event: 'hello'; data: EventHello }
	| { id: string; event: 'resync'; data: components['schemas']['EventResync'] }
	| { id: string; event: 'job'; data: components['schemas']['EventJob'] }
	| { id: string; event: 'users'; data: components['schemas']['EventUsers'] }
	| { id: string; event: 'movie'; data: components['schemas']['EventMovie'] }
	| { id: string; event: 'indexers'; data: components['schemas']['EventIndexers'] }
	| { id: string; event: 'connections'; data: components['schemas']['EventConnections'] }
	| { id: string; event: 'interop'; data: components['schemas']['EventInterop'] }
	| { id: string; event: 'request'; data: components['schemas']['EventRequest'] }
	| { id: string; event: 'system'; data: components['schemas']['EventSystem'] }
	| { id: string; event: 'log'; data: LogEntry };

// The identity a tab confirms its shared stream with: exactly the values its own
// session response carries, which the stream's hello repeats.
export type EventsIdentity = {
	installId: string;
	userId: number;
	restoreEpoch: number;
};

// The wire's hard bounds (architecture § API and wire contract): one line is at
// most 8,199 raw bytes excluding LF, and the data value's JSON at most 8,192.
const frameLineLimit = 8199;
const frameDataLimit = 8192;
const problemLimit = 8 << 10;

function lineBytes(text: string): number {
	return new TextEncoder().encode(text).length;
}

// boundedText reads at most limit bytes of a response body: a refusal is short,
// and a hostile one is cut instead of accumulated.
async function boundedText(response: Response, limit: number): Promise<string> {
	const body = response.body;
	if (!body) return '';
	const reader = body.getReader();
	const decoder = new TextDecoder();
	const chunks: Uint8Array[] = [];
	let total = 0;
	try {
		while (total < limit) {
			const { value, done } = await reader.read();
			if (done) break;
			if (!value) continue;
			const room = limit - total;
			const chunk = value.length > room ? value.subarray(0, room) : value;
			chunks.push(chunk);
			total += chunk.length;
		}
	} finally {
		void reader.cancel().catch(() => {});
	}
	return chunks.map((chunk) => decoder.decode(chunk, { stream: true })).join('') + decoder.decode();
}

async function boundedProblem(response: Response): Promise<Problem | undefined> {
	try {
		const text = await boundedText(response, problemLimit);
		const problem = JSON.parse(text) as Problem;
		return problem && typeof problem.code === 'string' ? problem : undefined;
	} catch {
		return undefined;
	}
}

// The schema each frame's data must satisfy, from the generated components: a
// frame that names another event or misses a field is malformed, never guessed at.
function frame(event: string, value: unknown): EventsFrame | undefined {
	switch (event) {
		case 'hello': {
			const hello = value as EventHello | undefined;
			if (
				typeof hello?.watermark !== 'number' ||
				typeof hello.installId !== 'string' ||
				typeof hello.restoreEpoch !== 'number' ||
				typeof hello.userId !== 'number' ||
				Array.isArray(hello.rights) !== true
			)
				return undefined;
			return { id: '', event: 'hello', data: hello };
		}
		case 'resync': {
			const resync = value as components['schemas']['EventResync'] | undefined;
			if (typeof resync?.watermark !== 'number' || typeof resync.reason !== 'string')
				return undefined;
			return { id: '', event: 'resync', data: resync };
		}
		case 'job': {
			const job = value as components['schemas']['EventJob'] | undefined;
			if (!job?.job || typeof job.job.id !== 'number') return undefined;
			return { id: '', event: 'job', data: job };
		}
		case 'users': {
			const users = value as components['schemas']['EventUsers'] | undefined;
			if (typeof users?.collectionRevision !== 'number') return undefined;
			return { id: '', event: 'users', data: users };
		}
		case 'movie': {
			const movie = value as components['schemas']['EventMovie'] | undefined;
			if (typeof movie?.id !== 'number' || typeof movie.collectionRevision !== 'number')
				return undefined;
			return { id: '', event: 'movie', data: movie };
		}
		case 'indexers': {
			const indexers = value as components['schemas']['EventIndexers'] | undefined;
			if (typeof indexers?.indexerId !== 'number' || typeof indexers.change !== 'string')
				return undefined;
			return { id: '', event: 'indexers', data: indexers };
		}
		case 'system': {
			const system = value as components['schemas']['EventSystem'] | undefined;
			if (typeof system?.state !== 'string') return undefined;
			return { id: '', event: 'system', data: system };
		}
		case 'connections': {
			const connections = value as components['schemas']['EventConnections'] | undefined;
			if (typeof connections?.connectionId !== 'number' || typeof connections.change !== 'string')
				return undefined;
			return { id: '', event: 'connections', data: connections };
		}
		case 'interop': {
			const interop = value as components['schemas']['EventInterop'] | undefined;
			if (
				typeof interop?.instanceId !== 'string' ||
				typeof interop.resourceRevision !== 'string' ||
				typeof interop.collectionRevision !== 'string'
			)
				return undefined;
			return { id: '', event: 'interop', data: interop };
		}
		case 'request': {
			const request = value as components['schemas']['EventRequest'] | undefined;
			if (typeof request?.requestId !== 'number' || typeof request.revision !== 'number')
				return undefined;
			return { id: '', event: 'request', data: request };
		}
		case 'log': {
			const entry = value as LogEntry | undefined;
			if (
				typeof entry?.seq !== 'number' ||
				typeof entry?.level !== 'string' ||
				typeof entry?.message !== 'string' ||
				typeof entry?.time !== 'string'
			)
				return undefined;
			return { id: '', event: 'log', data: entry };
		}
	}
	return undefined;
}

// eventsStream is the one event-stream fetch: the cookie rides with it, the cursor
// is the last frame the caller applied, and every frame is decoded under the wire's
// bounds. A frame that breaks them aborts this fetch instead of dispatching a
// partial one, so the caller resyncs rather than silently skipping.
export async function* eventsStream(
	signal?: AbortSignal,
	lastEventId?: string
): AsyncGenerator<EventsFrame> {
	const headers: Record<string, string> = { Accept: 'text/event-stream' };
	if (lastEventId) headers['Last-Event-ID'] = lastEventId;
	let response: Response;
	try {
		response = await fetch(`${base}/api/v1/events`, {
			credentials: 'same-origin',
			cache: 'no-store',
			headers,
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (!response.ok) throw failure(response, await boundedProblem(response));
	if (!response.body) throw new ApiError(0, 'offline');

	let id: string | undefined;
	let event: string | undefined;
	let data: string | undefined;
	let pending: number[] = [];
	const decoder = new TextDecoder();
	const malformed = () => new ApiError(0, 'malformed_frame');

	function fields(line: string): [string, string] {
		const colon = line.indexOf(':');
		if (colon < 0) return [line, ''];
		const value = line.slice(colon + 1);
		return [line.slice(0, colon), value.startsWith(' ') ? value.slice(1) : value];
	}

	function apply(line: string): EventsFrame | undefined {
		if (line === '') {
			if (id === undefined && event === undefined && data === undefined) return undefined;
			if (id === undefined || event === undefined || data === undefined) throw malformed();
			let value: unknown;
			try {
				value = JSON.parse(data);
			} catch {
				throw malformed();
			}
			const decoded = frame(event, value);
			if (!decoded) throw malformed();
			return { ...decoded, id } as EventsFrame;
		}
		if (line.startsWith(':')) return undefined;
		const [name, value] = fields(line);
		switch (name) {
			case 'id':
				if (id !== undefined || lineBytes(value) > 128) throw malformed();
				id = value;
				return undefined;
			case 'event':
				if (event !== undefined || lineBytes(value) > 32) throw malformed();
				event = value;
				return undefined;
			case 'data':
				if (data !== undefined || lineBytes(value) > frameDataLimit) throw malformed();
				data = value;
				return undefined;
		}
		// Every other field, and every comment, is discarded at its line end.
		return undefined;
	}

	const reader = response.body.getReader();
	try {
		for (;;) {
			const { value, done } = await reader.read();
			if (done) {
				if (pending.length > 0) throw malformed();
				throw new ApiError(0, 'stream_ended');
			}
			if (!value) continue;
			for (const byte of value) {
				if (byte === 0x0a) {
					// CRLF ends a line too: the carriage return belongs to the terminator.
					if (pending.length > 0 && pending[pending.length - 1] === 0x0d) pending.pop();
					const parsed = apply(decoder.decode(new Uint8Array(pending)));
					pending = [];
					if (parsed) {
						id = event = data = undefined;
						yield parsed;
					}
					continue;
				}
				if (pending.length >= frameLineLimit) throw malformed();
				pending.push(byte);
			}
		}
	} finally {
		void reader.cancel().catch(() => {});
	}
}

export async function indexers(signal?: AbortSignal): Promise<Indexer[]> {
	let result;
	try {
		result = await client.GET('/api/v1/indexers', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function createIndexer(input: IndexerInput): Promise<Indexer> {
	let result;
	try {
		result = await client.POST('/api/v1/indexers', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function updateIndexer(id: number, input: IndexerInput): Promise<Indexer> {
	let result;
	try {
		result = await client.PATCH('/api/v1/indexers/{id}', { params: { path: { id } }, body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function deleteIndexer(id: number): Promise<void> {
	let result;
	try {
		result = await client.DELETE('/api/v1/indexers/{id}', { params: { path: { id } } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.response.status === 204) return;
	throw failure(result.response, result.error);
}

export async function testIndexer(id: number): Promise<IndexerTest> {
	let result;
	try {
		result = await client.POST('/api/v1/indexers/{id}/test', { params: { path: { id } } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function previewIndexerPull(input: IndexerPull): Promise<IndexerPullPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/indexers/pull', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function applyIndexerPull(input: IndexerPullApply): Promise<IndexerPullApplyResult> {
	let result;
	try {
		result = await client.POST('/api/v1/indexers/pull/apply', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function indexerSettings(signal?: AbortSignal): Promise<IndexerSettings> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/indexers', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function saveIndexerSettings(
	rssMinutes: number,
	expectedRevision: number
): Promise<IndexerSettings> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/indexers', {
			body: { rssMinutes, expectedRevision }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function searchReleases(
	indexerId: number,
	query: string,
	signal?: AbortSignal
): Promise<ReleaseSearchResult> {
	let result;
	try {
		result = await client.POST('/api/v1/releases/search', {
			body: { indexerId, query },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}
export async function searchMovieReleases(
	movieId: number,
	body: SearchMovieInput,
	signal?: AbortSignal
): Promise<SearchCheckpoint> {
	let result;
	try {
		result = await client.POST('/api/v1/movies/{id}/search', {
			params: { path: { id: movieId } },
			body,
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getMovieSearch(
	movieId: number,
	searchId: number,
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<SearchResultPage> {
	let result;
	try {
		result = await client.GET('/api/v1/movies/{id}/searches/{searchId}', {
			params: { path: { id: movieId, searchId }, query: { limit, cursor } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function grabRelease(body: GrabInput): Promise<GrabResult> {
	let result;
	try {
		result = await client.POST('/api/v1/grabs', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function clientSchema(input: {
	clientId?: string;
	kind?: 'qbittorrent' | 'sabnzbd';
	implementation?: string;
	version?: string;
	apiVersion?: string;
}): Promise<ClientSchema> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/clients/schema', {
			params: { query: input },
			cache: 'no-store'
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function clientConfig(id: string, signal?: AbortSignal): Promise<ClientView> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/clients/{id}', {
			params: { path: { id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function createClientConfig(body: ClientCreateBody): Promise<ClientView> {
	let result;
	try {
		result = await client.POST('/api/v1/settings/clients', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function updateClientConfig(id: string, body: ClientPatchBody): Promise<ClientView> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/clients/{id}', {
			params: { path: { id } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function settingsCatalog(signal?: AbortSignal): Promise<SettingsCatalog> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/catalog', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function settingsResources(
	input: { group?: string; cursor?: string; limit?: number } = {},
	signal?: AbortSignal
): Promise<SettingsResourcePage> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/resources', {
			params: { query: input },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function settingsSchema(
	kind: string,
	id: string,
	signal?: AbortSignal
): Promise<SettingsSchema> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/schemas/{kind}/{id}', {
			params: { path: { kind, id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function settingsResource(
	kind: string,
	id: string,
	signal?: AbortSignal
): Promise<SettingsSnapshot> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/resources/{kind}/{id}', {
			params: { path: { kind, id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function saveSettingsResource(
	kind: string,
	id: string,
	body: SettingsSaveBody
): Promise<SettingsResult> {
	let result;
	try {
		result = await client.POST('/api/v1/settings/resources/{kind}/{id}/save', {
			params: { path: { kind, id } },
			body
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function settingsOperation(
	operationId: string,
	kind: string,
	id: string,
	signal?: AbortSignal
): Promise<SettingsOperation> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/operations/{operationId}', {
			params: { path: { operationId }, query: { kind, id } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function settingsOperations(
	kind: string,
	id: string,
	input: { cursor?: string; limit?: number } = {},
	signal?: AbortSignal
): Promise<SettingsOperationPage> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/resources/{kind}/{id}/operations', {
			params: { path: { kind, id }, query: input },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function testClientConfig(id: string): Promise<ClientTest> {
	let result;
	try {
		result = await client.POST('/api/v1/settings/clients/{id}/test', {
			params: { path: { id } }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function activityQueue(
	after = 0,
	limit = 50,
	reviewAfter = 0,
	reviewLimit = 50,
	signal?: AbortSignal
): Promise<QueuePage> {
	let result;
	try {
		result = await client.GET('/api/v1/activity/queue', {
			params: { query: { after, limit, reviewAfter, reviewLimit } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function activityHistory(
	options: {
		titleId?: number;
		after?: number;
		beforeTime?: number;
		beforeId?: number;
		limit?: number;
	} = {},
	signal?: AbortSignal
): Promise<HistoryPage> {
	let result;
	try {
		result = await client.GET('/api/v1/activity/history', {
			params: { query: options },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function activityBlocklist(
	after = 0,
	limit = 50,
	signal?: AbortSignal
): Promise<BlocklistPage> {
	let result;
	try {
		result = await client.GET('/api/v1/activity/blocklist', {
			params: { query: { after, limit } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type EverydayObservedPage = components['schemas']['EverydayObservedPage'];
export type EverydayObservedRow = components['schemas']['EverydayObservedRow'];

export async function activityObserved(
	after = 0,
	limit = 50,
	reviewAfter = 0,
	reviewLimit = 50,
	signal?: AbortSignal
): Promise<EverydayObservedPage> {
	let result;
	try {
		result = await client.GET('/api/v1/activity/observed', {
			params: { query: { after, limit, reviewAfter, reviewLimit } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type PathMappingRequest = components['schemas']['PathMappingRequest'];
export type PathMappingDecision = components['schemas']['PathMappingDecision'];

// Suggests how one claimed remote path maps under a local root. The preview
// performs no I/O and authorizes no transfer.
export async function previewPathMapping(input: PathMappingRequest): Promise<PathMappingDecision> {
	let result;
	try {
		result = await client.POST('/api/v1/activity/mapping/preview', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Verifies one mapping against the current rooted roots and observed
// headroom. A held decision (for example a remote custody claim) stays held.
export async function verifyPathMapping(input: PathMappingRequest): Promise<PathMappingDecision> {
	let result;
	try {
		result = await client.POST('/api/v1/activity/mapping/verify', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type AcquisitionHandlingSettings = components['schemas']['AcquisitionHandlingSettings'];
export type AcquisitionHandlingPatch = components['schemas']['AcquisitionHandlingPatch'];

// Reads the acquisition handling choices. Revision 0 with no choices set
// means no owner has saved one yet; the read invents no default.
export async function acquisitionHandling(
	signal?: AbortSignal
): Promise<AcquisitionHandlingSettings> {
	let result;
	try {
		result = await client.GET('/api/v1/settings/acquisition-handling', {
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Saves one handling patch under its expected revision. Fields absent from
// the patch keep their stored choice.
export async function saveAcquisitionHandling(
	input: AcquisitionHandlingPatch
): Promise<AcquisitionHandlingSettings> {
	let result;
	try {
		result = await client.PATCH('/api/v1/settings/acquisition-handling', { body: input });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type DestinationBinding = components['schemas']['DestinationBinding'];

// Reads one version's current rooted destination admission. The binding is
// comparison evidence only; no media moves on a read.
export async function versionDestination(
	slotId: number,
	signal?: AbortSignal
): Promise<DestinationBinding> {
	let result;
	try {
		result = await client.GET('/api/v1/versions/{id}/destination', {
			params: { path: { id: slotId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type AssignmentCandidate = components['schemas']['AssignmentCandidate'];
export type AssignmentOutcome = components['schemas']['AssignmentOutcome'];

// Assigns verified same-folder files to their version slots. Only a reply
// carrying a receipt has recorded anything; ambiguous outcomes stay in
// review and never imply the file was imported.
export async function assignVersions(
	candidates: AssignmentCandidate[]
): Promise<AssignmentOutcome[]> {
	let result;
	try {
		result = await client.POST('/api/v1/versions/assignments', {
			body: { candidates },
			cache: 'no-store'
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

export type VersionState = components['schemas']['VersionState'];

// Reads one version's public wanted/restriction projection. A read never
// moves standing intent: missing coverage shows as state, not as a policy edit.
export async function versionState(slotId: number, signal?: AbortSignal): Promise<VersionState> {
	let result;
	try {
		result = await client.GET('/api/v1/versions/{id}/state', {
			params: { path: { id: slotId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Reads every version state of one title in slot order.
export async function titleVersionStates(
	titleId: number,
	signal?: AbortSignal
): Promise<VersionState[]> {
	let result;
	try {
		result = await client.GET('/api/v1/titles/{id}/versions/state', {
			params: { path: { id: titleId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

export type LibraryConfiguration = components['schemas']['LibraryConfigurationBody'];
export type LibrarySettings = components['schemas']['LibrarySettings'];
export type CreationDefaults = components['schemas']['CreationDefaults'];
export type PolicyComparison = components['schemas']['PolicyComparison'];
export type MembershipResult = components['schemas']['MembershipResult'];

function newRequestId(): string {
	const bytes = new Uint8Array(16);
	crypto.getRandomValues(bytes);
	return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
}

export async function libraryConfigurations(signal?: AbortSignal): Promise<LibraryConfiguration[]> {
	let result;
	try {
		result = await client.GET('/api/v1/libraries/configurations', { cache: 'no-store', signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

export async function createLibrary(configuration: LibrarySettings): Promise<LibraryConfiguration> {
	let result;
	try {
		result = await client.POST('/api/v1/libraries', {
			body: { requestId: newRequestId(), configuration }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type LibraryChanges = {
	name?: string;
	templates?: { key: string; primary: boolean }[];
	defaults?: CreationDefaults;
	restrictions?: string[];
};

export async function configureLibrary(
	id: number,
	expectedRevision: number,
	changes: LibraryChanges
): Promise<LibraryConfiguration> {
	let result;
	try {
		result = await client.PATCH('/api/v1/libraries/{id}', {
			params: { path: { id } },
			body: { requestId: newRequestId(), expectedRevision, changes }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function membershipComparison(
	libraryId: number,
	titleId: number,
	signal?: AbortSignal
): Promise<PolicyComparison[]> {
	let result;
	try {
		result = await client.GET('/api/v1/libraries/{id}/memberships/{titleId}/comparison', {
			params: { path: { id: libraryId, titleId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

export async function removeMembership(
	libraryId: number,
	titleId: number,
	expectedRevision: number
): Promise<MembershipResult> {
	let result;
	try {
		result = await client.DELETE('/api/v1/libraries/{id}/memberships/{titleId}', {
			params: { path: { id: libraryId, titleId } },
			body: { requestId: newRequestId(), expectedRevision }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type VersionSummary = components['schemas']['VersionSummary'];
export type VersionPolicy = components['schemas']['VersionPolicy'];
export type VersionPatch = components['schemas']['VersionPatch'];
export type VersionCreate = components['schemas']['VersionCreate'];
export type MoviePatch = components['schemas']['MoviePatch'];
export type VersionPatchItem = components['schemas']['VersionPatchItem'];

// Lists one title's explicit version policies in stable slot order.
export async function listTitleVersions(
	titleId: number,
	signal?: AbortSignal
): Promise<VersionSummary[]> {
	let result;
	try {
		result = await client.GET('/api/v1/titles/{id}/versions', {
			params: { path: { id: titleId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

// Reads one version's current explicit policy.
export async function readVersionPolicy(
	slotId: number,
	signal?: AbortSignal
): Promise<VersionSummary> {
	let result;
	try {
		result = await client.GET('/api/v1/versions/{id}', {
			params: { path: { id: slotId } },
			cache: 'no-store',
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Adds one explicit version to a title; the server allocates its id.
export async function createVersion(
	titleId: number,
	body: Omit<VersionCreate, 'requestId'>
): Promise<VersionSummary> {
	let result;
	try {
		result = await client.POST('/api/v1/titles/{id}/versions', {
			params: { path: { id: titleId } },
			body: { ...body, requestId: newRequestId() }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Patches one version at its expected revision. Ordinary unmonitoring and
// scope reduction come back as a 409 retirement_required ApiError.
export async function patchVersionPolicy(
	slotId: number,
	body: Omit<VersionPatch, 'requestId'>
): Promise<VersionSummary> {
	let result;
	try {
		result = await client.PATCH('/api/v1/versions/{id}', {
			params: { path: { id: slotId } },
			body: { ...body, requestId: newRequestId() }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Patches a movie's primary version through the title-level path; both
// paths share the one slot policy revision.
export async function patchMoviePolicy(
	titleId: number,
	body: Omit<MoviePatch, 'requestId'>
): Promise<VersionSummary> {
	let result;
	try {
		result = await client.PATCH('/api/v1/movies/{id}', {
			params: { path: { id: titleId } },
			body: { ...body, requestId: newRequestId() }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Applies a bounded batch of version patches; the server validates the
// whole batch before changing any slot.
export async function patchVersionsBatch(
	items: VersionPatchItemInput[]
): Promise<VersionSummary[]> {
	let result;
	try {
		result = await client.POST('/api/v1/versions/patch-batch', {
			body: {
				items: items.map((item) => ({
					slotId: item.slotId,
					patch: { ...item.patch, requestId: newRequestId() }
				}))
			}
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items;
	throw failure(result.response, result.error);
}

export type VersionPatchItemInput = {
	slotId: number;
	patch: Omit<VersionPatch, 'requestId'>;
};

export type SelectionPreview = components['schemas']['SelectionPreview'];
export type SelectionReceipt = components['schemas']['SelectionReceipt'];
export type SelectionPreviewBody =
	paths['/api/v1/library/selections']['post']['requestBody']['content']['application/json'];
export type SelectionExecuteBody = Omit<
	paths['/api/v1/library/selections/{id}/execute']['post']['requestBody']['content']['application/json'],
	'requestId'
>;

// Resolves and stores one reviewed selection membership server-side. The
// browser never uploads a full-catalogue id list for a filtered selection.
export async function previewLibrarySelection(
	body: SelectionPreviewBody,
	requestId: string
): Promise<SelectionPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/library/selections', {
			body: { ...body, requestId }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

// Executes one reviewed selection over its stored membership. A 409 here
// reloads the stored receipt; it never re-posts the preview.
export async function executeLibrarySelection(
	selectionId: number,
	body: SelectionExecuteBody,
	requestId: string
): Promise<SelectionReceipt> {
	let result;
	try {
		result = await client.POST('/api/v1/library/selections/{id}/execute', {
			params: { path: { id: selectionId } },
			body: { ...body, requestId }
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getLibrarySelectionPreview(
	request: paths['/api/v1/library/selections/{id}/preview']['get']['parameters'],
	signal?: AbortSignal
): Promise<SelectionPreview> {
	let result;
	try {
		result = await client.GET('/api/v1/library/selections/{id}/preview', {
			params: request,
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getLibrarySelectionReceipt(
	request: paths['/api/v1/library/selections/{id}/receipt']['get']['parameters'],
	signal?: AbortSignal
): Promise<SelectionReceipt> {
	let result;
	try {
		result = await client.GET('/api/v1/library/selections/{id}/receipt', {
			params: request,
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type CalendarPage = components['schemas']['EverydayCalendarPage'];
export type CalendarEvent = NonNullable<CalendarPage['events']>[number];
export type CalendarZone = components['schemas']['CalendarZonePreference'];

export type CalendarQuery = {
	from: string;
	to: string;
	zone: string;
	kind?: 'all' | 'movie' | 'series';
	libraryId?: number;
	slotId?: number;
	limit?: number;
	cursor?: string;
};

export async function listCalendar(query: CalendarQuery): Promise<CalendarPage> {
	let result;
	try {
		result = await client.GET('/api/v1/calendar', { params: { query } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function getCalendarZone(): Promise<CalendarZone> {
	let result;
	try {
		result = await client.GET('/api/v1/calendar/zone');
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function patchCalendarZone(body: {
	zone: string;
	expectedRevision: string | null;
	requestId: string;
}): Promise<CalendarZone> {
	let result;
	try {
		result = await client.PATCH('/api/v1/calendar/zone', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type EverydayCorrectionRequest = components['schemas']['EverydayCorrectionRequest'];
export type EverydayCorrectionResult = components['schemas']['EverydayCorrectionResult'];
export type EverydayCorrectionInspection = components['schemas']['EverydayCorrectionInspection'];

/** Charge one supported affected-only root recheck for an operation. */
export async function correctEverydayWork(
	body: EverydayCorrectionRequest
): Promise<EverydayCorrectionResult> {
	let result;
	try {
		result = await client.POST('/api/v1/activity/corrections', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** Inspect committed recovery attempts for one exact operation. */
export async function getCorrection(
	operationId: number,
	operationNamespace: string,
	correctionId?: number
): Promise<EverydayCorrectionInspection> {
	let result;
	try {
		result = await client.GET('/api/v1/activity/corrections/{id}', {
			params: {
				path: { id: operationId },
				query: { operationNamespace, ...(correctionId ? { correctionId } : {}) }
			}
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** Charge one evidence-corrected matching/probe retry for an operation. */
export async function correctEverydayMatching(
	body: EverydayCorrectionRequest
): Promise<EverydayCorrectionResult> {
	let result;
	try {
		result = await client.POST('/api/v1/activity/corrections/matching', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** Charge one observation-only transfer/cleanup reconciliation for an operation. */
export async function correctEverydayTransfer(
	body: EverydayCorrectionRequest
): Promise<EverydayCorrectionResult> {
	let result;
	try {
		result = await client.POST('/api/v1/activity/corrections/transfer', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type EverydayHealthObservation = components['schemas']['EverydayHealthObservation'];
export type EverydayHealthObservationPage = components['schemas']['EverydayHealthObservationPage'];
export type EverydayCause = components['schemas']['EverydayCause'];
export type EverydayCausePage = components['schemas']['EverydayCausePage'];
export type EverydayCauseWorkPage = components['schemas']['EverydayCauseWorkPage'];

/** List attributable health observations for managers. */
export async function healthObservations(
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<EverydayHealthObservationPage> {
	let result;
	try {
		result = await client.GET('/api/v1/health/observations', {
			params: { query: { limit, ...(cursor ? { cursor } : {}) } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type OnboardingHealthPage = components['schemas']['HealthPage'];

/** Read current attributable health for setup step seven. The page
 * carries its delivery subject; callers must not paint it for
 * another subject. Effect-free: no check, probe or correction. */
export async function onboardingHealth(
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<OnboardingHealthPage> {
	let result;
	try {
		result = await client.GET('/api/v1/onboarding/health', {
			params: { query: { limit, ...(cursor ? { cursor } : {}) } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** List verified health causes for managers. */
export async function healthCauses(
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<EverydayCausePage> {
	let result;
	try {
		result = await client.GET('/api/v1/health/causes', {
			params: { query: { limit, ...(cursor ? { cursor } : {}) } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** List affected work for one verified health cause. */
export async function healthCauseWork(
	causeId: string,
	limit = 50,
	cursor?: string,
	signal?: AbortSignal
): Promise<EverydayCauseWorkPage> {
	let result;
	try {
		result = await client.GET('/api/v1/health/causes/{id}/work', {
			params: { path: { id: causeId }, query: { limit, ...(cursor ? { cursor } : {}) } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type EverydayHomePage = components['schemas']['EverydayHomePage'];
export type EverydayHomeSection = NonNullable<EverydayHomePage['sections']>[number];

/** Read the five public Home sections. Language and zone bind the read; the response is never enriched with administrative facts. */
export async function getEverydayHome(
	language: string,
	zone: string,
	signal?: AbortSignal
): Promise<EverydayHomePage> {
	let result;
	try {
		result = await client.GET('/api/v1/home', {
			params: { query: { language, zone } },
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type EverydaySearchPage = components['schemas']['EverydaySearchPage'];
export type EverydaySearchResult = components['schemas']['EverydaySearchResult'];
export type EverydaySearchKindState = components['schemas']['EverydaySearchKindState'];

/** Search titles, people, settings and actions in one bounded combined page. */
export async function getEverydaySearch(
	query: { q: string; language?: string; limit?: number; cursor?: string },
	signal?: AbortSignal
): Promise<EverydaySearchPage> {
	let result;
	try {
		result = await client.GET('/api/v1/search', {
			params: {
				query: {
					q: query.q,
					...(query.language ? { language: query.language } : {}),
					...(query.limit ? { limit: query.limit } : {}),
					...(query.cursor ? { cursor: query.cursor } : {})
				}
			},
			signal
		});
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type UserPreference = components['schemas']['UserPreferenceDTO'];
export type ShortcutPreference = components['schemas']['ShortcutPreferenceDTO'];
export type ShortcutBinding = components['schemas']['ShortcutBindingDTO'];

/** Read the current subject's everyday preferences; absent until first saved. */
export async function getEverydayPreferences(signal?: AbortSignal): Promise<UserPreference> {
	let result;
	try {
		result = await client.GET('/api/v1/preferences/everyday', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type EverydayPreferencePatch = {
	requestId: string;
	expectedRevision: string | null;
	displayLanguage?: string;
	calendarZone?: string;
	shortcuts?: { singleKeyEnabled: boolean; bindings: ShortcutBinding[] };
	firstWeekday?: number;
	weekHeaderKey?: string;
};

/** Patch the current subject's everyday preferences under its parent revision. */
export async function patchEverydayPreferences(
	body: EverydayPreferencePatch
): Promise<UserPreference> {
	let result;
	try {
		result = await client.PATCH('/api/v1/preferences/everyday', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type PreferenceSnapshot = components['schemas']['PreferenceSnapshot'];
export type PreferencePatchBody = components['schemas']['PreferencePatchBody'];
export type LocaleManifest = components['schemas']['LocaleManifest'];

/** Read the current user's five-field preferences; revision "0" until first saved. */
export async function getCurrentPreferences(signal?: AbortSignal): Promise<PreferenceSnapshot> {
	let result;
	try {
		result = await client.GET('/api/v1/preferences/current', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** Patch the current user's five-field preferences under its exact revision. */
export async function patchCurrentPreferences(
	body: PreferencePatchBody
): Promise<PreferenceSnapshot> {
	let result;
	try {
		result = await client.PATCH('/api/v1/preferences/current', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

/** Read the compiled locale manifest with its truthful fallback. */
export async function listPreferenceLocales(signal?: AbortSignal): Promise<LocaleManifest> {
	let result;
	try {
		result = await client.GET('/api/v1/preferences/locales', { signal });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export type FeedMeta = components['schemas']['FeedMetaDTO'];
export type FeedPreview = components['schemas']['FeedPreview'];
export type FeedScopeInput = components['schemas']['FeedScope'];
export type FeedOptionsInput = components['schemas']['FeedOptions'];

export async function previewCalendarFeed(body: {
	query: FeedScopeInput;
	options: FeedOptionsInput;
	from: string;
	to: string;
	limit?: number;
	cursor?: string;
}): Promise<FeedPreview> {
	let result;
	try {
		result = await client.POST('/api/v1/calendar/feed-previews', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function createCalendarFeed(body: {
	requestId: string;
	label: string;
	token: string;
	query: FeedScopeInput;
	options: FeedOptionsInput;
	expectedScopeRevision: string;
}): Promise<FeedMeta> {
	let result;
	try {
		result = await client.POST('/api/v1/calendar/feeds', { body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function listCalendarFeeds(): Promise<FeedMeta[]> {
	let result;
	try {
		result = await client.GET('/api/v1/calendar/feeds', { params: { query: { limit: 500 } } });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data.items ?? [];
	throw failure(result.response, result.error);
}

export async function patchCalendarFeed(
	id: string,
	body: {
		requestId: string;
		expectedRevision: string;
		expectedScopeRevision: string;
		label?: string;
		query?: FeedScopeInput;
		options?: FeedOptionsInput;
	}
): Promise<FeedMeta> {
	let result;
	try {
		result = await client.PATCH('/api/v1/calendar/feeds/{id}', { params: { path: { id } }, body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.data) return result.data;
	throw failure(result.response, result.error);
}

export async function revokeCalendarFeed(
	id: string,
	body: { requestId: string; expectedRevision: string }
): Promise<void> {
	let result;
	try {
		result = await client.DELETE('/api/v1/calendar/feeds/{id}', { params: { path: { id } }, body });
	} catch {
		throw new ApiError(0, 'offline');
	}
	if (result.response?.status === 204) return;
	if (result.data === undefined && result.response?.ok) return;
	throw failure(result.response, result.error);
}
