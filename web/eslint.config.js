import js from '@eslint/js';
import { defineConfig, globalIgnores } from 'eslint/config';
import svelte from 'eslint-plugin-svelte';
import globals from 'globals';
import ts from 'typescript-eslint';

export default defineConfig(
	globalIgnores(['.svelte-kit/', 'build/', 'test-results/']),
	js.configs.recommended,
	ts.configs.recommended,
	svelte.configs.recommended,
	{
		languageOptions: { globals: { ...globals.browser, ...globals.node } },
		rules: {
			// typescript-eslint strongly recommends against no-undef on TypeScript projects.
			'no-undef': 'off'
		}
	},
	{
		files: ['**/*.svelte', '**/*.svelte.ts', '**/*.svelte.js'],
		languageOptions: {
			parserOptions: {
				projectService: true,
				extraFileExtensions: ['.svelte'],
				parser: ts.parser
			}
		}
	},
	// Mechanical bans from AGENTS.md. Keep these checks, not prose rules.
	{
		rules: {
			'no-restricted-imports': [
				'error',
				{ paths: [{ name: '$app/stores', message: 'Use runes; $app/stores is Svelte 4.' }] }
			],
			'no-restricted-syntax': [
				'error',
				{
					selector: 'ExportNamedDeclaration > VariableDeclaration[kind="let"]',
					message: 'Use $props() instead of export let.'
				},
				{ selector: 'SvelteReactiveStatement', message: 'Use $derived/$effect instead of $:.' },
				{
					selector:
						'SvelteAttribute[key.name="class"] :matches(SvelteLiteral, Literal)[value=/\\[[^\\]\\n]*[#0-9][^\\]\\n]*\\]/]',
					message: 'No arbitrary Tailwind values; use a Boxset token.'
				},
				{
					selector:
						'SvelteAttribute[key.name="class"] :matches(SvelteLiteral, Literal)[value=/#[0-9a-fA-F]{3,8}\\b/]',
					message: 'No raw colours; use a Boxset token.'
				},
				{
					selector:
						'SvelteAttribute[key.name="class"] :matches(SvelteLiteral, Literal)[value=/\\b(bg|text|border|ring|fill|stroke|from|via|to)-(red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|slate|gray|grey|zinc|neutral|stone|white|black)(-\\d{2,3})?\\b/]',
					message: "No Tailwind's default palette; use a Boxset token."
				}
			]
		}
	}
);
