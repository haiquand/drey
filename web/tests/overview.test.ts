import { describe, expect, it, vi } from 'vitest';
import overviewPageSource from '../src/routes/+page.svelte?raw';
import {
	createOverviewState,
	loadOverview,
	overviewErrors,
	overviewIssues,
	overviewWarnings,
	type OverviewApi,
	type StateResponse
} from '../src/lib/overview/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function state(overrides: Partial<StateResponse> = {}): StateResponse {
	return {
		version: { component: 'drey-server', version: 'test', go_version: 'go' },
		allow_init_nonempty_dir: false,
		default_repo_dir: '/var/lib/drey/restic-repos',
		default_timezone: 'UTC',
		online_agents: 0,
		pending_sync_count: 0,
		backups_paused: false,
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
		backups: [],
		recent_runs: [],
		active_job_runs: [
			{
				id: 'job-run-1',
				job_id: 'job-1',
				run_number: 1,
				trigger: 'schedule',
				status: 'waiting_approval',
				started_at: CREATED_AT,
				steps: [],
				warnings: []
			}
		],
		snapshot_counts: { 'repo-1': 5 },
		snapshot_summaries: [
			{ repo_id: 'repo-1', count: 5, available: true }
		],
		snapshots_available: true,
		recent_issues: [
			{
				id: 'run-failed',
				kind: 'backup',
				name: 'nightly',
				status: 'failed',
				operation: 'backup',
				message: 'disk full',
				timestamp: CREATED_AT
			},
			{
				id: 'job-warn',
				kind: 'job',
				name: 'nightly-job',
				status: 'completed_with_warnings',
				message: 'hook returned HTTP 500',
				warnings: ['hook returned HTTP 500'],
				timestamp: CREATED_AT
			}
		],
		counts: {
			repos: 1,
			backups: 2,
			runs: 7,
			running: 0,
			interrupted: 0,
			failed: 1,
			jobs: 1,
			job_runs: 1,
			snapshots: 5
		},
		runs_last_24h: {
			total: 0,
			succeeded: 0,
			warnings: 0,
			failed: 0
		},
		...overrides
	};
}

function fakeApi(snapshot: StateResponse): OverviewApi {
	return {
		getState: vi.fn(async () => snapshot)
	};
}

describe('overview state', () => {
	it('uses cached snapshot counts from /state and maps recent issues', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state());
		await loadOverview(overview, api);
		expect(api.getState).toHaveBeenCalledOnce();
		expect(overview.loading).toBe(false);
		expect(overview.error).toBeNull();
		expect(overview.stats.counts).toEqual({
			repositories: 1,
			backups: 2,
			runs: 7,
			snapshots: 5
		});
		expect(overview.stats.pendingApprovals.map((run) => run.id)).toEqual(['job-run-1']);
		expect(overview.stats.issues).toHaveLength(2);
		expect(overview.stats.issues[0]).toMatchObject({
			id: 'run-failed',
			kind: 'backup',
			href: '/runs?run=run-failed',
			tone: 'danger'
		});
		expect(overview.stats.issues[1]).toMatchObject({
			id: 'job-warn',
			kind: 'job',
			href: '/jobs/runs/job-warn',
			tone: 'warning'
		});
		expect(overview.stats.warnings.join(' ')).toContain('hook returned HTTP 500');
		expect(overview.stats.errors.join(' ')).toContain('disk full');
	});

	it('shows the snapshot count as unavailable when snapshots_available is false', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state({ snapshots_available: false }));
		await loadOverview(overview, api);
		expect(overview.stats.counts.snapshots).toBeNull();
	});

	it('collects warning and error helpers defensively', () => {
		const source = state();
		expect(overviewIssues(source)).toHaveLength(2);
		expect(overviewWarnings(source)).toEqual(['nightly-job: hook returned HTTP 500']);
		expect(overviewErrors(source)).toEqual(['nightly failed: disk full']);
	});

	it('renders clickable issue links and warning details in the Warnings & errors card', () => {
		expect(overviewPageSource).toContain('overview.stats.issues');
		expect(overviewPageSource).toContain('href={issue.href}');
		expect(overviewPageSource).toContain('Open run');
		expect(overviewPageSource).toContain('issue.warnings');
		expect(overviewPageSource).toContain('extraIssueMessage');
		expect(overviewPageSource).not.toContain('listSnapshots');
	});

	it('surfaces completed_with_warnings runs and missing-path warnings from recent_runs', () => {
		const source = state({
			recent_runs: [
				{
					id: 'run-missing-path',
					backup_id: 'backup-1',
					repo_id: 'repo-1',
					operation: 'backup',
					status: 'completed_with_warnings',
					exit_code: 0,
					summary: {
						warnings: [
							{
								message: 'source path does not exist: /missing/path',
								source: 'path_missing',
								item: '/missing/path'
							}
						]
					},
					started_at: CREATED_AT,
					finished_at: CREATED_AT,
					cancelable: false
				}
			],
			backups: [
				{
					id: 'backup-1',
					name: 'nightly-source-backup',
					repo_id: 'repo-1',
					source_id: 'source-1',
					managed_by: 'ui',
					sources: ['/missing/path'],
					excludes: [],
					tags: [],
					retention: {},
					last_run_status: 'never_run',
					last_snapshot_id: '',
					last_snapshot_size: 0,
					created_at: CREATED_AT,
					updated_at: CREATED_AT
				}
			]
		});

		const issues = overviewIssues(source);
		const warningIssue = issues.find((issue) => issue.id === 'run-missing-path');
		expect(warningIssue).toMatchObject({
			kind: 'backup',
			name: 'nightly-source-backup',
			status: 'completed_with_warnings',
			tone: 'warning',
			href: '/runs?run=run-missing-path'
		});
		expect(warningIssue?.warnings).toEqual(['source path does not exist: /missing/path']);
		expect(warningIssue?.message).toContain('/missing/path');
		expect(overviewWarnings(source).join(' ')).toContain('source path does not exist: /missing/path');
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
