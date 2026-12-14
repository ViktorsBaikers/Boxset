import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import OIDCSignIn from './OIDCSignIn.svelte';

const api = vi.hoisted(() => ({
	listPublicIdentityProviders: vi.fn(),
	startIdentity: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		listPublicIdentityProviders: api.listPublicIdentityProviders,
		startIdentity: api.startIdentity
	};
});

afterEach(async () => {
	api.listPublicIdentityProviders.mockReset();
	api.startIdentity.mockReset();
	await cleanup();
});

test('an enabled provider offers its named sign-in entry', async () => {
	api.listPublicIdentityProviders.mockResolvedValue({
		items: [{ id: 7, displayName: 'Household Keycloak' }]
	});
	api.startIdentity.mockResolvedValue({ authorizationUrl: 'https://idp.example/authorize?x=1' });
	const navigate = vi.fn();
	render(OIDCSignIn, { props: { returnPath: '/', navigate } });
	await expect
		.element(page.getByRole('button', { name: 'Sign in with Household Keycloak' }))
		.toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Sign in with Household Keycloak' }));
	expect(api.startIdentity).toHaveBeenCalledWith({ providerId: 7, returnPath: '/' });
	expect(navigate).toHaveBeenCalledWith('https://idp.example/authorize?x=1');
});
test('no configured provider renders no entry', async () => {
	api.listPublicIdentityProviders.mockResolvedValue({ items: [] });
	render(OIDCSignIn, { props: { returnPath: '/' } });
	await vi.waitFor(() => expect(api.listPublicIdentityProviders).toHaveBeenCalled());
	expect(page.getByRole('button').elements()).toHaveLength(0);
});

test('a failed provider listing shows the unavailable message', async () => {
	api.listPublicIdentityProviders.mockRejectedValue(new Error('offline'));
	render(OIDCSignIn, { props: { returnPath: '/' } });
	await expect.element(page.getByText('Provider sign-in is unavailable right now.')).toBeVisible();
});
