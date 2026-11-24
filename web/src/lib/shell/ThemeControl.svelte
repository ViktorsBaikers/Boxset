<script lang="ts">
	import { Select } from 'bits-ui';
	import { m } from '../../../.svelte-kit/paraglide/messages.js';
	import { readThemeChoice, writeThemeChoice, type ThemeChoice } from '../theme';

	const choices: ThemeChoice[] = ['dark', 'light', 'system'];
	const labels: Record<ThemeChoice, string> = {
		dark: m.shell_theme_dark(),
		light: m.shell_theme_light(),
		system: m.shell_theme_system()
	};

	let choice = $state<ThemeChoice>(readThemeChoice());
	let systemDark = $state(matchMedia('(prefers-color-scheme: dark)').matches);

	// System resolves through the scheme query so an OS change applies without a reload.
	$effect(() => {
		const query = matchMedia('(prefers-color-scheme: dark)');
		const update = () => (systemDark = query.matches);
		query.addEventListener('change', update);
		return () => query.removeEventListener('change', update);
	});

	let applied = $derived(choice === 'system' ? (systemDark ? 'dark' : 'light') : choice);
	$effect(() => {
		document.documentElement.dataset.theme = applied;
	});
</script>

<Select.Root
	type="single"
	value={choice}
	onValueChange={(value) => {
		choice = value as ThemeChoice;
		writeThemeChoice(choice);
	}}
>
	<Select.Trigger
		aria-label={`${m.shell_theme_label()}: ${labels[choice]}`}
		class="ml-auto inline-flex shrink-0 items-center gap-2 rounded-control border border-transparent px-3 py-2 text-control text-ink-muted transition-colors motion-reduce:transition-none hover:bg-board hover:text-ink"
	>
		{labels[choice]}
		<svg
			aria-hidden="true"
			focusable="false"
			viewBox="0 0 24 24"
			class="size-4 shrink-0 fill-none stroke-current stroke-2"
			stroke-linecap="round"
			stroke-linejoin="round"
		>
			<path d="m6 9 6 6 6-6" />
		</svg>
	</Select.Trigger>
	<Select.Portal>
		<Select.Content
			class="z-50 rounded-panel border border-rule-strong bg-board-raised p-1 text-ink"
		>
			{#each choices as value (value)}
				<Select.Item
					value={value}
					label={labels[value]}
					class="rounded-control px-3 py-2 text-control text-ink-muted transition-colors motion-reduce:transition-none data-[highlighted]:bg-board data-[highlighted]:text-ink aria-[selected=true]:text-ink"
				>
					{labels[value]}
				</Select.Item>
			{/each}
		</Select.Content>
	</Select.Portal>
</Select.Root>
