// The current cookie user's five display preferences. The server row is
// the only durable source: nothing here reads a local unscoped value, and
// a snapshot paints only when its subject is the session's own subject.
import type { LocaleManifest, PreferenceSnapshot, Session, SettingsSubject } from '../api';

export type ThemeChoice = 'dark' | 'light' | 'system';
export type DensityChoice = 'comfortable' | 'compact';

export type PreferenceValues = {
	theme: ThemeChoice;
	density: DensityChoice;
	reducedMotion: boolean;
	language: string;
	advanced: boolean;
};

// The absent-row defaults. Theme is dark itself, never "system": no OS
// signal silently changes a user who never chose.
export const DEFAULT_PREFERENCES: PreferenceValues = {
	theme: 'dark',
	density: 'comfortable',
	reducedMotion: false,
	language: 'en',
	advanced: false
};

export function snapshotValues(snapshot: PreferenceSnapshot): PreferenceValues {
	return {
		theme: snapshot.theme,
		density: snapshot.density,
		reducedMotion: snapshot.reducedMotion,
		language: snapshot.language,
		advanced: snapshot.advanced
	};
}

// The theme the shell actually paints: an explicit choice is honored; only
// "system" follows the OS, and then only for a confirmed snapshot.
export function resolveTheme(choice: ThemeChoice, prefersLight: boolean): 'dark' | 'light' {
	if (choice === 'system') return prefersLight ? 'light' : 'dark';
	return choice;
}

// OS reduce always wins: reduced transitions are instant either way.
export function effectiveReducedMotion(values: PreferenceValues, osReduce: boolean): boolean {
	return values.reducedMotion || osReduce;
}

// Every identity field of the delivery subject must match exactly. A
// rounded or partial identity never substitutes.
export function samePreferenceSubject(
	a: SettingsSubject | undefined,
	b: SettingsSubject | undefined
): boolean {
	if (!a || !b) return false;
	return (
		a.kind === b.kind &&
		a.permissionKey === b.permissionKey &&
		a.installId === b.installId &&
		a.urlBase === b.urlBase &&
		a.restoreEpoch === b.restoreEpoch &&
		(a.subjectId ?? '') === (b.subjectId ?? '') &&
		(a.userRevision ?? '') === (b.userRevision ?? '')
	);
}

// A snapshot may paint only under the cookie session that owns it: same
// permission key, installation and restore epoch, the same user id as a
// string, and a cookie credential (a key session never owns preferences).
export function snapshotMatchesSession(
	snapshot: PreferenceSnapshot | undefined,
	session: Session | undefined
): boolean {
	if (!snapshot?.subject || !session) return false;
	if (session.credential !== 'cookie') return false;
	const s = snapshot.subject;
	return (
		s.kind === 'user' &&
		s.permissionKey === session.permissionKey &&
		s.installId === session.installId &&
		s.restoreEpoch === String(session.restoreEpoch) &&
		s.subjectId === String(session.user?.id ?? '')
	);
}

// The language to actually use: the wanted tag when the compiled manifest
// admits it, otherwise the manifest's truthful fallback.
export function fallbackLocale(manifest: LocaleManifest, wanted: string): string {
	return manifest.locales.some((l) => l.tag === wanted) ? wanted : manifest.fallback;
}
