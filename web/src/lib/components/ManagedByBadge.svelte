<script lang="ts">
	import LockIcon from '@lucide/svelte/icons/lock';
	import { Badge } from '$lib/components/ui/badge';
	import { gitManagedTitle, gitSyncOwnerName, isGitManaged } from '$lib/syncs/flow';

	interface Props {
		managedBy: string | null | undefined;
		class?: string;
	}

	let { managedBy, class: className = '' }: Props = $props();

	const managed = $derived(isGitManaged(managedBy));
	const owner = $derived(gitSyncOwnerName(managedBy));
	const title = $derived(gitManagedTitle(managedBy));
</script>

{#if managed}
	<span class={className} title={title}>
		<Badge variant="outline" class="gap-1 border-transparent bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300">
			<LockIcon class="h-3 w-3 shrink-0" aria-hidden="true" />
			<span class="font-mono">git:{owner || 'unknown'}</span>
		</Badge>
	</span>
{/if}
