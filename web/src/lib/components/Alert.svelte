<script lang="ts">
	import type { Snippet } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { cn } from '$lib/utils';

	type Variant = 'info' | 'error' | 'warning' | 'success';

	interface Props {
		variant?: Variant;
		title?: string;
		class?: string;
		children?: Snippet;
	}
	let { variant = 'info', title, class: className = '', children }: Props = $props();

	// Thin compatibility wrapper over the shadcn-svelte Alert primitive.
	const variants: Record<Variant, string> = {
		info: 'border-sky-200 bg-sky-50 text-sky-900 dark:border-sky-500/30 dark:bg-sky-500/10 dark:text-sky-200',
		error:
			'border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-200',
		warning:
			'border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200',
		success:
			'border-emerald-200 bg-emerald-50 text-emerald-900 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200'
	};
</script>

<Alert.Root
	variant={variant === 'error' ? 'destructive' : 'default'}
	class={cn('rounded-2xl', variants[variant], className)}
>
	{#if title}
		<Alert.Title class="font-semibold">{title}</Alert.Title>
	{/if}
	{#if children}
		<Alert.Description class={cn('text-inherit', title && 'mt-1')}>
			{@render children()}
		</Alert.Description>
	{/if}
</Alert.Root>
