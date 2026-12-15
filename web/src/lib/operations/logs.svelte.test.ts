import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Logs from './Logs.svelte';
import type * as ApiModule from '../api';
import { ApiError, type LogEntry, type LogPage } from '../api';

const api = vi.hoisted(() => ({ logList: vi.fn(), diagnosticsExport: vi.fn() }));
const events = vi.hoisted(() => ({
	handler: undefined as ((entry: LogEntry | null) => void) | undefined
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof ApiModule>();
	return { ...actual, logList: api.logList, diagnosticsExport: api.diagnosticsExport };
});

vi.mock('../events/client', () => ({
	subscribeLogs: (fn: (entry: LogEntry | null) => void) => {
		events.handler = fn;
		return () => {
			events.handler = undefined;
		};
	}
}));

function entry(overrides: Partial<LogEntry> = {}): LogEntry {
	return {
		seq: 1,
		time: '2026-12-15T10:00:00Z',
		level: 'info',
		message: 'first record',
		...overrides
	};
}

function logPage(overrides: Partial<LogPage> = {}): LogPage {
	return { boot: 'boot-1', watermark: 1, gap: false, entries: [entry()], ...overrides };
}

afterEach(async () => {
	api.logList.mockReset();
	api.diagnosticsExport.mockReset();
	events.handler = undefined;
	await cleanup();
});

test('shows the snapshot and appends live tail records until paused', async () => {
	api.logList.mockResolvedValue(logPage());
	render(Logs);
	await expect.element(page.getByText('first record')).toBeVisible();
	expect(api.logList).toHaveBeenCalledWith(undefined, undefined);

	events.handler?.(entry({ seq: 2, message: 'live record' }));
	await expect.element(page.getByText('live record')).toBeVisible();

	await page.getByRole('button', { name: 'Pause tail' }).click();
	events.handler?.(entry({ seq: 3, message: 'paused record' }));
	expect(page.getByText('paused record').query()).toBeNull();

	await page.getByRole('button', { name: 'Resume tail' }).click();
	await expect.element(page.getByText('first record')).toBeVisible();
	expect(api.logList.mock.calls.length).toBeGreaterThanOrEqual(2);
});

test('a sequence jump resyncs from a fresh snapshot', async () => {
	api.logList.mockResolvedValue(logPage());
	render(Logs);
	await expect.element(page.getByText('first record')).toBeVisible();

	api.logList.mockResolvedValue(
		logPage({ watermark: 9, entries: [entry({ seq: 9, message: 'after resync' })] })
	);
	events.handler?.(entry({ seq: 9, message: 'after resync' }));
	await expect.element(page.getByText('after resync')).toBeVisible();
});

test('identity loss clears painted records before any new identity loads', async () => {
	api.logList.mockResolvedValue(logPage());
	render(Logs);
	await expect.element(page.getByText('first record')).toBeVisible();

	api.logList.mockReturnValue(new Promise<LogPage>(() => {}));
	events.handler?.(null);
	await expect.element(page.getByText('first record')).not.toBeInTheDocument();
});

test('a gapped page says so instead of presenting partial records as complete', async () => {
	api.logList.mockResolvedValue(logPage({ gap: true }));
	render(Logs);
	await expect
		.element(
			page.getByText('Some records could not be shown. Resume the tail to load a fresh set.')
		)
		.toBeVisible();
	await expect.element(page.getByText('first record')).toBeVisible();
});

test('denied and unavailable reads never paint a record', async () => {
	api.logList.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Logs);
	await expect.element(page.getByText('This account cannot read logs.')).toBeVisible();
	expect(page.getByText('first record').query()).toBeNull();
	await cleanup();

	api.logList.mockRejectedValue(new ApiError(503, 'recovering'));
	render(Logs);
	await expect.element(page.getByText('Logs are unavailable right now.')).toBeVisible();
});

test('export downloads the complete archive and says so', async () => {
	api.logList.mockResolvedValue(logPage());
	api.diagnosticsExport.mockResolvedValue(new Blob(['archive'], { type: 'application/gzip' }));
	render(Logs);
	await expect.element(page.getByText('first record')).toBeVisible();
	await page.getByRole('button', { name: 'Export diagnostics' }).click();
	await expect.element(page.getByText('Diagnostics archive downloaded.')).toBeVisible();
	expect(page.getByText('first record').query()).not.toBeNull();
});

test('cancelling an export reports the cancel and saves nothing', async () => {
	api.logList.mockResolvedValue(logPage());
	api.diagnosticsExport.mockImplementation((signal?: AbortSignal) => {
		const { promise, reject } = Promise.withResolvers<Blob>();
		signal?.addEventListener('abort', () => {
			const abort = new Error('aborted');
			abort.name = 'AbortError';
			reject(abort);
		});
		return promise;
	});
	render(Logs);
	await expect.element(page.getByText('first record')).toBeVisible();
	await page.getByRole('button', { name: 'Export diagnostics' }).click();
	await page.getByRole('button', { name: 'Cancel export' }).click();
	await expect.element(page.getByText('Diagnostics export cancelled.')).toBeVisible();
});

test('a too-large refusal is actionable and offers a retry, never a partial save', async () => {
	api.logList.mockResolvedValue(logPage());
	api.diagnosticsExport.mockRejectedValue(new ApiError(413, 'diagnostics_too_large'));
	render(Logs);
	await expect.element(page.getByText('first record')).toBeVisible();
	await page.getByRole('button', { name: 'Export diagnostics' }).click();
	await expect
		.element(
			page.getByText(
				'Diagnostics exceed the export size limit. Wait for older records to rotate out, then try again.'
			)
		)
		.toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Export diagnostics' })).toBeVisible();
});
