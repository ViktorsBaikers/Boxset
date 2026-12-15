import { afterEach, expect, test, vi } from 'vitest';
import { page } from 'vitest/browser';
import { cleanup, render } from 'vitest-browser-svelte';
import Tasks from './Tasks.svelte';
import { ApiError } from '../api';
import type { TaskKind } from '../api';

const api = vi.hoisted(() => ({
	listTasks: vi.fn(),
	runTask: vi.fn()
}));

vi.mock('../api', async (importOriginal) => {
	const actual = await importOriginal<typeof import('../api')>();
	return {
		...actual,
		listTasks: api.listTasks,
		runTask: api.runTask
	};
});

function kind(overrides: Partial<TaskKind> = {}): TaskKind {
	return {
		kind: 'jobs.prune',
		class: 'optional',
		lane: 'background',
		runNow: true,
		maxAttempts: 3,
		...overrides
	};
}

afterEach(async () => {
	api.listTasks.mockReset();
	api.runTask.mockReset();
	await cleanup();
});

test('shows schedule and last state and runs the kind once', async () => {
	api.listTasks.mockResolvedValue({
		items: [
			kind({
				schedule: {
					name: 'jobs.prune',
					rule: 'daily',
					localTime: '04:00',
					zone: 'UTC',
					nextDueAt: '2026-12-16T04:00:00Z',
					revision: 2
				},
				lastJob: {
					id: 4,
					kind: 'jobs.prune',
					class: 'optional',
					lane: 'background',
					state: 'succeeded',
					attempts: 1,
					maxAttempts: 3,
					dueAt: '2026-12-15T04:00:00Z',
					createdAt: '2026-12-15T04:00:00Z',
					updatedAt: '2026-12-15T04:00:05Z',
					revision: 3
				}
			})
		]
	});
	api.runTask.mockResolvedValue({});
	render(Tasks, { props: { canRun: true } });
	await expect.element(page.getByText(/Next run/)).toBeVisible();
	await expect.element(page.getByText(/succeeded/)).toBeVisible();
	await page.getByRole('button', { name: 'Run now' }).click();
	expect(api.runTask).toHaveBeenCalledTimes(1);
	expect(api.runTask).toHaveBeenCalledWith('jobs.prune');
});

test('denied read shows the denied state, never a task', async () => {
	api.listTasks.mockRejectedValue(new ApiError(403, 'forbidden'));
	render(Tasks, { props: { canRun: true } });
	await expect.element(page.getByText('This account cannot see or start tasks.')).toBeVisible();
	expect(page.getByRole('button', { name: 'Run now' }).query()).toBeNull();
});

test('run button stays hidden for a kind that cannot run on demand', async () => {
	api.listTasks.mockResolvedValue({ items: [kind({ runNow: false })] });
	render(Tasks, { props: { canRun: true } });
	await expect.element(page.getByText('Not run yet')).toBeVisible();
	expect(page.getByRole('button', { name: 'Run now' }).query()).toBeNull();
});
