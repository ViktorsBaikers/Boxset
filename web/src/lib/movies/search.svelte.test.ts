test('one source budget refusal keeps the other sources and their results', async () => {
	api.searchReleases.mockImplementation((id: number) =>
		id === 1
			? Promise.reject(new ApiError(429, 'budget_exhausted'))
			: Promise.resolve(result(2, 'complete', [release()]))
	);
	await render(SearchModal, {
		props: { query: 'Dune', indexers, clientId: 'cinema', slots: [1], executionId: 7 }
	});
	await expect.element(page.getByText('News: search budget spent')).toBeVisible();
	await expect.element(page.getByText('Torrents: 1 release')).toBeVisible();
	await expect
		.element(page.getByText('Some sources did not answer. Results from the rest are shown.'))
		.toBeVisible();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
	expect(document.body.textContent).not.toContain('budget_exhausted');
});

test('a grab budget refusal keeps the visible results', async () => {
	api.searchReleases.mockResolvedValue(result(1, 'complete', [release()]));
	api.grabRelease.mockRejectedValue(new ApiError(429, 'budget_exhausted'));
	await render(SearchModal, {
		props: {
			query: 'Dune',
			indexers: [indexers[0]],
			clientId: 'cinema',
			slots: [1],
			executionId: 7
		}
	});
	await userEvent.click(page.getByRole('button', { name: 'Grab Dune 2021 1080p' }));
	await expect
		.element(page.getByText('The search budget is spent. Wait before searching again.'))
		.toBeVisible();
	await expect.element(page.getByText('Dune 2021 1080p')).toBeVisible();
});
