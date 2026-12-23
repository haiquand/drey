<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import ArrowRightIcon from '@lucide/svelte/icons/arrow-right';
	import GitBranchIcon from '@lucide/svelte/icons/git-branch';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PlayIcon from '@lucide/svelte/icons/play';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import SquareIcon from '@lucide/svelte/icons/square';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cronDescription } from '$lib/backups/v3/cron';
	import { createJobsApi } from '$lib/jobs/client';
	import {
		createJobRunPoller,
		createJobRunState,
		createJobsState,
		cancelJobRun,
		filterJobsByStatus,
		formatDuration,
		formatRunNumber,
		formatTimestamp,
		hasActiveJobRuns,
		isRunningJobRunStatus,
		isWaitingJobRunStatus,
		jobListCounts,
		jobFlowChain,
		jobFlowSummary,
		jobModeShortKey,
		jobStepCount,
		latestRunMap,
		loadJobRuns,
		loadJobs,
		runJob,
		sanitizeWarningMessage,
		type Job,
		type JobRun,
		type JobRunPoller,
		type JobRunState,
		type JobsState,
		type JobStatusFilter
	} from '$lib/jobs/flow';
	import { gitSyncOwnerName, isGitManaged } from '$lib/syncs/flow';
	import { preferences } from '$lib/preferences.svelte';
	import { cn } from '$lib/utils';
	import JobRunStatusPill from '$lib/components/jobs/JobRunStatusPill.svelte';
	import ConfirmDialog from './ConfirmDialog.svelte';

	const api = createJobsApi();
	const jobsState = $state<JobsState>(createJobsState());
	const runsState = $state<JobRunState>(createJobRunState());

	let filter = $state<JobStatusFilter>('all');
	let now = $state(Date.now());
	let poller: JobRunPoller | null = null;
	let destroyed = false;
	let refreshBusy = $state(false);

	let cancelOpen = $state(false);
	let cancelTargetJob = $state<Job | null>(null);
	let cancelTargetRun = $state<JobRun | null>(null);
	let cancelBusy = $state(false);
	let cancelError = $state<string | null>(null);

	const counts = $derived(jobListCounts(jobsState.jobs, runsState.runs));
	const latestRuns = $derived(latestRunMap(runsState.runs));
	const filteredJobs = $derived(filterJobsByStatus(jobsState.jobs, runsState.runs, filter));

	const filterPills = $derived<Array<{ id: JobStatusFilter; label: string; count: number }>>([
		{ id: 'all', label: i18n.t('jobs.filter.all'), count: counts.all },
		{ id: 'running', label: i18n.t('jobs.filter.running'), count: counts.running },
		{ id: 'waiting', label: i18n.t('jobs.filter.waiting'), count: counts.waiting },
		{ id: 'failed', label: i18n.t('jobs.filter.failed'), count: counts.failed }
	]);

	onMount(() => {
		void refreshAll();
		const clock = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => {
			destroyed = true;
			stopPoller();
			clearInterval(clock);
		};
	});

	async function refreshAll(): Promise<void> {
		refreshBusy = true;
		await Promise.all([
			loadJobs(jobsState, api),
			loadJobRuns(runsState, api, { limit: 100 })
		]);
		refreshBusy = false;
		syncPoller();
	}

	async function refreshJobs(): Promise<void> {
		await refreshAll();
	}

	function ensurePoller(): void {
		if (destroyed || poller) return;
		poller = createJobRunPoller({
			poll: async () => {
				if (destroyed) return;
				await Promise.all([
					loadJobs(jobsState, api),
					loadJobRuns(runsState, api, { limit: 100 })
				]);
				syncPoller();
			}
		});
		poller.start();
	}

	function stopPoller(): void {
		poller?.stop();
		poller = null;
	}

	function syncPoller(): void {
		if (destroyed) return;
		if (hasActiveJobRuns(runsState.runs)) ensurePoller();
		else stopPoller();
	}

	function openJob(job: Job): void {
		void goto(`/jobs/${encodeURIComponent(job.id)}`);
	}

	function scheduleHuman(job: Job): string {
		const schedule = job.schedule;
		if (!schedule?.enabled || !schedule.cron_expr?.trim()) {
			return i18n.t('jobs.list.manualOnly');
		}
		const description = cronDescription(schedule.cron_expr, i18n.locale);
		return description || schedule.cron_expr;
	}

	function scheduleHint(job: Job): string {
		const schedule = job.schedule;
		if (!schedule?.enabled || !schedule.cron_expr?.trim()) return '—';
		return `${schedule.cron_expr} · ${schedule.timezone || 'UTC'} · ${schedule.overlap_policy || 'skip'}`;
	}

	function nextRunLabel(job: Job): string {
		const schedule = job.schedule;
		if (!schedule?.enabled || !schedule.next_run_at) return '—';
		return preferences.formatTimestamp(schedule.next_run_at, { now: new Date(now) });
	}

	function nextRunTooltip(job: Job): string {
		const value = job.schedule?.next_run_at;
		return value ? preferences.formatTooltip(value) : '';
	}

	function lastRunTime(run: JobRun | null): string {
		if (!run) return i18n.t('jobs.list.neverRun');
		return formatTimestamp(run.started_at, new Date(now));
	}

	function lastRunDuration(run: JobRun | null): string {
		if (!run) return '';
		return formatDuration(run.started_at, run.finished_at ?? new Date(now).toISOString());
	}

	function jobFlowHint(job: Job): string {
		const schedule = job.schedule;
		const schedulePart =
			schedule?.enabled && schedule.cron_expr?.trim()
				? `${schedule.cron_expr} · ${schedule.timezone || 'UTC'}`
				: 'manual';
		const mapping = isGitManaged(job.managed_by)
			? `git:${gitSyncOwnerName(job.managed_by)}`
			: job.managed_by || 'ui';
		return `${schedulePart} · ${mapping}`;
	}

	function firstFailedStep(run: JobRun | null): string {
		if (!run) return '';
		const failed = (run.steps ?? []).find((step) => step.status === 'failed' || step.status === 'timed_out');
		if (!failed) return '';
		const message = sanitizeWarningMessage(failed.error_msg);
		return message ? `${failed.step_id} · ${message}` : failed.step_id;
	}

	async function runNow(job: Job): Promise<void> {
		const result = await runJob(jobsState, api, job.id);
		if (!result) {
			toast.error(jobsState.error ?? i18n.t('jobs.toast.runFailed'));
			return;
		}
		toast.success(i18n.t('jobs.toast.runStarted'));
		await loadJobRuns(runsState, api, { limit: 100 });
		if (!destroyed) ensurePoller();
		syncPoller();
	}

	function requestCancel(job: Job, run: JobRun): void {
		cancelTargetJob = job;
		cancelTargetRun = run;
		cancelError = null;
		cancelOpen = true;
	}

	async function confirmCancel(): Promise<void> {
		if (!cancelTargetRun) return;
		cancelBusy = true;
		cancelError = null;
		const ok = await cancelJobRun(runsState, api, cancelTargetRun.id);
		if (ok) {
			toast.success(i18n.t('jobs.toast.runCanceled'));
			cancelOpen = false;
			await Promise.all([
				loadJobRuns(runsState, api, { limit: 100 }),
				loadJobs(jobsState, api)
			]);
			syncPoller();
		} else {
			cancelError = runsState.actionError ?? i18n.t('jobs.toast.cancelFailed');
			toast.error(cancelError);
		}
		cancelBusy = false;
	}

	function runButtonState(job: Job): { disabled: boolean; label: string } {
		const status = latestRuns.get(job.id)?.status ?? '';
		if (isWaitingJobRunStatus(status)) {
			return { disabled: true, label: i18n.t('jobs.list.waitingDisabled') };
		}
		return { disabled: false, label: i18n.t('jobs.list.runNow') };
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('jobs.title')}</h1>
			<p class="mt-1.5 max-w-2xl text-sm text-muted-foreground">{i18n.t('jobs.subtitle')}</p>
		</div>
		<Button variant="outline" class="rounded-full" onclick={refreshJobs} disabled={refreshBusy}>
			{refreshBusy ? i18n.t('jobs.loading') : i18n.t('jobs.refresh')}
		</Button>
	</div>

	{#if jobsState.error}
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.error.title')}</Alert.Title>
			<Alert.Description class="text-inherit">{jobsState.error}</Alert.Description>
		</Alert.Root>
	{/if}
	{#if runsState.error}
		<Alert.Root class="rounded-2xl border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200">
			<Alert.Title>{i18n.t('jobs.error.title')}</Alert.Title>
			<Alert.Description class="text-inherit">{runsState.error}</Alert.Description>
		</Alert.Root>
	{/if}

	<div class="flex flex-wrap items-center gap-2">
		{#each filterPills as pill (pill.id)}
			<button
				type="button"
				class={cn(
					'inline-flex items-center gap-1.5 rounded-full border px-3.5 py-1.5 text-[13px] font-medium transition-colors',
					filter === pill.id
						? 'border-primary bg-primary text-primary-foreground'
						: 'border-border bg-card text-foreground hover:bg-muted/60'
				)}
				aria-pressed={filter === pill.id}
				onclick={() => (filter = pill.id)}
			>
				{pill.label}
				<span class={cn('tabular-nums text-[11px]', filter === pill.id ? 'opacity-75' : 'text-muted-foreground')}>
					{pill.count}
				</span>
			</button>
		{/each}
	</div>

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		<div class="overflow-x-auto">
			<Table.Root class="min-w-[960px]">
				<Table.Header>
					<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
						<Table.Head class="pl-5">{i18n.t('jobs.table.job')}</Table.Head>
						<Table.Head>{i18n.t('jobs.table.stepsMode')}</Table.Head>
						<Table.Head>{i18n.t('jobs.table.schedule')}</Table.Head>
						<Table.Head>{i18n.t('jobs.table.nextRun')}</Table.Head>
						<Table.Head>{i18n.t('jobs.table.lastRun')}</Table.Head>
						<Table.Head class="w-20 pr-5 text-center">{i18n.t('jobs.table.run')}</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#if jobsState.loading && jobsState.jobs.length === 0}
						{#each Array(3) as _, index (index)}
							<Table.Row>
								<Table.Cell class="pl-5 py-4">
									<Skeleton class="h-4 w-36 rounded-full" />
									<Skeleton class="mt-2 h-3 w-64 rounded-full" />
								</Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-16 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-32 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-24 rounded-full" /></Table.Cell>
								<Table.Cell><Skeleton class="h-4 w-28 rounded-full" /></Table.Cell>
								<Table.Cell class="pr-5"><Skeleton class="ml-auto size-9 rounded-full" /></Table.Cell>
							</Table.Row>
						{/each}
					{:else if jobsState.jobs.length === 0}
						<Table.Row>
							<Table.Cell colspan={6} class="px-6 py-12 text-center">
								<p class="text-sm font-medium">{i18n.t('jobs.emptyTitle')}</p>
								<p class="mx-auto mt-1 max-w-md text-sm text-muted-foreground">
									{i18n.t('jobs.emptyDescription')}
								</p>
							</Table.Cell>
						</Table.Row>
					{:else if filteredJobs.length === 0}
						<Table.Row>
							<Table.Cell colspan={6} class="px-6 py-10 text-center text-sm text-muted-foreground">
								{i18n.t('jobs.list.emptyFilter')}
							</Table.Cell>
						</Table.Row>
					{:else}
						{#each filteredJobs as job (job.id)}
							{@const latest = latestRuns.get(job.id) ?? null}
							{@const status = latest?.status ?? ''}
							{@const running = isRunningJobRunStatus(status)}
							{@const waiting = isWaitingJobRunStatus(status)}
							{@const failedStep = firstFailedStep(latest)}
							{@const gitManaged = isGitManaged(job.managed_by)}
							{@const modeKey = jobModeShortKey(job)}
							{@const runButton = runButtonState(job)}
							<Table.Row
								class={cn(
									'cursor-pointer border-b border-border/70 align-top transition-colors last:border-0 hover:bg-muted/40',
									status === 'failed' && 'shadow-[inset_3px_0_0_#f43f5e]'
								)}
								tabindex={0}
								onclick={() => openJob(job)}
								onkeydown={(event) => {
									if (event.key === 'Enter' || event.key === ' ') {
										event.preventDefault();
										openJob(job);
									}
								}}
							>
								<Table.Cell class="max-w-[360px] whitespace-normal py-3.5 pl-5 pr-4">
									<div class="flex flex-wrap items-center gap-2">
										<a
											href={`/jobs/${encodeURIComponent(job.id)}`}
											class="text-[13.5px] font-semibold hover:underline"
											onclick={(event) => event.stopPropagation()}
										>{job.name}</a
										>
										<JobRunStatusPill status={status || null} />
										{#if gitManaged}
											<a
												href={`/jobs/${encodeURIComponent(job.id)}/yaml`}
												class="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2 py-0.5 text-[10px] font-semibold tracking-wide text-muted-foreground transition-colors hover:text-foreground"
												title={i18n.t('jobs.badge.yamlTitle')}
												onclick={(event) => event.stopPropagation()}
											>
												<LockIcon class="size-3" aria-hidden="true" />
												{i18n.t('jobs.badge.yaml')}
											</a>
										{/if}
									</div>
									<p class="mt-1 truncate text-[11px] text-muted-foreground">{jobFlowSummary(job)}</p>
									<p class="mt-0.5 truncate font-mono text-[11px] text-muted-foreground" title={jobFlowChain(job)}>
										{jobFlowHint(job)}
									</p>
									{#if failedStep}
										<p class="mt-1 flex items-center gap-1 truncate text-[11px] text-rose-600 dark:text-rose-400" title={failedStep}>
											<TriangleAlertIcon class="size-3 shrink-0" aria-hidden="true" />
											{failedStep}
										</p>
									{/if}
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-3.5 pr-4">
									<div class="flex items-center gap-2">
										<span class="tabular-nums text-[13px] font-semibold">{jobStepCount(job)}</span>
										<span class="inline-flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-[11px] text-muted-foreground">
											{#if modeKey === 'jobs.list.modeDagShort'}
												<GitBranchIcon class="size-3" aria-hidden="true" />
											{:else}
												<ArrowRightIcon class="size-3" aria-hidden="true" />
											{/if}
											{i18n.t(modeKey)}
										</span>
									</div>
								</Table.Cell>
								<Table.Cell class="whitespace-normal py-3.5 pr-4">
									<p class="text-[13px] font-medium">{scheduleHuman(job)}</p>
									<p class="mt-0.5 font-mono text-[11px] text-muted-foreground">{scheduleHint(job)}</p>
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-3.5 pr-4">
									<span
										class="tabular-nums text-[13px]"
										title={nextRunTooltip(job)}
									>{nextRunLabel(job)}</span>
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-3.5 pr-4">
									<div class="tabular-nums text-[13px]" title={latest ? preferences.formatTooltip(latest.started_at) : ''}>
										{lastRunTime(latest)}
									</div>
									{#if latest}
										<div class="mt-1 flex flex-wrap items-center gap-1.5">
											<JobRunStatusPill status={latest.status} />
											<span class="text-[11px] text-muted-foreground">{lastRunDuration(latest)}</span>
										</div>
									{/if}
								</Table.Cell>
								<Table.Cell class="py-3.5 pr-5 text-center">
									{#if running && latest}
										<Button
											type="button"
											variant="outline"
											size="icon"
											class="rounded-full border-rose-200 bg-card text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-300 dark:hover:bg-rose-950/40"
											aria-label={i18n.t('jobs.list.cancelRun')}
											title={i18n.t('jobs.list.cancelRun')}
											onclick={(event) => {
												event.stopPropagation();
												requestCancel(job, latest);
											}}
										>
											<SquareIcon class="size-3.5 fill-current" aria-hidden="true" />
										</Button>
									{:else}
										<Button
											type="button"
											variant="outline"
											size="icon"
											class="rounded-full bg-card"
											disabled={runButton.disabled || jobsState.runningId === job.id}
											aria-label={runButton.label}
											title={runButton.label}
											onclick={(event) => {
												event.stopPropagation();
												void runNow(job);
											}}
										>
											{#if status === 'failed'}
												<RotateCcwIcon class="size-3.5" aria-hidden="true" />
											{:else}
												<PlayIcon
													class={cn('size-3.5', waiting && 'opacity-40')}
													aria-hidden="true"
												/>
											{/if}
										</Button>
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

<ConfirmDialog
	bind:open={cancelOpen}
	title={i18n.t('jobs.cancelDialog.title')}
	description={cancelTargetJob ? `${cancelTargetJob.name} · ${formatRunNumber(cancelTargetRun)}` : undefined}
	message={i18n.t('jobs.cancelDialog.description')}
	confirmLabel={cancelBusy ? i18n.t('jobs.cancelDialog.working') : i18n.t('jobs.cancelDialog.confirm')}
	busy={cancelBusy}
	error={cancelError}
	onConfirm={confirmCancel}
/>
