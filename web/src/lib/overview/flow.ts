import type { components } from '$lib/api/schema';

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

export function overviewIssues(state: StateResponse): OverviewIssue[] {
	return (state.recent_issues ?? []).map((issue) => {
		const warnings = issue.warnings ?? [];
		const isWarning =
			issue.status.includes('warning') || (issue.status !== 'failed' && warnings.length > 0);
		return {
			id: issue.id,
			kind: issue.kind,
			name: issue.name,
			status: issue.status,
			operation: issue.operation ?? '',
			message: issue.message,
			warnings,
			timestamp: issue.timestamp,
			href:
				issue.kind === 'job'
					? `/jobs/runs/${encodeURIComponent(issue.id)}`
					: `/runs?run=${encodeURIComponent(issue.id)}`,
			tone: isWarning ? 'warning' : 'danger'
		};
	});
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
