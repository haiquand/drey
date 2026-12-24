<script lang="ts">
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { MessageKey } from '$lib/i18n/en';
	import type { BackupDisplayStatus } from '$lib/backups/v3/model';
	import { cn } from '$lib/utils';

	let { status, class: className = '' }: { status: BackupDisplayStatus; class?: string } = $props();

	const styleMap: Record<BackupDisplayStatus, string> = {
		success:
			'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/50 dark:text-emerald-300',
		warning:
			'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/50 dark:text-amber-300',
		failed:
			'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/50 dark:text-rose-300',
		canceled:
			'border-zinc-200 bg-zinc-50 text-zinc-600 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300',
		interrupted:
			'border-orange-200 bg-orange-50 text-orange-700 dark:border-orange-800/60 dark:bg-orange-950/50 dark:text-orange-300',
		running:
			'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800/60 dark:bg-sky-950/50 dark:text-sky-300',
		paused:
			'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/50 dark:text-amber-300',
		idle: 'border-zinc-200 bg-zinc-50 text-zinc-600 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300'
	};

	const labelKeys: Record<BackupDisplayStatus, MessageKey> = {
		success: 'backups.list.status.success',
		warning: 'backups.list.status.warning',
		failed: 'backups.list.status.failed',
		canceled: 'backups.list.status.canceled',
		interrupted: 'backups.list.status.interrupted',
		running: 'backups.list.status.running',
		paused: 'backups.list.status.paused',
		idle: 'backups.list.status.idle'
	};

	const labelKey = $derived(labelKeys[status]);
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
