<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		createSyncsState,
		formatSyncTimestamp,
		lastPlanFromSync,
		loadSyncs,
		planSync,
		type GitSync,
		type SyncsState
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';
	import CommitShaPill from './CommitShaPill.svelte';
	import SyncStatusPill from './SyncStatusPill.svelte';

	const api = createSyncsApi();
	const syncState = $state<SyncsState>(createSyncsState());

	onMount(() => {
		void loadSyncs(syncState, api);
	});

	function openDetail(sync: GitSync): void {
		void goto(`/gitops/${encodeURIComponent(sync.id)}`);
	}

	function scanPathsLabel(sync: GitSync): string {
		const paths = (sync.scan_paths ?? []).filter((path) => path.trim() !== '');
		return paths.length > 0 ? paths.join(', ') : '.';
	}

	function autoApplyLabel(sync: GitSync): string {
		if (!sync.auto_apply) return i18n.t('gitops.list.auto.manual');
		return sync.auto_apply_deletes
			? i18n.t('gitops.list.auto.autoDeletes')
			: i18n.t('gitops.list.auto.auto');
	}

	function rowAccentStyle(sync: GitSync): string {
		const plan = lastPlanFromSync(sync);
		const status = (sync.last_status ?? '').trim().toLowerCase();
		if (status === 'failed' || status === 'conflict' || plan?.has_conflicts) {
			return 'box-shadow: inset 3px 0 0 #e11d48;';
		}
		if (sync.applying || status === 'pending_approval' || status === 'pending') {
			return 'box-shadow: inset 3px 0 0 #d97706;';
		}
		return '';
	}

	function lastUpdated(sync: GitSync): string {
		return formatSyncTimestamp(sync.last_synced_at ?? sync.updated_at);
	}

	function lastUpdatedTooltip(sync: GitSync): string {
		const value = sync.last_synced_at ?? sync.updated_at;
		return value ? preferences.formatTooltip(value) : '';
	}

	async function refreshSync(sync: GitSync): Promise<void> {
		syncState.error = null;
		syncState.notice = null;
		const plan = await planSync(syncState, api, sync.id);
		if (plan) {
			toast.success(i18n.t('gitops.list.planDone', { name: sync.name }));
		} else {
			toast.error(syncState.planError ?? i18n.t('gitops.list.planFailed'));
		}
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('gitops.list.title')}</h1>
			<p class="mt-1.5 max-w-2xl text-sm text-muted-foreground">
				{i18n.t('gitops.list.subtitle')}
			</p>
		</div>
		<Button href="/gitops/new" class="rounded-full">
			<PlusIcon class="size-3.5" aria-hidden="true" />
			{i18n.t('gitops.list.newSync')}
		</Button>
	</div>

	{#if syncState.error}
		<Alert.Root variant="destructive" class="rounded-2xl">
			<Alert.Title>{i18n.t('gitops.list.planFailed')}</Alert.Title>
			<Alert.Description>{syncState.error}</Alert.Description>
		</Alert.Root>
	{/if}

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		<Table.Root class="min-w-[820px]">
			<Table.Header>
				<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
					<Table.Head class="pl-6">{i18n.t('gitops.list.columns.sync')}</Table.Head>
					<Table.Head>{i18n.t('gitops.list.columns.appliedCommit')}</Table.Head>
					<Table.Head>{i18n.t('gitops.list.columns.lastUpdated')}</Table.Head>
					<Table.Head>{i18n.t('gitops.list.columns.autoApply')}</Table.Head>
					<Table.Head class="pr-6 text-right">
						{i18n.t('gitops.list.columns.refresh')}
					</Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#if syncState.loading && syncState.syncs.length === 0}
					{#each Array(4) as _, index (index)}
						<Table.Row>
							<Table.Cell class="pl-6">
								<Skeleton class="h-4 w-36 rounded-full" />
								<Skeleton class="mt-2 h-3 w-64 rounded-full" />
							</Table.Cell>
							<Table.Cell><Skeleton class="h-5 w-28 rounded-full" /></Table.Cell>
							<Table.Cell><Skeleton class="h-4 w-24 rounded-full" /></Table.Cell>
							<Table.Cell><Skeleton class="h-5 w-20 rounded-full" /></Table.Cell>
							<Table.Cell class="pr-6 text-right">
								<Skeleton class="ml-auto size-8 rounded-full" />
							</Table.Cell>
						</Table.Row>
					{/each}
				{:else if syncState.syncs.length === 0}
					<Table.Row>
						<Table.Cell colspan={5} class="px-6 py-14 text-center">
							<p class="text-sm font-medium">{i18n.t('gitops.list.emptyTitle')}</p>
							<p class="mx-auto mt-1 max-w-md text-sm text-muted-foreground">
								{i18n.t('gitops.list.emptyDescription')}
							</p>
							<Button href="/gitops/new" size="sm" class="mt-4 rounded-full">
								<PlusIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('gitops.list.newSync')}
							</Button>
						</Table.Cell>
					</Table.Row>
				{:else}
					{#each syncState.syncs as sync (sync.id)}
						{@const plan = lastPlanFromSync(sync)}
						{@const planning = syncState.planningId === sync.id}
						<Table.Row
							class="cursor-pointer align-top hover:bg-muted/40"
							style={rowAccentStyle(sync)}
							onclick={() => openDetail(sync)}
						>
							<Table.Cell class="min-w-[280px] whitespace-normal py-3.5 pl-6 pr-4 align-top">
								<div class="flex flex-wrap items-center gap-2">
									<span class="text-sm font-semibold">{sync.name}</span>
									<SyncStatusPill {sync} />
								</div>
								<p class="mt-1 max-w-[460px] truncate font-mono text-[11px] text-muted-foreground">
									{sync.repo_url} · {sync.branch} · {scanPathsLabel(sync)}
								</p>
								{#if sync.last_error}
									<p
										class="mt-1 max-w-[460px] truncate text-[11px] text-rose-600 dark:text-rose-400"
										title={sync.last_error}
									>
										{sync.last_error}
									</p>
								{/if}
							</Table.Cell>
							<Table.Cell class="whitespace-normal py-3.5 pr-4 align-top">
								<CommitShaPill
									{sync}
									{plan}
									showOutsideHint
									class="max-w-[300px]"
								/>
							</Table.Cell>
							<Table.Cell
								class="whitespace-nowrap py-3.5 pr-4 align-top text-xs tabular-nums text-muted-foreground"
								title={lastUpdatedTooltip(sync)}
							>
								{lastUpdated(sync)}
							</Table.Cell>
							<Table.Cell class="whitespace-nowrap py-3.5 pr-4 align-top">
								<Badge
									variant="outline"
									class={cn(
										'rounded-full text-[11px] font-medium',
										sync.auto_apply
											? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300'
											: 'border-border bg-muted/50 text-muted-foreground'
									)}
								>
									{autoApplyLabel(sync)}
								</Badge>
							</Table.Cell>
							<Table.Cell class="py-3.5 pr-6 text-right align-top">
								<Tooltip.Root>
									<Tooltip.Trigger>
										{#snippet child({ props })}
											<Button
												{...props}
												type="button"
												variant="outline"
												size="icon-sm"
												class="rounded-full bg-card"
												disabled={sync.applying || planning}
												aria-label={i18n.t('gitops.list.refreshLabel', { name: sync.name })}
												onclick={(event) => {
													event.stopPropagation();
													void refreshSync(sync);
												}}
											>
												<RefreshCwIcon
													class={cn('size-3.5', planning && 'animate-spin')}
													aria-hidden="true"
												/>
											</Button>
										{/snippet}
									</Tooltip.Trigger>
									<Tooltip.Content>{i18n.t('gitops.list.columns.refresh')}</Tooltip.Content>
								</Tooltip.Root>
							</Table.Cell>
						</Table.Row>
					{/each}
				{/if}
			</Table.Body>
		</Table.Root>
	</div>
</div>
