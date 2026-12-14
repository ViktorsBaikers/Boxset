import type { Snippet } from 'svelte';
import { beforeEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { render } from 'vitest-browser-svelte';
import { createAccount, listUsers, session, type Session, type User } from '../../../lib/api';
import Layout from '../../+layout.svelte';
import Page from './+page.svelte';

vi.mock('../../../lib/api', async (original) => ({
	...(await original<typeof import('../../../lib/api')>()),
	createAccount: vi.fn(),
	listUsers: vi.fn(),
	session: vi.fn()
}));
const createAccountMock = vi.mocked(createAccount);
const listUsersMock = vi.mocked(listUsers);
const sessionMock = vi.mocked(session);

const DISCLOSURE =
	'Everyone who uses this Boxset sees the same catalogue. Requests a person makes are private: only that person and the admin can see them. Kids is a way to organise titles for younger viewers — it does not hide titles or restrict who can see what.';

function confirmedSession(rights: string[]): Session {
	return {
		user: {
			id: 1,
			username: 'owner',
			role: 'admin',
			revision: 1,
			disabled: false,
			createdAt: '2026-10-24T00:00:00Z'
		},
		rights,
		credential: 'cookie',
		restoreEpoch: 1,
		expiresAt: '2026-11-23T00:00:00Z',
		localBypassEnabled: false,
		canLogout: true
	};
}

const otherMember: User = {
	id: 2,
	username: 'other-member-sentinel',
	role: 'member',
	disabled: false,
	revision: 1,
	createdAt: '2026-10-24T00:00:00Z'
};

beforeEach(() => {
	createAccountMock.mockReset();
	listUsersMock.mockResolvedValue({ items: [otherMember] });
	sessionMock.mockResolvedValue(confirmedSession(['accounts:manage']));
});

async function renderPage() {
	await render(Layout, { props: { children: Page as unknown as Snippet } });
}

test('the shared-catalogue policy is readable before the create control and names no other member', async () => {
	await renderPage();
	const disclosure = page.getByText(DISCLOSURE);
	await expect.element(disclosure).toBeVisible();
	const create = page.getByRole('button', { name: 'Create account' });
	await expect.element(create).toBeEnabled();
	expect(
		disclosure.element().compareDocumentPosition(create.element()) &
			Node.DOCUMENT_POSITION_FOLLOWING
	).toBeTruthy();
	expect(disclosure.element().textContent).not.toContain(otherMember.username);
	expect(createAccountMock).not.toHaveBeenCalled();
});

test('without accounts:manage there is no creation control to precede', async () => {
	sessionMock.mockResolvedValue(confirmedSession(['library:read']));
	await renderPage();
	await expect
		.element(page.getByRole('button', { name: 'Create account' }))
		.not.toBeInTheDocument();
	expect(createAccountMock).not.toHaveBeenCalled();
	expect(listUsersMock).not.toHaveBeenCalled();
});
