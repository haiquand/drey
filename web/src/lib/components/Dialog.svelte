<script lang="ts">
	import type { Snippet } from 'svelte';
	import * as DialogUI from '$lib/components/ui/dialog';
	import { Button } from '$lib/components/ui/button';
	import { cn } from '$lib/utils';

	interface Props {
		open?: boolean;
		title: string;
		description?: string;
		maxWidth?: string;
		children?: Snippet;
	}
	let {
		open = $bindable(false),
		title,
		description,
		maxWidth = 'max-w-lg',
		children
	}: Props = $props();

	const WIDTH_MAP: Record<string, string> = {
		'max-w-md': '28rem',
		'max-w-lg': '32rem',
		'max-w-xl': '36rem',
		'max-w-2xl': '42rem',
		'max-w-3xl': '48rem',
		'max-w-4xl': '56rem',
		'max-w-5xl': '64rem'
	};

	const maxWidthStyle = $derived(
		`max-width: min(calc(100vw - 2rem), ${WIDTH_MAP[maxWidth] ?? '32rem'})`
	);
</script>

<DialogUI.Root bind:open>
	<DialogUI.Content class={cn('rounded-3xl')} style={maxWidthStyle}>
		<DialogUI.Header>
			<DialogUI.Title class="text-lg font-semibold">{title}</DialogUI.Title>
			{#if description}
				<DialogUI.Description>
					{description}
				</DialogUI.Description>
			{/if}
		</DialogUI.Header>
		{#if children}
			<div class="text-sm text-muted-foreground">{@render children()}</div>
		{/if}
		<div class="flex justify-end">
			<Button variant="secondary" size="sm" class="rounded-full" onclick={() => (open = false)}>
				Close
			</Button>
		</div>
	</DialogUI.Content>
</DialogUI.Root>
