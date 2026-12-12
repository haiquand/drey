<script lang="ts">
	import type { Snippet } from 'svelte';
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
		muted: 'bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300',
		danger: 'bg-rose-50 text-rose-700 dark:bg-rose-500/10 dark:text-rose-300'
	};
</script>

<span
	class={cn(
		'inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-medium',
		variants[variant],
		className
	)}
>
	{@render children?.()}
</span>
