// Type-level contract between the generated API types and api.ts, checked by svelte-check in
// `bun --cwd=web run check:api`. A drift that breaks one of these lines fails that check.
import type { components } from './api.gen';
import type {
	setup,
	Session,
	User,
	ClientView,
	ReleaseSearchResult,
	GrabResult,
	ClientSchema,
	movieManagement,
	renamePreview,
	namingSettings,
	wantedMovies,
	searchMovieReleases,
	getMovieSearch,
	addSeries,
	seriesAuthority,
	seriesWanted,
	searchSeriesReleases,
	getSeriesSearch,
	grabSeriesRelease,
	seriesFulfillment,
	previewSeriesScope,
	applySeriesScope,
	seriesMappingResult,
	reviewSeriesMapping,
	applySeriesMapping,
	tvdbAccess,
	DestinationBinding,
	versionDestination,
	connections,
	createConnection,
	testConnection,
	Connection,
	ConnectionTest,
	libraryConfigurations,
	createLibrary,
	membershipComparison,
	removeMembership,
	updateStatus,
	checkUpdate,
	LogEntry,
	LogPage,
	assignVersions,
	catalogue,
	UpdateStatus,
	UpdateCheck,
	identifySymptom,
	listSymptoms,
	reportSymptom,
	BackupScheduleSettings,
	BackupScheduleSave,
	RestorePreview,
	ScopedRecovery,
	RecoveryGroup,
	TaskKind,
	TaskList,
	TaskRun,
	TaskJob
} from './api';

type Equals<A, B> =
	(<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;
type Schemas = components['schemas'];
type MovieDetail = Schemas['MovieDetail'];
type MovieDecision = Schemas['MovieDecision'];

// @ts-expect-error A user never carries a password.
export type UserPassword = User['password'];
// @ts-expect-error A problem never echoes an input value.
export type ProblemValue = Schemas['Problem']['value'];

export const contract: [
	Equals<Schemas['Problem']['code'], string>,
	Equals<User['createdAt'], string>,
	Equals<User['role'], 'admin' | 'member' | 'viewer'>,
	Equals<Awaited<ReturnType<typeof setup>>, Schemas['User']>,
	Equals<Parameters<typeof setup>[1], Schemas['Credentials']>,
	// The direct-peer grant answers without a user, and the warning and logout
	// facts are always serialized, so the SPA reads them off generated types.
	Equals<Session['user'], Schemas['User'] | undefined>,
	Equals<Session['credential'], 'cookie' | 'key' | 'local_bypass'>,
	Equals<Session['localBypassEnabled'], boolean>,
	Equals<Session['canLogout'], boolean>,
	// The detail's decision why block is generated from the same production document.
	Equals<MovieDetail['decision'], MovieDecision | undefined>,
	Equals<
		MovieDecision['traces'][number]['specType'],
		'allowed' | 'cutoff' | 'size' | 'already_have' | 'blocklist' | 'minimum_availability' | 'file'
	>,
	// Connections report credential presence only, never its value, and a
	// test delivery settles in the closed attempt statuses.
	Equals<Connection['credentialSet'], boolean>,
	Equals<Connection['pinConfigured'], boolean>,
	Equals<Connection['kind'], 'webhook'>,
	Equals<
		ConnectionTest['status'],
		'delivered' | 'refused' | 'failed' | 'pin_changed' | 'outcome_unknown'
	>,
	Equals<Awaited<ReturnType<typeof connections>>, Connection[]>,
	Equals<Awaited<ReturnType<typeof testConnection>>, ConnectionTest>,
	Equals<Parameters<typeof createConnection>[0]['private'], boolean>,
	// The client settings response reports a pin's presence and credential
	// field names only, never their values.
	Equals<ClientView['pinConfigured'], boolean>,
	Equals<ClientView['credentials'], string[]>,
	Equals<ClientSchema['fields'][number]['masked'], boolean>,
	Equals<ReleaseSearchResult['state'], 'complete' | 'unavailable'>,
	Equals<GrabResult['reconciling'], boolean | undefined>,
	// Management, rename and naming read the same generated document.
	Equals<Awaited<ReturnType<typeof movieManagement>>, Schemas['MovieManagement']>,
	Equals<Awaited<ReturnType<typeof renamePreview>>, Schemas['RenamePreview']>,
	Equals<Awaited<ReturnType<typeof namingSettings>>, Schemas['NamingView']>,
	// The Wanted page is the same generated MoviePage, and its kind is the
	// closed lower enum rather than a free string.
	Equals<Awaited<ReturnType<typeof wantedMovies>>, Schemas['MoviePage']>,
	Equals<Parameters<typeof wantedMovies>[1], 'missing' | 'cutoff_unmet'>,
	Equals<Schemas['MoviePage']['collectionRevision'], number>,
	Equals<Awaited<ReturnType<typeof searchMovieReleases>>, Schemas['SearchCheckpoint']>,
	Equals<Awaited<ReturnType<typeof getMovieSearch>>, Schemas['SearchResultPage']>,
	Equals<Parameters<typeof searchMovieReleases>[1]['mode'], 'automatic'>,
	Equals<
		Schemas['SearchCheckpoint']['state'],
		| 'accepted'
		| 'running'
		| 'partial'
		| 'complete'
		| 'unavailable'
		| 'exhausted'
		| 'cancelled'
		| 'reconciling'
		| 'decision_failed'
	>,
	Equals<
		Schemas['SearchCheckpoint']['outcome'],
		| 'results'
		| 'no_result'
		| 'partial'
		| 'unavailable'
		| 'exhausted'
		| 'cancelled'
		| 'decision_failed'
		| undefined
	>,
	Equals<Schemas['MoviePage']['changed'], boolean>,
	Equals<Schemas['NamingExample']['basis'], 'synthetic' | 'current'>,
	// The import review and its accepted correction projection are generated from
	// the same production document the review component consumes.
	Equals<
		Schemas['ImportReviewItem']['kind'],
		'matched' | 'unmatched' | 'conflicting' | 'technical_unknown' | 'blocked' | 'removed'
	>,
	Equals<Schemas['ImportReviewPage']['correction'], Schemas['AcceptedCorrection'] | undefined>,
	Equals<
		Schemas['AcceptedCorrection']['members'][number]['outcome'],
		'succeeded' | 'failed' | 'remaining_fault' | 'reconciling'
	>
] = [
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true
];

// The native series surface is generated from the same production document:
// the mapping result resolves by operation, and the preview it returns
// carries its own independent identity.
export const seriesContract: [
	Equals<Awaited<ReturnType<typeof addSeries>>, Schemas['SeriesOperation']>,
	Equals<Awaited<ReturnType<typeof seriesAuthority>>, Schemas['SeriesAuthority']>,
	Equals<Awaited<ReturnType<typeof seriesWanted>>, Schemas['SeriesWantedPage']>,
	Equals<Awaited<ReturnType<typeof previewSeriesScope>>, Schemas['ScopePreview']>,
	Equals<Awaited<ReturnType<typeof applySeriesScope>>, Schemas['SeriesOperation']>,
	Equals<Awaited<ReturnType<typeof seriesMappingResult>>, Schemas['MappingPreview']>,
	Equals<Awaited<ReturnType<typeof reviewSeriesMapping>>, Schemas['MappingPreview']>,
	Equals<Awaited<ReturnType<typeof applySeriesMapping>>, Schemas['SeriesOperation']>,
	Equals<Awaited<ReturnType<typeof tvdbAccess>>, Schemas['MetadataAccess']>,
	Equals<Awaited<ReturnType<typeof searchSeriesReleases>>, Schemas['SeriesSearchCheckpoint']>,
	Equals<Awaited<ReturnType<typeof getSeriesSearch>>, Schemas['SeriesSearchPage']>,
	Equals<Awaited<ReturnType<typeof grabSeriesRelease>>, Schemas['GrabResult']>,
	Equals<Awaited<ReturnType<typeof seriesFulfillment>>, Schemas['Fulfillment']>,
	Equals<Schemas['MappingPreview']['id'], number>,
	Equals<Schemas['SeriesOperation']['action'], string>,
	Equals<Schemas['MetadataAccess']['channel'], 'development' | 'release' | 'unavailable'>,
	Equals<Schemas['SeriesReleaseSummary']['outcome'], 'accepted' | 'rejected' | 'review'>,
	Equals<Schemas['Fulfillment']['episodeId'], string>,
	Equals<Schemas['FulfillmentFile']['sizeBytes'], string>
] = [
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true
];

// The version destination read resolves through the same generated document.
export const versionsContract: [
	Equals<DestinationBinding, Schemas['DestinationBinding']>,
	Equals<DestinationBinding['state'], 'resolved' | 'unavailable' | 'changed' | 'review'>,
	Equals<Parameters<typeof versionDestination>[0], number>
] = [true, true, true];

// The M05 library-configuration surface resolves through api.ts helpers.
export const libraryVersionsContract: [
	Equals<Awaited<ReturnType<typeof libraryConfigurations>>, Schemas['LibraryConfigurationBody'][]>,
	Equals<Awaited<ReturnType<typeof createLibrary>>, Schemas['LibraryConfigurationBody']>,
	Equals<Awaited<ReturnType<typeof membershipComparison>>, Schemas['PolicyComparison'][]>,
	Equals<Awaited<ReturnType<typeof removeMembership>>, Schemas['MembershipResult']>,
	Equals<Schemas['LibraryConfigurationBody']['revision'], number>
] = [true, true, true, true, true];

// The update surface resolves through api.ts helpers; new 64-bit values are
// decimal strings, and the conflict revision never rides the legacy field.
export const updatesContract: [
	Equals<Awaited<ReturnType<typeof updateStatus>>, Schemas['UpdateStatus']>,
	Equals<Awaited<ReturnType<typeof checkUpdate>>, Schemas['UpdateStatus']>,
	Equals<UpdateStatus, Schemas['UpdateStatus']>,
	Equals<UpdateCheck, Schemas['UpdateCheck']>,
	Equals<Schemas['UpdateStatus']['revision'], string>,
	Equals<Schemas['UpdateStatus']['restoreEpoch'], string>,
	Equals<
		Schemas['UpdateStatus']['state'],
		'unchecked' | 'checking' | 'current' | 'available' | 'stale' | 'unavailable' | 'error'
	>,
	Equals<Schemas['UpdateStatus']['channel'], 'stable' | 'edge'>,
	Equals<Schemas['UpdateStatus']['source'], 'github_releases' | 'main_image'>,
	Equals<Schemas['Problem']['currentResourceRevision'], string | undefined>,
	Equals<Schemas['Problem']['currentRevision'], number | undefined>
] = [true, true, true, true, true, true, true, true, true, true, true];

// The log surface resolves through the same helpers: one safe entry is both
// the snapshot row and the live-tail frame payload.
export const logsContract: [
	Equals<LogPage, Schemas['LogPage']>,
	Equals<LogEntry, Schemas['LogEntry']>,
	Equals<Schemas['LogEntry']['level'], 'debug' | 'info' | 'warn' | 'error'>,
	Equals<Schemas['LogEntry']['seq'], number>
] = [true, true, true, true];

// The task surface resolves through the same helpers: one run answers with
// the admitted job row, and a kind's schedule/last job stay optional truth.
export const tasksContract: [
	Equals<TaskKind, Schemas['TaskKind']>,
	Equals<TaskList, Schemas['TaskList']>,
	Equals<TaskRun, Schemas['TaskRun']>,
	Equals<TaskJob, Schemas['Job']>,
	Equals<Schemas['TaskSchedule']['nextDueAt'], string>
] = [true, true, true, true, true];

// The onboarding adoption surface resolves through the same helpers: the
// catalogue preview and the verified assignment verdicts are generated
// types, and only an assigned verdict carries a receipt.
export const adoptionContract: [
	Equals<Awaited<ReturnType<typeof catalogue>>, Schemas['Catalogue']>,
	Equals<Awaited<ReturnType<typeof assignVersions>>, Schemas['AssignmentOutcome'][]>,
	Equals<Parameters<typeof assignVersions>[0], Schemas['AssignmentCandidate'][]>,
	Equals<
		Schemas['AssignmentOutcome']['state'],
		'assigned' | 'ambiguous' | 'unsupported' | 'blocked'
	>,
	Equals<Schemas['AssignmentOutcome']['receipt'], string | undefined>,
	Equals<Schemas['Catalogue']['generation'], Schemas['Generation'] | undefined>
] = [true, true, true, true, true, true];

// The onboarding problem surface resolves through the same helpers:
// report, admin identify and explicit resolve/reopen all read and
// write the generated Symptom types.
export const problemContract: [
	Equals<Awaited<ReturnType<typeof listSymptoms>>, Schemas['Symptom'][]>,
	Equals<Awaited<ReturnType<typeof reportSymptom>>, Schemas['Symptom']>,
	Equals<Awaited<ReturnType<typeof identifySymptom>>, Schemas['Symptom']>,
	Equals<Parameters<typeof reportSymptom>[0], Schemas['SymptomBody']>,
	Equals<Parameters<typeof identifySymptom>[1], Schemas['SymptomTransitionBody']>,
	Equals<Schemas['Symptom']['status'], 'unresolved' | 'resolved'>,
	Equals<Schemas['Symptom']['unknownVersion'], boolean>
] = [true, true, true, true, true, true, true];

// The backup schedule surface resolves through the same helpers: the saved
// rule union and its CAS revision come from the generated document.
export const backupScheduleContract: [
	Equals<BackupScheduleSettings, Schemas['BackupScheduleSettings']>,
	Equals<BackupScheduleSave, Schemas['BackupScheduleSave']>,
	Equals<Schemas['BackupScheduleSettings']['state'], 'unconfigured' | 'disabled' | 'enabled'>,
	Equals<Schemas['BackupScheduleSettings']['rule'], 'unconfigured' | 'interval' | 'daily'>,
	Equals<Schemas['BackupScheduleSave']['rule'], 'interval' | 'daily'>,
	Equals<Schemas['BackupScheduleSettings']['revision'], number>
] = [true, true, true, true, true, true];

// The restore preview surface resolves through the same helper: the closed
// preview state union comes from the generated document.
export const restorePreviewContract: [
	Equals<RestorePreview, Schemas['RestorePreview']>,
	Equals<
		RestorePreview['state'],
		'valid' | 'invalid' | 'missing' | 'key_required' | 'platform_unsupported' | 'recovery_required'
	>,
	Equals<RestorePreview['id'], string | undefined>
] = [true, true, true];

// The scoped recovery surface resolves through the same helper: the
// closed readiness unions come from the generated document, and groups
// stay optional so a member's safe view can omit them entirely.
export const scopedRecoveryContract: [
	Equals<ScopedRecovery, Schemas['ScopedRecovery']>,
	Equals<ScopedRecovery['state'], 'starting' | 'recovering' | 'ready' | 'draining'>,
	Equals<ScopedRecovery['groups'], RecoveryGroup[] | null | undefined>,
	Equals<
		RecoveryGroup['blockerKind'],
		| 'identity'
		| 'selection'
		| 'probe'
		| 'root'
		| 'permission'
		| 'space'
		| 'corrupt'
		| 'incomplete'
		| 'encrypted'
		| 'unsupported'
		| 'non_media'
	>,
	Equals<RecoveryGroup['state'], 'reserved' | 'running' | 'unknown' | 'failed' | 'review'>,
	Equals<RecoveryGroup['nextAction'], 'retry_affected' | 'reconciling' | 'review'>
] = [true, true, true, true, true, true];
