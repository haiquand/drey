<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import { createAgentsApi } from '$lib/agents/client';
	import type { Agent } from '$lib/agents/flow';
	import { i18n } from '$lib/i18n/index.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import GitOpsOnlyBanner from '$lib/components/GitOpsOnlyBanner.svelte';
	import { createSourcesApi } from '$lib/sources/client';
	import {
		describeError,
		resolveAgentName,
		sortSources,
		type Source,
		type SourceBackupRef
	} from '$lib/sources/flow';
	import { gitManagedTitle, isGitManaged } from '$lib/syncs/flow';

	const api = createSourcesApi();
	const agentsApi = createAgentsApi();

	let loading = $state(true);
	let error = $state<string | null>(null);
	let sources = $state<Source[]>([]);
	let backups = $state<SourceBackupRef[]>([]);
	let agents = $state<Agent[]>([]);
	const gitopsOnly = $derived(runtimeState.gitopsOnly);

	const usedByMap = $derived.by(() => {
		const map = new Map<string, SourceBackupRef[]>();
		for (const backup of backups) {
			const list = map.get(backup.source_id) ?? [];
			list.push(backup);
			map.set(backup.source_id, list);
		}
		return map;
	});

	onMount(() => {
		void runtimeState.ensureLoaded();
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		error = null;
		try {
			const [sourceList, backupList, agentList] = await Promise.all([
				api.listSources(),
				api.listBackups(),
				agentsApi.listAgents().catch(() => [] as Agent[])
			]);
			sources = sortSources(sourceList);
			backups = backupList;
			agents = agentList;
		} catch (caught) {
			error = describeError(caught);
		} finally {
			loading = false;
		}
	}

	function openCreate(): void {
		void goto('/sources/new');
	}

	function openDetail(source: Source): void {
		void goto(`/sources/${encodeURIComponent(source.id)}`);
	}

</script>

<div class="space-y-5">
	<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
		<div>
			<div class="flex flex-wrap items-center gap-2.5">
				<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('sources.list.title')}</h1>
				{#if gitopsOnly}
					<GitOpsOnlyBadge />
				{/if}
			</div>
			<p class="mt-1 max-w-2xl text-sm text-muted-foreground">
				{i18n.t('sources.list.subtitle')}
			</p>
		</div>
		{#if !gitopsOnly}
			<div class="flex flex-wrap gap-2">
				<Button onclick={openCreate}>
					<PlusIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('sources.list.newSource')}
				</Button>
			</div>
		{/if}
	</div>

	{#if gitopsOnly}
		<GitOpsOnlyBanner />
	{/if}

	{#if error}
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('sources.list.errorTitle')}</Alert.Title>
			<Alert.Description>{error}</Alert.Description>
		</Alert.Root>
	{/if}

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		<div class="overflow-x-auto">
			<Table.Root>
				<Table.Header>
					<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
						<Table.Head class="pl-6">{i18n.t('sources.list.colSource')}</Table.Head>
						<Table.Head>{i18n.t('sources.list.colPaths')}</Table.Head>
						<Table.Head>{i18n.t('sources.list.colExcludes')}</Table.Head>
						<Table.Head class="pr-6">{i18n.t('sources.list.colUsedBy')}</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#if loading}
						{#each Array(4) as _, index (index)}
							<Table.Row>
								<Table.Cell class="pl-6"><Skeleton class="h-4 w-32 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-48 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-24 rounded-full" /></Table.Cell>
								<Table.Cell class="pr-6"><Skeleton class="h-6 w-28 rounded-full" /></Table.Cell>
							</Table.Row>
						{/each}
					{:else if sources.length === 0}
						<Table.Row>
							<Table.Cell colspan={4} class="py-12 text-center">
								<p class="text-sm font-medium">{i18n.t('sources.list.emptyTitle')}</p>
								<p class="mt-1 text-sm text-muted-foreground">
									{gitopsOnly
										? i18n.t('gitopsOnly.emptyHint')
										: i18n.t('sources.list.emptyDescription')}
								</p>
								{#if !gitopsOnly}
									<Button size="sm" class="mt-4" onclick={openCreate}>
										{i18n.t('sources.list.newSource')}
									</Button>
								{/if}
							</Table.Cell>
						</Table.Row>
					{:else}
						{#each sources as source (source.id)}
							{@const usedBy = usedByMap.get(source.id) ?? []}
							{@const firstPath = source.paths?.[0] ?? '—'}
							{@const extraPaths = Math.max(0, (source.paths?.length ?? 0) - 1)}
							<Table.Row
								class="cursor-pointer hover:bg-muted/40"
								onclick={() => openDetail(source)}
							>
								<Table.Cell class="pl-6">
									<div class="flex flex-wrap items-center gap-2">
										<span class="text-sm font-semibold">{source.name}</span>
										{#if source.agent_id}
											{@const hostLabel = resolveAgentName(source.agent_id, agents) || source.agent_id}
											<Badge variant="outline" class="font-mono text-[10px]">
												{hostLabel}
											</Badge>
										{/if}
										{#if isGitManaged(source.managed_by)}
											<Badge variant="secondary" title={gitManagedTitle(source.managed_by)}>
												<LockIcon class="size-3" aria-hidden="true" />
												{i18n.t('sources.badge.yaml')}
											</Badge>
										{/if}
									</div>
								</Table.Cell>
								<Table.Cell>
									<div class="flex flex-wrap items-center gap-1.5">
										<span class="font-mono text-xs text-foreground">{firstPath}</span>
										{#if extraPaths > 0}
											<Badge variant="outline" class="font-mono text-[10px]">+{extraPaths}</Badge>
										{/if}
									</div>
								</Table.Cell>
								<Table.Cell>
									{#if (source.excludes?.length ?? 0) > 0}
										<Badge variant="secondary" class="tabular-nums">
											{i18n.t('sources.list.rulesCount', { n: source.excludes.length })}
										</Badge>
									{:else}
										<span class="text-xs text-muted-foreground">{i18n.t('sources.list.noRules')}</span>
									{/if}
								</Table.Cell>
								<Table.Cell class="pr-6" onclick={(event) => event.stopPropagation()}>
									{#if usedBy.length > 0}
										<div class="flex flex-wrap gap-1.5">
											{#each usedBy as backup (backup.id)}
												<a
													href={`/backups/${encodeURIComponent(backup.id)}`}
													class="rounded-full border border-border bg-card px-2.5 py-0.5 text-[11px] font-medium transition-colors hover:bg-muted"
												>
													{backup.name}
												</a>
											{/each}
										</div>
									{:else}
										<span class="text-xs text-muted-foreground">{i18n.t('sources.list.unused')}</span>
									{/if}
								</Table.Cell>
							</Table.Row>
						{/each}
					{/if}
				</Table.Body>
			</Table.Root>
		</div>
	</div>
</div>
