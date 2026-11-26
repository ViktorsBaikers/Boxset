export type ThemeChoice = 'dark' | 'light' | 'system';

const THEME_KEY = 'boxset.theme';

export function readThemeChoice(): ThemeChoice {
	try {
		const stored = localStorage.getItem(THEME_KEY);
		if (stored === 'dark' || stored === 'light' || stored === 'system') return stored;
	} catch {
		// Storage can be unavailable; dark is the default either way.
	}
	return 'dark';
}

export function writeThemeChoice(choice: ThemeChoice): void {
	try {
		localStorage.setItem(THEME_KEY, choice);
	} catch {
		// A refused write leaves this page's in-memory choice intact.
	}
}
