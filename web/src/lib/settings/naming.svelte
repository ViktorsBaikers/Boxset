<script lang="ts">
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import type { components } from '../api.gen';

	type NamingView = components['schemas']['NamingView'];

	let {
		view,
		pending = false,
		denied = false,
		error = ''
	}: {
		view?: NamingView;
		pending?: boolean;
		denied?: boolean;
		error?: string;
	} = $props();

	const unavailable = $derived(view?.unavailableReason ?? '');
</script>

<section class="flex flex-col gap-3" aria-labelledby="naming-title">
	<h2 id="naming-title" class="text-title text-ink">{m.naming_title()}</h2>
	<p class="text-body text-ink-muted">{m.naming_read_only()}</p>
	{#if pending}
		<p role="status" class="text-body text-ink-muted">{m.naming_loading()}</p>
	{:else if denied}
		<p role="status" class="text-body text-fault">{m.naming_denied()}</p>
	{:else if error}
		<p role="status" class="text-body text-fault">{error}</p>
	{:else if view}
		{#if !view.config.movie.rename}
			<p class="text-data text-ink-muted">{m.naming_rename_off()}</p>
		{/if}
		{#if view.rootId}
			<p class="text-data text-ink-muted">
				{m.naming_root_label()}: <code>{view.rootId}</code>
			</p>
		{/if}
		<dl class="flex flex-col gap-2">
			<div class="flex flex-col gap-1">
				<dt class="text-label text-ink-muted">{m.naming_file_template()}</dt>
				<dd class="text-data text-ink"><code>{view.config.movie.file}</code></dd>
			</div>
			<div class="flex flex-col gap-1">
				<dt class="text-label text-ink-muted">{m.naming_folder_template()}</dt>
				<dd class="text-data text-ink"><code>{view.config.movie.folder}</code></dd>
			</div>
		</dl>
		{#if unavailable === 'root_required'}
			<p role="status" class="text-body text-ink-muted">{m.naming_root_required()}</p>
		{:else if unavailable === 'root_unavailable' || unavailable === 'root_changed'}
			<p role="status" class="text-body text-fault">{m.naming_root_unavailable()}</p>
		{:else if view.examples.length === 0}
			<p role="status" class="text-body text-ink-muted">{m.naming_examples_empty()}</p>
		{:else}
			<ul class="flex flex-col gap-2" aria-label={m.naming_examples()}>
				{#each view.examples as example (example.field + example.basis)}
					<li class="flex flex-col gap-1">
						<span class="text-label text-ink-muted">
							{example.field === 'movie.file' ? m.naming_file_example() : m.naming_folder_example()}
							· {example.basis === 'current' ? m.naming_current() : m.naming_synthetic()}
						</span>
						<span class="text-data text-ink">{example.component}</span>
						{#if example.relativePath}
							<span class="text-data text-ink-muted">{example.relativePath}</span>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
	{/if}
</section>
