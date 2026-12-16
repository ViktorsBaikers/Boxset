import { describe, expect, test } from 'vitest';
import {
	isNewerTonightRecord,
	parseTonightPreference,
	readTonightPreference,
	tonightRecordFromStorageValue,
	tonightVisibilityKey,
	writeTonightPreference,
	type StorageLike
} from './tonight-preference';

function fakeStorage(
	initial: Record<string, string> = {}
): StorageLike & { map: Map<string, string> } {
	const map = new Map(Object.entries(initial));
	return {
		map,
		getItem: (key) => map.get(key) ?? null,
		setItem: (key, value) => void map.set(key, value)
	};
}

const throwingStorage: StorageLike = {
	getItem: () => {
		throw new Error('denied');
	},
	setItem: () => {
		throw new Error('denied');
	}
};

test('key is scoped to the installation base', () => {
	expect(tonightVisibilityKey('')).toBe('boxset.tonight-visibility');
	expect(tonightVisibilityKey('/media')).toBe('boxset.tonight-visibility:/media');
	expect(tonightVisibilityKey('/media/')).toBe('boxset.tonight-visibility:/media');
});

test('default is visible; a written choice survives a fresh read (reload)', () => {
	const storage = fakeStorage();
	const key = tonightVisibilityKey('/media');
	expect(readTonightPreference(storage, key)).toMatchObject({ visibility: 'visible', revision: 0 });

	const written = writeTonightPreference({
		storage,
		key,
		visibility: 'hidden',
		now: 1000,
		writer: 'tab-a'
	});
	expect(written).toMatchObject({ applied: true, persisted: true });
	expect(written.record).toEqual({ visibility: 'hidden', revision: 1000, writer: 'tab-a' });

	expect(readTonightPreference(storage, key)).toMatchObject({
		visibility: 'hidden',
		revision: 1000,
		writer: 'tab-a',
		persisted: true
	});
	// The stored record holds only the nonsecret choice, revision, and writer.
	const stored = JSON.parse(storage.map.get(key) ?? '{}') as Record<string, unknown>;
	expect(Object.keys(stored).sort()).toEqual(['revision', 'visibility', 'writer']);
});

test('revisions stay monotone even when the clock does not advance', () => {
	const storage = fakeStorage();
	const key = tonightVisibilityKey('');
	writeTonightPreference({ storage, key, visibility: 'hidden', now: 500, writer: 'tab-a' });
	const second = writeTonightPreference({
		storage,
		key,
		visibility: 'visible',
		now: 500,
		writer: 'tab-a'
	});
	expect(second.record.revision).toBe(501);
});

test('denied storage: writes report not persisted and reads fall back to visible', () => {
	const key = tonightVisibilityKey('');
	const denied = writeTonightPreference({
		storage: throwingStorage,
		key,
		visibility: 'hidden',
		now: 10,
		writer: 'tab-a'
	});
	expect(denied.applied).toBe(true);
	expect(denied.persisted).toBe(false);
	expect(readTonightPreference(throwingStorage, key)).toMatchObject({
		visibility: 'visible',
		persisted: false
	});
	expect(readTonightPreference(null, key)).toMatchObject({
		visibility: 'visible',
		persisted: false
	});
});

test('invalid stored values fall back to the visible default', () => {
	const key = tonightVisibilityKey('');
	for (const raw of [
		'neon',
		'{"visibility":"neon","revision":1,"writer":"x"}',
		'{"visibility":"hidden"}'
	]) {
		const storage = fakeStorage({ [key]: raw });
		expect(readTonightPreference(storage, key).visibility).toBe('visible');
	}
	expect(parseTonightPreference(null)).toBeNull();
});

describe('cross-tab ordering', () => {
	test('a later record wins; equal revisions break by writer id', () => {
		const current = { visibility: 'hidden' as const, revision: 10, writer: 'tab-a' };
		expect(
			isNewerTonightRecord({ visibility: 'visible', revision: 11, writer: 'tab-a' }, current)
		).toBe(true);
		expect(
			isNewerTonightRecord({ visibility: 'visible', revision: 9, writer: 'tab-z' }, current)
		).toBe(false);
		expect(
			isNewerTonightRecord({ visibility: 'visible', revision: 10, writer: 'tab-b' }, current)
		).toBe(true);
		expect(
			isNewerTonightRecord({ visibility: 'visible', revision: 10, writer: 'tab-0' }, current)
		).toBe(false);
	});

	test('Undo against a stale expected revision cannot overwrite a later choice', () => {
		const storage = fakeStorage();
		const key = tonightVisibilityKey('');
		// This tab hides at revision 1000.
		const hide = writeTonightPreference({
			storage,
			key,
			visibility: 'hidden',
			now: 1000,
			writer: 'tab-a'
		});
		// Another tab later chooses visible.
		writeTonightPreference({ storage, key, visibility: 'visible', now: 2000, writer: 'tab-b' });

		const undo = writeTonightPreference({
			storage,
			key,
			visibility: 'visible',
			expectedRevision: hide.record.revision,
			now: 3000,
			writer: 'tab-a'
		});
		expect(undo.applied).toBe(false);
		expect(undo.record).toMatchObject({ visibility: 'visible', revision: 2000, writer: 'tab-b' });
		expect(readTonightPreference(storage, key)).toMatchObject({
			visibility: 'visible',
			revision: 2000
		});
	});

	test('Undo with the matching revision applies', () => {
		const storage = fakeStorage();
		const key = tonightVisibilityKey('');
		const hide = writeTonightPreference({
			storage,
			key,
			visibility: 'hidden',
			now: 1000,
			writer: 'tab-a'
		});
		const undo = writeTonightPreference({
			storage,
			key,
			visibility: 'visible',
			expectedRevision: hide.record.revision,
			now: 2000,
			writer: 'tab-a'
		});
		expect(undo.applied).toBe(true);
		expect(undo.record.visibility).toBe('visible');
	});

	test('Undo after an unpersisted Hide applies when storage holds no later record', () => {
		const denied = writeTonightPreference({
			storage: throwingStorage,
			key: tonightVisibilityKey(''),
			visibility: 'hidden',
			now: 1000,
			writer: 'tab-a'
		});
		expect(denied.persisted).toBe(false);
		const storage = fakeStorage();
		const undo = writeTonightPreference({
			storage,
			key: tonightVisibilityKey(''),
			visibility: 'visible',
			expectedRevision: denied.record.revision,
			now: 2000,
			writer: 'tab-a'
		});
		expect(undo.applied).toBe(true);
		expect(undo.persisted).toBe(true);
	});

	test('storage-event values parse through the same validation', () => {
		expect(
			tonightRecordFromStorageValue('{"visibility":"hidden","revision":7,"writer":"tab-b"}')
		).toEqual({ visibility: 'hidden', revision: 7, writer: 'tab-b' });
		expect(tonightRecordFromStorageValue('garbage')).toBeNull();
		expect(tonightRecordFromStorageValue(null)).toBeNull();
	});
});
