import { afterEach, expect, test } from 'vitest';
import { cleanup, render } from 'vitest-browser-svelte';
import ConfigImport from './config-import.svelte';
import type { InteropImportReport } from '../api';

afterEach(async () => {
	await cleanup();
});

function report(overrides: Partial<InteropImportReport> = {}): InteropImportReport {
	return {
		id: 'r1',
		revision: '1',
		source: {
			id: 'inst',
			revision: '1',
			family: 'movie',
			incarnationState: 'observed'
		},
		profile: {
			id: 'p1',
			family: 'movie',
			appMajor: 6,
			appBuild: '1',
			apiRepresentation: 'v3',
			revision: '1',
			translationDigest: 't1'
		},
		observedAt: '2026-01-01T00:00:00Z',
		checked: [{ entity: 'library', count: '3' }],
		excluded: [{ entity: 'clients', count: '0' }],
		unknown: [{ entity: 'history', count: '0' }],
		counts: {
			selected: '3',
			preserve: '2',
			skip: '1',
			conflict: '1',
			unmappedProfiles: '1',
			missingPaths: '1',
			unsupported: '0'
		},
		issues: [
			{
				sourceKey: { instanceId: 'inst', entity: 'library', sourceId: '21' },
				kind: 'identity_conflict',
				reason: { code: 'identity_conflict' }
			}
		],
		completeness: 'complete',
		sourceDigest: 'abc',
		targetRevision: '0',
		expiresAt: '2026-01-01T00:15:00Z',
		phase: 'preview',
		historyMonths: 0,
		...overrides
	};
}

test('no source checked yet reads unchecked, never as an empty source', async () => {
	await render(ConfigImport, { props: {} });
	const text = document.body.textContent ?? '';
	expect(text).toContain('have not been checked yet');
	expect(text).not.toContain('Preview this source');
});

test('empty source list reads as no source, not as a clean preview', async () => {
	await render(ConfigImport, { props: { connections: [] } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('No source is connected yet');
	expect(text).not.toContain('No problems found');
});

test('denied and unavailable stay distinct and offer no preview', async () => {
	await render(ConfigImport, { props: { denied: true, connections: [] } });
	let text = document.body.textContent ?? '';
	expect(text).toContain('needs an account that can manage the library');
	await cleanup();
	await render(ConfigImport, { props: { unavailable: true } });
	text = document.body.textContent ?? '';
	expect(text).toContain('not available right now');
	expect(text).not.toContain('Preview this source');
});

test('complete report distinguishes read, kept, conflicted and unknown scopes', async () => {
	await render(ConfigImport, { props: { connections: [], report: report() } });
	const text = document.body.textContent ?? '';
	expect(text).toContain('Complete report');
	expect(text).toContain('library: 3');
	expect(text).toContain('history: 0');
	expect(text).toContain('Conflicting');
	expect(text).toContain('identity_conflict');
	expect(text).toContain('Nothing has been imported yet');
	expect(text).not.toContain('cannot confirm a full import');
});

test('partial report refuses to seal a full confirmation', async () => {
	await render(ConfigImport, {
		props: { connections: [], report: report({ completeness: 'partial' }) }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Partial report');
	expect(text).toContain('cannot confirm a full import');
	expect(text).not.toContain('Complete report');
});

test('unknown completeness reads unknown, never as partial or complete', async () => {
	await render(ConfigImport, {
		props: { connections: [], report: report({ completeness: 'unknown' }) }
	});
	const text = document.body.textContent ?? '';
	expect(text).toContain('Completeness unknown');
	expect(text).toContain('cannot confirm a full import');
	expect(text).not.toContain('Partial report');
});

test('supported source offers a preview only to an editable account', async () => {
	await render(ConfigImport, {
		props: {
			connections: [
				{
					id: 'c1',
					revision: '1',
					label: 'Other box',
					state: 'supported',
					credentialConfigured: false,
					redactedOrigin: 'http://127.0.0.1'
				}
			],
			editable: true
		}
	});
	let text = document.body.textContent ?? '';
	expect(text).toContain('Preview this source');
	await cleanup();
	await render(ConfigImport, {
		props: {
			connections: [
				{
					id: 'c1',
					revision: '1',
					label: 'Other box',
					state: 'supported',
					credentialConfigured: false,
					redactedOrigin: 'http://127.0.0.1'
				}
			],
			editable: false
		}
	});
	text = document.body.textContent ?? '';
	expect(text).not.toContain('Preview this source');
});
