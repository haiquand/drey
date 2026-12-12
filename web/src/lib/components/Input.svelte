<script lang="ts">
	import type { HTMLInputAttributes } from 'svelte/elements';
	import { cn } from '$lib/utils';

	interface Props extends Omit<HTMLInputAttributes, 'value'> {
		class?: string;
		value?: string;
	}
	let { class: className = '', value = $bindable(''), ...rest }: Props = $props();
</script>

<input
	bind:value
	class={cn(
		'h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500',
		className
	)}
	{...rest}
/>
