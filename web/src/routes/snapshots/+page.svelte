<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import WifiOffIcon from '@lucide/svelte/icons/wifi-off';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Select from '$lib/components/ui/select';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import { i18n } from '$lib/i18n/index.svelte';
	import { formatBytes, formatNumber } from '$lib/backups/v3/format';
	import { preferences } from '$lib/preferences.svelte';
	import { createSnapshotsApi } from '$lib/snapshots/client';
	import {
		DEFAULT_SNAPSHOT_PAGE_LIMIT,
		describeError,
		formatSnapshotChangeCounts,
		isExternalSnapshot,
		snapshotMappingLabel,
		snapshotPageSummary,
		snapshotRowKey,
		type SnapshotBackupOption,
		type SnapshotListItem,
		type SnapshotListPage,
		type SnapshotRepoOption,
		type SnapshotsApi
	} from '$lib/snapshots/flow';
	import { cn } from '$lib/utils';

	const api: SnapshotsApi = createSnapshotsApi();

	let repositories = $state<SnapshotRepoOption[]>([]);
	let backups = $state<SnapshotBackupOption[]>([]);
	let pageData = $state<SnapshotListPage>({
		items: [],
		total: 0,
		page: 1,
		limit: DEFAULT_SNAPSHOT_PAGE_LIMIT,
		offline_repos: []
	});
	let repoFilter = $state(page.url.searchParams.get('repo_id')?.trim() || 'all');
	let backupFilter = $state('all');
	let currentPage = $state(1);
	let allTotal = $state(0);
	let loading = $state(true);
	let error = $state<string | null>(null);
	let requestSeq = 0;
	let initialized = $state(false);
	let now = $state(Date.now());

	const pagination = $derived(
		snapshotPageSummary(pageData.page, pageData.limit, pageData.total)
	);

	onMount(() => {
		void initialize();
		const timer = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => clearInterval(timer);
	});

	async function initialize(): Promise<void> {
		const seq = ++requestSeq;
		loading = true;
		error = null;
		const initialRepo = repoFilter;
		try {
			const [repoList, backupList, firstPage, totalPage] = await Promise.all([
				api.listRepositories(),
				api.listBackups(),
				api.listSnapshots({
					...(initialRepo !== 'all' ? { repo_id: initialRepo } : {}),
					page: 1,
					limit: DEFAULT_SNAPSHOT_PAGE_LIMIT
				}),
				initialRepo !== 'all'
					? api.listSnapshots({ page: 1, limit: 1 })
					: Promise.resolve(null)
			]);
			if (seq !== requestSeq) return;
			repositories = repoList;
			backups = backupList;
			allTotal = totalPage ? totalPage.total : firstPage.total;
			pageData = firstPage;
			currentPage = firstPage.page;
		} catch (caught) {
			if (seq === requestSeq) error = describeError(caught);
		} finally {
			if (seq === requestSeq) {
				loading = false;
				initialized = true;
			}
		}
	}

	$effect(() => {
		const urlRepo = page.url.searchParams.get('repo_id')?.trim() || 'all';
		if (!initialized || urlRepo === repoFilter) return;
		repoFilter = urlRepo;
		currentPage = 1;
		void loadPage();
	});

	async function loadPage(): Promise<void> {
		const seq = ++requestSeq;
		loading = true;
		error = null;
		try {
			const result = await api.listSnapshots({
				...(repoFilter !== 'all' ? { repo_id: repoFilter } : {}),
				...(backupFilter !== 'all' ? { backup_id: backupFilter } : {}),
				page: currentPage,
				limit: DEFAULT_SNAPSHOT_PAGE_LIMIT
			});
			if (seq !== requestSeq) return;
			pageData = result;
			currentPage = result.page;
			if (repoFilter === 'all' && backupFilter === 'all') allTotal = result.total;
		} catch (caught) {
			if (seq === requestSeq) error = describeError(caught);
		} finally {
			if (seq === requestSeq) loading = false;
		}
	}

	function setRepoFilter(value: string): void {
		if (!initialized || repoFilter === value) return;
		repoFilter = value;
		currentPage = 1;
		const params = new URLSearchParams(page.url.searchParams);
		if (value === 'all') params.delete('repo_id');
		else params.set('repo_id', value);
		const qs = params.toString();
		void goto(qs ? `/snapshots?${qs}` : '/snapshots', {
			keepFocus: true,
			noScroll: true
		});
		void loadPage();
	}

	function setBackupFilter(value: string | undefined): void {
		if (!initialized) return;
		const next = value || 'all';
		if (backupFilter === next) return;
		backupFilter = next;
		currentPage = 1;
		void loadPage();
	}

	function goToPage(page: number): void {
		if (page < 1 || page > pagination.totalPages || page === currentPage) return;
		currentPage = page;
		void loadPage();
	}

	function openSnapshot(snapshot: SnapshotListItem): void {
		void goto(
			`/snapshots/${encodeURIComponent(snapshot.repo_id)}/${encodeURIComponent(snapshot.id)}`
		);
	}

	function relativeTime(value: string): string {
		return preferences.formatTimestamp(value, { now: new Date(now) });
	}
</script>

<div class="space-y-5">
	<div>
		<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('snapshots.list.title')}</h1>
		<p class="mt-1 max-w-2xl text-sm text-muted-foreground">
			{i18n.t('snapshots.list.subtitle')}
		</p>
	</div>

	{#if pageData.offline_repos.length > 0}
		<div class="space-y-2">
			{#each pageData.offline_repos as repo (repo.repo_id)}
				<Alert.Root
					class="border-amber-200 bg-amber-50/80 text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200"
				>
					<WifiOffIcon class="size-4 shrink-0" aria-hidden="true" />
					<Alert.Title>{repo.repo_name}</Alert.Title>
					<Alert.Description class="font-mono text-[11px] text-amber-900/80 dark:text-amber-200/80">
						{repo.error || i18n.t('snapshots.list.offlineFallback')}
					</Alert.Description>
				</Alert.Root>
			{/each}
		</div>
	{/if}

	{#if error}
		<Alert.Root
			variant="destructive"
			class="border-rose-200 bg-rose-50/80 dark:border-rose-900/60 dark:bg-rose-950/30"
		>
			<Alert.Title>{i18n.t('snapshots.list.errorTitle')}</Alert.Title>
			<Alert.Description>{error}</Alert.Description>
		</Alert.Root>
	{/if}

	<div class="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
		<div class="flex flex-wrap items-center gap-1.5">
			<button
				type="button"
				disabled={!initialized}
				onclick={() => setRepoFilter('all')}
				class={cn(
					'rounded-full border px-3.5 py-1.5 text-xs font-medium tabular-nums transition-colors',
					repoFilter === 'all'
						? 'border-primary bg-primary text-primary-foreground'
						: 'border-border bg-card text-muted-foreground hover:bg-muted'
				)}
			>
				{i18n.t('snapshots.list.allRepos')} ({formatNumber(allTotal, i18n.locale)})
			</button>
			{#each repositories as repo (repo.id)}
				<button
					type="button"
					onclick={() => setRepoFilter(repo.id)}
					class={cn(
						'rounded-full border px-3.5 py-1.5 font-mono text-xs font-medium transition-colors',
						repoFilter === repo.id
							? 'border-primary bg-primary text-primary-foreground'
							: 'border-border bg-card text-muted-foreground hover:bg-muted'
					)}
				>
					{repo.name}
				</button>
			{/each}
		</div>

		<div class="shrink-0">
			<Select.Root
				type="single"
				value={backupFilter}
				disabled={!initialized}
				onValueChange={(value) => setBackupFilter(value)}
			>
				<Select.Trigger
					class="w-48 rounded-full text-xs"
					disabled={!initialized}
					aria-label={i18n.t('snapshots.list.allBackups')}
				>
					<span class="truncate">
						{backupFilter === 'all'
							? i18n.t('snapshots.list.allBackups')
							: (backups.find((backup) => backup.id === backupFilter)?.name ?? backupFilter)}
					</span>
				</Select.Trigger>
				<Select.Content>
					<Select.Item value="all" label={i18n.t('snapshots.list.allBackups')}>
						{i18n.t('snapshots.list.allBackups')}
					</Select.Item>
					{#each backups as backup (backup.id)}
						<Select.Item value={backup.id} label={backup.name}>
							{backup.name}
						</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		</div>
	</div>

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		<div class="overflow-x-auto">
			<Table.Root>
				<Table.Header>
					<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
						<Table.Head class="pl-6">{i18n.t('snapshots.list.colSnapshot')}</Table.Head>
						<Table.Head class="text-right">{i18n.t('snapshots.list.colFiles')}</Table.Head>
						<Table.Head class="text-right">{i18n.t('snapshots.list.colSize')}</Table.Head>
						<Table.Head>{i18n.t('snapshots.list.colChanges')}</Table.Head>
						<Table.Head class="pr-6 text-right">{i18n.t('snapshots.list.colCreated')}</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#if loading && pageData.items.length === 0}
						{#each Array(6) as _, index (index)}
							<Table.Row>
								<Table.Cell class="pl-6">
									<Skeleton class="h-4 w-56 rounded-full" />
									<Skeleton class="mt-2 h-3 w-40 rounded-full" />
								</Table.Cell>
								<Table.Cell><Skeleton class="ml-auto h-4 w-14 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="ml-auto h-4 w-16 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-32 rounded-full" /></Table.Cell>
								<Table.Cell class="pr-6"><Skeleton class="ml-auto h-4 w-20 rounded-full" /></Table.Cell>
							</Table.Row>
						{/each}
					{:else if pageData.items.length === 0}
						<Table.Row>
							<Table.Cell colspan={5} class="py-12 text-center text-sm text-muted-foreground">
								{i18n.t('snapshots.list.empty')}
							</Table.Cell>
						</Table.Row>
					{:else}
						{#each pageData.items as snapshot (snapshotRowKey(snapshot))}
							{@const external = isExternalSnapshot(snapshot)}
							{@const changes = formatSnapshotChangeCounts(snapshot)}
							<Table.Row
								class="cursor-pointer hover:bg-muted/40"
								onclick={() => openSnapshot(snapshot)}
							>
								<Table.Cell class="min-w-[280px] pl-6">
									<div class="flex flex-wrap items-center gap-2">
										<span class="font-mono text-xs font-semibold">#{snapshot.short_id}</span>
										{#if external}
											<Badge variant="outline">{i18n.t('snapshots.list.externalBadge')}</Badge>
										{:else}
											<span class="text-xs font-medium">{snapshot.backup_name}</span>
										{/if}
										{#each snapshot.tags as tag (tag)}
											<Badge variant="secondary" class="font-mono text-[10px]">{tag}</Badge>
										{/each}
									</div>
									<div class="mt-0.5 font-mono text-xs text-muted-foreground">
										{snapshotMappingLabel(snapshot, i18n.t('snapshots.list.externalMapping'))}
									</div>
								</Table.Cell>
								<Table.Cell class="text-right text-xs font-medium tabular-nums">
									{formatNumber(snapshot.files, i18n.locale)}
								</Table.Cell>
								<Table.Cell class="text-right font-mono text-xs tabular-nums">
									{formatBytes(snapshot.size_bytes, i18n.locale)}
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap">
									<div class="inline-flex items-center gap-1 font-mono text-[11px] tabular-nums">
										<span class="rounded-full bg-emerald-50 px-2 py-0.5 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-400">
											+{changes.added}
										</span>
										<span class="rounded-full bg-amber-50 px-2 py-0.5 text-amber-700 dark:bg-amber-950/50 dark:text-amber-400">
											~{changes.modified}
										</span>
										{#if changes.deleted > 0}
											<span class="rounded-full bg-rose-50 px-2 py-0.5 text-rose-700 dark:bg-rose-950/50 dark:text-rose-400">
												-{changes.deleted}
											</span>
										{/if}
									</div>
								</Table.Cell>
								<Table.Cell
									class="whitespace-nowrap pr-6 text-right text-xs tabular-nums text-muted-foreground"
									title={preferences.formatTooltip(snapshot.time)}
								>
									{relativeTime(snapshot.time)}
								</Table.Cell>
							</Table.Row>
						{/each}
					{/if}
				</Table.Body>
			</Table.Root>
		</div>

		<div class="flex flex-col items-center justify-between gap-3 border-t border-border bg-muted/30 px-6 py-3.5 text-xs sm:flex-row">
			<span class="text-muted-foreground tabular-nums">
				{i18n.t('snapshots.list.pageSummary', {
					page: pagination.page,
					totalPages: pagination.totalPages,
					total: formatNumber(pageData.total, i18n.locale)
				})}
			</span>
			<div class="flex items-center gap-2">
				<Button
					variant="outline"
					size="sm"
					disabled={!pagination.hasPrev || loading}
					onclick={() => goToPage(pagination.page - 1)}
				>
					<ChevronLeftIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('snapshots.list.prev')}
				</Button>
				<Button
					variant="outline"
					size="sm"
					disabled={!pagination.hasNext || loading}
					onclick={() => goToPage(pagination.page + 1)}
				>
					{i18n.t('snapshots.list.next')}
					<ChevronRightIcon class="size-3.5" aria-hidden="true" />
				</Button>
			</div>
		</div>
	</div>
</div>
