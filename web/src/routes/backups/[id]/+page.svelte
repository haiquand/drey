<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import PlayIcon from '@lucide/svelte/icons/play';
	import SquareIcon from '@lucide/svelte/icons/square';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import ArrowRightIcon from '@lucide/svelte/icons/arrow-right';
import HistoryIcon from '@lucide/svelte/icons/history';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Button } from '$lib/components/ui/button';
	import * as Alert from '$lib/components/ui/alert';
	import { i18n } from '$lib/i18n/index.svelte';
	import { backupsV3Api as api } from '$lib/backups/v3/client';
	import {
	isGitOpsManaged,
	selectBackupRun,
	type BackupRecord,
	type BackupRunRecord
} from '$lib/backups/v3/model';
	import {
		formatBytes,
		formatDuration,
		formatNumber
	} from '$lib/backups/v3/format';
	import { parseBackupLog, type ParsedBackupLogEntry } from '$lib/backups/v3/log';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
import { hasMissingPathWarning } from '$lib/runs/flow';
	import { formatScheduleShort } from '$lib/backups/v3/cron';
	import { retentionShortSummary } from '$lib/backups/v3/form';
	import {
		isPausedForSchedule,
		resolveBackupDisplayStatus,
		runDisplayStatus
	} from '$lib/backups/v3/status';
	import BackupStatusBadge from '$lib/components/backups/BackupStatusBadge.svelte';
	import GitOpsBadge from '$lib/components/backups/GitOpsBadge.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import DeleteBackupConfirm from '$lib/components/backups/DeleteBackupConfirm.svelte';
	import { cn } from '$lib/utils';

	const backupId = $derived(page.params.id ?? '');
	const requestedRunId = $derived(page.url.searchParams.get('run') ?? '');

	let loading = $state(true);
	let error = $state<string | null>(null);
	let backup = $state<BackupRecord | null>(null);
	let backupsPaused = $state(false);
	let gitopsOnly = $state(false);
	let now = $state(Date.now());
	let runningAction = $state(false);
	let deleteOpen = $state(false);
	let deleteBusy = $state(false);
	let deleteError = $state<string | null>(null);

	let logLines = $state<string[]>([]);
	let logViewMode = $state<'smart' | 'raw'>('smart');
	let logRunId = $state('');
	let logRunStatus = $state('');
	let logLive = $state(false);
	let logLoading = $state(false);
	let logAbort: AbortController | null = null;
	const parsedLog = $derived(parseBackupLog(logLines));
	const showSmartLog = $derived(logViewMode === 'smart' && parsedLog.hasStructuredOutput);

	function effectiveStatus(record: BackupRecord): BackupRecord['status'] {
		return resolveBackupDisplayStatus(record, backupsPaused);
	}

	const selection = $derived(
		backup ? selectBackupRun(backup, requestedRunId) : { run: undefined, historical: false }
	);
	const selectedRun = $derived(selection.run ?? null);
	const historical = $derived(selection.historical);
	const displayStatus = $derived.by<BackupRecord['status']>(() => {
		if (!backup) return 'idle';
		if (historical && selectedRun) return runDisplayStatus(selectedRun.status);
		return effectiveStatus(backup);
	});
	const gitops = $derived(backup ? isGitOpsManaged(backup.managed_by) : false);
	const latestRun = $derived(selectedRun ?? backup?.last_run ?? null);
	const isRunning = $derived(displayStatus === 'running');
	const isFailed = $derived(displayStatus === 'failed');
	const pausedForSchedule = $derived(backup ? isPausedForSchedule(backup, backupsPaused) : false);
	const failedRun = $derived(isFailed ? latestRun : null);
	const selectedWarnings = $derived(latestRun?.warnings ?? []);
	const selectedSnapshot = $derived.by(() => {
		if (!backup) return null;
		if (!historical) return backup.last_snapshot ?? null;
		const snapshotId = latestRun?.summary?.snapshot_id;
		if (!snapshotId) return null;
		return (
			backup.snapshots.find(
				(snapshot) =>
					snapshot.id === snapshotId ||
					snapshot.short_id === snapshotId ||
					snapshot.id.startsWith(snapshotId) ||
					snapshotId.startsWith(snapshot.short_id)
			) ?? null
		);
	});
	const displaySnapshots = $derived.by(() => {
		if (!backup) return [];
		if (!historical) return backup.snapshots;
		return selectedSnapshot ? [selectedSnapshot] : [];
	});

	function stopLogStream(): void {
		logAbort?.abort();
		logAbort = null;
	}

	async function fallbackHistoricalLog(runId: string, signal: AbortSignal): Promise<void> {
		try {
			const response = await api.getRunLog(runId);
			if (signal.aborted) return;
			logLines = response.available
				? response.content
						.split('\n')
						.map((line) => line.trimEnd())
						.filter((line) => line.length > 0)
				: [];
		} catch {
			if (!signal.aborted) logLines = [];
		} finally {
			if (!signal.aborted) logLoading = false;
		}
	}

	function loadLog(run: BackupRunRecord | null): void {
		if (!run) {
			stopLogStream();
			logRunId = '';
			logRunStatus = '';
			logLines = [];
			logLive = false;
			logLoading = false;
			return;
		}
		if (run.id === logRunId && run.status === logRunStatus) return;
		stopLogStream();
		logRunId = run.id;
		logRunStatus = run.status;
		logLines = [];
		logLoading = true;
		const controller = new AbortController();
		logAbort = controller;
		if (run.status === 'running') {
			logLive = true;
			void api
				.streamRunLog(run.id, {
					signal: controller.signal,
					onEvent: (event) => {
						if (controller.signal.aborted) return;
						if (event.type === 'log') {
							logLines = [...logLines, event.line];
						} else if (event.type === 'error') {
							logLines = [...logLines, event.message];
						} else if (event.type === 'done') {
							logLive = false;
							logLoading = false;
							void refresh();
						}
					}
				})
				.then(() => {
					if (controller.signal.aborted) return;
					logLoading = false;
					logLive = false;
					void refresh();
				})
				.catch(async () => {
					if (controller.signal.aborted) return;
					logLive = false;
					await fallbackHistoricalLog(run.id, controller.signal);
				});
		} else {
			logLive = false;
			void fallbackHistoricalLog(run.id, controller.signal);
		}
	}

	async function refresh(): Promise<void> {
		try {
			const record = await api.getBackup(backupId);
			backup = record;
			error = null;
			loadLog(selectBackupRun(record, requestedRunId).run ?? null);
		} catch {
			backup = null;
			error = i18n.t('backups.detail.notFoundDescription');
			loading = false;
			return;
		}
		// Pause state is supplementary; an auxiliary state failure must not turn
		// an existing, valid backup into a not-found screen.
		const epoch = runtimeState.epoch;
		try {
			const state = await api.getState();
			if (!runtimeState.syncFromState(state, { epoch })) return;
			backupsPaused = Boolean(state.backups_paused);
			gitopsOnly = Boolean(state.gitops_only);
		} catch {
			if (epoch !== runtimeState.epoch) return;
			backupsPaused = false;
			gitopsOnly = runtimeState.gitopsOnly;
		} finally {
			if (epoch === runtimeState.epoch) loading = false;
		}
	}

	onMount(() => {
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
			stopLogStream();
		};
	});

	$effect(() => {
		if (!backup) return;
		loadLog(selectedRun);
	});

	async function runNow(): Promise<void> {
		if (!backup) return;
		runningAction = true;
		try {
			await api.startBackup(backup.id);
			await refresh();
			toast.success(i18n.t('backups.detail.runStarted'));
		} catch {
			toast.error(i18n.t('backups.detail.runFailed'));
		} finally {
			runningAction = false;
		}
	}

	async function stopRun(): Promise<void> {
		if (!backup) return;
		runningAction = true;
		try {
			await api.stopBackup(backup.id);
			await refresh();
		} catch {
			toast.error(i18n.t('backups.toast.actionFailed'));
		} finally {
			runningAction = false;
		}
	}

	async function confirmDelete(): Promise<void> {
		if (!backup) return;
		deleteBusy = true;
		deleteError = null;
		try {
			const name = backup.name;
			await api.deleteBackup(backup.id);
			deleteOpen = false;
			toast.success(i18n.t('backups.toast.deleted', { name }));
			await goto('/backups');
		} catch (err) {
			deleteError = err instanceof Error ? err.message : i18n.t('backups.toast.actionFailed');
		} finally {
			deleteBusy = false;
		}
	}

	async function copyLog(): Promise<void> {
		const text = logLines.join('\n');
		try {
			if (navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(text);
			} else {
				const area = document.createElement('textarea');
				area.value = text;
				area.style.position = 'fixed';
				area.style.opacity = '0';
				document.body.appendChild(area);
				area.select();
				document.execCommand('copy');
				area.remove();
			}
			toast.success(i18n.t('backups.detail.log.copySuccess'));
		} catch {
			toast.error(i18n.t('backups.detail.log.copyFailed'));
		}
	}

	function parsedEntryClass(kind: ParsedBackupLogEntry['kind']): string {
		if (kind === 'error') return 'text-rose-400';
		if (kind === 'warning') return 'text-amber-300';
		if (kind === 'add') return 'text-emerald-400';
		if (kind === 'done') return 'text-sky-300';
		if (kind === 'stop') return 'text-amber-300';
		if (kind === 'info') return 'text-zinc-200';
		return 'text-zinc-400';
	}

	function nextRunText(record: BackupRecord): string {
		if (!record.schedule?.enabled) return i18n.t('backups.detail.card.notScheduled');
		if (pausedForSchedule) return i18n.t('backups.list.status.paused');
		const effective = effectiveStatus(record);
		if (effective === 'paused') return i18n.t('backups.list.status.paused');
		if (!record.schedule.next_run_at) return i18n.t('backups.list.nextRunEmpty');
		return preferences.formatTimestamp(record.schedule.next_run_at, { now: new Date(now) });
	}

	function nextRunSub(record: BackupRecord): string {
		if (!record.schedule?.enabled) return i18n.t('backups.manualOnly');
		if (pausedForSchedule || effectiveStatus(record) === 'paused') {
			return i18n.t('backups.list.status.paused');
		}
		return record.schedule.timezone || 'UTC';
	}

	function deltaText(run: BackupRunRecord | null): string {
		const added = run?.summary?.data_added;
		if (typeof added !== 'number') return '—';
		return i18n.t('backups.detail.card.delta', {
			size: formatBytes(added, i18n.locale)
		});
	}
</script>

{#if loading}
	<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else if !backup}
	<div class="space-y-4">
		<Alert.Root
			variant="destructive"
			class="rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
		>
			<Alert.Title>{i18n.t('backups.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>
				{error ?? i18n.t('backups.detail.notFoundDescription')}
			</Alert.Description>
		</Alert.Root>
		<Button href="/backups" variant="outline" class="rounded-full">
			{i18n.t('backups.detail.backToList')}
		</Button>
	</div>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/backups" class="text-xs">
						{i18n.t('backups.detail.breadcrumbBack')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium text-foreground">
						{backup.name}
					</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		{#if historical && backup}
			<div
				class="flex flex-wrap items-center justify-between gap-2 rounded-2xl border border-amber-200 bg-amber-50/80 px-4 py-2.5 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/35 dark:text-amber-100"
			>
				<span class="flex items-center gap-2">
					<HistoryIcon class="size-3.5 shrink-0" aria-hidden="true" />
					<span class="font-medium">{i18n.t('backups.detail.viewingHistorical')}</span>
					<span class="text-amber-800/70 dark:text-amber-300/70">·</span>
					<a
						href={`/backups/${encodeURIComponent(backup.id)}`}
						class="font-medium underline-offset-2 hover:underline"
					>
						{i18n.t('backups.detail.backToLatest')}
					</a>
				</span>
			</div>
		{/if}

		<div class="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
			<div>
				<div class="flex flex-wrap items-center gap-2.5">
					<h1 class="text-2xl font-semibold tracking-tight">{backup.name}</h1>
					<BackupStatusBadge status={displayStatus} />
					{#if gitops}
						<GitOpsBadge label={i18n.t('backups.config.gitopsBadge')} />
					{/if}
					{#if gitopsOnly}
						<GitOpsOnlyBadge />
					{/if}
					{#if latestRun?.parent_job_run}
						{@const parentJobRun = latestRun.parent_job_run}
						{#if parentJobRun.job_id}
							<a
								href={`/jobs/${encodeURIComponent(parentJobRun.job_id)}?run=${encodeURIComponent(parentJobRun.job_run_id)}`}
								class="inline-flex items-center gap-1 rounded-full border border-sky-200 bg-sky-50 px-2.5 py-0.5 text-[11px] font-medium text-sky-700 transition-colors hover:bg-sky-100 dark:border-sky-800/60 dark:bg-sky-950/40 dark:text-sky-300 dark:hover:bg-sky-900/50"
							>
								{i18n.t('backups.detail.viaJob', {
									name: parentJobRun.job_name || i18n.t('activity.runs.kind.job'),
									number: parentJobRun.run_number
								})}
							</a>
						{:else}
							<span
								class="inline-flex items-center rounded-full border border-sky-200 bg-sky-50 px-2.5 py-0.5 text-[11px] font-medium text-sky-700 dark:border-sky-800/60 dark:bg-sky-950/40 dark:text-sky-300"
							>
								{i18n.t('backups.detail.viaJob', {
									name: parentJobRun.job_name || i18n.t('activity.runs.kind.job'),
									number: parentJobRun.run_number
								})}
							</span>
						{/if}
					{/if}
				</div>
				<div class="mt-1.5 font-mono text-xs text-muted-foreground">
					{backup.source_name} → {backup.repo_name} ·{' '}
					{formatScheduleShort(backup.schedule, i18n.locale)}
				</div>
			</div>
			<div class="flex flex-wrap items-center gap-2">
				{#if isRunning}
					<Button
						class="rounded-full"
						disabled={runningAction}
						onclick={() => void stopRun()}
					>
						<SquareIcon class="size-3.5 fill-current" aria-hidden="true" />
						{i18n.t('backups.detail.stopRun')}
					</Button>
				{:else}
					<Button class="rounded-full" disabled={runningAction} onclick={() => void runNow()}>
						<PlayIcon class="size-3.5 fill-current" aria-hidden="true" />
						{i18n.t('backups.detail.runNow')}
					</Button>
				{/if}
				{#if !gitopsOnly}
					<Button
						href={`/backups/${encodeURIComponent(backup.id)}/config`}
						variant="outline"
						class="rounded-full bg-card"
					>
						<SlidersHorizontalIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('backups.detail.config')}
					</Button>
				{/if}
				{#if !gitops && !gitopsOnly}
					<Button
						variant="outline"
						class="rounded-full border-rose-200 bg-rose-50 text-rose-700 hover:bg-rose-100 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300"
						onclick={() => {
							deleteError = null;
							deleteOpen = true;
						}}
					>
						<Trash2Icon class="size-3.5" aria-hidden="true" />
						{i18n.t('backups.detail.delete')}
					</Button>
				{/if}
			</div>
		</div>

		{#if isFailed && failedRun}
			<div
				class="flex flex-col gap-4 rounded-2xl border border-l-[3px] border-rose-200 border-l-rose-500 bg-rose-50/90 px-5 py-4 dark:border-rose-900/60 dark:border-l-rose-500 dark:bg-rose-950/35 sm:flex-row sm:items-center sm:justify-between"
			>
				<div class="flex items-start gap-3 text-xs">
					<TriangleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-rose-600 dark:text-rose-400"
						aria-hidden="true"
					/>
					<div>
						<p class="font-semibold text-rose-800 dark:text-rose-300">
							{i18n.t('backups.detail.failureTitle')} ·{' '}
							<span class="tabular-nums">
								{preferences.formatShort(failedRun.finished_at ?? failedRun.started_at)}
							</span>
						</p>
						<p class="mt-0.5 font-mono text-rose-700 dark:text-rose-400">
							{failedRun.error ?? i18n.t('common.unknown')}
						</p>
					</div>
				</div>
				<Button
					size="sm"
					class="shrink-0 self-start rounded-full bg-rose-600 text-white hover:bg-rose-700 sm:self-auto"
					disabled={runningAction}
					onclick={() => void runNow()}
				>
					<RotateCcwIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('backups.detail.retryNow')}
				</Button>
			</div>
		{/if}

		{#if latestRun?.summary?.skipped_no_changes && !latestRun.summary.snapshot_id}
			<div
				data-testid="backup-skipped-no-changes"
				class="flex items-center gap-2.5 rounded-2xl border border-emerald-200 bg-emerald-50/80 px-5 py-3 text-xs font-medium text-emerald-800 dark:border-emerald-900/60 dark:bg-emerald-950/35 dark:text-emerald-200"
			>
				<span>{i18n.t('backups.detail.skippedNoChanges')}</span>
			</div>
		{/if}

		{#if selectedWarnings.length > 0}
			<div
				class="rounded-2xl border border-l-[3px] border-amber-300 border-l-amber-500 bg-amber-50/90 px-5 py-4 dark:border-amber-900/60 dark:border-l-amber-500 dark:bg-amber-950/35"
			>
				<p class="text-xs font-semibold text-amber-950 dark:text-amber-100">
					{hasMissingPathWarning(selectedWarnings)
						? i18n.t('backups.detail.missingPathWarnings', { n: selectedWarnings.length })
						: i18n.t('backups.detail.warningsTitle', { n: selectedWarnings.length })}
				</p>
				<ul class="mt-1.5 list-disc space-y-1 pl-4 text-xs text-amber-900/90 dark:text-amber-200/90">
					{#each selectedWarnings as warning, warningIndex (warningIndex)}
						<li class="break-words">{warning}</li>
					{/each}
				</ul>
			</div>
		{/if}

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
			<div class="rounded-2xl border border-border bg-card p-5">
				<p class="text-xs text-muted-foreground">{i18n.t('backups.detail.card.lastRun')}</p>
				{#if latestRun}
					<div class="mt-2 flex flex-wrap items-center gap-2">
						<BackupStatusBadge status={displayStatus} />
						<span class="text-xs tabular-nums text-muted-foreground">
							{preferences.formatTimestamp(latestRun.finished_at ?? latestRun.started_at, { now: new Date(now) })}
						</span>
					</div>
					<p class="mt-2 text-xs tabular-nums text-muted-foreground">
						<span class="font-mono">
							{formatDuration(latestRun.duration_ms, i18n.locale)}
						</span>
						· <span class="font-mono">{deltaText(latestRun)}</span>
					</p>
				{:else}
					<p class="mt-2 text-sm text-muted-foreground">
						{i18n.t('backups.detail.card.neverRun')}
					</p>
				{/if}
			</div>

			<div class="rounded-2xl border border-border bg-card p-5">
				<p class="text-xs text-muted-foreground">{i18n.t('backups.detail.card.snapshotSize')}</p>
				{#if selectedSnapshot}
					<p class="mt-2 font-mono text-xl font-semibold tabular-nums">
						{formatBytes(selectedSnapshot.size_bytes, i18n.locale)}
					</p>
					<p class="mt-1 text-xs tabular-nums text-muted-foreground">
						{i18n.t('backups.detail.card.files', {
							n: formatNumber(selectedSnapshot.files, i18n.locale)
						})}
					</p>
				{:else}
					<p class="mt-2 text-sm text-muted-foreground">
						{i18n.t('backups.detail.card.noSnapshot')}
					</p>
				{/if}
			</div>

			<div class="rounded-2xl border border-border bg-card p-5">
				<p class="text-xs text-muted-foreground">
					{i18n.t('backups.detail.card.nextScheduled')}
				</p>
				<p class="mt-2 text-xl font-semibold tabular-nums">{nextRunText(backup)}</p>
				<p class="mt-1 truncate font-mono text-xs text-muted-foreground">
					{nextRunSub(backup)}
				</p>
			</div>
		</div>

		<div
			class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-card px-5 py-3.5"
		>
			<div class="flex flex-wrap items-center gap-2 font-mono text-xs">
				<a
					href={backup.source_id ? `/sources/${encodeURIComponent(backup.source_id)}` : '/sources'}
					class="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-3 py-1 font-medium transition-colors hover:bg-muted/70"
				>
					{i18n.t('backups.detail.strip.source', { name: backup.source_name })}
					<ArrowUpRightIcon class="size-3 text-muted-foreground" aria-hidden="true" />
				</a>
				<ArrowRightIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
				<a
					href={`/repositories/${encodeURIComponent(backup.repo_id)}`}
					class="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-3 py-1 font-medium transition-colors hover:bg-muted/70"
				>
					{i18n.t('backups.detail.strip.repo', { name: backup.repo_name })}
					<ArrowUpRightIcon class="size-3 text-muted-foreground" aria-hidden="true" />
				</a>
			</div>
			<div class="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
				<span class="rounded-full border border-border bg-muted/50 px-2.5 py-1 text-muted-foreground">
					{i18n.t('backups.detail.strip.timezone', {
						timezone: backup.schedule?.timezone || 'UTC'
					})}
				</span>
				<span class="rounded-full border border-border bg-muted/50 px-2.5 py-1 text-muted-foreground">
					{i18n.t('backups.detail.strip.overlap', {
						policy: backup.schedule?.overlap_policy ?? 'skip'
					})}
				</span>
				<span class="rounded-full border border-border bg-muted/50 px-2.5 py-1 font-sans text-muted-foreground">
					{retentionShortSummary(backup.retention, i18n.locale)}
				</span>
				{#each backup.tags as tag (tag)}
					<span class="rounded-full border border-border bg-muted px-2.5 py-1 text-foreground">
						#{tag}
					</span>
				{/each}
			</div>
		</div>

		<div class="space-y-3 rounded-2xl border border-border bg-card p-5">
			<div class="flex flex-wrap items-center justify-between gap-2">
				<div class="flex items-center gap-2">
					<h2 class="text-sm font-semibold">{historical
						? i18n.t('backups.detail.log.titleHistorical')
						: i18n.t('backups.detail.log.title')}</h2>
					{#if latestRun}
						<span
							class={cn(
								'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-medium',
								logLive
									? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300'
									: 'border-border bg-muted/60 text-muted-foreground'
							)}
						>
							<i
								class={cn(
									'inline-block size-1.5 rounded-full bg-current',
									logLive && 'animate-pulse'
								)}
								aria-hidden="true"
							></i>
							{logLive
								? i18n.t('backups.detail.log.live')
								: i18n.t('backups.detail.log.historical')}
						</span>
					{/if}
				</div>
				<div class="flex items-center gap-2">
					{#if parsedLog.hasStructuredOutput}
						<Button
							variant="outline"
							size="sm"
							class="rounded-full bg-card"
							onclick={() => (logViewMode = logViewMode === 'smart' ? 'raw' : 'smart')}
						>
							{logViewMode === 'smart'
								? i18n.t('backups.detail.log.showRaw')
								: i18n.t('backups.detail.log.showSummary')}
						</Button>
					{/if}
					<Button
						variant="outline"
						size="sm"
						class="rounded-full bg-card"
						disabled={!latestRun}
						onclick={() => void copyLog()}
					>
						<CopyIcon class="size-3" aria-hidden="true" />
						{i18n.t('backups.detail.log.copy')}
					</Button>
				</div>
			</div>
			{#if showSmartLog && parsedLog.summary}
				{@const s = parsedLog.summary}
				<div class="rounded-2xl border border-border bg-muted/30 p-4 text-xs">
					<div class="mb-2.5 flex flex-wrap items-center justify-between gap-2">
						<span class="font-medium">{i18n.t('backups.detail.log.summaryTitle')}</span>
						{#if s.snapshot_id}
							<span class="font-mono text-[11px] text-muted-foreground">
								{i18n.t('backups.detail.log.snapshotId')}: #{s.snapshot_id.slice(0, 8)}
							</span>
						{/if}
					</div>
					<div class="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:grid-cols-7">
						{#if s.files_new !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.filesNew')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums text-emerald-700 dark:text-emerald-400">
									+{formatNumber(s.files_new, i18n.locale)}
								</p>
							</div>
						{/if}
						{#if s.files_changed !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.filesChanged')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums text-amber-700 dark:text-amber-400">
									~{formatNumber(s.files_changed, i18n.locale)}
								</p>
							</div>
						{/if}
						{#if s.files_unmodified !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.filesUnmodified')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums">
									{formatNumber(s.files_unmodified, i18n.locale)}
								</p>
							</div>
						{/if}
						{#if s.files_deleted !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.filesDeleted')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums text-rose-700 dark:text-rose-400">
									-{formatNumber(s.files_deleted, i18n.locale)}
								</p>
							</div>
						{/if}
						{#if s.data_added !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.dataAdded')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums">
									{formatBytes(s.data_added, i18n.locale)}
								</p>
							</div>
						{/if}
						{#if s.total_bytes_processed !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.bytesProcessed')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums">
									{formatBytes(s.total_bytes_processed, i18n.locale)}
								</p>
							</div>
						{/if}
						{#if s.total_duration_seconds !== undefined}
							<div>
								<p class="text-[11px] text-muted-foreground">{i18n.t('backups.detail.log.duration')}</p>
								<p class="mt-0.5 font-mono font-medium tabular-nums">
									{formatDuration(Math.round(s.total_duration_seconds * 1000), i18n.locale)}
								</p>
							</div>
						{/if}
					</div>
				</div>
			{/if}
			<div
				class="max-h-80 overflow-auto rounded-2xl border border-zinc-800 bg-zinc-950 p-4 font-mono text-[11px] leading-relaxed text-zinc-200"
			>
				{#if logLines.length === 0}
					<p class="text-zinc-500">
						{logLoading ? i18n.t('common.loading') : i18n.t('backups.detail.log.empty')}
					</p>
				{:else if showSmartLog}
					{#if parsedLog.entries.length > 0}
						{#each parsedLog.entries as entry, index (index)}
							<div class={cn('whitespace-pre', parsedEntryClass(entry.kind))}>{entry.text}</div>
						{/each}
					{:else}
						<p class="text-zinc-400">{i18n.t('backups.detail.log.noMessages')}</p>
					{/if}
					{#if parsedLog.hiddenStatusCount > 0}
						<p class="mt-2 text-[10px] text-zinc-500">
							{i18n.t('backups.detail.log.hiddenProgress', { n: parsedLog.hiddenStatusCount })}
						</p>
					{/if}
				{:else}
					{#each logLines as line, index (index)}
						<div class={cn('whitespace-pre', parsedEntryClass(line.includes('[ERR ]') ? 'error' : line.includes('[ADD ]') ? 'add' : line.includes('[DONE]') ? 'done' : line.includes('[STOP]') ? 'stop' : 'text'))}>{line}</div>
					{/each}
				{/if}
			</div>
		</div>

		<div class="overflow-hidden rounded-2xl border border-border bg-card">
			<div class="flex items-center justify-between border-b border-border px-5 py-4">
				<h2 class="text-sm font-semibold">{i18n.t('backups.detail.snapshots.title')}</h2>
				<span class="text-xs tabular-nums text-muted-foreground">
					{displaySnapshots.length}
				</span>
			</div>
			{#if displaySnapshots.length === 0}
				<div class="px-5 py-8 text-center text-sm text-muted-foreground">
					{i18n.t('backups.detail.snapshots.empty')}
				</div>
			{:else}
				<div class="divide-y divide-border/80">
					{#each displaySnapshots as snapshot (snapshot.id)}
						<a
							href={`/snapshots/${encodeURIComponent(backup.repo_id)}/${encodeURIComponent(snapshot.id)}`}
							class="flex flex-col gap-2 px-5 py-3.5 text-xs transition-colors hover:bg-muted/40 sm:flex-row sm:items-center sm:justify-between"
						>
							<div class="flex flex-wrap items-center gap-2.5">
								<span class="font-mono font-medium">#{snapshot.short_id}</span>
								<span
									class="tabular-nums text-muted-foreground"
									title={preferences.formatTooltip(snapshot.time)}
								>
									{preferences.formatTimestamp(snapshot.time, { now: new Date(now) })}
								</span>
								{#each snapshot.tags as tag (tag)}
									<span
										class="rounded-full border border-border bg-muted px-2 py-0.5 font-mono text-[10px] text-muted-foreground"
									>
										{tag}
									</span>
								{/each}
							</div>
							<div class="flex flex-wrap items-center gap-3 tabular-nums">
								<span class="text-muted-foreground">
									{i18n.t('backups.detail.snapshots.files', {
										n: formatNumber(snapshot.files, i18n.locale)
									})}
								</span>
								<span class="font-mono font-medium">
									{formatBytes(snapshot.size_bytes, i18n.locale)}
								</span>
								<span
									class="rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 font-mono text-[11px] text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300"
								>
									{i18n.t('backups.detail.snapshots.added', { n: snapshot.added })}
								</span>
								<span
									class="rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 font-mono text-[11px] text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300"
								>
									{i18n.t('backups.detail.snapshots.modified', { n: snapshot.modified })}
								</span>
								<ArrowUpRightIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
							</div>
						</a>
					{/each}
				</div>
			{/if}
		</div>
	</div>

	<DeleteBackupConfirm
		bind:open={deleteOpen}
		name={backup.name}
		busy={deleteBusy}
		error={deleteError}
		onConfirm={confirmDelete}
	/>
{/if}
