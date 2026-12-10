import axe from 'axe-core';
import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import {
	wantedNextCursor,
	type MappingPreview,
	type ScopePreview,
	type SeriesAuthority
} from '../api';
import SeriesAuthorityView from './SeriesAuthority.svelte';
import SeriesMapping from './SeriesMapping.svelte';
import SeriesScope from './SeriesScope.svelte';
import TvdbAccess from './TvdbAccess.svelte';

afterEach(async () => {
	await cleanup();
});

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

async function expectNoAxeViolation() {
	const results = await axe.run(document.body, {
		runOnly: { type: 'tag', values: WCAG_TAGS }
	});
	expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
}

const authority: SeriesAuthority = {
	titleId: 7,
	health: { state: 'current' },
	slots: [
		{
			slotId: 10,
			label: 'HD',
			profile: 'hd',
			primary: true,
			scope: {
				id: 3,
				revision: 1,
				titleId: 7,
				slotId: 10,
				preset: 'all',
				desiredSetRevision: 1,
				futureRule: { kind: 'none' },
				follow: 'off'
			}
		},
		{ slotId: 11, label: '4K', profile: 'uhd', primary: false }
	]
};

test('SeriesAuthority renders slots, scopes and source health, and passes axe', async () => {
	await render(SeriesAuthorityView, { props: { authority } });
	await expect.element(page.getByText(/current/)).toBeInTheDocument();
	await expect.element(page.getByText(/all/)).toBeInTheDocument();
	await expectNoAxeViolation();
});

test('SeriesScope previews the chosen preset and applies only after a preview', async () => {
	const onPreview = vi.fn();
	const onApply = vi.fn();
	const onFollow = vi.fn();
	const { rerender } = await render(SeriesScope, {
		props: {
			preview: null,
			busy: false,
			error: null,
			canManage: true,
			canFollow: false,
			onPreview,
			onApply,
			onFollow
		}
	});
	// No apply control exists before a server preview freezes the selection.
	expect(page.getByRole('button', { name: 'Apply scope' }).elements()).toHaveLength(0);
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	expect(onPreview).toHaveBeenCalledWith('all');

	const preview: ScopePreview = {
		id: 9,
		revision: 1,
		titleId: 7,
		slotId: 10,
		target: { kind: 'series', mappingRevision: 1 },
		preset: 'all',
		futureRule: { kind: 'none' },
		evaluatedAt: 1800000000,
		evaluationZone: 'UTC',
		baseMappingRevision: 1,
		baseCoverageRevision: 1,
		selectedCount: 2,
		selectedDigest: 'b'.repeat(64),
		expiresAt: 1800000900,
		items: [201, 202]
	};
	await rerender({
		preview,
		busy: false,
		error: null,
		canManage: true,
		canFollow: false,
		onPreview,
		onApply,
		onFollow
	});
	await userEvent.click(page.getByRole('button', { name: 'Apply scope' }));
	expect(onApply).toHaveBeenCalledTimes(1);
	await expectNoAxeViolation();
});

test('SeriesMapping reviews entries against the preview identity', async () => {
	const onReview = vi.fn();
	const onApply = vi.fn();
	const preview: MappingPreview = {
		id: 9001,
		revision: 2,
		titleId: 7,
		baseAuthorityRevision: 1,
		baseMappingRevision: 1,
		sourceDigest: 'c'.repeat(64),
		active: false,
		expiresAt: 1800000900,
		matched: 1,
		new: 1,
		ambiguous: 0,
		removed: 0,
		items: [
			{
				id: 501,
				ordinal: 0,
				disposition: 'new',
				provider: 'tmdb',
				providerId: '201',
				season: 1,
				number: 1,
				equivalence: 'unknown',
				decision: 'pending'
			}
		]
	};
	await render(SeriesMapping, {
		props: { preview, busy: false, error: null, canManage: true, onReview, onApply }
	});
	const select = page.getByLabelText(/Season 1 episode 1/);
	await userEvent.selectOptions(select, 'accept');
	await userEvent.click(page.getByRole('button', { name: 'Save review' }));
	expect(onReview).toHaveBeenCalledWith([{ entryId: 501, decision: 'accept' }]);
	await expectNoAxeViolation();
});

test('SeriesScope follow stands alone after apply and an expired preview cannot apply', async () => {
	const onPreview = vi.fn();
	const onApply = vi.fn();
	const onFollow = vi.fn();
	const { rerender } = await render(SeriesScope, {
		props: {
			preview: null,
			busy: false,
			error: null,
			canManage: true,
			canFollow: true,
			onPreview,
			onApply,
			onFollow
		}
	});
	// Follow is reachable with no preview standing, guarded by the applied
	// scope operation the page owns.
	await userEvent.click(page.getByRole('button', { name: 'Follow selection' }));
	expect(onFollow).toHaveBeenCalledTimes(1);

	const expired: ScopePreview = {
		id: 10,
		revision: 1,
		titleId: 7,
		slotId: 10,
		target: { kind: 'series', mappingRevision: 1 },
		preset: 'all',
		futureRule: { kind: 'none' },
		evaluatedAt: 1000,
		evaluationZone: 'UTC',
		baseMappingRevision: 1,
		baseCoverageRevision: 1,
		selectedCount: 2,
		selectedDigest: 'b'.repeat(64),
		expiresAt: 2000,
		items: [201, 202]
	};
	await rerender({
		preview: expired,
		busy: false,
		error: null,
		canManage: true,
		canFollow: false,
		onPreview,
		onApply,
		onFollow
	});
	await expect.element(page.getByText(/expired/)).toBeVisible();
	const apply = page.getByRole('button', { name: 'Apply scope' });
	expect(apply.element()).toBeDisabled();
});

test('SeriesMapping choices reset when the preview revision moves', async () => {
	const onReview = vi.fn();
	const onApply = vi.fn();
	const base: MappingPreview = {
		id: 9001,
		revision: 2,
		titleId: 7,
		baseAuthorityRevision: 1,
		baseMappingRevision: 1,
		sourceDigest: 'c'.repeat(64),
		active: false,
		expiresAt: 1800000900,
		matched: 1,
		new: 0,
		ambiguous: 0,
		removed: 0,
		items: [
			{
				id: 501,
				ordinal: 0,
				disposition: 'matched',
				provider: 'tmdb',
				providerId: '201',
				season: 1,
				number: 1,
				equivalence: 'descriptive_only',
				decision: 'pending'
			}
		]
	};
	const { rerender } = await render(SeriesMapping, {
		props: { preview: base, busy: false, error: null, canManage: true, onReview, onApply }
	});
	const select = page.getByLabelText(/Season 1 episode 1/);
	await userEvent.selectOptions(select, 'accept');
	await rerender({
		preview: { ...base, revision: 3 },
		busy: false,
		error: null,
		canManage: true,
		onReview,
		onApply
	});
	await userEvent.click(page.getByRole('button', { name: 'Save review' }));
	expect(onReview).toHaveBeenCalledWith([]);
});

test('TvdbAccess requires a PIN for subscriber mode and saves through its callback', async () => {
	const onSave = vi.fn();
	const onClear = vi.fn();
	await render(TvdbAccess, {
		props: {
			access: {
				revision: 1,
				mode: 'project',
				projectKeyConfigured: true,
				pinConfigured: false,
				channel: 'development',
				accessState: 'ready'
			},
			busy: false,
			error: null,
			canManage: true,
			onSave,
			onClear
		}
	});
	await userEvent.selectOptions(page.getByRole('combobox', { name: 'Mode' }), 'subscriber');
	await userEvent.click(page.getByRole('button', { name: 'Save PIN' }));
	expect(onSave).not.toHaveBeenCalled();
	await expect.element(page.getByText('This field is required.')).toBeVisible();
	await userEvent.type(page.getByLabelText('Subscriber PIN'), 'pin-value');
	await userEvent.click(page.getByRole('button', { name: 'Save PIN' }));
	expect(onSave).toHaveBeenCalledWith('subscriber', 'pin-value');
	await expectNoAxeViolation();
});

test('wantedNextCursor never resurrects the first-page cursor after exhaustion', () => {
	expect(wantedNextCursor('first-token', null)).toBe('first-token');
	expect(wantedNextCursor('first-token', { cursor: 'second-token' })).toBe('second-token');
	expect(wantedNextCursor('first-token', { cursor: '' })).toBeUndefined();
	expect(wantedNextCursor(undefined, null)).toBeUndefined();
	expect(wantedNextCursor(undefined, { cursor: '' })).toBeUndefined();
});
