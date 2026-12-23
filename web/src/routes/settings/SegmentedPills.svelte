<script lang="ts">
	import { cn } from '$lib/utils';

	interface Option {
		value: string;
		label: string;
	}

	let {
		options,
		value,
		ariaLabel,
		disabled = false,
		onSelect
	}: {
		options: Option[];
		value: string;
		ariaLabel?: string;
		disabled?: boolean;
		onSelect: (value: string) => void;
	} = $props();
</script>

<div
	class="inline-flex w-fit max-w-full flex-wrap items-center gap-1 rounded-full border border-border bg-muted/50 p-1"
	role="group"
	aria-label={ariaLabel}
>
	{#each options as option (option.value)}
		{@const active = value === option.value}
		<button
			type="button"
			disabled={disabled}
			aria-pressed={active}
			class={cn(
				'whitespace-nowrap rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-50',
				active
					? 'bg-card text-foreground shadow-sm'
					: 'text-muted-foreground hover:bg-card/60 hover:text-foreground'
			)}
			onclick={() => onSelect(option.value)}
		>
			{option.label}
		</button>
	{/each}
</div>
