<script lang="ts">
	import type { Request } from '../api';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	let { request }: { request: Request } = $props();

	const scopeLine = $derived.by(() => {
		const parts: string[] = [];
		if (request.season !== undefined)
			parts.push(m.request_scope_season({ season: request.season }));
		if (request.episode !== undefined)
			parts.push(m.request_scope_episode({ episode: request.episode }));
		if (request.edition) parts.push(m.request_scope_edition({ edition: request.edition }));
		if (request.audioLanguage) parts.push(m.request_scope_audio({ audio: request.audioLanguage }));
		if (request.subtitleLanguage)
			parts.push(m.request_scope_subtitle({ subtitle: request.subtitleLanguage }));
		return parts.length > 0 ? parts.join(' · ') : request.scopeText;
	});
	const statusLine = $derived(
		request.status === 'awaiting_approval'
			? m.request_status_awaiting()
			: m.request_status_requested()
	);
</script>

<span class="flex flex-col gap-1">
	<span class="text-body text-ink">{scopeLine}</span>
	<span class="text-data text-ink-muted">
		{statusLine} · {m.request_reason_awaiting()}
	</span>
</span>
