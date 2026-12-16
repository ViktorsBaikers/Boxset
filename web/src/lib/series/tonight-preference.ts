// The single writer for the Tonight visibility preference. The record holds
// only the nonsecret visibility choice, a monotone revision, and the writer
// id: the revision is what lets a later cross-tab choice beat a stale Undo.

export type TonightVisibility = 'visible' | 'hidden';

export type TonightPreferenceRecord = {
	visibility: TonightVisibility;
	revision: number;
	writer: string;
};

export type StorageLike = {
	getItem(key: string): string | null;
	setItem(key: string, value: string): void;
};

export type TonightPreferenceState = TonightPreferenceRecord & {
	// Whether the record is actually in storage. A refused write reports
	// false so callers show the save-failed state instead of claiming saved.
	persisted: boolean;
};

export type TonightWriteResult = {
	// False when a later record superseded the caller's expected revision;
	// the stored choice stands and nothing was overwritten.
	applied: boolean;
	persisted: boolean;
	record: TonightPreferenceRecord;
};

const KEY_PREFIX = 'boxset.tonight-visibility';

export function tonightVisibilityKey(base: string): string {
	const scoped = base.replace(/\/$/, '');
	return scoped ? `${KEY_PREFIX}:${scoped}` : KEY_PREFIX;
}

const writerId =
	typeof crypto !== 'undefined' && 'randomUUID' in crypto
		? crypto.randomUUID()
		: `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;

export function parseTonightPreference(raw: string | null): TonightPreferenceRecord | null {
	if (!raw) return null;
	try {
		const value: unknown = JSON.parse(raw);
		if (typeof value !== 'object' || value === null) return null;
		const record = value as Partial<TonightPreferenceRecord>;
		if (record.visibility !== 'visible' && record.visibility !== 'hidden') return null;
		if (typeof record.revision !== 'number' || !Number.isFinite(record.revision)) return null;
		if (typeof record.writer !== 'string' || record.writer === '') return null;
		return { visibility: record.visibility, revision: record.revision, writer: record.writer };
	} catch {
		return null;
	}
}

const DEFAULT_RECORD: TonightPreferenceRecord = { visibility: 'visible', revision: 0, writer: '' };

export function readTonightPreference(
	storage: StorageLike | null,
	key: string
): TonightPreferenceState {
	if (!storage) return { ...DEFAULT_RECORD, persisted: false };
	try {
		const record = parseTonightPreference(storage.getItem(key));
		return record ? { ...record, persisted: true } : { ...DEFAULT_RECORD, persisted: true };
	} catch {
		return { ...DEFAULT_RECORD, persisted: false };
	}
}

export function isNewerTonightRecord(
	candidate: TonightPreferenceRecord,
	current: TonightPreferenceRecord
): boolean {
	if (candidate.revision !== current.revision) return candidate.revision > current.revision;
	return candidate.writer > current.writer;
}

export function writeTonightPreference(options: {
	storage: StorageLike | null;
	key: string;
	visibility: TonightVisibility;
	// When set, the write applies only if storage still holds this revision:
	// an Undo captured before a later cross-tab choice cannot overwrite it.
	expectedRevision?: number;
	now?: number;
	writer?: string;
}): TonightWriteResult {
	const current = readTonightPreference(options.storage, options.key);
	if (
		options.expectedRevision !== undefined &&
		options.storage !== null &&
		current.persisted &&
		// No stored record (writer '') holds no later choice to protect: an
		// unpersisted Hide in a denied-storage tab still undoes in memory.
		current.writer !== '' &&
		current.revision !== options.expectedRevision
	) {
		const { persisted, ...record } = current;
		return { applied: false, persisted, record };
	}
	const now = options.now ?? Date.now();
	const record: TonightPreferenceRecord = {
		visibility: options.visibility,
		revision: Math.max(now, current.revision + 1),
		writer: options.writer ?? writerId
	};
	if (!options.storage) return { applied: true, persisted: false, record };
	try {
		options.storage.setItem(options.key, JSON.stringify(record));
		return { applied: true, persisted: true, record };
	} catch {
		return { applied: true, persisted: false, record };
	}
}

// The storage-event newValue is the other tab's whole record; parse it the
// same way so a cross-tab choice needs no read from a denied storage.
export function tonightRecordFromStorageValue(raw: string | null): TonightPreferenceRecord | null {
	return parseTonightPreference(raw);
}
