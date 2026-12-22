<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Badge as UIBadge } from '$lib/components/ui/badge';
	import { cn } from '$lib/utils';

	type Variant = 'default' | 'success' | 'warning' | 'muted' | 'danger';

	interface Props {
		variant?: Variant;
		class?: string;
		children?: Snippet;
	}
	let { variant = 'default', class: className = '', children }: Props = $props();

	const variants: Record<Variant, string> = {
		default: 'bg-indigo-50 text-indigo-700 dark:bg-indigo-500/10 dark:text-indigo-300',
		success: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300',
		warning: 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300',
		muted: 'bg-muted text-muted-foreground',
		danger: 'bg-rose-50 text-rose-700 dark:bg-rose-500/10 dark:text-rose-300'
	};
</script>

<UIBadge variant="outline" class={cn('rounded-full border-transparent', variants[variant], className)}>
	{@render children?.()}
</UIBadge>
