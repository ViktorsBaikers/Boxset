<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Dialog } from 'bits-ui';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import Button from '../ui/Button.svelte';

	let { icon }: { icon: Snippet } = $props();
	let open = $state(false);

	// DESIGN.md caps the search field at 440px: 110 steps of the 4px grid.
	const searchMaxWidth = 'calc(var(--spacing-1) * 110)';
	// The hint is redundant on a touch-width header; the accessible name keeps it.
	const phoneQuery = matchMedia('(max-width: 720px)');
	let phone = $state(phoneQuery.matches);
	$effect(() => {
		const update = () => (phone = phoneQuery.matches);
		phoneQuery.addEventListener('change', update);
		return () => phoneQuery.removeEventListener('change', update);
	});

	// One catalogue hint (⌘K) serves every platform: a per-platform key would split the
	// single English catalogue. Ctrl+K opens the stub too, so a browser without a meta key
	// keeps the same visible control. Shift stays excluded so Ctrl/Cmd+Shift+K remains the
	// browser's own shortcut.
	function shortcut(event: KeyboardEvent) {
		if (
			(event.metaKey || event.ctrlKey) &&
			!event.altKey &&
			!event.shiftKey &&
			event.key.toLowerCase() === 'k'
		) {
			event.preventDefault();
			open = true;
		}
	}
</script>

<svelte:window onkeydown={shortcut} />

<Dialog.Root bind:open>
	<Dialog.Trigger
		aria-label={`${m.shell_search_opener()} ${m.shell_search_hint()}`}
		style="max-width: {searchMaxWidth}"
		class="flex min-w-0 flex-1 items-center gap-3 rounded-panel border border-rule bg-board px-3 py-2.25 text-body text-ink-dim transition-colors motion-reduce:transition-none hover:border-rule-strong"
	>
		<svg
			aria-hidden="true"
			focusable="false"
			viewBox="0 0 24 24"
			class="size-4 shrink-0 fill-none stroke-current stroke-2"
			stroke-linecap="round"
			stroke-linejoin="round"
		>
			{@render icon()}
		</svg>
		<span class="flex-1 truncate text-left text-ink-muted">{m.shell_tab_search()}</span>
		<kbd
			class={[
				'rounded-cover border border-rule px-1.5 text-data text-ink-muted',
				phone && 'hidden'
			]}>{m.shell_search_hint()}</kbd
		>
	</Dialog.Trigger>
	<Dialog.Portal>
		<Dialog.Overlay class="fixed z-40 bg-scrim" style="inset: calc(var(--spacing-1) * 0)" />
		<Dialog.Content
			class="fixed inset-4 z-50 m-auto h-fit w-fit rounded-panel border border-rule-strong bg-board-raised p-4 text-ink"
		>
			<Dialog.Title class="text-title">{m.shell_stub_title()}</Dialog.Title>
			<Dialog.Description class="mt-2 text-body text-ink-muted"
				>{m.shell_stub_message()}</Dialog.Description
			>
			<div class="mt-4 flex justify-end">
				<Button onclick={() => (open = false)}>{m.shell_stub_close()}</Button>
			</div>
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>
