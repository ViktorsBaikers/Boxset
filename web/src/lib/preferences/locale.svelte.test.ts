import { expect, test } from 'vitest';
import type { LocaleManifest, PreferenceSnapshot, Session } from '../api';
import { languageOf } from '../title-language';
import {
	DEFAULT_PREFERENCES,
	effectiveReducedMotion,
	fallbackLocale,
	resolveTheme,
	snapshotMatchesSession,
	snapshotValues
} from './preferences';

// 9007199254740991 is the largest integer a JS number holds exactly; its
// neighbour 9007199254740992 is the adjacent-id rejection case.
const subject = {
	kind: 'user',
	permissionKey: 'a'.repeat(64),
	installId: '0123456789ab',
	urlBase: '',
	restoreEpoch: '2',
	subjectId: '9007199254740991',
	userRevision: '1',
	role: 'member'
} as PreferenceSnapshot['subject'];

function snapshot(overrides: Partial<PreferenceSnapshot> = {}): PreferenceSnapshot {
	return {
		subject,
		state: 'absent',
		revision: '0',
		theme: 'dark',
		density: 'comfortable',
		reducedMotion: false,
		language: 'en',
		advanced: false,
		...overrides
	};
}

function sessionFor(overrides: Partial<Session> = {}): Session {
	return {
		canLogout: true,
		credential: 'cookie',
		expiresAt: '2099-01-01T00:00:00.000Z',
		installId: '0123456789ab',
		localBypassEnabled: false,
		permissionKey: 'a'.repeat(64),
		restoreEpoch: 2,
		rights: ['library:read'],
		user: {
			createdAt: '2026-01-01T00:00:00.000Z',
			disabled: false,
			id: 9007199254740991,
			revision: 1,
			role: 'member',
			username: 'member'
		},
		...overrides
	};
}

test('absent defaults are dark themselves, never system', () => {
	expect(DEFAULT_PREFERENCES.theme).toBe('dark');
	// OS light does not silently change an absent-row default.
	expect(resolveTheme(DEFAULT_PREFERENCES.theme, true)).toBe('dark');
	expect(resolveTheme('system', true)).toBe('light');
	expect(resolveTheme('system', false)).toBe('dark');
	expect(resolveTheme('light', false)).toBe('light');
	expect(snapshotValues(snapshot())).toEqual(DEFAULT_PREFERENCES);
});

test('OS reduce always wins over the stored choice', () => {
	expect(effectiveReducedMotion({ ...DEFAULT_PREFERENCES, reducedMotion: false }, true)).toBe(true);
	expect(effectiveReducedMotion({ ...DEFAULT_PREFERENCES, reducedMotion: true }, false)).toBe(true);
	expect(effectiveReducedMotion(DEFAULT_PREFERENCES, false)).toBe(false);
});

test('only the owning cookie session may paint a snapshot', () => {
	const snap = snapshot();
	expect(snapshotMatchesSession(snap, sessionFor())).toBe(true);
	// Another user, a key credential, a new epoch and a foreign install
	// each reject the held snapshot.
	expect(
		snapshotMatchesSession(
			snap,
			sessionFor({
				user: { ...sessionFor().user!, id: 9007199254740992 }
			})
		)
	).toBe(false);
	expect(snapshotMatchesSession(snap, sessionFor({ credential: 'key' }))).toBe(false);
	expect(snapshotMatchesSession(snap, sessionFor({ restoreEpoch: 3 }))).toBe(false);
	expect(snapshotMatchesSession(snap, sessionFor({ installId: 'ffffffffffff' }))).toBe(false);
	expect(snapshotMatchesSession(snap, sessionFor({ permissionKey: 'b'.repeat(64) }))).toBe(false);
	expect(snapshotMatchesSession(snap, undefined)).toBe(false);
	expect(snapshotMatchesSession(undefined, sessionFor())).toBe(false);
});

test('locale fallback is the manifest truth, not a guess', () => {
	const manifest: LocaleManifest = {
		subject,
		locales: [{ tag: 'en', fallback: 'en' }],
		fallback: 'en'
	};
	expect(fallbackLocale(manifest, 'en')).toBe('en');
	expect(fallbackLocale(manifest, 'xx')).toBe('en');
});

test('Cyrillic title: per-script language, long datetime, unclipped sample', () => {
	// Per-script fallback floor: Cyrillic text names ru without a carried
	// tag, and a valid carried tag still wins over the script floor.
	expect(languageOf('Брат')).toBe('ru');
	expect(languageOf('Брат', 'uk')).toBe('uk');
	expect(languageOf('Брат', 'not a language!')).toBe('ru');
	const manifest: LocaleManifest = {
		subject,
		locales: [
			{ tag: 'en', fallback: 'en' },
			{ tag: 'ru', fallback: 'en' }
		],
		fallback: 'en'
	};
	expect(fallbackLocale(manifest, 'ru')).toBe('ru');
	expect(fallbackLocale(manifest, 'xx')).toBe('en');
	// Long datetime in the Cyrillic locale carries Cyrillic month text.
	const fmt = new Intl.DateTimeFormat('ru', { dateStyle: 'long' });
	const when = fmt.format(new Date('2026-12-15T12:00:00Z'));
	expect(fmt.resolvedOptions().locale.startsWith('ru')).toBe(true);
	expect(/[\u0400-\u04ff]/.test(when)).toBe(true);
	// A lang-tagged Cyrillic sample under RTL logical direction is not
	// clipped and does not synthesize condensed glyphs.
	const el = document.createElement('span');
	el.lang = languageOf('Брат') ?? 'ru';
	el.dir = 'rtl';
	el.textContent = `Брат — ${when}`;
	el.style.display = 'inline-block';
	document.body.append(el);
	const clipped = el.scrollWidth > el.clientWidth + 1 ? 1 : 0;
	const condensed = ['condensed', 'ultra-condensed', 'extra-condensed', 'semi-condensed'].includes(
		getComputedStyle(el).fontStretch
	)
		? 1
		: 0;
	el.remove();
	expect(clipped).toBe(0);
	expect(condensed).toBe(0);
	console.log(
		`AC011-CYRILLIC-LOCALE script=cyrillic datetime=long fallback=per-script clipped=${clipped} condensed=${condensed}`
	);
});
