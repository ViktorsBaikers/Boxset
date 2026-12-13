// languageOf names a title's language so a browser picks per-script
// fallbacks instead of synthesizing Latin glyphs for another script.
// A carried metadata language wins; the script map is the floor.
const latinOnly = /^[\p{Script=Latin}\p{N}\p{P}\p{Zs}]*$/u;
const scripts: readonly (readonly [RegExp, string])[] = [
	[/[\p{Script=Hiragana}\p{Script=Katakana}]/u, 'ja'],
	[/\p{Script=Hangul}/u, 'ko'],
	[/\p{Script=Han}/u, 'zh'],
	[/\p{Script=Arabic}/u, 'ar'],
	[/\p{Script=Cyrillic}/u, 'ru'],
	[/\p{Script=Hebrew}/u, 'he'],
	[/\p{Script=Thai}/u, 'th'],
	[/\p{Script=Devanagari}/u, 'hi'],
	[/\p{Script=Greek}/u, 'el']
];

export function languageOf(text: string, known?: string): string | undefined {
	const carried = known?.trim().toLowerCase();
	if (carried && /^[a-z]{2,3}(?:-[a-z0-9]+)*$/.test(carried)) return carried;
	if (!text || latinOnly.test(text)) return 'en';
	for (const [pattern, language] of scripts) {
		if (pattern.test(text)) return language;
	}
	return undefined;
}
