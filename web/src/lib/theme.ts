export type ThemeChoice = 'dark' | 'light' | 'system';

const THEME_KEY = 'boxset.theme';

export function readThemeChoice(): ThemeChoice {
	const stored = localStorage.getItem(THEME_KEY);
	if (stored === 'dark' || stored === 'light' || stored === 'system') return stored;
	return 'dark';
}

export function writeThemeChoice(choice: ThemeChoice): void {
	localStorage.setItem(THEME_KEY, choice);
}
