<script lang="ts">
	import { i18n } from '$lib/i18n/index.svelte';
	import { jobRunTone, runStatusKey } from '$lib/jobs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		status?: string | null;
		class?: string;
	}

	let { status = '', class: className = '' }: Props = $props();

	const tone = $derived(jobRunTone(status));
	const label = $derived(i18n.t(runStatusKey(status)));
	const toneClass = $derived.by(() => {
		switch (tone) {
			case 'success':
				return 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300';
			case 'warning':
				return 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300';
			case 'danger':
				return 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/40 dark:text-rose-300';
			case 'neutral':
				return 'border-zinc-300 bg-zinc-100 text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200';
			default:
				return 'border-border bg-muted text-muted-foreground';
		}
	});
	const dotClass = $derived.by(() => {
		switch (tone) {
			case 'success':
				return 'bg-emerald-500';
			case 'warning':
				return 'bg-amber-500';
			case 'danger':
				return 'bg-rose-500';
			case 'neutral':
				return 'bg-zinc-500 dark:bg-zinc-300';
			default:
				return 'bg-muted-foreground/60';
		}
	});
</script>

<span
	class={cn(
		'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium',
		toneClass,
		className
	)}
	data-job-status={status || 'never'}
>
	<span class={cn('size-1.5 rounded-full', dotClass)} aria-hidden="true"></span>
	{label}
</span>
