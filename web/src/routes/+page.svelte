<script lang="ts">
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import ActivityIcon from '@lucide/svelte/icons/activity';
	import ArchiveIcon from '@lucide/svelte/icons/archive';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import CalendarClockIcon from '@lucide/svelte/icons/calendar-clock';
	import CirclePauseIcon from '@lucide/svelte/icons/circle-pause';
	import DatabaseIcon from '@lucide/svelte/icons/database';
	import HandIcon from '@lucide/svelte/icons/hand';
	import InfoIcon from '@lucide/svelte/icons/info';
	import LayoutGridIcon from '@lucide/svelte/icons/layout-grid';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import GitOpsBadge from '$lib/components/backups/GitOpsBadge.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import { formatBytes, formatNumber } from '$lib/backups/v3/format';
	import { createOverviewApi } from '$lib/overview/client';
	import OverviewActivityRow from '$lib/overview/OverviewActivityRow.svelte';
	import {
		createOverviewState,
		loadOverview,
		type OverviewState
	} from '$lib/overview/flow';
	import { isGitManaged } from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	const api = createOverviewApi();
	const overview = $state<OverviewState>(createOverviewState());
	let now = $state(Date.now());
	let resumeBusy = $state(false);
	let destroyed = false;

	const data = $derived(overview.stats.state);
	const stats = $derived(overview.stats);
	const gitopsOnly = $derived(runtimeState.gitopsOnly);
	const empty = $derived(data !== null && (data.backups?.length ?? 0) === 0);

	async function refreshOverview(): Promise<void> {
		const epoch = runtimeState.epoch;
		await loadOverview(overview, api);
		if (destroyed || epoch !== runtimeState.epoch) return;
		if (overview.stats.state) {
			runtimeState.syncFromState(overview.stats.state, { epoch });
		}
	}
	const failedBackupNames = $derived(stats.failedBackupNames);
	const failedBackupCount = $derived(stats.backupHealth.failed);
	const showFailureBanner = $derived(failedBackupCount > 0);
	const pendingCount = $derived(stats.pendingApprovals.length + stats.pendingSyncCount);
	const showPendingBanner = $derived(
		stats.pendingApprovals.length > 0 || stats.pendingSyncCount > 0
	);
	const pendingDescription = $derived.by(() => {
		const parts: string[] = [];
		if (stats.pendingApprovals.length > 0) {
			parts.push(
				i18n.t('overview.banner.pending.jobs', { n: stats.pendingApprovals.length })
			);
		}
		if (stats.pendingSyncCount > 0) {
			parts.push(
				i18n.t('overview.banner.pending.gitops', { n: stats.pendingSyncCount })
			);
		}
		return parts.join(' · ');
	});

	onMount(() => {
		void runtimeState.ensureLoaded();
		void refreshOverview();
		const clock = setInterval(() => {
			now = Date.now();
		}, 1_000);
		return () => {
			destroyed = true;
			clearInterval(clock);
		};
	});

	async function resumeScheduling(): Promise<void> {
		if (resumeBusy) return;
		resumeBusy = true;
		try {
			await api.resumeAll();
			toast.success(i18n.t('overview.toast.resumed'));
			if (!destroyed) await refreshOverview();
		} catch {
			toast.error(i18n.t('overview.toast.resumeFailed'));
		} finally {
			resumeBusy = false;
		}
	}

	function repoStatusLabel(status: 'healthy' | 'unreachable' | 'never_checked'): string {
		if (status === 'healthy') return i18n.t('repositories.status.healthy');
		if (status === 'unreachable') return i18n.t('repositories.status.unreachable');
		return i18n.t('repositories.status.neverChecked');
	}

	function repoStatusDot(status: 'healthy' | 'unreachable' | 'never_checked'): string {
		if (status === 'healthy') return 'bg-emerald-500';
		if (status === 'unreachable') return 'bg-rose-500';
		return 'bg-zinc-400';
	}
</script>

<div class="space-y-5">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('overview.title')}</h1>
			{#if gitopsOnly}
				<GitOpsOnlyBadge />
			{/if}
		</div>
	</div>

	{#if overview.error}
		<Alert.Root variant="destructive" class="border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('overview.error.title')}</Alert.Title>
			<Alert.Description>{overview.error}</Alert.Description>
			<Alert.Action>
				<Button variant="outline" size="sm" onclick={() => void refreshOverview()}>
					{i18n.t('common.retry')}
				</Button>
			</Alert.Action>
		</Alert.Root>
	{/if}

	{#if overview.loading && !data}
		<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
			{i18n.t('common.loading')}
		</div>
	{:else if data}
		{#if showFailureBanner || stats.backupsPaused || showPendingBanner}
			<div class="space-y-3">
				{#if showFailureBanner}
					<div
						class="animate-fade-in flex flex-col gap-3 rounded-2xl border border-l-[3px] border-rose-200 border-l-rose-500 bg-rose-50/90 px-5 py-4 dark:border-rose-900/60 dark:border-l-rose-500 dark:bg-rose-950/35 sm:flex-row sm:items-center sm:justify-between"
					>
						<div class="flex min-w-0 items-start gap-3">
							<span
								class="flex size-8 shrink-0 items-center justify-center rounded-full bg-rose-100 text-rose-600 dark:bg-rose-900/50 dark:text-rose-300"
							>
								<TriangleAlertIcon class="size-4" aria-hidden="true" />
							</span>
							<div class="min-w-0">
								<p class="text-sm font-semibold text-rose-800 dark:text-rose-200">
									{i18n.t(
										failedBackupCount === 1
											? 'overview.banner.failed.titleOne'
											: 'overview.banner.failed.titleMany',
										{ n: failedBackupCount }
									)}
								</p>
								<p class="mt-0.5 text-xs leading-relaxed text-rose-700/80 dark:text-rose-300/80">
									{i18n.t('overview.banner.failed.description', {
										names: failedBackupNames.slice(0, 3).join(', ')
									})}
								</p>
							</div>
						</div>
						<Button
							href="/backups?status=failed"
							size="sm"
							class="shrink-0 self-start rounded-full bg-rose-600 text-white hover:bg-rose-700 sm:self-auto"
						>
							{i18n.t('overview.banner.failed.action')}
						</Button>
					</div>
				{/if}

				{#if stats.backupsPaused}
					<div
						class="animate-fade-in flex flex-col gap-3 rounded-2xl border border-l-[3px] border-amber-300 border-l-amber-500 bg-amber-50/90 px-5 py-4 dark:border-amber-900/60 dark:border-l-amber-500 dark:bg-amber-950/40 sm:flex-row sm:items-center sm:justify-between"
					>
						<div class="flex min-w-0 items-start gap-3">
							<span
								class="flex size-8 shrink-0 items-center justify-center rounded-full bg-amber-100 text-amber-700 dark:bg-amber-900/60 dark:text-amber-300"
							>
								<CirclePauseIcon class="size-4" aria-hidden="true" />
							</span>
							<div class="min-w-0">
								<p class="text-sm font-semibold text-amber-950 dark:text-amber-100">
									{i18n.t('overview.banner.paused.title')}
								</p>
								<p class="mt-0.5 text-xs leading-relaxed text-amber-800/80 dark:text-amber-300/80">
									{i18n.t('overview.banner.paused.description')}
								</p>
							</div>
						</div>
						<Button
							size="sm"
							class="shrink-0 self-start rounded-full bg-amber-600 text-white hover:bg-amber-700 sm:self-auto"
							disabled={resumeBusy}
							onclick={() => void resumeScheduling()}
						>
							{resumeBusy
								? i18n.t('overview.banner.paused.resuming')
								: i18n.t('overview.banner.paused.action')}
						</Button>
					</div>
				{/if}

				{#if showPendingBanner}
					<div
						class="animate-fade-in flex flex-col gap-3 rounded-2xl border border-l-[3px] border-amber-300 border-l-amber-500 bg-amber-50/90 px-5 py-4 dark:border-amber-900/60 dark:border-l-amber-500 dark:bg-amber-950/40 sm:flex-row sm:items-center sm:justify-between"
					>
						<div class="flex min-w-0 items-start gap-3">
							<span
								class="flex size-8 shrink-0 items-center justify-center rounded-full bg-amber-100 text-amber-700 dark:bg-amber-900/60 dark:text-amber-300"
							>
								<HandIcon class="size-4" aria-hidden="true" />
							</span>
							<div class="min-w-0">
								<p class="text-sm font-semibold text-amber-950 dark:text-amber-100">
									{i18n.t('overview.banner.pending.title', { n: pendingCount })}
								</p>
								<p class="mt-0.5 text-xs leading-relaxed text-amber-800/80 dark:text-amber-300/80">
									{pendingDescription}
								</p>
							</div>
						</div>
						<div class="flex shrink-0 flex-wrap items-center gap-2 self-start sm:self-auto">
							{#if stats.pendingApprovals.length > 0}
								<Button
									href="/jobs"
									size="sm"
									class="rounded-full bg-amber-600 text-white hover:bg-amber-700"
								>
									{i18n.t('overview.banner.pending.reviewJob')}
								</Button>
							{/if}
							{#if stats.pendingSyncCount > 0}
								<Button
									href="/gitops"
									size="sm"
									variant="outline"
									class="rounded-full border-amber-400/80 bg-white/80 text-amber-900 hover:bg-amber-100 dark:border-amber-700 dark:bg-amber-950/60 dark:text-amber-100 dark:hover:bg-amber-900/50"
								>
									{i18n.t('overview.banner.pending.reviewGitops')}
								</Button>
							{/if}
						</div>
					</div>
				{/if}
			</div>
		{/if}

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
			<a
				href="/backups"
				class="group block rounded-2xl border border-border bg-card p-5 transition-all hover:border-zinc-300 hover:shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 dark:hover:border-zinc-600"
			>
				<span class="flex items-start justify-between gap-3">
					<span class="text-xs text-muted-foreground">{i18n.t('overview.kpi.healthy')}</span>
					<span
						class="flex size-7 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
					>
						<ShieldCheckIcon class="size-3.5" aria-hidden="true" />
					</span>
				</span>
				<span
					class={cn(
						'mt-2 block text-[26px] leading-7 font-semibold tabular-nums',
						stats.backupHealth.total === 0 && 'text-muted-foreground/70'
					)}
				>
					{stats.backupHealth.healthy}/{stats.backupHealth.total}
				</span>
				<span
					class={cn(
						'mt-1.5 block text-xs',
						stats.backupHealth.total === 0 ? 'text-muted-foreground/70' : 'text-muted-foreground'
					)}
				>
					{#if stats.backupHealth.total === 0}
						—
					{:else if stats.backupHealth.failed > 0 || stats.backupHealth.warnings > 0}
						<span class="inline-flex flex-wrap items-center gap-x-1.5 gap-y-1">
							{#if stats.backupHealth.failed > 0}
								<span class="inline-flex items-center gap-1.5">
									<span class="size-1.5 rounded-full bg-rose-500"></span>
									<span class="tabular-nums">
										{i18n.t('overview.kpi.failed', { n: stats.backupHealth.failed })}
									</span>
								</span>
							{/if}
							{#if stats.backupHealth.failed > 0 && stats.backupHealth.warnings > 0}
								<span class="text-muted-foreground/50">·</span>
							{/if}
							{#if stats.backupHealth.warnings > 0}
								<span class="inline-flex items-center gap-1.5">
									<span class="size-1.5 rounded-full bg-amber-500"></span>
									<span class="tabular-nums">
										{i18n.t('overview.kpi.warnings', { n: stats.backupHealth.warnings })}
									</span>
								</span>
							{/if}
						</span>
					{:else}
						<span class="inline-flex items-center gap-1.5">
							<span class="size-1.5 rounded-full bg-emerald-500"></span>
							{i18n.t('overview.kpi.healthyAll')}
						</span>
					{/if}
				</span>
			</a>

			<a
				href="/repositories"
				class="group block rounded-2xl border border-border bg-card p-5 transition-all hover:border-zinc-300 hover:shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 dark:hover:border-zinc-600"
			>
				<span class="flex items-start justify-between gap-3">
					<span class="text-xs text-muted-foreground">{i18n.t('overview.kpi.storage')}</span>
					<span
						class="flex size-7 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
					>
						<DatabaseIcon class="size-3.5" aria-hidden="true" />
					</span>
				</span>
				<span
					class={cn(
						'mt-2 block text-[26px] leading-7 font-semibold tabular-nums',
						empty && 'text-muted-foreground/70'
					)}
				>
					{formatBytes(stats.storage.bytes, i18n.locale)}
				</span>
				<span
					class={cn(
						'mt-1.5 block text-xs tabular-nums',
						empty ? 'text-muted-foreground/70' : 'text-muted-foreground'
					)}
				>
					{i18n.t('overview.kpi.storageSub', {
						n: formatNumber(stats.storage.snapshots, i18n.locale),
						m: formatNumber(stats.storage.repositories, i18n.locale)
					})}
				</span>
			</a>

			<a
				href="/activity"
				class="group block rounded-2xl border border-border bg-card p-5 transition-all hover:border-zinc-300 hover:shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 dark:hover:border-zinc-600"
			>
				<span class="flex items-start justify-between gap-3">
					<span class="text-xs text-muted-foreground">{i18n.t('overview.kpi.runs')}</span>
					<span
						class="flex size-7 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
					>
						<ActivityIcon class="size-3.5" aria-hidden="true" />
					</span>
				</span>
				<span
					class={cn(
						'mt-2 block text-[26px] leading-7 font-semibold tabular-nums',
						stats.runsLast24h.total === 0 && 'text-muted-foreground/70'
					)}
				>
					{formatNumber(stats.runsLast24h.total, i18n.locale)}
				</span>
				<span
					class={cn(
						'mt-1.5 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs',
						stats.runsLast24h.total === 0 ? 'text-muted-foreground/70' : 'text-muted-foreground'
					)}
				>
					<span class="inline-flex items-center gap-1.5">
						<span class="size-1.5 rounded-full bg-emerald-500"></span>
						<span class="tabular-nums">
							{stats.runsLast24h.succeeded} {i18n.t('activity.runs.status.success')}
						</span>
					</span>
					<span class="text-muted-foreground/50">·</span>
					<span class="inline-flex items-center gap-1.5">
						<span class="size-1.5 rounded-full bg-amber-500"></span>
						<span class="tabular-nums">
							{stats.runsLast24h.warnings} {i18n.t('activity.runs.status.warning')}
						</span>
					</span>
					<span class="text-muted-foreground/50">·</span>
					<span class="inline-flex items-center gap-1.5">
						<span class="size-1.5 rounded-full bg-rose-500"></span>
						<span class="tabular-nums">
							{stats.runsLast24h.failed} {i18n.t('activity.runs.status.failed')}
						</span>
					</span>
				</span>
			</a>

			<a
				href="/backups"
				class="group block rounded-2xl border border-border bg-card p-5 transition-all hover:border-zinc-300 hover:shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50 dark:hover:border-zinc-600"
				title={stats.nextScheduledRun
					? preferences.formatTooltip(stats.nextScheduledRun.next_run_at)
					: undefined}
			>
				<span class="flex items-start justify-between gap-3">
					<span class="text-xs text-muted-foreground">{i18n.t('overview.kpi.next')}</span>
					<span
						class="flex size-7 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
					>
						<CalendarClockIcon class="size-3.5" aria-hidden="true" />
					</span>
				</span>
				{#if stats.backupsPaused}
					<span class="mt-2 block text-[26px] leading-7 font-semibold text-muted-foreground/70">
						—
					</span>
					<span class="mt-1.5 block text-xs text-muted-foreground/80">
						<span class="inline-flex items-center gap-1.5">
							<span class="size-1.5 rounded-full bg-amber-500"></span>
							{i18n.t('overview.kpi.schedulingPaused')}
						</span>
					</span>
				{:else if empty}
					<span class="mt-2 block text-[26px] leading-7 font-semibold text-muted-foreground/70">
						—
					</span>
					<span class="mt-1.5 block text-xs text-muted-foreground/70">
						{i18n.t('overview.kpi.noPlanYet')}
					</span>
				{:else if stats.nextScheduledRun}
					<span class="mt-2 block text-[26px] leading-7 font-semibold tabular-nums">
						{preferences.formatTimestamp(stats.nextScheduledRun.next_run_at, {
							now: new Date(now)
						})}
					</span>
					<span class="mt-1.5 block truncate font-mono text-xs text-muted-foreground">
						{stats.nextScheduledRun.backup_name}
					</span>
				{:else}
					<span class="mt-2 block text-[26px] leading-7 font-semibold text-muted-foreground/70">
						—
					</span>
					<span class="mt-1.5 block text-xs text-muted-foreground/70">
						{i18n.t('overview.kpi.noPlanYet')}
					</span>
				{/if}
			</a>
		</div>

		{#if empty}
			<div
				class="animate-fade-in flex flex-col items-center justify-center gap-3 rounded-2xl border border-border bg-card p-10 text-center shadow-xs"
			>
				<span
					class="flex size-11 items-center justify-center rounded-full bg-muted text-muted-foreground"
				>
					<LayoutGridIcon class="size-5" aria-hidden="true" />
				</span>
				<p class="text-sm font-medium">{i18n.t('overview.empty.title')}</p>
				<p class="max-w-[520px] text-xs leading-relaxed text-muted-foreground">
					{gitopsOnly
						? i18n.t('gitopsOnly.overviewEmptyHint')
						: i18n.t('overview.empty.description')}
				</p>
				<div class="mt-2 flex flex-wrap items-center justify-center gap-2">
					{#if gitopsOnly}
						<Button href="/gitops" size="sm" class="rounded-full">
							{i18n.t('gitopsOnly.goToGitops')}
						</Button>
					{:else}
						<Button href="/backups/new" size="sm" class="rounded-full">
							<PlusIcon class="size-3.5" aria-hidden="true" />
							{i18n.t('overview.empty.newBackup')}
						</Button>
						<Button href="/repositories/new" size="sm" variant="outline" class="rounded-full">
							<DatabaseIcon class="size-3.5" aria-hidden="true" />
							{i18n.t('overview.empty.addRepo')}
						</Button>
					{/if}
				</div>
			</div>
		{:else}
			<div class="grid grid-cols-1 items-start gap-5 xl:grid-cols-3">
				<section class="min-w-0 overflow-hidden rounded-2xl border border-border bg-card shadow-xs xl:col-span-2">
					<div class="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
						<h2 class="text-sm font-semibold">{i18n.t('overview.recent.title')}</h2>
						<a
							href="/activity"
							class="inline-flex shrink-0 items-center gap-1 text-xs font-medium text-foreground hover:underline"
						>
							<span>{i18n.t('overview.recent.viewAll')}</span>
							<ArrowUpRightIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
						</a>
					</div>
					{#if stats.recentRunsError}
						<div class="px-5 py-4">
							<Alert.Root variant="destructive">
								<Alert.Title>{i18n.t('overview.recent.errorTitle')}</Alert.Title>
								<Alert.Description>{stats.recentRunsError}</Alert.Description>
							</Alert.Root>
						</div>
					{:else if stats.recentRuns.length === 0}
						<div class="flex flex-col items-center justify-center gap-2 px-5 py-12 text-center">
							<span
								class="flex size-10 items-center justify-center rounded-full bg-muted text-muted-foreground"
							>
								<ArchiveIcon class="size-4" aria-hidden="true" />
							</span>
							<p class="text-xs text-muted-foreground">{i18n.t('overview.recent.empty')}</p>
						</div>
					{:else}
						<div class="divide-y divide-border/80">
							{#each stats.recentRuns as item (item.id)}
								<OverviewActivityRow {item} {now} />
							{/each}
						</div>
					{/if}
				</section>

				<section class="min-w-0 overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
						<h2 class="text-sm font-semibold">{i18n.t('overview.storage.title')}</h2>
						<a
							href="/repositories"
							class="inline-flex shrink-0 items-center gap-1 text-xs font-medium text-foreground hover:underline"
						>
							<span>{i18n.t('overview.recent.viewAll')}</span>
							<ArrowUpRightIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
						</a>
					</div>
					{#if stats.repositoryStorage.length === 0}
						<p class="px-5 py-8 text-center text-xs text-muted-foreground">
							{i18n.t('overview.storage.empty')}
						</p>
					{:else}
						<div class="divide-y divide-border/80">
							{#each stats.repositoryStorage as repo (repo.id)}
								<a
									href={`/repositories/${encodeURIComponent(repo.id)}`}
									title={`${i18n.t('overview.storage.shareTip')} · ${i18n.t('overview.storage.cachedHint')}`}
									class="group block px-5 py-4 transition-colors hover:bg-muted/40 focus-visible:bg-muted/40 focus-visible:outline-none"
								>
									<span class="flex items-center justify-between gap-3">
										<span class="flex min-w-0 items-center gap-2">
											<span class="truncate text-sm font-semibold group-hover:underline">
												{repo.name}
											</span>
											{#if isGitManaged(repo.managedBy)}
												<GitOpsBadge label={i18n.t('repositories.badge.yaml')} />
											{/if}
										</span>
										<span class="shrink-0 text-sm font-medium tabular-nums">
											{formatBytes(repo.usedBytes, i18n.locale)}
										</span>
									</span>
									<span class="mt-2.5 block h-1.5 w-full overflow-hidden rounded-full bg-muted">
										<span
											class={cn(
												'block h-full rounded-full',
												repo.unreachable ? 'bg-rose-500' : 'bg-foreground dark:bg-zinc-100'
											)}
											style={`width: ${repo.sharePercent.toFixed(1)}%`}
										></span>
									</span>
									<span class="mt-2 flex items-center justify-between gap-3">
										<span
											class="flex min-w-0 items-center gap-2 text-[11px] text-muted-foreground"
										>
											<span class="inline-flex items-center gap-1.5 whitespace-nowrap">
												<span
													class={cn('size-1.5 rounded-full', repoStatusDot(repo.lastStatus))}
												></span>
												<span
													class={cn(
														repo.unreachable
															? 'font-medium text-rose-600 dark:text-rose-400'
															: ''
													)}
												>
													{repoStatusLabel(repo.lastStatus)}
												</span>
											</span>
											<span class="truncate tabular-nums">
												{i18n.t('overview.storage.snapshots', {
													n: formatNumber(repo.snapshots, i18n.locale)
												})}
												{#if repo.lastCheckedAt}
													· {preferences.formatTimestamp(repo.lastCheckedAt, {
														now: new Date(now)
													})}
												{/if}
											</span>
										</span>
										<span class="shrink-0 text-[11px] tabular-nums text-muted-foreground">
											{repo.sharePercent.toFixed(1)}%
										</span>
									</span>
								</a>
							{/each}
						</div>
					{/if}
					<div
						class="flex items-start gap-1.5 border-t border-border px-5 py-3 text-[11px] text-muted-foreground"
					>
						<InfoIcon class="mt-0.5 size-3.5 shrink-0 text-muted-foreground/70" aria-hidden="true" />
						<span>{i18n.t('overview.storage.cachedHint')}</span>
					</div>
				</section>
			</div>
		{/if}
	{/if}
</div>
