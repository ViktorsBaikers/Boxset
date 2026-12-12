import { afterEach, expect, test, vi } from 'vitest';
import { page, userEvent } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Connections from './connections.svelte';
import { ApiError, type Connection } from '../api';

const api = vi.hoisted(() => ({
	connections: vi.fn(),
	createConnection: vi.fn(),
	updateConnection: vi.fn(),
	deleteConnection: vi.fn(),
	testConnection: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		connections: api.connections,
		createConnection: api.createConnection,
		updateConnection: api.updateConnection,
		deleteConnection: api.deleteConnection,
		testConnection: api.testConnection
	};
});

const destination: Connection = {
	id: 1,
	kind: 'webhook',
	name: 'Front desk',
	url: 'https://hooks.example.com/notify',
	private: false,
	enabled: true,
	revision: 3,
	credentialSet: true,
	pinConfigured: false,
	origin: { scheme: 'https', host: 'hooks.example.com', port: 443 }
};

afterEach(async () => {
	await cleanup();
	api.connections.mockReset();
	api.createConnection.mockReset();
	api.updateConnection.mockReset();
	api.deleteConnection.mockReset();
	api.testConnection.mockReset();
});

test('an empty registry names the missing destination and the next action', async () => {
	api.connections.mockResolvedValue([]);
	await render(Connections, { props: { editable: true } });
	await expect
		.element(
			page.getByText(
				'No destination is configured yet. Add a webhook destination below so Boxset can send test deliveries and notices.'
			)
		)
		.toBeVisible();
	await expect.element(page.getByRole('button', { name: 'Add destination' })).toBeVisible();
});

test('a saved destination lists its redacted state and test-delivers', async () => {
	api.connections.mockResolvedValue([destination]);
	api.testConnection.mockResolvedValue({
		attemptId: 9,
		connectionId: 1,
		status: 'delivered',
		statusCode: 204,
		at: '2026-12-12T00:00:00Z'
	});
	await render(Connections, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'Front desk' })).toBeVisible();
	await expect.element(page.getByText('Secret set')).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Test delivery' }));
	await expect.element(page.getByText('Delivered. The destination answered 204.')).toBeVisible();
	expect(api.testConnection).toHaveBeenCalledWith(1);
});

test('a changed pin names the presented pin and the re-pin action', async () => {
	api.connections.mockResolvedValue([destination]);
	api.testConnection.mockRejectedValue(
		new ApiError(502, 'certificate_pin_changed', [], { actualPin: 'presented-pin-1' })
	);
	await render(Connections, { props: { editable: true } });
	await expect.element(page.getByRole('heading', { name: 'Front desk' })).toBeVisible();
	await userEvent.click(page.getByRole('button', { name: 'Test delivery' }));
	await expect
		.element(page.getByText(/presented a different certificate pin \(presented-pin-1\)/))
		.toBeVisible();
});

test('creating sends the secret once and the form clears', async () => {
	api.connections.mockResolvedValue([]);
	api.createConnection.mockResolvedValue(destination);
	await render(Connections, { props: { editable: true } });
	await expect.element(page.getByRole('button', { name: 'Add destination' })).toBeVisible();
	await userEvent.fill(page.getByLabelText(/Name/), 'Front desk');
	await userEvent.fill(page.getByLabelText(/Destination URL/), 'https://hooks.example.com/notify');
	await userEvent.fill(page.getByLabelText(/Secret/), 'sentinel-secret');
	await userEvent.click(page.getByRole('button', { name: 'Add destination' }));
	await expect.element(page.getByText('Destination saved.')).toBeVisible();
	expect(api.createConnection).toHaveBeenCalledWith(
		expect.objectContaining({ name: 'Front desk', secret: 'sentinel-secret', private: false })
	);
});

test('a denied read is named, never an empty list', async () => {
	api.connections.mockRejectedValue(new ApiError(403, 'forbidden'));
	await render(Connections, { props: { editable: true } });
	await expect.element(page.getByText('Your account cannot read connections.')).toBeVisible();
});

test('without the write right the form and actions are absent', async () => {
	api.connections.mockResolvedValue([destination]);
	await render(Connections, { props: { editable: false } });
	await expect.element(page.getByRole('heading', { name: 'Front desk' })).toBeVisible();
	expect(page.getByRole('button', { name: 'Test delivery' }).query()).toBeNull();
	expect(page.getByRole('button', { name: 'Add destination' }).query()).toBeNull();
});
