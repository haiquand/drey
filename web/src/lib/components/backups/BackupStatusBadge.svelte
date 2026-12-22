<script lang="ts">
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { BackupDisplayStatus } from '$lib/backups/v3/model';
	import { cn } from '$lib/utils';

	let { status, class: className = '' }: { status: BackupDisplayStatus; class?: string } = $props();

	const styleMap: Record<BackupDisplayStatus, string> = {
		success:
			'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/50 dark:text-emerald-300',
		failed:
			'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/50 dark:text-rose-300',
		running:
			'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800/60 dark:bg-sky-950/50 dark:text-sky-300',
		paused:
			'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/50 dark:text-amber-300',
		idle: 'border-zinc-200 bg-zinc-50 text-zinc-600 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300'
	};

	const labelKey = $derived(
		status === 'success'
			? 'backups.list.status.success'
			: status === 'failed'
				? 'backups.list.status.failed'
				: status === 'running'
					? 'backups.list.status.running'
					: status === 'paused'
						? 'backups.list.status.paused'
						: 'backups.list.status.idle'
	);
</script>

<Badge
	variant="outline"
	class={cn('h-auto rounded-full px-2.5 py-0.5 text-[11px] font-medium', styleMap[status], className)}
>
	<i
		class={cn(
			'inline-block size-1.5 rounded-full bg-current',
			status === 'running' && 'animate-pulse'
		)}
		aria-hidden="true"
	></i>
	{i18n.t(labelKey)}
</Badge>
