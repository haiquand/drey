<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '$lib/utils';

	interface Props {
		class?: string;
		children?: Snippet;
	}
	let { class: className = '', children }: Props = $props();
</script>

<div
	class={cn(
		'rounded-2xl border border-slate-200 bg-white shadow-sm dark:border-slate-800 dark:bg-slate-900',
		className
	)}
>
	{@render children?.()}
</div>
