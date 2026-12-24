<script lang="ts">
	import { i18n } from '$lib/i18n/index.svelte';
	import { activityRunStatusMeta } from './activity';
	import { cn } from '$lib/utils';

	let { status, class: className = '' }: { status: string; class?: string } = $props();

	const meta = $derived(activityRunStatusMeta(status));
	const toneClass = $derived.by(() => {
		switch (meta.tone) {
			case 'success':
				return { dot: 'bg-emerald-500', text: 'text-emerald-600 dark:text-emerald-400' };
			case 'warning':
				return { dot: 'bg-amber-500', text: 'text-amber-600 dark:text-amber-400' };
			case 'danger':
				return { dot: 'bg-rose-500', text: 'text-rose-600 dark:text-rose-400' };
			case 'running':
				return { dot: 'bg-sky-500', text: 'text-sky-600 dark:text-sky-400' };
			case 'waiting':
				return { dot: 'bg-amber-500', text: 'text-amber-600 dark:text-amber-400' };
			default:
				return { dot: 'bg-zinc-400', text: 'text-muted-foreground' };
		}
	});
</script>

<span class={cn('inline-flex items-center gap-1.5 whitespace-nowrap', className)}>
	<span
		class={cn('size-2 shrink-0 rounded-full', toneClass.dot, meta.pulse && 'animate-pulse')}
		aria-hidden="true"
	></span>
	<span class={cn('text-[11px] font-medium', toneClass.text)}>
		{i18n.t(meta.labelKey)}
	</span>
</span>
