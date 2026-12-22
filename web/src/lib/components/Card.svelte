<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Card as UICard } from '$lib/components/ui/card';
	import { cn } from '$lib/utils';

	interface Props {
		class?: string;
		children?: Snippet;
	}
	let { class: className = '', children }: Props = $props();
</script>

<UICard class={cn('gap-0 rounded-2xl', className)}>
	{@render children?.()}
</UICard>
