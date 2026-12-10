<script lang="ts">
	import Status from '../ui/Status.svelte';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';

	// The input is guarded: one query leaves for the server 120 ms after the
	// last keystroke, never on every keystroke. IME composition is not
	// interrupted, Enter searches at once, and the component reports invalid
	// input instead of sending it.
	const SEARCH_DEBOUNCE_MS = 120;
	const MAX_QUERY_BYTES = 128;

	let {
		onsearch,
		searching = false,
		label = m.library_search_label()
	}: {
		onsearch: (query: string) => void;
		searching?: boolean;
		label?: string;
	} = $props();

	let raw = $state('');
	let pending = $state(false);
	let invalid = $state(false);
	let composing = $state(false);
	let timer: ReturnType<typeof setTimeout> | undefined;

	function valid(value: string): boolean {
		return (
			!value.includes('\0') &&
			!value.includes('\u0001') &&
			new TextEncoder().encode(value).length <= MAX_QUERY_BYTES
		);
	}

	function stopTimer(): void {
		if (timer !== undefined) {
			clearTimeout(timer);
			timer = undefined;
		}
	}

	function cleared(): boolean {
		return raw.trim() === '';
	}

	function schedule(): void {
		stopTimer();
		if (composing) return;
		if (cleared()) {
			invalid = false;
			pending = false;
			onsearch('');
			return;
		}
		if (!valid(raw)) {
			invalid = true;
			pending = false;
			onsearch('');
			return;
		}
		invalid = false;
		pending = true;
		timer = setTimeout(() => {
			timer = undefined;
			pending = false;
			onsearch(raw);
		}, SEARCH_DEBOUNCE_MS);
	}

	function input(event: Event): void {
		raw = (event.currentTarget as HTMLInputElement).value;
		schedule();
	}

	function submit(event: SubmitEvent): void {
		event.preventDefault();
		stopTimer();
		pending = false;
		if (cleared()) {
			invalid = false;
			onsearch('');
			return;
		}
		if (valid(raw)) {
			invalid = false;
			onsearch(raw);
		} else {
			invalid = true;
		}
	}

	$effect(() => () => stopTimer());
</script>

<form role="search" class="flex flex-col gap-2" onsubmit={submit}>
	<label class="flex flex-col gap-1">
		<span class="text-data text-ink-muted">{label}</span>
		<input
			type="search"
			class="rounded-control border border-rule bg-board px-3 py-2 text-control text-ink placeholder:text-ink-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ink"
			value={raw}
			aria-invalid={invalid ? 'true' : undefined}
			autocomplete="off"
			spellcheck="false"
			placeholder={m.library_search_placeholder()}
			oninput={input}
			oncompositionstart={() => {
				composing = true;
				stopTimer();
				pending = false;
			}}
			oncompositionend={() => {
				composing = false;
				schedule();
			}}
		/>
	</label>
	{#if invalid}
		<Status tone="fault">{m.library_search_invalid()}</Status>
	{:else if pending || searching}
		<Status>{m.library_search_pending()}</Status>
	{/if}
</form>
