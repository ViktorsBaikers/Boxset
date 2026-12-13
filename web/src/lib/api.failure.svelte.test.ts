import { afterEach, expect, test } from 'vitest';
import { ApiError, login } from './api';

const PASSWORD = 'submitted-password-sentinel';
const original = globalThis.fetch;

afterEach(() => {
	globalThis.fetch = original;
});

function problem(errors: unknown): Response {
	return new Response(
		JSON.stringify({
			status: 422,
			title: 'Unprocessable Content',
			code: 'validation_failed',
			errors
		}),
		{ status: 422, headers: { 'Content-Type': 'application/problem+json' } }
	);
}

async function refused(errors: unknown): Promise<ApiError> {
	globalThis.fetch = (async () => problem(errors)) as typeof fetch;
	const error = await login({ username: 'owner', password: PASSWORD }).then(
		() => null,
		(caught: unknown) => caught
	);
	expect(error).toBeInstanceOf(ApiError);
	return error as ApiError;
}

test('the real failure path retains fixed location/code/message and drops value echoes', async () => {
	const error = await refused([
		{
			location: 'body.baseUrl',
			code: 'required',
			message: 'Base URL is required',
			value: 'secret-value-sentinel'
		},
		{ location: 42, code: null, message: { text: 'secret-value-sentinel' } },
		null,
		'secret-value-sentinel'
	]);
	expect(error.status).toBe(422);
	expect(error.code).toBe('validation_failed');
	expect(error.errors).toEqual([
		{ location: 'body.baseUrl', code: 'required', message: 'Base URL is required' }
	]);
	const serialized = JSON.stringify(error);
	expect(serialized).not.toContain('secret-value-sentinel');
	expect(serialized).not.toContain(PASSWORD);
});

test('the real failure path bounds retained errors at 32', async () => {
	const entries = Array.from({ length: 40 }, (_, index) => ({
		location: `body.field${index}`,
		code: 'invalid',
		message: 'Fixed server message'
	}));
	const error = await refused(entries);
	expect(error.errors).toHaveLength(32);
	expect(error.errors?.[31]?.location).toBe('body.field31');
});
