import type { components } from '$lib/api/schema';
import { runWarnings } from '$lib/runs/flow';

export type StateResponse = components['schemas']['StateResponse'];
export type StateCounts = components['schemas']['StateCountsResponse'];
export type StateIssue = components['schemas']['StateIssueResponse'];
export type JobRun = components['schemas']['JobRunResponse'];
export type Run = components['schemas']['RunResponse'];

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

export interface OverviewStats {
	state: StateResponse | null;
	counts: OverviewCounts;
	onlineAgents: number;
	pendingSyncCount: number;
	pendingApprovals: JobRun[];
	issues: OverviewIssue[];
	warnings: string[];
	errors: string[];
}

export interface OverviewApi {
	getState(): Promise<StateResponse>;
}

export interface OverviewState {
	loading: boolean;
	error: string | null;
	stats: OverviewStats;
}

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
			errors: []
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

	for (const issue of state.recent_issues ?? []) {
		const warnings = issue.warnings ?? [];
		const isWarning =
			issue.status.includes('warning') || (issue.status !== 'failed' && warnings.length > 0);
		issues.push({
			id: issue.id,
			kind: issue.kind,
			name: issue.name,
			status: issue.status,
			operation: issue.operation ?? '',
			message: combinedMessage(issue.message ?? '', warnings),
			warnings,
			timestamp: issue.timestamp,
			href:
				issue.kind === 'job'
					? `/jobs/runs/${encodeURIComponent(issue.id)}`
					: `/runs?run=${encodeURIComponent(issue.id)}`,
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
		const isWarning = run.status === 'completed_with_warnings' || (run.status !== 'failed' && warnings.length > 0);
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
			href: `/runs?run=${encodeURIComponent(run.id)}`,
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

export async function loadOverview(state: OverviewState, api: OverviewApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const snapshot = await api.getState();
		const pendingApprovals = (snapshot.active_job_runs ?? []).filter(
			(run) => run.status === 'waiting_approval'
		);
		const issues = overviewIssues(snapshot);
		const snapshots = snapshot.snapshots_available ? snapshot.counts.snapshots : null;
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
			errors: overviewErrors(snapshot)
		};
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}
