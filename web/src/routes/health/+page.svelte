<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { session } from '../../lib/api';
	import Recovery from '../../lib/everyday/recovery.svelte';
	import Attention from '../../lib/everyday/attention.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	const current = createQuery(() => ({
		queryKey: ['settings-session'],
		queryFn: ({ signal }) => session(signal),
		networkMode: 'always',
		retry: false,
		gcTime: 0,
		staleTime: 0
	}));
	const canManage = $derived((current.data?.rights ?? []).includes('library:manage'));

	// Scope arrives only as an exact deep link from a blocked
	// operation; absent or malformed scope never invents an operation.
	const scope = (() => {
		const params = new URLSearchParams(window.location.search);
		const operationNamespace = params.get('operationNamespace');
		const operationId = Number(params.get('operationId'));
		const evidenceRevision = Number(params.get('evidenceRevision'));
		const environmentRevision = Number(params.get('environmentRevision'));
		if (
			!operationNamespace ||
			!Number.isInteger(operationId) ||
			operationId <= 0 ||
			!Number.isInteger(evidenceRevision) ||
			evidenceRevision <= 0 ||
			!Number.isInteger(environmentRevision) ||
			environmentRevision <= 0
		) {
			return null;
		}
		return { operationNamespace, operationId, evidenceRevision, environmentRevision };
	})();
</script>

<h1>{m.health_title()}</h1>
{#if !canManage}
	<p>{m.recovery_denied()}</p>
{:else if scope}
	<Recovery {...scope} />
{:else}
	<Attention />
{/if}
