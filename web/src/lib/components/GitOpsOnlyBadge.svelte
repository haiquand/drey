<script lang="ts">
	import LockIcon from '@lucide/svelte/icons/lock';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		class?: string;
	}

	let { class: className = '' }: Props = $props();
</script>

<span
	data-testid="gitops-only-badge"
	class={cn(
		'inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-zinc-300 bg-zinc-100 px-2.5 py-0.5 text-[11px] font-medium text-zinc-700 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300',
		className
	)}
>
	<LockIcon class="size-3" aria-hidden="true" />
	{i18n.t('gitopsOnly.badge')}
</span>
