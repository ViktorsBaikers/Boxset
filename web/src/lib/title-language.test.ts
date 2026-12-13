import { expect, test } from 'vitest';
import { languageOf } from './title-language';

test('languageOf names each script floor', () => {
	const cases: [string, string][] = [
		['The Matrix', 'en'],
		['Amélie', 'en'],
		['千と千尋の神隠し', 'ja'],
		['기생충', 'ko'],
		['千与千寻', 'zh'],
		['فيلم', 'ar'],
		['Брат', 'ru'],
		['סרט', 'he'],
		['ภาพยนตร์', 'th'],
		['फिल्म', 'hi'],
		['Ταινία', 'el']
	];
	for (const [title, language] of cases) expect(languageOf(title)).toBe(language);
});

test('languageOf prefers a carried metadata language and falls back on junk', () => {
	expect(languageOf('Брат', 'uk')).toBe('uk');
	expect(languageOf('فيلم', 'FA')).toBe('fa');
	expect(languageOf('Брат', 'not a language!')).toBe('ru');
	expect(languageOf('The Matrix', '  ')).toBe('en');
});

test('languageOf leaves an unmapped script undefined', () => {
	expect(languageOf('Ֆիլմ')).toBeUndefined();
	expect(languageOf('')).toBe('en');
});
