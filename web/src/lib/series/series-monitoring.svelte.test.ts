import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import type { ScopePreview, SeriesOperation } from '../api';
import SeriesMonitoring from './SeriesMonitoring.svelte';
import SeriesDetailView from './SeriesDetail.svelte';
import type { SeriesDetail, SeriesEpisodePage } from '../api';

type Call = { url: string; method: string; body: Record<string, unknown> };

const calls: Call[] = [];
let handler: (call: Call) => Promise<Response>;

function json(status: number, body: unknown): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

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
	expiresAt: 4102444800,
	items: [201, 202]
};

const operation: SeriesOperation = {
	id: 5,
	scopeOperationId: 5,
	titleId: 7,
	revision: 2,
	action: 'scope',
	state: 'complete',
	applied: 2,
	total: 2,
	reason: '',
	createdAt: '1800000000'
};

function installFetch(respond: (call: Call) => Promise<Response>) {
	handler = respond;
	vi.stubGlobal(
		'fetch',
		vi.fn(async (input: RequestInfo | URL) => {
			const request = input as Request;
			const call: Call = {
				url: request.url,
				method: request.method,
				body: request.method === 'GET' ? {} : await request.clone().json()
			};
			calls.push(call);
			return handler(call);
		})
	);
}

function okFetch(): void {
	installFetch(async (call) =>
		call.url.includes('/scope/preview') ? json(200, preview) : json(200, operation)
	);
}

afterEach(async () => {
	await cleanup();
	vi.unstubAllGlobals();
	calls.length = 0;
});

const props = {
	titleId: 7,
	slotId: 10,
	slotLabel: 'HD',
	expectedRevision: 1,
	mappingRevision: 1,
	canManage: true
};

test('ready editor offers all eight choices and an explicit future rule for the selected slot only', async () => {
	okFetch();
	await render(SeriesMonitoring, { props });
	await expect.element(page.getByText('Monitoring scope')).toBeVisible();
	await expect.element(page.getByText(/HD/)).toBeVisible();
	const preset = page.getByLabelText(/Preset/);
	const options = preset.element() as HTMLSelectElement;
	expect(Array.from(options.options).map((o) => o.value)).toEqual([
		'all',
		'future',
		'missing',
		'existing',
		'first_season',
		'latest_season',
		'pilot',
		'none'
	]);
	const future = page.getByLabelText(/Future episodes rule/);
	expect(Array.from((future.element() as HTMLSelectElement).options).map((o) => o.value)).toEqual([
		'none',
		'regular',
		'selected_seasons'
	]);
	// Nothing can be applied before the server freezes a preview.
	expect(page.getByRole('button', { name: 'Apply scope' }).elements()).toHaveLength(0);
});

test('preview sends only the selected slot, apply follows the preview, success waits for the server', async () => {
	okFetch();
	const onApplied = vi.fn();
	await render(SeriesMonitoring, { props: { ...props, onApplied } });
	await userEvent.selectOptions(page.getByLabelText(/Preset/), 'missing');
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/2 episodes selected/)).toBeVisible();
	expect(calls).toHaveLength(1);
	expect(calls[0].url).toContain('/api/v1/series/7/scope/preview');
	expect(calls[0].body).toMatchObject({
		slotId: 10,
		preset: 'missing',
		futureRule: { kind: 'none' },
		target: { kind: 'series', mappingRevision: 1 },
		expectedRevision: 1
	});
	await userEvent.click(page.getByRole('button', { name: 'Apply scope' }));
	await expect.element(page.getByText(/2 of 2 episodes updated/)).toBeVisible();
	expect(calls).toHaveLength(2);
	expect(calls[1].url).toContain('/api/v1/series/7/scope/apply');
	expect(calls[1].body).toMatchObject({ previewId: 9, expectedRevision: 1 });
	expect(onApplied).toHaveBeenCalledTimes(1);
});

test('pending preview disables controls and shows no completion', async () => {
	const held = Promise.withResolvers<Response>();
	installFetch(() => held.promise);
	const release = held.resolve;
	await render(SeriesMonitoring, { props });
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/Previewing selection/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Preview selection' }).element()).toBeDisabled();
	expect(page.getByRole('button', { name: 'Apply scope' }).elements()).toHaveLength(0);
	release(json(200, preview));
	await expect.element(page.getByText(/2 episodes selected/)).toBeVisible();
});

test('conflict on preview and on apply clears the preview and asks for a fresh preview', async () => {
	installFetch(async () => json(409, { code: 'stale' }));
	await render(SeriesMonitoring, { props });
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/Selection changed. Preview it again/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Apply scope' }).elements()).toHaveLength(0);
	await cleanup();

	installFetch(async (call) =>
		call.url.includes('/scope/preview') ? json(200, preview) : json(409, { code: 'stale' })
	);
	await render(SeriesMonitoring, { props });
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/2 episodes selected/)).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Apply scope' }));
	await expect.element(page.getByText(/Selection changed. Preview it again/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Apply scope' }).elements()).toHaveLength(0);
});

test('denied rights disable the editor, a 403 lands in the denied state, other failures are errors', async () => {
	okFetch();
	await render(SeriesMonitoring, { props: { ...props, canManage: false } });
	await expect.element(page.getByText(/cannot change monitoring/)).toBeVisible();
	expect(page.getByRole('button', { name: 'Preview selection' }).element()).toBeDisabled();
	expect(calls).toHaveLength(0);
	await cleanup();

	installFetch(async () => json(403, { code: 'forbidden' }));
	await render(SeriesMonitoring, { props });
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/cannot change monitoring/)).toBeVisible();
	await cleanup();

	installFetch(async () => json(500, { code: 'boom' }));
	await render(SeriesMonitoring, { props });
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/Monitoring could not be updated/)).toBeVisible();
});

test('future selected seasons are validated and preset none clears future interest', async () => {
	okFetch();
	await render(SeriesMonitoring, { props });
	await userEvent.selectOptions(page.getByLabelText(/Future episodes rule/), 'selected_seasons');
	await userEvent.type(page.getByLabelText(/Future seasons/), '2, 2');
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/distinct positive season numbers/)).toBeVisible();
	expect(calls).toHaveLength(0);

	const seasons = page.getByLabelText(/Future seasons/);
	await userEvent.clear(seasons);
	await userEvent.type(seasons, '2, 3');
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/2 episodes selected/)).toBeVisible();
	expect(calls).toHaveLength(1);
	expect(calls[0].body).toMatchObject({
		futureRule: { kind: 'selected_seasons', seasons: [2, 3] }
	});
	await cleanup();
	calls.length = 0;

	okFetch();
	await render(SeriesMonitoring, { props });
	await userEvent.selectOptions(page.getByLabelText(/Future episodes rule/), 'regular');
	await userEvent.selectOptions(page.getByLabelText(/Preset/), 'none');
	const futureSelect = page.getByLabelText(/Future episodes rule/);
	expect((futureSelect.element() as HTMLSelectElement).disabled).toBe(true);
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/2 episodes selected/)).toBeVisible();
	expect(calls[0].body).toMatchObject({ preset: 'none', futureRule: { kind: 'none' } });
});

test('SeriesDetail mounts the monitoring editor for its selected slot', async () => {
	okFetch();
	const detail: SeriesDetail = {
		titleId: 7,
		name: 'Wanted Show',
		metadataId: 'tmdb:101',
		slotId: 10,
		slotLabel: 'HD',
		slotProfile: 'hd',
		primary: true,
		provider: 'tmdb',
		providerId: '101',
		sourceState: 'current',
		headerDenied: false,
		partial: false,
		authorityRevision: 3,
		mappingRevision: 1,
		seasons: [],
		cast: [],
		castKnown: false,
		stats: {
			totalEpisodes: 2,
			monitoredEpisodes: 2,
			downloadedEpisodes: 0,
			missingMonitoredReleased: 1,
			unairedEpisodes: 0,
			unknownAirEpisodes: 1,
			conflictingAirEpisodes: 0,
			queuedEpisodes: 0,
			fileCount: 0,
			seasonCount: 1,
			progressKnown: true,
			progressNumerator: 0,
			progressDenominator: 1,
			mappingRevision: 1,
			scopeRevision: 1,
			coverageRevision: 1,
			collectionRevision: 3
		}
	};
	const episodes: SeriesEpisodePage = { items: [], total: 0, slotId: 10, headerDenied: false };
	await render(SeriesDetailView, { props: { status: 'ready', detail, episodes } });
	await expect.element(page.getByText('Monitoring scope')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Preview selection' }));
	await expect.element(page.getByText(/2 episodes selected/)).toBeVisible();
	expect(calls[0].body).toMatchObject({ slotId: 10, expectedRevision: 1 });
});
