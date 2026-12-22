<script lang="ts">
	import LockIcon from '@lucide/svelte/icons/lock';
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';

	let { label, class: className = '' }: { label?: string; class?: string } = $props();
</script>

<Badge
	variant="outline"
	class={cn(
		'gap-1 rounded-full border-zinc-300 bg-zinc-100/80 px-2 py-0.5 text-[10px] font-medium text-zinc-600 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300',
		className
	)}
>
	<LockIcon class="size-2.5" aria-hidden="true" />
	<span>{label ?? i18n.t('backups.list.gitopsBadge')}</span>
</Badge>
