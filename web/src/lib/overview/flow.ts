import type { components } from '$lib/api/schema';
import type { ActivityRunItem } from '$lib/runs/activity';
import { runWarnings } from '$lib/runs/flow';

export type StateResponse = components['schemas']['StateResponse'];
export type StateCounts = components['schemas']['StateCountsResponse'];
export type StateIssue = components['schemas']['StateIssueResponse'];
export type JobRun = components['schemas']['JobRunResponse'];
export type Run = components['schemas']['RunResponse'];
export type NextScheduledRun = components['schemas']['NextScheduledRunResponse'];
export type RunsLast24h = components['schemas']['StateRunsLast24hResponse'];
export type StateRepository = components['schemas']['RepositoryResponse'];

export interface OverviewCounts {
	repositories: number;
	backups: number;
	runs: number;
	snapshots: number | null;
}

export interface OverviewIssue {
	id: string;
	kind: string;
	name: string;
	status: string;
	operation?: string;
	message: string;
	warnings: string[];
	timestamp: string;
	href: string;
	tone: 'danger' | 'warning';
}

export interface OverviewBackupHealth {
	total: number;
	healthy: number;
	failed: number;
	warnings: number;
}

export interface OverviewStorageSummary {
	bytes: number;
	snapshots: number;
	repositories: number;
}

export interface OverviewRepositoryStorage {
	id: string;
	name: string;
	usedBytes: number;
	snapshots: number;
	lastStatus: 'healthy' | 'unreachable' | 'never_checked';
	lastCheckedAt: string | null;
	managedBy: string;
	unreachable: boolean;
	sharePercent: number;
}

export interface OverviewStats {
	state: StateResponse | null;
	counts: OverviewCounts;
	onlineAgents: number;
	pendingSyncCount: number;
	pendingApprovals: JobRun[];
	issues: OverviewIssue[];
	warnings: string[];
	errors: string[];
	backupsPaused: boolean;
	runsLast24h: RunsLast24h;
	nextScheduledRun: NextScheduledRun | null;
	backupHealth: OverviewBackupHealth;
	failedBackupNames: string[];
	storage: OverviewStorageSummary;
	repositoryStorage: OverviewRepositoryStorage[];
	recentRuns: ActivityRunItem[];
	recentRunsError: string | null;
}

export interface OverviewApi {
	getState(): Promise<StateResponse>;
	listRecentActivity(): Promise<ActivityRunItem[]>;
	resumeAll(): Promise<{ paused: boolean; affected_count: number }>;
}

export interface OverviewState {
	loading: boolean;
	error: string | null;
	stats: OverviewStats;
}

const EMPTY_BACKUP_HEALTH: OverviewBackupHealth = {
	total: 0,
	healthy: 0,
	failed: 0,
	warnings: 0
};

const EMPTY_RUNS_24H: RunsLast24h = {
	total: 0,
	succeeded: 0,
	warnings: 0,
	failed: 0
};

export function createOverviewState(): OverviewState {
	return {
		loading: false,
		error: null,
		stats: {
			state: null,
			counts: { repositories: 0, backups: 0, runs: 0, snapshots: null },
			onlineAgents: 0,
			pendingSyncCount: 0,
			pendingApprovals: [],
			issues: [],
			warnings: [],
			errors: [],
			backupsPaused: false,
			runsLast24h: { ...EMPTY_RUNS_24H },
			nextScheduledRun: null,
			backupHealth: { ...EMPTY_BACKUP_HEALTH },
			failedBackupNames: [],
			storage: { bytes: 0, snapshots: 0, repositories: 0 },
			repositoryStorage: [],
			recentRuns: [],
			recentRunsError: null
		}
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

function combinedMessage(base: string, warnings: string[]): string {
	const trimmed = base.trim();
	if (warnings.length === 0) return trimmed;
	const missing = warnings.filter((warning) => !trimmed.includes(warning));
	if (missing.length === 0) return trimmed;
	return trimmed ? `${trimmed}; ${missing.join('; ')}` : missing.join('; ');
}

export function overviewIssues(state: StateResponse): OverviewIssue[] {
	const issues: OverviewIssue[] = [];
	const seen = new Set<string>();
	const backupNames = new Map<string, string>();
	for (const backup of state.backups ?? []) backupNames.set(backup.id, backup.name);
	const runBackupIds = new Map<string, string>();
	for (const run of state.recent_runs ?? []) {
		if (run.backup_id) runBackupIds.set(run.id, run.backup_id);
	}
	const jobIdsByRun = new Map<string, string>();
	for (const run of state.active_job_runs ?? []) {
		if (run.job_id) jobIdsByRun.set(run.id, run.job_id);
	}

	for (const issue of state.recent_issues ?? []) {
		const warnings = issue.warnings ?? [];
		const isWarning =
			issue.status.includes('warning') || (issue.status !== 'failed' && warnings.length > 0);
		let href = '/activity';
		if (issue.kind === 'job') {
			const jobId = jobIdsByRun.get(issue.id);
			href = jobId ? `/jobs/${encodeURIComponent(jobId)}?run=${encodeURIComponent(issue.id)}` : '/jobs';
		} else {
			const backupId = runBackupIds.get(issue.id);
			href = backupId
				? `/backups/${encodeURIComponent(backupId)}?run=${encodeURIComponent(issue.id)}`
				: '/backups';
		}
		issues.push({
			id: issue.id,
			kind: issue.kind,
			name: issue.name,
			status: issue.status,
			operation: issue.operation ?? '',
			message: combinedMessage(issue.message ?? '', warnings),
			warnings,
			timestamp: issue.timestamp,
			href,
			tone: isWarning ? 'warning' : 'danger'
		});
		seen.add(issue.id);
	}

	// Backup runs promoted to completed_with_warnings (for example a missing
	// source path) are not part of recent_issues, but /state still returns them
	// in recent_runs. Surface their persisted summary warnings on Overview.
	for (const run of state.recent_runs ?? []) {
		if (seen.has(run.id)) continue;
		const warnings = runWarnings(run);
		const isWarning =
			run.status === 'completed_with_warnings' ||
			(run.status !== 'failed' && warnings.length > 0);
		const isFailure = run.status === 'failed';
		if (!isWarning && !isFailure) continue;
		const fallbackName = run.backup_id ? (backupNames.get(run.backup_id) ?? run.backup_id) : 'Ad-hoc run';
		const message = combinedMessage(
			run.error || (isWarning ? 'Backup run completed with warnings' : 'Backup run failed'),
			warnings
		);
		issues.push({
			id: run.id,
			kind: 'backup',
			name: fallbackName,
			status: run.status,
			operation: run.operation,
			message,
			warnings,
			timestamp: run.finished_at ?? run.started_at,
			href: run.backup_id
				? `/backups/${encodeURIComponent(run.backup_id)}?run=${encodeURIComponent(run.id)}`
				: '/activity',
			tone: isWarning ? 'warning' : 'danger'
		});
		seen.add(run.id);
	}
	return issues;
}

export function overviewWarnings(state: StateResponse): string[] {
	return overviewIssues(state)
		.filter((issue) => issue.tone === 'warning')
		.map((issue) => `${issue.name}: ${issue.message}`);
}

export function overviewErrors(state: StateResponse): string[] {
	return overviewIssues(state)
		.filter((issue) => issue.tone === 'danger')
		.map((issue) => `${issue.name} ${issue.status}: ${issue.message}`);
}

const FAILED_BACKUP_STATUSES = new Set(['failed', 'interrupted', 'canceled']);

function isFailedBackupStatus(status: string | null | undefined): boolean {
	return FAILED_BACKUP_STATUSES.has((status ?? '').trim().toLowerCase());
}

export function overviewBackupHealth(state: StateResponse): OverviewBackupHealth {
	const backups = state.backups ?? [];
	const health: OverviewBackupHealth = {
		total: backups.length,
		healthy: 0,
		failed: 0,
		warnings: 0
	};
	for (const backup of backups) {
		const status = (backup.last_run_status ?? '').trim().toLowerCase();
		if (isFailedBackupStatus(status)) {
			health.failed += 1;
		} else if (status === 'completed_with_warnings') {
			health.warnings += 1;
		} else if (status === 'completed' || status === 'success') {
			health.healthy += 1;
		}
	}
	return health;
}

/**
 * Names of backups currently counted as failed by `overviewBackupHealth()`,
 * including interrupted/canceled latest runs so the failure banner never shows
 * an empty name list when its count is non-zero.
 */
export function overviewFailedBackupNames(state: StateResponse): string[] {
	const names = new Set<string>();
	for (const backup of state.backups ?? []) {
		if (!isFailedBackupStatus(backup.last_run_status)) continue;
		const name = (backup.name ?? '').trim() || backup.id;
		if (name) names.add(name);
	}
	for (const issue of overviewIssues(state)) {
		if (issue.kind !== 'backup' || issue.tone !== 'danger') continue;
		const name = (issue.name ?? '').trim() || issue.id;
		if (name) names.add(name);
	}
	return [...names];
}

export function normalizeRepositoryHealth(status: string | null | undefined): {
	lastStatus: 'healthy' | 'unreachable' | 'never_checked';
	unreachable: boolean;
} {
	const normalized = (status ?? '').trim().toLowerCase();
	if (normalized === 'healthy') return { lastStatus: 'healthy', unreachable: false };
	if (normalized === 'unreachable') return { lastStatus: 'unreachable', unreachable: true };
	return { lastStatus: 'never_checked', unreachable: false };
}

export function overviewRepositoryStorage(state: StateResponse): OverviewRepositoryStorage[] {
	const repositories = state.repositories ?? [];
	const rows = repositories.map((repo) => {
		const health = normalizeRepositoryHealth(repo.last_status);
		const usedBytes =
			typeof repo.used_bytes === 'number' && Number.isFinite(repo.used_bytes)
				? Math.max(0, repo.used_bytes)
				: 0;
		const snapshots =
			typeof repo.snapshot_count === 'number' && Number.isFinite(repo.snapshot_count)
				? Math.max(0, repo.snapshot_count)
				: 0;
		return {
			id: repo.id,
			name: repo.name,
			usedBytes,
			snapshots,
			lastStatus: health.lastStatus,
			lastCheckedAt: repo.last_checked_at ?? null,
			managedBy: repo.managed_by ?? 'ui',
			unreachable: health.unreachable,
			sharePercent: 0
		};
	});
	const totalBytes = rows.reduce((sum, row) => sum + row.usedBytes, 0);
	for (const row of rows) {
		row.sharePercent = totalBytes > 0 ? (row.usedBytes / totalBytes) * 100 : 0;
	}
	return rows.sort((left, right) => {
		if (left.unreachable !== right.unreachable) return left.unreachable ? -1 : 1;
		if (left.usedBytes !== right.usedBytes) return right.usedBytes - left.usedBytes;
		return left.name.localeCompare(right.name);
	});
}

export function overviewStorageSummary(
	state: StateResponse,
	repositoryStorage: OverviewRepositoryStorage[]
): OverviewStorageSummary {
	const bytes = repositoryStorage.reduce((sum, repo) => sum + repo.usedBytes, 0);
	const snapshots = state.snapshots_available
		? state.counts.snapshots
		: repositoryStorage.reduce((sum, repo) => sum + repo.snapshots, 0);
	return {
		bytes,
		snapshots,
		repositories: state.counts.repos ?? repositoryStorage.length
	};
}

export async function loadOverview(state: OverviewState, api: OverviewApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [stateResult, activityResult] = await Promise.allSettled([
			api.getState(),
			api.listRecentActivity()
		]);
		if (stateResult.status === 'rejected') throw stateResult.reason;
		const snapshot = stateResult.value;
		const recentRuns = activityResult.status === 'fulfilled' ? activityResult.value : [];
		const recentRunsError =
			activityResult.status === 'rejected' ? describeError(activityResult.reason) : null;
		const pendingApprovals = (snapshot.active_job_runs ?? []).filter(
			(run) => run.status === 'waiting_approval'
		);
		const issues = overviewIssues(snapshot);
		const snapshots = snapshot.snapshots_available ? snapshot.counts.snapshots : null;
		const repositoryStorage = overviewRepositoryStorage(snapshot);
		const backupsPaused = Boolean(snapshot.backups_paused);
		const nextScheduledRun = backupsPaused ? null : (snapshot.next_scheduled_run ?? null);
		state.stats = {
			state: snapshot,
			onlineAgents: snapshot.online_agents ?? 0,
			pendingSyncCount: snapshot.pending_sync_count ?? 0,
			counts: {
				repositories: snapshot.counts.repos,
				backups: snapshot.counts.backups,
				runs: snapshot.counts.runs,
				snapshots
			},
			pendingApprovals,
			issues,
			warnings: overviewWarnings(snapshot),
			errors: overviewErrors(snapshot),
			backupsPaused,
			runsLast24h: snapshot.runs_last_24h ?? { ...EMPTY_RUNS_24H },
			nextScheduledRun,
			backupHealth: overviewBackupHealth(snapshot),
			failedBackupNames: overviewFailedBackupNames(snapshot),
			storage: overviewStorageSummary(snapshot, repositoryStorage),
			repositoryStorage,
			recentRuns: recentRuns.slice(0, 5),
			recentRunsError
		};
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}
