<script lang="ts">
	import DatabaseIcon from '@lucide/svelte/icons/database';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import ArchiveIcon from '@lucide/svelte/icons/archive';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		owner: string;
		repositories: string[];
		sources: string[];
		backups: string[];
	}

	let { owner, repositories, sources, backups }: Props = $props();

	const groups = $derived([
		{
			key: 'repositories',
			label: i18n.t('gitops.detail.groupRepositories'),
			href: '/repositories',
			names: repositories,
			icon: DatabaseIcon
		},
		{
			key: 'sources',
			label: i18n.t('gitops.detail.groupSources'),
			href: '/sources',
			names: sources,
			icon: FolderIcon
		},
		{
			key: 'backups',
			label: i18n.t('gitops.detail.groupBackups'),
			href: '/backups',
			names: backups,
			icon: ArchiveIcon
		}
	]);
</script>

<div class="space-y-5 rounded-2xl border border-border bg-card p-5 shadow-xs">
	<div>
		<h2 class="text-sm font-semibold">{i18n.t('gitops.detail.managedTitle')}</h2>
		<p class="mt-1 text-xs text-muted-foreground">
			{i18n.t('gitops.detail.managedDescription', { owner })}
		</p>
	</div>

	<div class="grid grid-cols-1 gap-4 md:grid-cols-3">
		{#each groups as group (group.key)}
			<div class="space-y-3 rounded-2xl border border-border bg-muted/25 p-4">
				<div class="flex items-center justify-between gap-2">
					<span class="flex items-center gap-2 text-xs font-semibold">
						<group.icon class="size-3.5 text-muted-foreground" aria-hidden="true" />
						{group.label}
					</span>
					<Badge variant="outline" class="rounded-full tabular-nums text-[10px]">
						{group.names.length}
					</Badge>
				</div>
				{#if group.names.length === 0}
					<p class="text-xs text-muted-foreground">{i18n.t('gitops.detail.groupEmpty')}</p>
				{:else}
					<div class="flex flex-wrap gap-1.5">
						{#each group.names as name (name)}
							<a
								href={group.href}
								class="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2.5 py-0.5 font-mono text-[11px] font-medium transition-colors hover:bg-muted"
							>
								{name}
								<ArrowUpRightIcon class="size-2.5 text-muted-foreground" aria-hidden="true" />
							</a>
						{/each}
					</div>
				{/if}
			</div>
		{/each}
	</div>
</div>
