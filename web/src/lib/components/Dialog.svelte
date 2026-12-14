<script lang="ts">
	import { Dialog as DialogPrimitive } from 'bits-ui';
	import type { Snippet } from 'svelte';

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
</script>

<DialogPrimitive.Root bind:open>
	<DialogPrimitive.Portal>
		<DialogPrimitive.Overlay class="fixed inset-0 z-50 bg-slate-950/60 backdrop-blur-sm" />
		<DialogPrimitive.Content
			class="fixed left-1/2 top-1/2 z-50 w-[calc(100%-2rem)] {maxWidth} -translate-x-1/2 -translate-y-1/2 rounded-2xl border border-slate-200 bg-white p-6 text-slate-900 shadow-xl outline-none dark:border-slate-800 dark:bg-slate-900 dark:text-slate-100"
		>
			<DialogPrimitive.Title class="text-lg font-semibold">{title}</DialogPrimitive.Title>
			{#if description}
				<DialogPrimitive.Description class="mt-1 text-sm text-slate-500 dark:text-slate-400">
					{description}
				</DialogPrimitive.Description>
			{/if}
			{#if children}<div class="mt-4 text-sm text-slate-600 dark:text-slate-300">{@render children()}</div>{/if}
			<div class="mt-6 flex justify-end">
				<DialogPrimitive.Close
					class="rounded-lg bg-slate-100 px-4 py-2 text-sm font-medium hover:bg-slate-200 dark:bg-slate-800 dark:hover:bg-slate-700"
				>
					Close
				</DialogPrimitive.Close>
			</div>
		</DialogPrimitive.Content>
	</DialogPrimitive.Portal>
</DialogPrimitive.Root>
