<script lang="ts">
	import type { HTMLInputAttributes } from 'svelte/elements';
	import { Input as UIInput } from '$lib/components/ui/input';
	import { cn } from '$lib/utils';

	interface Props extends Omit<HTMLInputAttributes, 'value'> {
		class?: string;
		value?: string;
	}
	let { class: className = '', value = $bindable(''), ...rest }: Props = $props();
	const uiProps = $derived(rest as unknown as Record<string, unknown>);
</script>

<UIInput
	bind:value
	class={cn(
		'h-10 rounded-full border-input bg-transparent px-4 text-sm shadow-xs outline-none transition placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 dark:bg-input/30',
		className
	)}
	{...uiProps}
/>
