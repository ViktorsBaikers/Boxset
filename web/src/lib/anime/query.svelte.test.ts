import { expect, test } from 'vitest';
import type { LibraryQueryScope } from '../library/query';
import { animeDisplayKey, animeSourcesKey, animeViewKey } from './query';

const scope: LibraryQueryScope = {
	installId: 'abcdef123456',
	base: '',
	userId: 7,
	restoreEpoch: 2,
	credential: 'cookie',
	permissionKey: 'a'.repeat(64),
	cacheSchema: 1,
	buildCompatibility: 'boxset-web.1'
};

test('the view key binds title and slot independently', () => {
	const a = animeViewKey(scope, { path: { id: '9007199254740993' }, query: { slotId: '42' } });
	const otherTitle = animeViewKey(scope, {
		path: { id: '9007199254740994' },
		query: { slotId: '42' }
	});
	const otherSlot = animeViewKey(scope, {
		path: { id: '9007199254740993' },
		query: { slotId: '43' }
	});
	expect(otherTitle).not.toEqual(a);
	expect(otherSlot).not.toEqual(a);
	expect(JSON.stringify(otherTitle)).not.toContain('9007199254740993');
});

test('the sources key binds limit and cursor, with the documented default merged', () => {
	const implicit = animeSourcesKey(scope, { query: {} });
	const explicitDefault = animeSourcesKey(scope, { query: { limit: 50 } });
	const otherLimit = animeSourcesKey(scope, { query: { limit: 5 } });
	const withCursor = animeSourcesKey(scope, { query: { cursor: 'abc' } });
	expect(explicitDefault).toEqual(implicit);
	expect(otherLimit).not.toEqual(implicit);
	expect(withCursor).not.toEqual(implicit);
});

test('view and sources namespaces never collide and scope changes rebind', () => {
	const view = animeViewKey(scope, { path: { id: '1' }, query: { slotId: '2' } });
	const sources = animeSourcesKey(scope, { query: { limit: 2 } });
	expect(sources).not.toEqual(view);
	const resigned = animeViewKey(
		{ ...scope, permissionKey: 'b'.repeat(64) },
		{ path: { id: '1' }, query: { slotId: '2' } }
	);
	expect(resigned).not.toEqual(view);
});

test('the display key binds title, order and expected revision independently', () => {
	const base = animeDisplayKey(scope, {
		id: '9007199254740993',
		preferredOrder: 'absolute',
		expectedRevision: 1
	});
	expect(
		animeDisplayKey(scope, {
			id: '9007199254740994',
			preferredOrder: 'absolute',
			expectedRevision: 1
		})
	).not.toEqual(base);
	expect(
		animeDisplayKey(scope, {
			id: '9007199254740993',
			preferredOrder: 'seasonal',
			expectedRevision: 1
		})
	).not.toEqual(base);
	expect(
		animeDisplayKey(scope, {
			id: '9007199254740993',
			preferredOrder: 'absolute',
			expectedRevision: 2
		})
	).not.toEqual(base);
	expect(
		JSON.stringify(
			animeDisplayKey(scope, {
				id: '9007199254740994',
				preferredOrder: 'absolute',
				expectedRevision: 1
			})
		)
	).not.toContain('9007199254740993');
});
