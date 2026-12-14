import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import IdentityProviders from './IdentityProviders.svelte';
import { ApiError } from '../api';

const api = vi.hoisted(() => ({
	listIdentityProviders: vi.fn(),
	createIdentityProvider: vi.fn(),
	configureIdentityProvider: vi.fn(),
	listIdentityBindings: vi.fn(),
	bindIdentity: vi.fn(),
	unbindIdentity: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		listIdentityProviders: api.listIdentityProviders,
		createIdentityProvider: api.createIdentityProvider,
		configureIdentityProvider: api.configureIdentityProvider,
		listIdentityBindings: api.listIdentityBindings,
		bindIdentity: api.bindIdentity,
		unbindIdentity: api.unbindIdentity
	};
});

afterEach(async () => {
	for (const fn of Object.values(api)) fn.mockReset();
	await cleanup();
});

const loaded = {
	id: 7,
	revision: 2,
	groupMapRevision: 1,
	enabled: true,
	kind: 'keycloak',
	displayName: 'Household Keycloak',
	issuer: 'https://idp.example.test/realms/household',
	clientId: 'boxset',
	authStyle: 'client_secret_basic',
	groupSource: 'id_token',
	groupClaim: 'groups',
	scopes: ['openid'],
	signingAlgorithms: ['RS256'],
	groupMappings: [{ group: 'admins', role: 'admin' }],
	providerArtifactDigest: 'a'.repeat(64),
	credentialConfigured: true
};

test('saving a loaded provider keeps its secret blank and sends the revision', async () => {
	api.listIdentityProviders.mockResolvedValue({ items: [structuredClone(loaded)] });
	api.configureIdentityProvider.mockResolvedValue({ ...structuredClone(loaded), revision: 3 });
	render(IdentityProviders, { props: { editable: true } });
	await expect.element(page.getByLabelText('Display name')).toHaveValue('Household Keycloak');
	await userEvent.fill(page.getByLabelText('Display name'), 'Family Keycloak');
	await userEvent.click(page.getByRole('button', { name: 'Save provider' }));
	await expect.element(page.getByText('Provider saved.')).toBeVisible();
	expect(api.configureIdentityProvider).toHaveBeenCalledTimes(1);
	const [id, input] = api.configureIdentityProvider.mock.calls[0] as [
		number,
		Record<string, unknown>
	];
	expect(id).toBe(7);
	expect(input.expectedRevision).toBe(2);
	expect(input.displayName).toBe('Family Keycloak');
	expect(input).not.toHaveProperty('clientSecret');
});

test('a stale save shows the conflict message', async () => {
	api.listIdentityProviders.mockResolvedValue({ items: [structuredClone(loaded)] });
	api.configureIdentityProvider.mockRejectedValue(new ApiError(409, 'revision_conflict'));
	render(IdentityProviders, { props: { editable: true } });
	await expect.element(page.getByLabelText('Display name')).toHaveValue('Household Keycloak');
	await userEvent.click(page.getByRole('button', { name: 'Save provider' }));
	await expect
		.element(
			page.getByText('These settings changed since you loaded them. Reload the page and try again.')
		)
		.toBeVisible();
});

test('linking an identity sends the exact subject and lists it for removal', async () => {
	api.listIdentityProviders.mockResolvedValue({ items: [structuredClone(loaded)] });
	api.bindIdentity.mockResolvedValue({
		id: 3,
		revision: 1,
		userId: 1,
		providerId: 7,
		issuer: loaded.issuer,
		subject: 'user-1',
		enabled: true
	});
	api.listIdentityBindings.mockResolvedValue({
		items: [
			{
				id: 3,
				revision: 1,
				userId: 1,
				providerId: 7,
				issuer: loaded.issuer,
				subject: 'user-1',
				enabled: true
			}
		]
	});
	api.unbindIdentity.mockResolvedValue({
		id: 3,
		revision: 2,
		userId: 1,
		providerId: 7,
		issuer: loaded.issuer,
		subject: 'user-1',
		enabled: false
	});
	render(IdentityProviders, { props: { editable: true } });
	await expect.element(page.getByLabelText('Boxset account ID')).toBeVisible();
	await userEvent.fill(page.getByLabelText('Boxset account ID'), '1');
	await userEvent.fill(page.getByLabelText('Provider subject'), 'user-1');
	await userEvent.click(page.getByRole('button', { name: 'Link identity' }));
	await expect.element(page.getByText('Identity linked.')).toBeVisible();
	const [input] = api.bindIdentity.mock.calls[0] as [Record<string, unknown>];
	expect(input.providerId).toBe(7);
	expect(input.userId).toBe(1);
	expect(input.subject).toBe('user-1');
	await expect.element(page.getByRole('button', { name: 'Remove link' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Remove link' }));
	expect(api.unbindIdentity).toHaveBeenCalledTimes(1);
});

test('an account without identity manage sees the denied message', async () => {
	render(IdentityProviders, { props: { editable: false } });
	await expect
		.element(page.getByText('This account cannot manage sign-in providers.'))
		.toBeVisible();
	expect(api.listIdentityProviders).not.toHaveBeenCalled();
});
