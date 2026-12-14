<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { listPublicIdentityProviders, startIdentity, type IdentityPublicProvider } from '../api';
	import Button from '../ui/Button.svelte';
	import Status from '../ui/Status.svelte';

	let {
		returnPath = '/',
		navigate = (url: string) => {
			window.location.href = url;
		}
	}: { returnPath?: string; navigate?: (url: string) => void } = $props();

	let providers = $state<IdentityPublicProvider[]>([]);
	let failed = $state(false);
	let busyId = $state(0);
	const refusal = $derived(page.url.searchParams.get('identity_error'));

	onMount(async () => {
		try {
			providers = (await listPublicIdentityProviders()).items;
		} catch {
			failed = true;
		}
	});

	async function signIn(providerId: number) {
		busyId = providerId;
		try {
			const { authorizationUrl } = await startIdentity({ providerId, returnPath });
			navigate(authorizationUrl);
		} catch {
			failed = true;
			busyId = 0;
		}
	}
</script>

{#if refusal}
	<Status tone="fault">{m.identity_oidc_failed({ reason: refusal })}</Status>
{/if}
{#if failed}
	<Status tone="fault">{m.identity_oidc_unavailable()}</Status>
{:else if providers.length > 0}
	<div class="flex flex-col gap-2">
		{#each providers as provider (provider.id)}
			<Button
				type="button"
				variant="primary"
				disabled={busyId !== 0}
				onclick={() => void signIn(provider.id)}
			>
				{m.identity_oidc_sign_in_with({ name: provider.displayName })}
			</Button>
		{/each}
	</div>
{/if}
