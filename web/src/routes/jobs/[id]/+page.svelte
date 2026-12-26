<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { page } from '$app/state';
	import { replaceState } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import CheckIcon from '@lucide/svelte/icons/check';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import GitBranchIcon from '@lucide/svelte/icons/git-branch';
	import HandIcon from '@lucide/svelte/icons/hand';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PlayIcon from '@lucide/svelte/icons/play';
	import SearchIcon from '@lucide/svelte/icons/search';
	import SquareIcon from '@lucide/svelte/icons/square';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Alert from '$lib/components/ui/alert';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { cronDescription } from '$lib/backups/v3/cron';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { createJobsApi } from '$lib/jobs/client';
	import { createHooksApi } from '$lib/hooks/client';
	import { createRepositoriesApi } from '$lib/repositories/client';
	import {
		assembleStepLogLines,
		cancelJobRun as cancelRunState,
		copiedSnapshotsCount,
		createJobRunPoller,
		createJobRunState,
		currentRunForJob,
		describeError,
		extractJobSteps,
		fetchJobRunLog,
		filterLogLines,
		formatDuration,
		formatRunNumber,
		formatStepRetry,
		formatStepTimeout,
		formatTimestamp,
		highlightLogParts,
		isContinueOnAlways,
		isHistoryRun,
		isRunningJobRunStatus,
		isTerminalJobRunStatus,
		isWaitingJobRunStatus,
		jobFlowChain,
		jobRunWarnings,
		pollJobRunDetail,
		recentRunsForDropdown,
		runBelongsToJob,
		sanitizeStepOutput,
		sanitizeWarningMessage,
		sortJobRunsNewestFirst,
		stepCopySummary,
		stepStatusKey,
		visibleStepLog,
		type Job,
		type JobHookCatalogEntry,
		type JobRun,
		type JobRunLog,
		type JobRunPoller,
		type JobRunState,
		type JobStepRun
	} from '$lib/jobs/flow';
	import { createSyncsApi } from '$lib/syncs/client';
	import { gitManagedTitle, gitSyncOwnerName, isGitManaged } from '$lib/syncs/flow';
	import { cn } from '$lib/utils';
	import JobFlowDag from '$lib/components/jobs/JobFlowDag.svelte';
	import JobHooksStrip from '$lib/components/jobs/JobHooksStrip.svelte';
	import JobRunStatusPill from '$lib/components/jobs/JobRunStatusPill.svelte';
	import ApprovalDialog from '../runs/[id]/ApprovalDialog.svelte';
	import ConfirmDialog from '../ConfirmDialog.svelte';

	const api = createJobsApi();
	const hooksApi = createHooksApi();
	const reposApi = createRepositoriesApi();
	const syncsApi = createSyncsApi();
	const cancelRunStateHolder = $state<JobRunState>(createJobRunState());

	const jobId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let notFound = $state(false);
	let loadError = $state<string | null>(null);
	let actionError = $state<string | null>(null);
	let job = $state<Job | null>(null);
	let runs = $state<JobRun[]>([]);
	let selectedRun = $state<JobRun | null>(null);
	let selectedRunId = $state<string | null>(null);
	let selectedStepId = $state('');
	let rightTab = $state<'log' | 'params'>('log');
	let logQuery = $state('');
	let runLog = $state<JobRunLog | null>(null);
	let logRequestedRunId = $state('');
	let logLoadedRunId = $state('');
	let logLoading = $state(false);
	let logError = $state<string | null>(null);
	let logContainer = $state<HTMLDivElement | null>(null);
	let now = $state(Date.now());

	let syncName = $state('');
	let syncId = $state('');
	let hooksCatalog = $state<JobHookCatalogEntry[]>([]);
	let hooksCatalogError = $state(false);
	let repoNamesById = $state<Record<string, string>>({});

	let runBusy = $state(false);
	let cancelOpen = $state(false);
	let cancelBusy = $state(false);
	let cancelError = $state<string | null>(null);

	let approvalOpen = $state(false);
	let approvalMode = $state<'approve' | 'reject'>('approve');
	let approvalStep = $state<JobStepRun | null>(null);
	let approvalError = $state<string | null>(null);
	let approvalBusy = $state(false);

	let poller: JobRunPoller | null = null;
	let destroyed = false;
	let loadedId = '';
	let requestSeq = 0;
	let logSeq = 0;
	let pollInFlight = false;

	const jobSteps = $derived(extractJobSteps(job));

	const jobStepsList = $derived(
		jobSteps.length > 0
			? jobSteps
			: (selectedRun?.steps ?? []).map((step) => ({
					id: step.step_id,
					action: step.action,
					depends: [] as string[],
					hasExplicitDepends: false,
					params: {} as Record<string, unknown>,
					continueOn: undefined as string | undefined,
					raw: {} as Record<string, unknown>
				}))
	);

	const currentRun = $derived(currentRunForJob(runs));
	const viewingHistory = $derived(isHistoryRun(selectedRun, currentRun));
	const selectedStepDef = $derived(
		jobSteps.find((step) => step.id === selectedStepId) ??
			jobSteps[0] ??
			null
	);
	const selectedStepRun = $derived(
		(selectedRun?.steps ?? []).find((step) => step.step_id === selectedStepId) ?? null
	);
	const selectedStepRunId = $derived(selectedStepRun?.run_id ?? '');
	const waitingStep = $derived(
		(selectedRun?.steps ?? []).find((step) => step.status === 'waiting_approval') ?? null
	);
	const failedStep = $derived(
		(selectedRun?.steps ?? []).find(
			(step) => step.status === 'failed' || step.status === 'timed_out'
		) ?? null
	);
	const warnings = $derived(jobRunWarnings(selectedRun));
	const syncHref = $derived(syncId ? `/gitops/${encodeURIComponent(syncId)}` : '/gitops');
	const activeLog = $derived(
		visibleStepLog({
			selectedStepRunId,
			requestedRunId: logRequestedRunId,
			loadedRunId: logLoadedRunId,
			log: runLog
		})
	);
	const logLines = $derived(
		assembleStepLogLines({
			persistedLog: activeLog,
			output: selectedStepRun?.output ?? null,
			errorMsg: selectedStepRun?.error_msg ?? null
		})
	);
	const filteredLog = $derived(filterLogLines(logLines, logQuery));
	const recentRuns = $derived(recentRunsForDropdown(runs));
	const selectedScheduleHuman = $derived.by(() => {
		const schedule = job?.schedule;
		if (!schedule?.enabled || !schedule.cron_expr?.trim()) {
			return i18n.t('jobs.list.manualOnly');
		}
		return cronDescription(schedule.cron_expr, i18n.locale) || schedule.cron_expr;
	});
	const selectedRunActive = $derived(
		Boolean(selectedRun && !isTerminalJobRunStatus(selectedRun.status))
	);

	onMount(() => {
		const clock = setInterval(() => {
			now = Date.now();
		}, 10_000);
		return () => {
			destroyed = true;
			stopPoller();
			logSeq += 1;
			clearInterval(clock);
		};
	});

	$effect(() => {
		const id = jobId;
		if (!id || id === untrack(() => loadedId)) return;
		loadedId = id;
		untrack(() => {
			void loadJob(id);
		});
	});

	$effect(() => {
		const runId = selectedStepRunId;
		if (!runId) {
			untrack(() => {
				logRequestedRunId = '';
				logLoadedRunId = '';
				runLog = null;
				logLoading = false;
				logError = null;
			});
			return;
		}
		if (runId !== untrack(() => logRequestedRunId)) {
			untrack(() => {
				void loadStepLog(runId);
			});
		}
	});

	$effect(() => {
		const count = filteredLog.length;
		const step = selectedStepId;
		if (!count || !step) return;
		const live =
			Boolean(selectedRun && !isTerminalJobRunStatus(selectedRun.status)) ||
			selectedStepRun?.status === 'running' ||
			selectedStepRun?.status === 'waiting_approval';
		if (!live || !logContainer) return;
		void tick().then(() => {
			if (logContainer) logContainer.scrollTop = logContainer.scrollHeight;
		});
	});

	function resetState(): void {
		job = null;
		runs = [];
		selectedRun = null;
		selectedRunId = null;
		selectedStepId = '';
		rightTab = 'log';
		logQuery = '';
		runLog = null;
		logRequestedRunId = '';
		logLoadedRunId = '';
		logLoading = false;
		logError = null;
		syncId = '';
		syncName = '';
		hooksCatalog = [];
		hooksCatalogError = false;
		actionError = null;
		approvalError = null;
		approvalOpen = false;
		cancelOpen = false;
		stopPoller();
		logSeq += 1;
	}

	async function loadJob(id: string): Promise<void> {
		const seq = ++requestSeq;
		loading = true;
		notFound = false;
		loadError = null;
		resetState();
		try {
			const [jobData, runList, syncList, hookList, repoList] = await Promise.all([
				api.getJob(id),
				api.listRuns({ jobId: id, limit: 50 }),
				syncsApi.listSyncs().catch(() => []),
				hooksApi.listHooks().catch(() => null),
				reposApi.listRepositories().catch(() => [])
			]);
			if (seq !== requestSeq || id !== jobId) return;
			const repoMap: Record<string, string> = {};
			for (const repo of repoList) repoMap[repo.id] = repo.name;
			repoNamesById = repoMap;
			job = jobData;
			runs = sortJobRunsNewestFirst(runList);
			if (Array.isArray(hookList)) {
				hooksCatalog = hookList.map((hook) => ({ id: hook.id, name: hook.name }));
				hooksCatalogError = false;
			} else {
				hooksCatalog = [];
				hooksCatalogError = true;
			}
			if (isGitManaged(jobData.managed_by)) {
				const owner = gitSyncOwnerName(jobData.managed_by);
				syncName = owner;
				const match = syncList.find((candidate) => candidate.name === owner);
				syncId = match?.id ?? '';
			}
			const requested = page.url.searchParams.get('run')?.trim() || '';
			const initialId = requested || runs[0]?.id || null;
			if (initialId) {
				const loadOwnedRun = async (runId: string | null | undefined): Promise<JobRun | null> => {
					const target = (runId ?? '').trim();
					if (!target) return null;
					try {
						const candidate = await api.getRun(target);
						return runBelongsToJob(candidate, id) ? candidate : null;
					} catch {
						return null;
					}
				};
				let loadedRun = await loadOwnedRun(initialId);
				if (seq !== requestSeq || id !== jobId) return;
				if (!loadedRun && runs[0] && runs[0].id !== initialId) {
					loadedRun = await loadOwnedRun(runs[0].id);
				}
				if (seq !== requestSeq || id !== jobId) return;
				if (loadedRun) {
					selectedRunId = loadedRun.id;
					selectedRun = loadedRun;
				} else if (runs[0]) {
					selectedRunId = runs[0].id;
				}
			}
			if (seq !== requestSeq || id !== jobId) return;
			selectedStepId = pickDefaultStep(extractJobSteps(jobData), selectedRun);
			loading = false;
			syncPoller();
		} catch (error) {
			if (seq !== requestSeq || id !== jobId) return;
			const message = describeError(error);
			if (/not found|404/i.test(message)) {
				notFound = true;
			} else {
				loadError = message;
			}
			loading = false;
		}
	}

	function pickDefaultStep(steps: Array<{ id: string }>, run: JobRun | null): string {
		const available = new Set(steps.map((step) => step.id));
		const statusOrder = [
			'waiting_approval',
			'running',
			'failed',
			'timed_out',
			'completed_with_warnings',
			'completed'
		];
		for (const status of statusOrder) {
			const found = (run?.steps ?? []).find(
				(step) => step.status === status && available.has(step.step_id)
			);
			if (found) return found.step_id;
		}
		const firstDefined = steps[0]?.id;
		if (firstDefined) return firstDefined;
		return run?.steps?.[0]?.step_id ?? '';
	}

	async function refreshJobRuns(options: { selectRunId?: string | null; preserveStep?: boolean } = {}): Promise<void> {
		if (!jobId) return;
		try {
			const nextRuns = sortJobRunsNewestFirst(
				await api.listRuns({ jobId, limit: 50 })
			);
			if (jobId !== loadedId) return;
			runs = nextRuns;
			const targetId =
				options.selectRunId ??
				selectedRunId ??
				nextRuns[0]?.id ??
				null;
			if (targetId) {
				const fresh = await api.getRun(targetId);
				if (jobId !== loadedId) return;
				if (!runBelongsToJob(fresh, jobId)) return;
				selectedRunId = fresh.id;
				selectedRun = fresh;
				const stepExists = fresh.steps?.some((step) => step.step_id === selectedStepId);
				if (!options.preserveStep || !stepExists) {
					selectedStepId = pickDefaultStep(jobSteps, fresh);
				}
			}
			syncPoller();
		} catch (error) {
			if (jobId === loadedId) actionError = describeError(error);
		}
	}

	function stopPoller(): void {
		poller?.stop();
		poller = null;
	}

	function ensurePoller(): void {
		if (destroyed || poller) return;
		poller = createJobRunPoller({
			intervalMs: 2000,
			poll: async () => {
				await pollOnce();
			}
		});
		poller.start();
	}

	function shouldKeepPolling(): boolean {
		if (selectedRunActive) return true;
		return runs.some(
			(run) => !isTerminalJobRunStatus(run.status) || run.status === 'waiting_approval'
		);
	}

	function syncPoller(): void {
		if (destroyed) return;
		if (shouldKeepPolling()) ensurePoller();
		else stopPoller();
	}

	async function pollOnce(): Promise<void> {
		if (destroyed || pollInFlight || !jobId) return;
		pollInFlight = true;
		try {
			const result = await pollJobRunDetail({
				api,
				jobId,
				selectedRunId: selectedRunId ?? undefined,
				limit: 50
			});
			if (destroyed || jobId !== loadedId) return;
			runs = result.runs;
			if (result.run && (!selectedRunId || result.run.id === selectedRunId)) {
				selectedRun = result.run;
				if (!selectedStepId) selectedStepId = pickDefaultStep(extractJobSteps(job), result.run);
			}
			if (!result.active) {
				stopPoller();
			} else {
				const freshStep = (result.run?.steps ?? []).find(
					(step) => step.step_id === selectedStepId
				);
				if (freshStep?.run_id) void loadStepLog(freshStep.run_id, true);
			}
			syncPoller();
		} catch {
			// Keep polling until the run reaches a terminal state or the page unmounts.
		} finally {
			pollInFlight = false;
		}
	}

	async function loadStepLog(runId: string, force = false): Promise<void> {
		const id = runId.trim();
		if (!id) return;
		if (logLoading && logRequestedRunId === id) return;
		if (!force && logRequestedRunId === id && logLoadedRunId === id && runLog) return;
		const seq = ++logSeq;
		if (logLoadedRunId !== id) {
			// Never flash the previous step's log while the next one loads.
			runLog = null;
			logLoadedRunId = '';
		}
		logRequestedRunId = id;
		logLoading = true;
		logError = null;
		try {
			const data = await fetchJobRunLog(api, id);
			if (seq !== logSeq || destroyed) return;
			if (data) {
				runLog = data;
				logLoadedRunId = id;
			} else {
				runLog = null;
				logLoadedRunId = '';
			}
		} catch (error) {
			if (seq !== logSeq || destroyed) return;
			runLog = null;
			logLoadedRunId = '';
			logError = describeError(error);
		} finally {
			if (seq === logSeq) logLoading = false;
		}
	}

	function updateRunParam(runId: string | null): void {
		if (typeof window === 'undefined') return;
		try {
			const url = new URL(window.location.href);
			if (runId) url.searchParams.set('run', runId);
			else url.searchParams.delete('run');
			replaceState(url, page.state);
		} catch {
			// URL deep-link updates are best-effort.
		}
	}

	function selectStep(stepId: string): void {
		selectedStepId = stepId;
		if (selectedStepRunId) {
			void loadStepLog(selectedStepRunId);
		}
	}

	async function selectRun(run: JobRun): Promise<void> {
		if (!jobId) return;
		actionError = null;
		try {
			const fresh = await api.getRun(run.id);
			if (!runBelongsToJob(fresh, jobId)) {
				actionError = i18n.t('jobs.errors.generic');
				return;
			}
			selectedRunId = fresh.id;
			selectedRun = fresh;
			selectedStepId = pickDefaultStep(jobSteps, fresh);
			const isCurrent = runs[0]?.id === fresh.id;
			updateRunParam(isCurrent ? null : fresh.id);
			syncPoller();
		} catch (error) {
			actionError = describeError(error);
		}
	}

	async function backToCurrent(): Promise<void> {
		const current = runs[0] ?? currentRun;
		if (!current) return;
		await selectRun(current);
	}

	async function runNow(): Promise<void> {
		if (!job || !jobId) return;
		runBusy = true;
		actionError = null;
		try {
			const result = await api.runJob(jobId);
			toast.success(i18n.t('jobs.toast.runStarted'));
			await refreshJobRuns({ selectRunId: result.job_run_id });
			updateRunParam(null);
			ensurePoller();
		} catch (error) {
			const message = describeError(error);
			actionError = message;
			toast.error(message || i18n.t('jobs.toast.runFailed'));
		} finally {
			runBusy = false;
		}
	}

	function requestCancel(): void {
		cancelError = null;
		cancelOpen = true;
	}

	async function confirmCancel(): Promise<void> {
		if (!selectedRun) return;
		cancelBusy = true;
		cancelError = null;
		cancelRunStateHolder.selected = selectedRun;
		const ok = await cancelRunState(cancelRunStateHolder, api, selectedRun.id);
		if (ok) {
			toast.success(i18n.t('jobs.toast.runCanceled'));
			cancelOpen = false;
			await refreshJobRuns({ preserveStep: true });
		} else {
			cancelError = cancelRunStateHolder.actionError ?? i18n.t('jobs.toast.cancelFailed');
			toast.error(cancelError);
		}
		cancelBusy = false;
	}

	function openApproval(step: JobStepRun | null, mode: 'approve' | 'reject'): void {
		if (!step) return;
		approvalStep = step;
		approvalMode = mode;
		approvalError = null;
		approvalOpen = true;
	}

	async function submitApproval(actor: string, reason: string): Promise<boolean> {
		if (!selectedRun || !approvalStep) return false;
		const trimmedActor = actor.trim();
		if (!trimmedActor) {
			approvalError = i18n.t(
				approvalMode === 'approve'
					? 'jobs.approval.actorRequired'
					: 'jobs.approval.rejectActorRequired'
			);
			return false;
		}
		if (approvalMode === 'reject' && !reason.trim()) {
			approvalError = i18n.t('jobs.approval.reasonRequired');
			return false;
		}
		approvalBusy = true;
		approvalError = null;
		try {
			if (approvalMode === 'approve') {
				await api.approveStep(selectedRun.id, approvalStep.step_id, trimmedActor);
				toast.success(i18n.t('jobs.toast.approved'));
			} else {
				await api.rejectStep(selectedRun.id, approvalStep.step_id, trimmedActor, reason.trim());
				toast.success(i18n.t('jobs.toast.rejected'));
			}
			await refreshJobRuns({ preserveStep: true });
			ensurePoller();
			return true;
		} catch (error) {
			const message = describeError(error);
			approvalError = message;
			actionError = message;
			toast.error(message || i18n.t('jobs.toast.decisionFailed'));
			return false;
		} finally {
			approvalBusy = false;
		}
	}

	async function copyLog(): Promise<void> {
		const text = logLines.join('\n');
		const ok = await copyTextToClipboard(text);
		if (ok) toast.success(i18n.t('jobs.detail.logCopied'));
		else toast.error(i18n.t('jobs.detail.logCopyFailed'));
	}

	function stepDuration(step: JobStepRun | null | undefined): string {
		if (!step?.started_at) return '—';
		return formatDuration(step.started_at, step.finished_at ?? new Date(now).toISOString());
	}

	function stepError(step: JobStepRun | null | undefined): string {
		return sanitizeWarningMessage(step?.error_msg);
	}

	function formattedParams(params: Record<string, unknown>): string {
		const sanitized = sanitizeStepOutput(params);
		try {
			return JSON.stringify(sanitized, null, 2);
		} catch {
			return '{}';
		}
	}

	function formattedOutput(output: Record<string, unknown> | null | undefined): string {
		const sanitized = sanitizeStepOutput(output);
		if (!sanitized || (typeof sanitized === 'object' && Object.keys(sanitized).length === 0)) {
			return '';
		}
		try {
			return JSON.stringify(sanitized, null, 2);
		} catch {
			return '';
		}
	}

	function runTriggerLabel(run: JobRun | null): string {
		if (!run) return i18n.t('jobs.detail.trigger.manual');
		return run.trigger === 'schedule'
			? i18n.t('jobs.detail.trigger.schedule')
			: i18n.t('jobs.detail.trigger.manual');
	}
</script>

{#if loading}
	<div class="space-y-4">
		<Skeleton class="h-4 w-40 rounded-full" />
		<Skeleton class="h-8 w-72 rounded-full" />
		<Skeleton class="h-48 w-full rounded-2xl" />
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description class="text-inherit">{i18n.t('jobs.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button href="/jobs" variant="outline" class="rounded-full">
			<ArrowLeftIcon class="size-4" aria-hidden="true" />
			{i18n.t('jobs.detail.back')}
		</Button>
	</div>
{:else if loadError}
	<div class="space-y-4">
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.detail.loadErrorTitle')}</Alert.Title>
			<Alert.Description class="text-inherit">{loadError}</Alert.Description>
		</Alert.Root>
		<Button href="/jobs" variant="outline" class="rounded-full">
			<ArrowLeftIcon class="size-4" aria-hidden="true" />
			{i18n.t('jobs.detail.back')}
		</Button>
	</div>
{:else if !job}
	<div class="space-y-4">
		<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
			<Alert.Title>{i18n.t('jobs.detail.loadErrorTitle')}</Alert.Title>
			<Alert.Description class="text-inherit">{i18n.t('jobs.errors.generic')}</Alert.Description>
		</Alert.Root>
		<Button href="/jobs" variant="outline" class="rounded-full">
			<ArrowLeftIcon class="size-4" aria-hidden="true" />
			{i18n.t('jobs.detail.back')}
		</Button>
	</div>
{:else}
	<div class="space-y-5">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/jobs" class="text-xs">
						{i18n.t('jobs.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium text-foreground">{job.name}</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		{#if selectedRun && !viewingHistory && isWaitingJobRunStatus(selectedRun.status) && waitingStep}
			<div
				class="sticky top-0 z-20 flex flex-wrap items-center gap-3 overflow-hidden rounded-2xl border border-amber-300 bg-amber-50 px-4 py-3.5 shadow-xs dark:border-amber-900/60 dark:bg-amber-950/35"
				data-waiting-banner
			>
				<span class="absolute left-0 top-0 bottom-0 w-[3px] bg-amber-500" aria-hidden="true"></span>
				<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-amber-100 text-amber-700 dark:bg-amber-950/70 dark:text-amber-300">
					<HandIcon class="size-4" aria-hidden="true" />
				</span>
				<span class="min-w-0">
					<span class="block text-sm font-semibold text-amber-900 dark:text-amber-200">
						{i18n.t('jobs.detail.waitingTitle')}
					</span>
					<span class="mt-0.5 block font-mono text-[11px] text-amber-700/90 dark:text-amber-300/90">
						{i18n.t('jobs.detail.waitingStep', { step: waitingStep.step_id })} · {stepDuration(waitingStep)}
					</span>
				</span>
				<span class="ml-auto flex flex-wrap items-center gap-2">
					<Button
						size="sm"
						class="rounded-full bg-emerald-600 text-white hover:bg-emerald-700"
						onclick={() => openApproval(waitingStep, 'approve')}
					>
						<CheckIcon class="size-4" aria-hidden="true" />
						{i18n.t('jobs.detail.approve')}
					</Button>
					<Button
						size="sm"
						variant="outline"
						class="rounded-full border-rose-300 bg-card text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-300 dark:hover:bg-rose-950/40"
						onclick={() => openApproval(waitingStep, 'reject')}
					>
						<XIcon class="size-4" aria-hidden="true" />
						{i18n.t('jobs.detail.reject')}
					</Button>
				</span>
			</div>
		{/if}

		<div class="flex flex-wrap items-start justify-between gap-4">
			<div class="min-w-0">
				<div class="flex flex-wrap items-center gap-2">
					<h1 class="text-[22px] font-semibold leading-tight tracking-tight">{job.name}</h1>
					<JobRunStatusPill status={selectedRun?.status ?? null} />
					<a
						href={`/jobs/${encodeURIComponent(job.id)}/yaml`}
						class="inline-flex items-center gap-1 rounded-full border border-border bg-card px-2.5 py-0.5 text-[10px] font-semibold tracking-wide text-muted-foreground transition-colors hover:text-foreground"
						title={i18n.t('jobs.badge.yamlTitle')}
					>
						<LockIcon class="size-3" aria-hidden="true" />
						{i18n.t('jobs.badge.yaml')}
					</a>
					{#if isGitManaged(job.managed_by)}
						<Tooltip.Root>
							<Tooltip.Trigger>
								{#snippet child({ props })}
									<a
										{...props}
										href={syncHref}
										class="inline-flex items-center gap-1.5 rounded-full border border-border bg-card px-2.5 py-0.5 font-mono text-[11px] text-muted-foreground transition-colors hover:text-foreground"
										title={gitManagedTitle(job?.managed_by)}
									>
										<GitBranchIcon class="size-3" aria-hidden="true" />
										{syncName || gitSyncOwnerName(job?.managed_by)}
									</a>
								{/snippet}
							</Tooltip.Trigger>
							<Tooltip.Content>
								{i18n.t('jobs.badge.syncTitle', { name: syncName || gitSyncOwnerName(job?.managed_by) })}
							</Tooltip.Content>
						</Tooltip.Root>
					{/if}
				</div>
				<div class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
					<span>{runTriggerLabel(selectedRun)}</span>
					<span class="text-border" aria-hidden="true">·</span>
					<span
						class="tabular-nums"
						title={selectedRun ? preferences.formatTooltip(selectedRun.started_at) : ''}
					>
						{selectedRun
							? formatTimestamp(selectedRun.started_at, new Date(now))
							: i18n.t('jobs.detail.noRuns')}
					</span>
					{#if selectedRun}
						<span class="text-border" aria-hidden="true">·</span>
						<span class="tabular-nums">
							{formatDuration(selectedRun.started_at, selectedRun.finished_at ?? new Date(now).toISOString())}
						</span>
					{/if}
					<span class="text-border" aria-hidden="true">·</span>
					<span>{selectedScheduleHuman}</span>
					{#if job.schedule?.enabled && job.schedule.next_run_at}
						<span class="text-border" aria-hidden="true">·</span>
						<span
							class="tabular-nums"
							title={preferences.formatTooltip(job.schedule.next_run_at)}
						>
							{i18n.t('jobs.detail.nextRun')} {preferences.formatTimestamp(job.schedule.next_run_at, { now: new Date(now) })}
						</span>
					{/if}
				</div>
			</div>

			<div class="flex flex-wrap items-center gap-2">
				{#if recentRuns.length > 0}
					<DropdownMenu.Root>
						<DropdownMenu.Trigger>
							{#snippet child({ props })}
								<Button
									{...props}
									type="button"
									variant="outline"
									class="rounded-full bg-card font-mono text-[13px] tabular-nums"
									aria-label={i18n.t('jobs.detail.runSelector')}
								>
									{selectedRun
										? i18n.t('jobs.detail.runNumber', { number: formatRunNumber(selectedRun) })
										: '—'}
									<ChevronDownIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
								</Button>
							{/snippet}
						</DropdownMenu.Trigger>
						<DropdownMenu.Content align="end" class="w-[300px] rounded-2xl p-1.5">
							<div class="px-3 py-1.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
								{i18n.t('jobs.detail.runHistory')}
							</div>
							{#each recentRuns as run (run.id)}
								<DropdownMenu.Item
									class="gap-2 rounded-full px-3 py-2"
									onSelect={() => void selectRun(run)}
								>
									<span class="font-mono text-[13px] font-medium tabular-nums">{formatRunNumber(run)}</span>
									<span class="text-[11px] tabular-nums text-muted-foreground">
										{formatTimestamp(run.started_at, new Date(now))}
									</span>
									<span class="ml-auto"><JobRunStatusPill status={run.status} /></span>
								</DropdownMenu.Item>
							{/each}
							<DropdownMenu.Separator />
							<a
								href="/activity"
								class="flex w-full items-center justify-between rounded-full px-3 py-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
							>
								<span>{i18n.t('jobs.detail.viewAllActivity')}</span>
								<ArrowUpRightIcon class="size-3.5" aria-hidden="true" />
							</a>
						</DropdownMenu.Content>
					</DropdownMenu.Root>
				{/if}
				{#if selectedRun && !viewingHistory && isRunningJobRunStatus(selectedRun.status)}
					<Button
						variant="outline"
						class="rounded-full border-rose-200 bg-card text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-300 dark:hover:bg-rose-950/40"
						disabled={runBusy}
						onclick={requestCancel}
					>
						<SquareIcon class="size-3.5 fill-current" aria-hidden="true" />
						{i18n.t('jobs.list.cancelRun')}
					</Button>
				{:else}
					<Button
						class="rounded-full"
						disabled={runBusy || (selectedRun !== null && isWaitingJobRunStatus(currentRun?.status ?? ''))}
						onclick={() => void runNow()}
					>
						<PlayIcon class="size-3.5 fill-current" aria-hidden="true" />
						{i18n.t('jobs.list.runNow')}
					</Button>
				{/if}
			</div>
		</div>

		{#if actionError}
			<Alert.Root class="rounded-2xl border-rose-200 bg-rose-50 text-rose-900 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200">
				<Alert.Title>{i18n.t('jobs.error.action')}</Alert.Title>
				<Alert.Description class="text-inherit">{actionError}</Alert.Description>
			</Alert.Root>
		{/if}

		{#if viewingHistory && selectedRun}
			<div class="flex flex-wrap items-center gap-3 rounded-2xl border border-zinc-300 bg-zinc-100 px-4 py-3 dark:border-zinc-700 dark:bg-zinc-900/70">
				<span class="text-sm font-medium">{i18n.t('jobs.detail.viewingHistory')}</span>
				<span class="font-mono text-[11px] tabular-nums text-muted-foreground">
					{formatRunNumber(selectedRun)} · {formatTimestamp(selectedRun.started_at, new Date(now))}
				</span>
				<Button variant="outline" size="sm" class="ml-auto rounded-full bg-card" onclick={() => void backToCurrent()}>
					<ArrowLeftIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('jobs.detail.backToCurrent')}
				</Button>
			</div>
		{/if}

		{#if selectedRun && (failedStep || selectedRun.error_msg || selectedRun.status === 'failed')}
			<div class="relative overflow-hidden rounded-2xl border border-rose-300 bg-rose-50 px-4 py-3.5 dark:border-rose-900/60 dark:bg-rose-950/30">
				<span class="absolute left-0 top-0 bottom-0 w-[3px] bg-rose-500" aria-hidden="true"></span>
				<div class="flex items-start gap-3">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-rose-100 text-rose-600 dark:bg-rose-950/70 dark:text-rose-300">
						<TriangleAlertIcon class="size-4" aria-hidden="true" />
					</span>
					<div class="min-w-0 flex-1 text-sm text-rose-900 dark:text-rose-200">
						<p class="font-semibold">{i18n.t('jobs.detail.failureTitle')}</p>
						{#if failedStep}
							<p class="mt-0.5 break-words text-xs">
								{i18n.t('jobs.detail.stepError', {
									step: failedStep.step_id,
									message: stepError(failedStep) || (failedStep.status === 'timed_out' ? i18n.t('jobs.status.timedOut') : '')
								})}
							</p>
						{/if}
						{#if selectedRun.error_msg}
							<p class="mt-0.5 break-words text-xs">{sanitizeWarningMessage(selectedRun.error_msg)}</p>
						{/if}
						{#if warnings.length > 0}
							<p class="mt-1.5 text-xs font-medium">
								{i18n.t('jobs.detail.warningsTitle', { n: warnings.length })}
							</p>
							<ul class="mt-1 list-disc space-y-0.5 pl-4 text-xs">
								{#each warnings as warning, index (index)}
									<li class="break-words">
										{sanitizeWarningMessage(warning.message)}
										{#if warning.status_code} · HTTP {warning.status_code}{/if}
									</li>
								{/each}
							</ul>
						{/if}
					</div>
				</div>
			</div>
		{:else if warnings.length > 0}
			<div class="relative overflow-hidden rounded-2xl border border-amber-300 bg-amber-50 px-4 py-3.5 dark:border-amber-900/60 dark:bg-amber-950/30">
				<span class="absolute left-0 top-0 bottom-0 w-[3px] bg-amber-500" aria-hidden="true"></span>
				<div class="flex items-start gap-3">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-amber-100 text-amber-700 dark:bg-amber-950/70 dark:text-amber-300">
						<TriangleAlertIcon class="size-4" aria-hidden="true" />
					</span>
					<div class="min-w-0 flex-1 text-sm text-amber-900 dark:text-amber-200">
						<p class="font-semibold">{i18n.t('jobs.detail.warningsTitle', { n: warnings.length })}</p>
						<ul class="mt-1 list-disc space-y-0.5 pl-4 text-xs">
							{#each warnings as warning, index (index)}
								<li class="break-words">
									<span class="font-mono">{warning.hook_name || 'hook'}</span>
									{#if warning.trigger} · {warning.trigger}{/if}
									{#if warning.status_code} · HTTP {warning.status_code}{/if}
									· {sanitizeWarningMessage(warning.message)}
								</li>
							{/each}
						</ul>
					</div>
				</div>
			</div>
		{/if}

		<div class="rounded-2xl border border-border bg-card p-4">
			<div class="mb-2 flex flex-wrap items-center justify-between gap-2">
				<h2 class="text-sm font-semibold">{i18n.t('jobs.detail.flowTitle')}</h2>
				<span class="truncate font-mono text-[11px] text-muted-foreground">{jobFlowChain(job)}</span>
			</div>
			<JobFlowDag
				job={job}
				steps={selectedRun?.steps ?? []}
				selectedStep={selectedStepId}
				{repoNamesById}
				onSelect={selectStep}
			/>
		</div>

		<div class="flex flex-col overflow-hidden rounded-2xl border border-border bg-card lg:flex-row">
			<aside class="shrink-0 border-b border-border lg:w-[300px] lg:border-b-0 lg:border-r">
				<div class="flex h-14 items-center border-b border-border px-4">
					<h2 class="text-sm font-semibold">{i18n.t('jobs.detail.stepsTitle')}</h2>
				</div>
				<div class="space-y-0.5 p-2">
					{#each jobStepsList as step (step.id)}
						{@const runStep = (selectedRun?.steps ?? []).find((candidate) => candidate.step_id === step.id) ?? null}
						{@const status = runStep?.status ?? 'pending'}
						{@const selected = selectedStepId === step.id}
						{@const err = stepError(runStep)}
						<button
							type="button"
							class={cn(
								'flex w-full items-center gap-2.5 rounded-full px-2.5 py-2 text-left transition-colors hover:bg-muted/60',
								selected && 'bg-muted',
								['pending', 'skipped'].includes(status) && 'opacity-75'
							)}
							aria-current={selected ? 'true' : undefined}
							data-step-nav={step.id}
							onclick={() => selectStep(step.id)}
						>
							<span
								class={cn(
									'size-2.5 shrink-0 rounded-full',
									status === 'completed'
										? 'bg-emerald-500'
										: status === 'completed_with_warnings' || status === 'waiting_approval'
											? 'bg-amber-500'
											: status === 'running'
												? 'animate-pulse bg-zinc-500'
												: status === 'failed' || status === 'timed_out' || status === 'interrupted'
													? 'bg-rose-500'
													: 'bg-muted-foreground/40'
								)}
								aria-hidden="true"
							></span>
							<span class="min-w-0 flex-1">
								<span class="block truncate text-[13px] font-medium">{step.id}</span>
								<span class="block truncate font-mono text-[10.5px] text-muted-foreground">
									{step.action === 'copy' && stepCopySummary(step, repoNamesById)
										? `copy (${stepCopySummary(step, repoNamesById)})`
										: step.action} · {i18n.t(stepStatusKey(status))}
								</span>
								{#if step.continueOn}
									<span
										class={cn(
											'mt-0.5 inline-flex rounded-full border px-1.5 py-0 font-mono text-[9.5px] leading-4',
											isContinueOnAlways(step)
												? 'border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-300'
												: 'border-border bg-muted text-muted-foreground'
										)}
										title={isContinueOnAlways(step) ? i18n.t('jobs.detail.continueOnAlwaysHint') : undefined}
									>
										{i18n.t('jobs.detail.continueOnChip', { value: step.continueOn })}
									</span>
								{/if}
								{#if err}
									<span class="mt-0.5 block truncate text-[11px] text-rose-600 dark:text-rose-400" title={err}>{err}</span>
								{/if}
							</span>
							<span class="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
								{stepDuration(runStep)}
							</span>
						</button>
					{/each}
				</div>
			</aside>

			<div class="flex min-w-0 flex-1 flex-col">
				<div class="flex min-h-14 flex-wrap items-center gap-2 border-b border-border px-4 py-2">
					{#if selectedStepDef}
						<span class="text-sm font-semibold">{selectedStepDef.id}</span>
						<span class="font-mono text-[11px] text-muted-foreground">{selectedStepDef.action}</span>
						<JobRunStatusPill status={selectedStepRun?.status ?? 'pending'} />
					{:else}
						<span class="text-sm font-semibold">{i18n.t('jobs.detail.stepsTitle')}</span>
					{/if}
					<span class="ml-auto flex flex-wrap items-center gap-2">
						<div class="inline-flex items-center gap-0.5 rounded-full border border-border bg-muted/40 p-0.5" role="tablist">
							<button
								type="button"
								role="tab"
								aria-selected={rightTab === 'log'}
								class={cn(
									'rounded-full px-3 py-1 text-[11px] font-medium transition-colors',
									rightTab === 'log'
										? 'bg-primary text-primary-foreground'
										: 'text-muted-foreground hover:bg-muted hover:text-foreground'
								)}
								onclick={() => (rightTab = 'log')}
							>
								{i18n.t('jobs.detail.logTab')}
							</button>
							<button
								type="button"
								role="tab"
								aria-selected={rightTab === 'params'}
								class={cn(
									'rounded-full px-3 py-1 text-[11px] font-medium transition-colors',
									rightTab === 'params'
										? 'bg-primary text-primary-foreground'
										: 'text-muted-foreground hover:bg-muted hover:text-foreground'
								)}
								onclick={() => (rightTab = 'params')}
							>
								{i18n.t('jobs.detail.paramsTab')}
							</button>
						</div>
						{#if rightTab === 'log'}
							<label class="inline-flex items-center gap-1.5 rounded-full border border-border bg-card px-3 py-1.5 text-muted-foreground">
								<SearchIcon class="size-3.5" aria-hidden="true" />
								<span class="sr-only">{i18n.t('jobs.detail.searchLogs')}</span>
								<input
									class="w-[130px] bg-transparent text-[12px] text-foreground outline-none placeholder:text-muted-foreground"
									placeholder={i18n.t('jobs.detail.logPlaceholder')}
									aria-label={i18n.t('jobs.detail.searchLogs')}
									bind:value={logQuery}
								/>
							</label>
							<Button
								type="button"
								variant="outline"
								size="icon-sm"
								class="rounded-full bg-card"
								aria-label={i18n.t('jobs.detail.copy')}
								title={i18n.t('jobs.detail.copy')}
								disabled={logLines.length === 0}
								onclick={() => void copyLog()}
							>
								<CopyIcon class="size-3.5" aria-hidden="true" />
							</Button>
						{/if}
					</span>
				</div>

				{#if selectedStepDef}
					<div class="flex flex-wrap items-center gap-1.5 border-b border-border px-4 py-2.5">
						<span class="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-1 font-mono text-[11px] text-muted-foreground">
							{i18n.t('jobs.detail.actionChip', { action: selectedStepDef.action })}
						</span>
						{#if selectedStepDef.timeout}
							<span class="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-1 font-mono text-[11px] tabular-nums text-muted-foreground">
								{i18n.t('jobs.detail.timeoutChip', { timeout: formatStepTimeout(selectedStepDef) })}
							</span>
						{/if}
						{#if selectedStepDef.retry}
							<span class="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-1 font-mono text-[11px] tabular-nums text-muted-foreground">
								{i18n.t('jobs.detail.retryChip', { retry: formatStepRetry(selectedStepDef) })}
							</span>
						{/if}
						{#if selectedStepDef.continueOn}
							<span
								class={cn(
									'inline-flex items-center gap-1 rounded-full border px-2 py-1 font-mono text-[11px]',
									isContinueOnAlways(selectedStepDef)
										? 'border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-800/70 dark:bg-amber-950/40 dark:text-amber-300'
										: 'border-border bg-muted/50 text-muted-foreground'
								)}
								title={isContinueOnAlways(selectedStepDef) ? i18n.t('jobs.detail.continueOnAlwaysHint') : undefined}
							>
								{i18n.t('jobs.detail.continueOnChip', { value: selectedStepDef.continueOn })}
							</span>
						{/if}
						{#if selectedStepDef.action === 'copy' && stepCopySummary(selectedStepDef, repoNamesById)}
							<span class="inline-flex items-center gap-1 rounded-full border border-border bg-muted/50 px-2 py-1 font-mono text-[11px] text-foreground">
								{stepCopySummary(selectedStepDef, repoNamesById)}
							</span>
						{/if}
						{#if selectedStepDef.action === 'copy' && copiedSnapshotsCount(selectedStepRun?.output) !== null}
							<span class="inline-flex items-center gap-1 rounded-full border border-emerald-200 bg-emerald-50 px-2 py-1 text-[11px] font-medium text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300">
								{i18n.t('jobs.detail.copySummary', { n: copiedSnapshotsCount(selectedStepRun?.output) ?? 0 })}
							</span>
						{/if}
						{#if selectedStepRun?.status === 'running'}
							<span class="inline-flex items-center gap-1.5 rounded-full border border-border bg-card px-2 py-1 text-[11px] font-medium">
								<span class="size-1.5 animate-pulse rounded-full bg-foreground"></span>
								{i18n.t('jobs.detail.live')}
							</span>
						{/if}
					</div>
				{/if}

				{#if rightTab === 'log'}
					<div class="bg-slate-950">
						<div
							bind:this={logContainer}
							class="h-[420px] overflow-auto px-3 py-3 font-mono text-[11.5px] leading-[1.75] text-slate-200"
							data-step-log
						>
							{#if logError}
								<p class="mb-2 rounded-xl border border-rose-800/60 bg-rose-950/40 px-3 py-2 text-rose-300" data-log-error>{logError}</p>
							{/if}
							{#if selectedStepRunId && logLoading && logLines.length === 0}
								<p class="text-slate-400">{i18n.t('jobs.detail.logLoading')}</p>
							{:else if logLines.length === 0}
								{#if !logError}
									<p class="text-slate-400">{i18n.t('jobs.detail.logEmpty')}</p>
								{/if}
							{:else if filteredLog.length === 0}
								<p class="text-slate-400">{i18n.t('jobs.detail.logNoMatch', { query: logQuery })}</p>
							{:else}
								{#each filteredLog as entry (entry.index)}
									<div class="flex min-w-max">
										<span class="w-10 shrink-0 select-none pr-3 text-right tabular-nums text-slate-600">{entry.index}</span>
										<span class="flex-1 whitespace-pre-wrap break-words">
											{#each highlightLogParts(entry.line, logQuery) as part, partIndex (partIndex)}
												{#if part.match}
													<span class="rounded bg-amber-400/25 text-amber-200">{part.text}</span>
												{:else}
													<span class={/\[ERR\]|error|failed|rejected:/i.test(entry.line) ? 'text-rose-300' : /\[DONE\]|OK/i.test(entry.line) ? 'text-emerald-300' : 'text-slate-200'}>{part.text}</span>
												{/if}
											{/each}
										</span>
									</div>
								{/each}
							{/if}
						</div>
						<div class="flex items-center justify-between border-t border-slate-800 px-3 py-1.5 text-[10px] tabular-nums text-slate-500">
							<span>{i18n.t('jobs.detail.logCount', { shown: filteredLog.length, total: logLines.length })}</span>
						</div>
					</div>
				{:else}
					<div class="space-y-4 p-4">
						{#if selectedStepDef}
							<div>
								<h3 class="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
									{i18n.t('jobs.detail.paramsTab')}
								</h3>
								{#if Object.keys(selectedStepDef.params ?? {}).length === 0}
									<p class="mt-2 text-xs text-muted-foreground">{i18n.t('jobs.detail.paramsEmpty')}</p>
								{:else}
									<pre class="mt-2 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-[11.5px] leading-relaxed text-slate-200">{formattedParams(selectedStepDef.params)}</pre>
								{/if}
							</div>
							<div class="grid gap-4 sm:grid-cols-2">
								<div>
									<h3 class="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
										{i18n.t('jobs.detail.outputTitle')}
									</h3>
									{#if formattedOutput(selectedStepRun?.output)}
										<pre class="mt-2 max-h-48 overflow-auto whitespace-pre-wrap rounded-xl border border-border bg-muted/40 p-3 font-mono text-[11.5px] text-foreground">{formattedOutput(selectedStepRun?.output)}</pre>
									{:else}
										<p class="mt-2 text-xs text-muted-foreground">—</p>
									{/if}
								</div>
								<div>
									<h3 class="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
										{i18n.t('jobs.detail.errorLabel')}
									</h3>
									{#if stepError(selectedStepRun)}
										<p class="mt-2 break-words rounded-full border border-rose-200 bg-rose-50 px-3 py-1.5 text-xs text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300">
											{stepError(selectedStepRun)}
										</p>
									{:else}
										<p class="mt-2 text-xs text-muted-foreground">—</p>
									{/if}
								</div>
							</div>
						{:else}
							<p class="text-sm text-muted-foreground">{i18n.t('jobs.detail.noStepSelected')}</p>
						{/if}
					</div>
				{/if}
			</div>
		</div>

		<JobHooksStrip job={job} run={selectedRun} hookCatalog={hooksCatalog} catalogError={hooksCatalogError} />
	</div>
{/if}

<ApprovalDialog
	bind:open={approvalOpen}
	mode={approvalMode}
	step={approvalStep}
	busy={approvalBusy}
	error={approvalError}
	onSubmit={submitApproval}
/>

<ConfirmDialog
	bind:open={cancelOpen}
	title={i18n.t('jobs.cancelDialog.title')}
	description={job ? job.name : undefined}
	message={i18n.t('jobs.cancelDialog.description')}
	confirmLabel={cancelBusy ? i18n.t('jobs.cancelDialog.working') : i18n.t('jobs.cancelDialog.confirm')}
	busy={cancelBusy}
	error={cancelError}
	onConfirm={confirmCancel}
/>
