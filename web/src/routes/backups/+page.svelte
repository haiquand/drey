<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import PauseIcon from '@lucide/svelte/icons/pause';
	import PlayIcon from '@lucide/svelte/icons/play';
	import SquareIcon from '@lucide/svelte/icons/square';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PauseCircleIcon from '@lucide/svelte/icons/pause-circle';
	import * as Table from '$lib/components/ui/table';
	import { Button } from '$lib/components/ui/button';
	import { Switch } from '$lib/components/ui/switch';
	import { Progress } from '$lib/components/ui/progress';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import * as Alert from '$lib/components/ui/alert';
	import { i18n } from '$lib/i18n/index.svelte';
	import { backupsV3Api as api } from '$lib/backups/v3/client';
	import {
		isGitOpsManaged,
		type BackupDisplayStatus,
		type BackupRecord
	} from '$lib/backups/v3/model';
	import { formatBytes } from '$lib/backups/v3/format';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import { formatScheduleShort } from '$lib/backups/v3/cron';
	import { retentionShortSummary } from '$lib/backups/v3/form';
	import {
		matchesBackupListFilter,
		resolveBackupDisplayStatus,
		summarizeBackupListStatuses,
		type BackupListFilter
	} from '$lib/backups/v3/status';
	import BackupStatusBadge from '$lib/components/backups/BackupStatusBadge.svelte';
	import GitOpsBadge from '$lib/components/backups/GitOpsBadge.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import GitOpsOnlyBanner from '$lib/components/GitOpsOnlyBanner.svelte';
	import PauseAllConfirm from '$lib/components/backups/PauseAllConfirm.svelte';
	import { cn } from '$lib/utils';

	type FilterId = BackupListFilter;

	let loading = $state(true);
	let error = $state<string | null>(null);
	let backups = $state<BackupRecord[]>([]);
	let backupsPaused = $state(false);
	const gitopsOnly = $derived(runtimeState.gitopsOnly);
	function initialFilter(): FilterId {
		const raw = page.url.searchParams.get('status');
		if (
			raw === 'success' ||
			raw === 'warning' ||
			raw === 'failed' ||
			raw === 'running' ||
			raw === 'paused'
		) {
			return raw;
		}
		return 'all';
	}

	let filter = $state<FilterId>(initialFilter());
	let pauseDialogOpen = $state(false);
	let busy = $state(false);
	let mutatingId = $state<string | null>(null);
	let now = $state(Date.now());

	function effectiveStatus(backup: BackupRecord): BackupDisplayStatus {
		return resolveBackupDisplayStatus(backup, backupsPaused);
	}

	function isDimmed(backup: BackupRecord): boolean {
		const gitops = isGitOpsManaged(backup.managed_by);
		return !gitops && (backupsPaused || !backup.schedule?.enabled || effectiveStatus(backup) === 'paused');
	}

	const counts = $derived(
		summarizeBackupListStatuses(backups.map((backup) => effectiveStatus(backup)))
	);

	const filterPills = $derived.by(() => {
		const pills: { id: FilterId; labelKey: Parameters<typeof i18n.t>[0]; count: number }[] = [
			{ id: 'all', labelKey: 'backups.list.filter.all', count: counts.all },
			{ id: 'success', labelKey: 'backups.list.filter.success', count: counts.success },
			{ id: 'failed', labelKey: 'backups.list.filter.failed', count: counts.failed }
		];
		if (counts.warning > 0) {
			pills.push({
				id: 'warning',
				labelKey: 'backups.list.filter.warning',
				count: counts.warning
			});
		}
		if (counts.running > 0) {
			pills.push({
				id: 'running',
				labelKey: 'backups.list.filter.running',
				count: counts.running
			});
		}
		if (counts.paused > 0) {
			pills.push({
				id: 'paused',
				labelKey: 'backups.list.filter.paused',
				count: counts.paused
			});
		}
		return pills;
	});

	const filtered = $derived(
		backups.filter((backup) => matchesBackupListFilter(effectiveStatus(backup), filter))
	);

	// Mirrors backend `countScheduledBackupScopes`: only active schedules
	// (`enabled && cron_expr != ""`) are affected by global pause/resume.
	const activeScheduled = $derived(
		backups.filter(
			(backup) =>
				Boolean(backup.schedule?.enabled) && (backup.schedule?.cron_expr ?? '').trim() !== ''
		)
	);
	const uiManagedCount = $derived(
		activeScheduled.filter((backup) => !isGitOpsManaged(backup.managed_by)).length
	);
	const gitopsCount = $derived(
		activeScheduled.filter((backup) => isGitOpsManaged(backup.managed_by)).length
	);

	async function refresh(): Promise<void> {
		const epoch = runtimeState.epoch;
		try {
			const state = await api.getState();
			if (!runtimeState.syncFromState(state, { epoch })) return;
			backupsPaused = state.backups_paused;
			backups = state.backups;
			error = null;
		} catch {
			if (epoch !== runtimeState.epoch) return;
			error = i18n.t('backups.list.error.load');
		} finally {
			if (epoch === runtimeState.epoch) loading = false;
		}
	}

	onMount(() => {
		void runtimeState.ensureLoaded();
		void refresh();
		const unsubscribe = api.subscribe?.(() => {
			void refresh();
		});
		const clock = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => {
			unsubscribe?.();
			clearInterval(clock);
		};
	});

	function nextRunLabel(backup: BackupRecord): string {
		const gitops = isGitOpsManaged(backup.managed_by);
		if (!backup.schedule?.enabled || !backup.schedule.next_run_at) {
			return i18n.t('backups.list.nextRunEmpty');
		}
		if (!gitops && backupsPaused) return i18n.t('backups.list.nextRunEmpty');
		if (backup.status === 'running') return i18n.t('backups.list.nextRunEmpty');
		return preferences.formatTimestamp(backup.schedule.next_run_at, { now: new Date(now) });
	}

	function nextRunTooltip(backup: BackupRecord): string {
		if (!backup.schedule?.next_run_at) return '';
		return preferences.formatTooltip(backup.schedule.next_run_at);
	}

	function failureLine(backup: BackupRecord): string {
		const run = backup.last_run;
		const time = preferences.formatClock(run?.finished_at ?? run?.started_at);
		return i18n.t('backups.list.failedAt', {
			time,
			message: run?.error ?? i18n.t('common.unknown')
		});
	}

	function snapshotTooltip(backup: BackupRecord): string {
		const snapshot = backup.last_snapshot;
		if (!snapshot) return '';
		const exact = preferences.formatTooltip(snapshot.time);
		const logical = i18n.t('time.tooltip.logicalSize', {
			size: formatBytes(snapshot.size_bytes, i18n.locale)
		});
		return `${exact}\n${logical}`;
	}

	async function toggleEnabled(backup: BackupRecord, enabled: boolean): Promise<void> {
		if (gitopsOnly || isGitOpsManaged(backup.managed_by)) return;
		mutatingId = backup.id;
		try {
			await api.setBackupEnabled(backup.id, enabled);
			await refresh();
		} catch {
			toast.error(i18n.t('backups.list.error.action'));
		} finally {
			mutatingId = null;
		}
	}

	async function startBackup(backup: BackupRecord): Promise<void> {
		try {
			await api.startBackup(backup.id);
			await refresh();
		} catch {
			toast.error(i18n.t('backups.list.error.action'));
		}
	}

	async function stopBackup(backup: BackupRecord): Promise<void> {
		try {
			await api.stopBackup(backup.id);
			await refresh();
		} catch {
			toast.error(i18n.t('backups.list.error.action'));
		}
	}

	async function undoToggle(): Promise<void> {
		try {
			await api.resumeAll();
			await refresh();
			toast.success(i18n.t('backups.pauseDialog.toastUndone'));
		} catch {
			toast.error(i18n.t('backups.list.error.action'));
		}
	}

	async function confirmPauseAll(): Promise<void> {
		busy = true;
		try {
			const result = await api.pauseAll();
			backupsPaused = true;
			pauseDialogOpen = false;
			await refresh();
			toast.warning(i18n.t('backups.pauseDialog.toastTitle', { n: result.affected_count }), {
				description: i18n.t('backups.pauseDialog.toastDescription', {
					n: result.gitops_unaffected_count
				}),
				duration: 6000,
				action: {
					label: i18n.t('common.undo'),
					onClick: () => {
						void undoToggle();
					}
				}
			});
		} catch {
			toast.error(i18n.t('backups.list.error.action'));
		} finally {
			busy = false;
		}
	}

	async function resumeAll(): Promise<void> {
		busy = true;
		try {
			const result = await api.resumeAll();
			backupsPaused = false;
			await refresh();
			toast.success(
				i18n.t('backups.resumeDialog.toastTitle', { n: result.affected_count })
			);
		} catch {
			toast.error(i18n.t('backups.list.error.action'));
		} finally {
			busy = false;
		}
	}

	function openBackup(backup: BackupRecord): void {
		void goto(`/backups/${encodeURIComponent(backup.id)}`);
	}
</script>

<div class="space-y-5">
	<div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
		<div>
			<div class="flex flex-wrap items-center gap-2.5">
				<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('backups.list.title')}</h1>
				{#if gitopsOnly}
					<GitOpsOnlyBadge />
				{/if}
			</div>
			<p class="mt-1 text-sm text-muted-foreground">{i18n.t('backups.list.subtitle')}</p>
		</div>
		<div class="flex flex-wrap items-center gap-2">
			<Button
				variant="outline"
				class="rounded-full"
				disabled={busy}
				onclick={() => {
					if (backupsPaused) void resumeAll();
					else pauseDialogOpen = true;
				}}
			>
				{#if backupsPaused}
					<PlayIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('backups.list.resumeAll')}
				{:else}
					<PauseIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('backups.list.pauseAll')}
				{/if}
			</Button>
			{#if !gitopsOnly}
				<Button href="/backups/new" class="rounded-full">
					<PlusIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('backups.list.newBackup')}
				</Button>
			{/if}
		</div>
	</div>

	{#if gitopsOnly}
		<GitOpsOnlyBanner />
	{/if}

	{#if error}
		<Alert.Root
			variant="destructive"
			class="flex items-center justify-between gap-3 rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
		>
			<Alert.Description>{error}</Alert.Description>
			<Button variant="outline" size="sm" class="rounded-full" onclick={() => void refresh()}>
				{i18n.t('common.retry')}
			</Button>
		</Alert.Root>
	{/if}

	{#if backupsPaused}
		<div
			class="animate-fade-in flex flex-col gap-3 rounded-2xl border border-l-[3px] border-amber-300 border-l-amber-500 bg-amber-50/90 px-5 py-3.5 dark:border-amber-900/60 dark:border-l-amber-500 dark:bg-amber-950/35 sm:flex-row sm:items-center sm:justify-between"
		>
			<div class="flex items-center gap-3">
				<span
					class="flex size-8 shrink-0 items-center justify-center rounded-full bg-amber-100 text-amber-700 dark:bg-amber-900/60 dark:text-amber-300"
				>
					<PauseCircleIcon class="size-4" aria-hidden="true" />
				</span>
				<div class="text-xs">
					<p class="font-semibold text-amber-950 dark:text-amber-100">
						{i18n.t('backups.list.pausedBannerTitle')}
					</p>
					<p class="mt-0.5 text-amber-800/80 dark:text-amber-300/80">
						{i18n.t('backups.list.pausedBannerDescription')}
					</p>
				</div>
			</div>
			<Button
				size="sm"
				class="shrink-0 self-start rounded-full bg-amber-600 text-white hover:bg-amber-700 sm:self-auto"
				disabled={busy}
				onclick={() => void resumeAll()}
			>
				{i18n.t('backups.list.resumeAll')}
			</Button>
		</div>
	{/if}

	<div class="flex flex-wrap items-center gap-1.5">
		{#each filterPills as pill (pill.id)}
			<Button
				type="button"
				size="sm"
				variant={filter === pill.id ? 'default' : 'outline'}
				class={cn(
					'rounded-full px-3.5 text-xs tabular-nums',
					filter !== pill.id && 'bg-card text-muted-foreground'
				)}
				aria-pressed={filter === pill.id}
				onclick={() => (filter = pill.id)}
			>
				{i18n.t(pill.labelKey)} ({pill.count})
			</Button>
		{/each}
	</div>

	{#if loading}
		<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
			{i18n.t('backups.list.loading')}
		</div>
	{:else if backups.length === 0}
		<div class="rounded-2xl border border-border bg-card p-10 text-center">
			<p class="text-sm font-medium">{i18n.t('backups.list.emptyTitle')}</p>
			<p class="mt-1 text-sm text-muted-foreground">
				{gitopsOnly
					? i18n.t('gitopsOnly.emptyHint')
					: i18n.t('backups.list.emptyDescription')}
			</p>
			{#if !gitopsOnly}
				<Button href="/backups/new" size="sm" class="mt-4 rounded-full">
					<PlusIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('backups.list.newBackup')}
				</Button>
			{/if}
		</div>
	{:else}
		<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
			<Table.Root>
				<Table.Header>
					<Table.Row
						class="border-b border-border bg-muted/40 text-[11px] uppercase tracking-wider text-muted-foreground hover:bg-transparent"
					>
						<Table.Head class="h-auto py-3.5 pl-6 pr-3 font-medium">
							{i18n.t('backups.list.table.backup')}
						</Table.Head>
						<Table.Head class="h-auto px-3 py-3.5 font-medium">
							{i18n.t('backups.list.table.schedule')}
						</Table.Head>
						<Table.Head class="h-auto px-3 py-3.5 font-medium">
							{i18n.t('backups.list.table.nextRun')}
						</Table.Head>
						<Table.Head class="h-auto px-3 py-3.5 font-medium">
							{i18n.t('backups.list.table.lastSnapshot')}
						</Table.Head>
						<Table.Head class="h-auto px-3 py-3.5 text-center font-medium">
							{i18n.t('backups.list.table.enabled')}
						</Table.Head>
						<Table.Head class="h-auto py-3.5 pl-3 pr-6 text-right font-medium">
							{i18n.t('backups.list.table.run')}
						</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#if filtered.length === 0}
						<Table.Row class="hover:bg-transparent">
							<Table.Cell colspan={6} class="px-6 py-10 text-center text-sm text-muted-foreground">
								{i18n.t('backups.list.emptyFilter')}
							</Table.Cell>
						</Table.Row>
					{/if}
					{#each filtered as backup (backup.id)}
						{@const status = effectiveStatus(backup)}
						{@const gitops = isGitOpsManaged(backup.managed_by)}
						{@const failed = status === 'failed'}
						{@const snapshot = backup.last_snapshot}
						{@const running = status === 'running'}
						<Table.Row
							class={cn(
								'group cursor-pointer border-b border-border/70 transition-colors hover:bg-muted/40',
								failed && 'border-l-[3px] border-l-rose-500',
								isDimmed(backup) && 'opacity-65'
							)}
							onclick={() => openBackup(backup)}
						>
							<Table.Cell class={cn('py-4 pr-3', failed ? 'pl-5' : 'pl-6')}>
								<div class="flex flex-wrap items-center gap-2">
									<a
										href={`/backups/${encodeURIComponent(backup.id)}`}
										class="rounded-full font-medium group-hover:underline focus-visible:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
										onclick={(event) => event.stopPropagation()}
									>
										{backup.name}
									</a>
									<BackupStatusBadge {status} />
									{#if gitops}
										<GitOpsBadge />
									{/if}
								</div>
								<div class="mt-1 font-mono text-xs text-muted-foreground">
									{backup.source_name} → {backup.repo_name}
								</div>
								{#if failed}
									<div class="mt-1 text-[11px] text-rose-600 dark:text-rose-400">
										{failureLine(backup)}
									</div>
								{/if}
								{#if running}
									<div class="mt-2 max-w-[220px]">
										<div
											class="mb-1 flex justify-between font-mono text-[11px] tabular-nums text-sky-600 dark:text-sky-400"
										>
											<span>{backup.run_progress ?? 0}%</span>
											<span>{backup.run_speed ?? '—'}</span>
										</div>
										<Progress
											value={backup.run_progress ?? 0}
											class="h-1.5 bg-sky-100 [&_[data-slot=progress-indicator]]:bg-sky-500 dark:bg-sky-950"
										/>
									</div>
								{/if}
							</Table.Cell>

							<Table.Cell class="whitespace-nowrap px-3 py-4">
								<div class="font-mono text-xs font-medium">
									{formatScheduleShort(backup.schedule, i18n.locale)}
								</div>
								<div class="mt-0.5 text-[11px] tabular-nums text-muted-foreground">
									{retentionShortSummary(backup.retention, i18n.locale)}
								</div>
							</Table.Cell>

							<Table.Cell class="whitespace-nowrap px-3 py-4">
								{#if nextRunLabel(backup) === i18n.t('backups.list.nextRunEmpty')}
									<span class="text-xs tabular-nums text-muted-foreground">
										{i18n.t('backups.list.nextRunEmpty')}
									</span>
								{:else}
									<Tooltip.Root>
										<Tooltip.Trigger>
											{#snippet child({ props })}
												<span {...props} class="text-xs tabular-nums">
													{nextRunLabel(backup)}
												</span>
											{/snippet}
										</Tooltip.Trigger>
										<Tooltip.Content class="whitespace-pre-line">
											{nextRunTooltip(backup)}
										</Tooltip.Content>
									</Tooltip.Root>
								{/if}
							</Table.Cell>

							<Table.Cell class="whitespace-nowrap px-3 py-4">
								{#if snapshot}
									<Tooltip.Root>
										<Tooltip.Trigger>
											{#snippet child({ props })}
												<span
													{...props}
													class="text-xs tabular-nums text-muted-foreground"
												>
													{preferences.formatTimestamp(snapshot.time, { now: new Date(now) })} ·{' '}
													<span class="font-mono">
														{formatBytes(snapshot.size_bytes, i18n.locale)}
													</span>
												</span>
											{/snippet}
										</Tooltip.Trigger>
										<Tooltip.Content class="whitespace-pre-line">
											{snapshotTooltip(backup)}
										</Tooltip.Content>
									</Tooltip.Root>
								{:else}
									<span class="text-xs text-muted-foreground">
										{i18n.t('backups.list.noSnapshot')}
									</span>
								{/if}
							</Table.Cell>

							<Table.Cell class="px-3 py-4 text-center" onclick={(event) => event.stopPropagation()}>
								{#if gitops || gitopsOnly}
									{@const lockedTip = gitopsOnly
										? i18n.t('gitopsOnly.switchLockedTip')
										: i18n.t('backups.list.gitopsLockedTip')}
									<Tooltip.Root>
										<Tooltip.Trigger>
											{#snippet child({ props })}
												<span
													{...props}
													class="inline-flex items-center gap-1.5"
													title={lockedTip}
												>
													<Switch
														checked={backup.schedule?.enabled ?? false}
														disabled={true}
														aria-label={i18n.t('backups.list.table.enabled')}
													/>
													<LockIcon class="size-3 text-muted-foreground" aria-hidden="true" />
												</span>
											{/snippet}
										</Tooltip.Trigger>
										<Tooltip.Content>{lockedTip}</Tooltip.Content>
									</Tooltip.Root>
								{:else}
									<Switch
										checked={backup.schedule?.enabled ?? false}
										disabled={mutatingId === backup.id}
										aria-label={i18n.t('backups.list.table.enabled')}
										onCheckedChange={(checked) => void toggleEnabled(backup, checked)}
									/>
								{/if}
							</Table.Cell>

							<Table.Cell
								class="whitespace-nowrap py-4 pl-3 pr-6 text-right"
								onclick={(event) => event.stopPropagation()}
							>
								{#if running}
									<Button
										type="button"
										variant="outline"
										size="icon-sm"
										class="rounded-full border-rose-200 bg-rose-50 text-rose-600 hover:bg-rose-100 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-400"
										title={i18n.t('backups.list.stopRun')}
										aria-label={i18n.t('backups.list.stopRun')}
										onclick={() => void stopBackup(backup)}
									>
										<SquareIcon class="size-3 fill-current" aria-hidden="true" />
									</Button>
								{:else}
									<Button
										type="button"
										variant="outline"
										size="icon-sm"
										class="rounded-full bg-card"
										title={i18n.t('backups.list.runNow')}
										aria-label={i18n.t('backups.list.runNow')}
										onclick={() => void startBackup(backup)}
									>
										<PlayIcon class="ml-0.5 size-3.5 fill-current" aria-hidden="true" />
									</Button>
								{/if}
							</Table.Cell>
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
		</div>
	{/if}
</div>

<PauseAllConfirm
	bind:open={pauseDialogOpen}
	uiCount={uiManagedCount}
	gitopsCount={gitopsCount}
	{busy}
	onConfirm={confirmPauseAll}
/>
