import type { components } from '$lib/api/schema';

export type StateResponse = components['schemas']['StateResponse'];
export type StateCounts = components['schemas']['StateCountsResponse'];
export type ProcedureRun = components['schemas']['ProcedureRunResponse'];
export type Run = components['schemas']['RunResponse'];

export interface OverviewCounts {
	repositories: number;
	plans: number;
	runs: number;
	snapshots: number | null;
}

export interface OverviewStats {
	state: StateResponse | null;
	counts: OverviewCounts;
	pendingApprovals: ProcedureRun[];
	warnings: string[];
	errors: string[];
}

export interface OverviewApi {
	getState(): Promise<StateResponse>;
	listSnapshots(repoID: string): Promise<components['schemas']['SnapshotResponse'][]>;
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
			counts: { repositories: 0, plans: 0, runs: 0, snapshots: null },
			pendingApprovals: [],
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

export function overviewWarnings(state: StateResponse): string[] {
	const messages: string[] = [];
	for (const run of state.active_procedure_runs ?? []) {
		for (const warning of run.warnings ?? []) {
			if (warning.message) messages.push(`Procedure run ${run.id}: ${warning.message}`);
		}
	}
	for (const run of state.recent_runs ?? []) {
		if (run.status === 'completed_with_warnings') {
			const summary = run.summary as { warnings?: { message?: string }[] } | null | undefined;
			const warningMessages = (summary?.warnings ?? [])
				.map((warning) => warning.message)
				.filter((message): message is string => Boolean(message));
			messages.push(
				warningMessages.length > 0
					? `Run ${run.id}: ${warningMessages.join('; ')}`
					: `Run ${run.id} completed with warnings.`
			);
		}
	}
	return [...new Set(messages)];
}

export function overviewErrors(state: StateResponse): string[] {
	return (state.recent_runs ?? [])
		.filter((run) => run.status === 'failed' || run.status === 'interrupted')
		.map((run) => `Run ${run.id} ${run.status}${run.error ? `: ${run.error}` : '.'}`);
}

export async function loadOverview(state: OverviewState, api: OverviewApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const snapshot = await api.getState();
		let snapshots: number | null = 0;
		const repositories = snapshot.repositories ?? [];
		const results = await Promise.allSettled(
			repositories.map((repository) => api.listSnapshots(repository.id))
		);
		for (const result of results) {
			if (result.status === 'fulfilled') snapshots = (snapshots ?? 0) + result.value.length;
		}
		if (results.some((result) => result.status === 'rejected')) snapshots = null;
		const pendingApprovals = (snapshot.active_procedure_runs ?? []).filter(
			(run) => run.status === 'waiting_approval'
		);
		state.stats = {
			state: snapshot,
			counts: {
				repositories: snapshot.counts.repos,
				plans: snapshot.counts.plans,
				runs: snapshot.counts.runs,
				snapshots
			},
			pendingApprovals,
			warnings: overviewWarnings(snapshot),
			errors: overviewErrors(snapshot)
		};
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}
