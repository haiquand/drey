import { describe, expect, it, vi } from 'vitest';
import {
	createOverviewState,
	loadOverview,
	overviewErrors,
	overviewWarnings,
	type OverviewApi,
	type StateResponse
} from '../src/lib/overview/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function state(overrides: Partial<StateResponse> = {}): StateResponse {
	return {
		version: { component: 'drey-server', version: 'test', go_version: 'go' },
		default_repo_dir: '/var/lib/drey/restic-repos',
		repositories: [
			{
				id: 'repo-1',
				name: 'prod',
				type: 'local',
				location: '/srv/restic/prod',
				managed_by: 'ui',
				origin: 'init',
				password: '***',
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			}
		],
		plans: [],
		recent_runs: [
			{
				id: 'run-failed',
				repo_id: 'repo-1',
				operation: 'backup',
				status: 'failed',
				summary: {},
				error: 'disk full',
				started_at: CREATED_AT,
				cancelable: false
			},
			{
				id: 'run-warning',
				repo_id: 'repo-1',
				operation: 'backup',
				status: 'completed_with_warnings',
				summary: { warnings: [{ message: 'file unreadable' }] },
				started_at: CREATED_AT,
				cancelable: false
			}
		],
		active_procedure_runs: [
			{
				id: 'proc-run-1',
				procedure_id: 'proc-1',
				trigger: 'schedule',
				status: 'waiting_approval',
				started_at: CREATED_AT,
				steps: [],
				warnings: [
					{
						at: CREATED_AT,
						hook_id: 'hook-1',
						hook_name: 'notify',
						trigger: 'on_start',
						status_code: 500,
						message: 'hook returned HTTP 500'
					}
				]
			}
		],
		counts: {
			repos: 1,
			plans: 2,
			runs: 7,
			running: 0,
			interrupted: 0,
			failed: 1,
			procedures: 1,
			procedure_runs: 1
		},
		...overrides
	};
}

function fakeApi(snapshot: StateResponse, snapshots = 3): OverviewApi {
	return {
		getState: vi.fn(async () => snapshot),
		listSnapshots: vi.fn(async () =>
			Array.from({ length: snapshots }, (_, index) => ({
				id: `snap-${index}`,
				time: CREATED_AT,
				is_latest: index === 0
			}))
		)
	};
}

describe('overview state', () => {
	it('loads real counts, snapshot totals and pending approvals', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state());
		await loadOverview(overview, api);
		expect(api.getState).toHaveBeenCalledOnce();
		expect(api.listSnapshots).toHaveBeenCalledWith('repo-1');
		expect(overview.loading).toBe(false);
		expect(overview.error).toBeNull();
		expect(overview.stats.counts).toEqual({
			repositories: 1,
			plans: 2,
			runs: 7,
			snapshots: 3
		});
		expect(overview.stats.pendingApprovals.map((run) => run.id)).toEqual(['proc-run-1']);
		expect(overview.stats.warnings.join(' ')).toContain('file unreadable');
		expect(overview.stats.warnings.join(' ')).toContain('hook returned HTTP 500');
		expect(overview.stats.errors.join(' ')).toContain('disk full');
	});

	it('shows the snapshot count as unavailable when a repository fails', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state());
		api.listSnapshots = vi.fn(async () => {
			throw new Error('restic offline');
		});
		await loadOverview(overview, api);
		expect(overview.stats.counts.snapshots).toBeNull();
	});

	it('collects warning and error helpers defensively', () => {
		const source = state();
		expect(overviewWarnings(source)).toHaveLength(2);
		expect(overviewErrors(source)).toEqual(['Run run-failed failed: disk full']);
	});

	it('unwinds loading and reports state errors', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state());
		api.getState = vi.fn(async () => {
			throw new Error('state unavailable');
		});
		await loadOverview(overview, api);
		expect(overview.loading).toBe(false);
		expect(overview.error).toBe('state unavailable');
	});
});
