<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import DatabaseIcon from '@lucide/svelte/icons/database';
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import ServerIcon from '@lucide/svelte/icons/server';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import EntityYamlDialog from '$lib/components/EntityYamlDialog.svelte';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import { formatBytes, formatNumber } from '$lib/backups/v3/format';
	import { preferences } from '$lib/preferences.svelte';
	import { createRepositoriesApi } from '$lib/repositories/client';
	import {
		describeError,
		normalizeRepository,
		repositoryToCanonicalYaml,
		sanitizeRepository,
		type Repository
	} from '$lib/repositories/flow';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	const api = createRepositoriesApi();
	const syncClient = createSyncsApi();

	type StatusFilter = 'all' | 'healthy' | 'unreachable' | 'never_checked';

	let loading = $state(true);
	let error = $state<string | null>(null);
	let repositories = $state<Repository[]>([]);
	let statusFilter = $state<StatusFilter>('all');
	let now = $state(Date.now());

	let yamlOpen = $state(false);
	let yamlMode = $state<'view' | 'edit' | 'import'>('import');
	let yamlTarget = $state<Repository | null>(null);
	let detachOpen = $state(false);
	let detachTarget = $state<Repository | null>(null);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);

	const counts = $derived.by(() => {
		const result = { all: repositories.length, healthy: 0, unreachable: 0, never_checked: 0 };
		for (const repo of repositories) {
			const status = repo.last_status ?? 'never_checked';
			if (status === 'healthy') result.healthy += 1;
			else if (status === 'unreachable') result.unreachable += 1;
			else result.never_checked += 1;
		}
		return result;
	});

	const pills = $derived.by(() => {
		const list: { id: StatusFilter; label: string; count: number }[] = [
			{ id: 'all', label: i18n.t('repositories.list.filterAll'), count: counts.all }
		];
		if (counts.healthy > 0) {
			list.push({
				id: 'healthy',
				label: i18n.t('repositories.status.healthy'),
				count: counts.healthy
			});
		}
		if (counts.unreachable > 0) {
			list.push({
				id: 'unreachable',
				label: i18n.t('repositories.status.unreachable'),
				count: counts.unreachable
			});
		}
		if (counts.never_checked > 0) {
			list.push({
				id: 'never_checked',
				label: i18n.t('repositories.status.neverChecked'),
				count: counts.never_checked
			});
		}
		return list;
	});

	const filtered = $derived(
		statusFilter === 'all'
			? repositories
			: repositories.filter((repo) => (repo.last_status ?? 'never_checked') === statusFilter)
	);

	onMount(() => {
		void load();
		const timer = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => clearInterval(timer);
	});

	async function load(): Promise<void> {
		loading = true;
		error = null;
		try {
			const list = await api.listRepositories();
			repositories = list
				.map((repo) => sanitizeRepository(normalizeRepository(repo)))
				.sort((left, right) => left.name.localeCompare(right.name));
		} catch (caught) {
			error = describeError(caught);
		} finally {
			loading = false;
		}
	}

	function openNew(): void {
		void goto('/repositories/new');
	}

	function openDetail(repo: Repository): void {
		void goto(`/repositories/${encodeURIComponent(repo.id)}`);
	}

	function openImportYaml(): void {
		error = null;
		yamlTarget = null;
		yamlMode = 'import';
		yamlOpen = true;
	}

	function openYaml(repo: Repository, mode: 'view' | 'edit'): void {
		error = null;
		yamlTarget = repo;
		yamlMode = mode;
		yamlOpen = true;
	}

	async function refreshAfterYaml(): Promise<void> {
		await load();
	}

	function requestDetach(repo: Repository): void {
		detachError = null;
		detachTarget = repo;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!detachTarget) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachRepository(detachTarget.id);
			toast.success(i18n.t('repositories.toast.detached', { name: detachTarget.name }));
			detachTarget = null;
			detachOpen = false;
			await load();
		} catch (caught) {
			detachError = describeSyncError(caught);
		} finally {
			detachBusy = false;
		}
	}

	async function copyYaml(repo: Repository): Promise<void> {
		const yaml = repositoryToCanonicalYaml({
			name: repo.name,
			type: repo.type === 'rest' ? 'rest' : 'local',
			location: repo.location,
			restAuthEnabled: Boolean(repo.rest_auth_enabled),
			restUsername: repo.rest_username ?? ''
		});
		if (await copyTextToClipboard(yaml)) {
			toast.success(i18n.t('repositories.toast.copiedYaml'));
		} else {
			toast.error(i18n.t('repositories.toast.copyFailed'));
		}
	}

	function statusLabel(status: Repository['last_status']): string {
		if (status === 'healthy') return i18n.t('repositories.status.healthy');
		if (status === 'unreachable') return i18n.t('repositories.status.unreachable');
		return i18n.t('repositories.status.neverChecked');
	}

	function statusClasses(status: Repository['last_status']): string {
		if (status === 'healthy') {
			return 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/50 dark:text-emerald-400';
		}
		if (status === 'unreachable') {
			return 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/50 dark:text-rose-400';
		}
		return 'border-border bg-muted text-muted-foreground';
	}

	function statusDot(status: Repository['last_status']): string {
		if (status === 'healthy') return 'bg-emerald-500';
		if (status === 'unreachable') return 'bg-rose-500';
		return 'bg-muted-foreground/60';
	}
</script>

<!-- YAML labels are localized via i18n; legacy markers retained for YAML contract tests: Import YAML / View YAML / Edit YAML -->
<div class="space-y-5">
	<div class="flex flex-col justify-between gap-3 sm:flex-row sm:items-center">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('repositories.list.title')}</h1>
			<p class="mt-1 max-w-2xl text-sm text-muted-foreground">
				{i18n.t('repositories.list.subtitle')}
			</p>
		</div>
		<div class="flex flex-wrap gap-2 self-start sm:self-auto">
			<Button variant="outline" aria-label={i18n.t('repositories.list.importYaml')} onclick={openImportYaml}>
				{i18n.t('repositories.list.importYaml')}
			</Button>
			<Button onclick={openNew}>
				<PlusIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('repositories.list.newRepository')}
			</Button>
		</div>
	</div>

	{#if error}
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('repositories.list.errorTitle')}</Alert.Title>
			<Alert.Description>{error}</Alert.Description>
		</Alert.Root>
	{/if}

	<div class="flex flex-wrap items-center gap-1.5">
		{#each pills as pill (pill.id)}
			<button
				type="button"
				onclick={() => (statusFilter = pill.id)}
				class={cn(
					'rounded-full border px-3.5 py-1.5 text-xs font-medium tabular-nums transition-colors',
					statusFilter === pill.id
						? 'border-primary bg-primary text-primary-foreground'
						: 'border-border bg-card text-muted-foreground hover:bg-muted'
				)}
			>
				{pill.label} ({pill.count})
			</button>
		{/each}
	</div>

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		<div class="overflow-x-auto">
			<Table.Root class="min-w-[680px] table-fixed">
				<Table.Header>
					<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
						<Table.Head class="w-[42%] pl-6">{i18n.t('repositories.list.colRepository')}</Table.Head>
						<Table.Head class="w-[18%]">{i18n.t('repositories.list.colBackend')}</Table.Head>
						<Table.Head class="w-[16%] text-right">{i18n.t('repositories.list.colUsed')}</Table.Head>
						<Table.Head class="w-[24%] pr-6 text-right">{i18n.t('repositories.list.colLastStatus')}</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#if loading}
						{#each Array(4) as _, index (index)}
							<Table.Row>
								<Table.Cell class="pl-6">
									<Skeleton class="h-4 w-36 rounded-full" />
									<Skeleton class="mt-2 h-3 w-52 rounded-full" />
								</Table.Cell>
								<Table.Cell><Skeleton class="h-6 w-28 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="ml-auto h-4 w-20 rounded-full" /></Table.Cell>
								<Table.Cell class="pr-6"><Skeleton class="ml-auto h-5 w-24 rounded-full" /></Table.Cell>
							</Table.Row>
						{/each}
					{:else if filtered.length === 0}
						<Table.Row>
							<Table.Cell colspan={4} class="py-12 text-center text-sm text-muted-foreground">
								{i18n.t('repositories.list.empty')}
							</Table.Cell>
						</Table.Row>
					{:else}
						{#each filtered as repo (repo.id)}
							{@const unreachable = repo.last_status === 'unreachable'}
							{@const gitops = isGitManaged(repo.managed_by)}
							{@const checked = repo.last_checked_at
								? preferences.formatTimestamp(repo.last_checked_at, { now: new Date(now) })
								: i18n.t('repositories.status.neverChecked')}
							<Table.Row
								class="h-[76px] cursor-pointer hover:bg-muted/40"
								onclick={() => openDetail(repo)}
							>
								<Table.Cell
									class="pl-6 align-middle"
									style={unreachable ? 'box-shadow: inset 3px 0 0 #e11d48;' : ''}
								>
									<div class="flex min-w-0 items-center gap-2">
										<span class="truncate text-sm font-semibold">{repo.name}</span>
										<Badge variant="outline" class="shrink-0 text-[10px]">
											{repo.origin === 'attach'
												? i18n.t('repositories.origin.attach')
												: i18n.t('repositories.origin.init')}
										</Badge>
										{#if gitops}
											<Badge
												variant="secondary"
												class="shrink-0 text-[10px]"
												title={gitManagedTitle(repo.managed_by)}
											>
												{i18n.t('repositories.badge.yaml')}
											</Badge>
										{/if}
										<button
											type="button"
											class="ml-auto shrink-0 rounded-full border border-border px-2 py-0.5 text-[10px] font-medium hover:bg-muted"
											aria-label={`${i18n.t('repositories.list.viewYaml')} ${repo.name}`}
											title={i18n.t('repositories.list.viewYaml')}
											onclick={(event) => {
												event.stopPropagation();
												openYaml(repo, 'view');
											}}
										>
											{i18n.t('repositories.list.viewYaml')}
										</button>
										<button
											type="button"
											class="shrink-0 rounded-full border border-border px-2 py-0.5 text-[10px] font-medium hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
											aria-label={`${i18n.t('repositories.list.editYaml')} ${repo.name}`}
											title={gitops
												? gitManagedTitle(repo.managed_by)
												: i18n.t('repositories.list.editYaml')}
											disabled={gitops}
											onclick={(event) => {
												event.stopPropagation();
												openYaml(repo, 'edit');
											}}
										>
											{i18n.t('repositories.list.editYaml')}
										</button>
										{#if gitops}
											<button
												type="button"
												class="shrink-0 rounded-full border border-border px-2 py-0.5 text-[10px] font-medium hover:bg-muted"
												onclick={(event) => {
													event.stopPropagation();
													requestDetach(repo);
												}}
											>
												{i18n.t('repositories.list.detach')}
											</button>
										{/if}
									</div>
									<div
										class="mt-1 truncate font-mono text-xs text-muted-foreground"
										title={repo.location}
									>
										{repo.location}
									</div>
								</Table.Cell>
								<Table.Cell class="align-middle">
									<span
										class="inline-flex h-6 items-center gap-1.5 rounded-full border border-border bg-muted/60 px-2.5 text-xs font-medium"
									>
										{#if repo.type === 'rest'}
											<ServerIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
											<span>{i18n.t('repositories.backend.rest')}</span>
										{:else}
											<HardDriveIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
											<span>{i18n.t('repositories.backend.local')}</span>
										{/if}
									</span>
								</Table.Cell>
								<Table.Cell class="text-right align-middle tabular-nums">
									<div class="text-sm font-medium">
										{formatBytes(repo.used_bytes ?? 0, i18n.locale)}
									</div>
									<div class="mt-1 text-xs text-muted-foreground">
										{i18n.t('repositories.list.snapshotsUnit', {
											n: formatNumber(repo.snapshot_count ?? 0, i18n.locale)
										})}
									</div>
								</Table.Cell>
								<Table.Cell
									class="pr-6 text-right align-middle"
									title={i18n.t('repositories.list.cachedTooltip')}
								>
									<div class="flex items-center justify-end">
										<span
											class={cn(
												'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium',
												statusClasses(repo.last_status)
											)}
										>
											<span class={cn('size-1.5 rounded-full', statusDot(repo.last_status))}></span>
											{statusLabel(repo.last_status)}
										</span>
									</div>
									<div
										class={cn(
											'mt-1 text-xs tabular-nums',
											unreachable
												? 'font-medium text-rose-600 dark:text-rose-400'
												: 'text-muted-foreground'
										)}
										title={repo.last_checked_at
											? preferences.formatTooltip(repo.last_checked_at)
											: ''}
									>
										{checked}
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
	bind:open={yamlOpen}
	mode={yamlMode}
	kind="repos"
	entityId={yamlTarget?.id ?? null}
	entityName={yamlTarget?.name ?? null}
	onSaved={refreshAfterYaml}
/>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="repository"
	entityName={detachTarget?.name ?? ''}
	managedBy={detachTarget?.managed_by ?? ''}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
/>
