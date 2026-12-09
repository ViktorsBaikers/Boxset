import { expect, test } from 'vitest';
import { nextAfter, pageKey } from './query';

test('nextAfter follows the last id and keeps the cursor on an empty page', () => {
	expect(nextAfter({ items: [{ id: 4 }, { id: 9 }], total: 2, more: false }, 0)).toBe(9);
	expect(nextAfter({ items: [], total: 0, more: false }, 9)).toBe(9);
});

test('pageKey binds every filter in a stable order', () => {
	expect(pageKey('activity/queue', { state: 'imported', after: 0 })).toEqual([
		'activity/queue',
		'state:imported',
		'after:0'
	]);
});
