<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import EntityYamlDialog from '$lib/components/EntityYamlDialog.svelte';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { createSourcesApi } from '$lib/sources/client';
	import {
		describeError,
		sortSources,
		sourceToCanonicalYaml,
		type Source,
		type SourceBackupRef
	} from '$lib/sources/flow';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	const api = createSourcesApi();
	const syncClient = createSyncsApi();

	let loading = $state(true);
	let error = $state<string | null>(null);
	let sources = $state<Source[]>([]);
	let backups = $state<SourceBackupRef[]>([]);

	let yamlDialogOpen = $state(false);
	let yamlDialogMode = $state<'view' | 'edit' | 'import'>('import');
	let yamlTarget = $state<Source | null>(null);
	let detachOpen = $state(false);
	let detachTarget = $state<Source | null>(null);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);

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
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		error = null;
		try {
			const [sourceList, backupList] = await Promise.all([api.listSources(), api.listBackups()]);
			sources = sortSources(sourceList);
			backups = backupList;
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

	function openImportYaml(): void {
		error = null;
		yamlTarget = null;
		yamlDialogMode = 'import';
		yamlDialogOpen = true;
	}

	function openYaml(source: Source, mode: 'view' | 'edit'): void {
		error = null;
		yamlTarget = source;
		yamlDialogMode = mode;
		yamlDialogOpen = true;
	}

	async function refreshAfterYaml(): Promise<void> {
		await load();
	}

	function requestDetach(source: Source): void {
		detachError = null;
		detachTarget = source;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!detachTarget) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachSource(detachTarget.id);
			toast.success(i18n.t('sources.toast.detached', { name: detachTarget.name }));
			detachTarget = null;
			detachOpen = false;
			await load();
		} catch (caught) {
			detachError = describeSyncError(caught);
		} finally {
			detachBusy = false;
		}
	}

	async function copySourceYaml(source: Source): Promise<void> {
		try {
			await navigator.clipboard.writeText(sourceToCanonicalYaml(source));
			toast.success(i18n.t('sources.toast.copiedYaml'));
		} catch {
			toast.error(i18n.t('sources.toast.copyFailed'));
		}
	}
</script>

<div class="space-y-5">
	<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('sources.list.title')}</h1>
			<p class="mt-1 max-w-2xl text-sm text-muted-foreground">
				{i18n.t('sources.list.subtitle')}
			</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button variant="outline" aria-label="Import YAML" onclick={openImportYaml}>{i18n.t('sources.list.importYaml')}</Button>
			<Button onclick={openCreate}>
				<PlusIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('sources.list.newSource')}
			</Button>
		</div>
	</div>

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
						<Table.Head class="pr-6 text-right">{i18n.t('sources.list.colActions')}</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#if loading}
						{#each Array(4) as _, index (index)}
							<Table.Row>
								<Table.Cell class="pl-6"><Skeleton class="h-4 w-32 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-48 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-24 rounded-full" /></Table.Cell>
								<Table.Cell class="pr-6"><Skeleton class="ml-auto h-8 w-36 rounded-full" /></Table.Cell>
							</Table.Row>
						{/each}
					{:else if sources.length === 0}
						<Table.Row>
							<Table.Cell colspan={4} class="py-12 text-center">
								<p class="text-sm font-medium">{i18n.t('sources.list.emptyTitle')}</p>
								<p class="mt-1 text-sm text-muted-foreground">
									{i18n.t('sources.list.emptyDescription')}
								</p>
								<Button size="sm" class="mt-4" onclick={openCreate}>
									{i18n.t('sources.list.newSource')}
								</Button>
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
										{#if isGitManaged(source.managed_by)}
											<Badge variant="secondary" title={gitManagedTitle(source.managed_by)}>
												<LockIcon class="size-3" aria-hidden="true" />
												{i18n.t('sources.badge.yaml')}
											</Badge>
										{/if}
										<ManagedByBadge managedBy={source.managed_by} />
									</div>
									<div class="mt-1 text-xs text-muted-foreground">
										{#if usedBy.length > 0}
											{i18n.t('sources.list.usedByShort', { n: usedBy.length })}:
											<span class="font-medium">
												{usedBy.map((backup) => backup.name).join(', ')}
											</span>
										{:else}
											{i18n.t('sources.list.unused')}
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
								<Table.Cell class="pr-6 text-right" onclick={(event) => event.stopPropagation()}>
									<div class="flex flex-wrap justify-end gap-1.5">
										<Button variant="outline" size="sm" aria-label="View YAML" onclick={() => openYaml(source, 'view')}>
											{i18n.t('sources.list.viewYaml')}
										</Button>
										<Button
											variant="outline"
											size="sm"
											disabled={isGitManaged(source.managed_by)}
											title={isGitManaged(source.managed_by)
												? gitManagedTitle(source.managed_by)
												: i18n.t('sources.list.editYaml')}
											aria-label="Edit YAML"
							onclick={() => openYaml(source, 'edit')}
										>
											{i18n.t('sources.list.editYaml')}
										</Button>
										{#if isGitManaged(source.managed_by)}
											<Button variant="secondary" size="sm" onclick={() => requestDetach(source)}>
												{i18n.t('sources.list.detach')}
											</Button>
										{/if}
										<Button
											variant="ghost"
											size="sm"
											class={cn('px-2')}
											title={i18n.t('sources.list.copyYaml')}
											aria-label={i18n.t('sources.list.copyYaml')}
											onclick={() => void copySourceYaml(source)}
										>
											{i18n.t('common.copy')}
										</Button>
									</div>
								</Table.Cell>
							</Table.Row>
						{/each}
					{/if}
				</Table.Body>
			</Table.Root>
		</div>
	</div>
</div>

<EntityYamlDialog
	bind:open={yamlDialogOpen}
	mode={yamlDialogMode}
	kind="sources"
	entityId={yamlTarget?.id ?? null}
	entityName={yamlTarget?.name ?? null}
	onSaved={refreshAfterYaml}
/>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="source"
	entityName={detachTarget?.name ?? ''}
	managedBy={detachTarget?.managed_by ?? ''}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
/>
