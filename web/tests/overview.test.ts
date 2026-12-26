import { describe, expect, it, vi } from 'vitest';
import overviewPageSource from '../src/routes/+page.svelte?raw';
import { FAILED_BACKUP_STATUSES } from '../src/lib/backups/v3/status';
import {
	createOverviewState,
	loadOverview,
	overviewBackupHealth,
	overviewErrors,
	overviewIssues,
	overviewFailedBackupNames,
	overviewRepositoryStorage,
	overviewWarnings,
	type OverviewApi,
	type StateResponse
} from '../src/lib/overview/flow';
import type { ActivityRunItem } from '../src/lib/runs/activity';

const CREATED_AT = '2026-01-02T03:04:05Z';

function state(overrides: Partial<StateResponse> = {}): StateResponse {
	return {
		version: { component: 'drey-server', version: 'test', go_version: 'go' },
		allow_init_nonempty_dir: false,
		gitops_only: false,
		default_repo_dir: '/var/lib/drey/restic-repos',
		default_timezone: 'UTC',
		online_agents: 0,
		pending_sync_count: 2,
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
				used_bytes: 1024,
				snapshot_count: 5,
				last_status: 'healthy',
				last_checked_at: CREATED_AT,
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			},
			{
				id: 'repo-2',
				name: 'usb-vault',
				type: 'local',
				location: '/mnt/usb-vault',
				managed_by: 'git:config-sync',
				origin: 'init',
				password: '***',
				used_bytes: 512,
				snapshot_count: 2,
				last_status: 'unreachable',
				last_error: 'not mounted',
				last_checked_at: CREATED_AT,
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			}
		],
		backups: [
			{
				id: 'backup-1',
				name: 'nightly',
				repo_id: 'repo-1',
				source_id: 'source-1',
				managed_by: 'ui',
				sources: ['/home'],
				excludes: [],
				iexcludes: [],
				exclude_files: [],
				exclude_caches: false,
				exclude_if_present: [],
				exclude_larger_than: '',
				one_file_system: false,
				host: '',
				compression: 'auto',
				skip_if_unchanged: false,
				limit_upload: 0,
				limit_download: 0,
				read_concurrency: 0,
				tags: [],
				retention: {},
				last_run_status: 'failed',
				last_snapshot_id: '',
				last_snapshot_size: 0,
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			},
			{
				id: 'backup-2',
				name: 'warn-backup',
				repo_id: 'repo-1',
				source_id: 'source-1',
				managed_by: 'ui',
				sources: ['/warn'],
				excludes: [],
				iexcludes: [],
				exclude_files: [],
				exclude_caches: false,
				exclude_if_present: [],
				exclude_larger_than: '',
				one_file_system: false,
				host: '',
				compression: 'auto',
				skip_if_unchanged: false,
				limit_upload: 0,
				limit_download: 0,
				read_concurrency: 0,
				tags: [],
				retention: {},
				last_run_status: 'completed_with_warnings',
				last_snapshot_id: '',
				last_snapshot_size: 0,
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			},
			{
				id: 'backup-3',
				name: 'healthy-backup',
				repo_id: 'repo-1',
				source_id: 'source-1',
				managed_by: 'ui',
				sources: ['/data'],
				excludes: [],
				iexcludes: [],
				exclude_files: [],
				exclude_caches: false,
				exclude_if_present: [],
				exclude_larger_than: '',
				one_file_system: false,
				host: '',
				compression: 'auto',
				skip_if_unchanged: false,
				limit_upload: 0,
				limit_download: 0,
				read_concurrency: 0,
				tags: [],
				retention: {},
				last_run_status: 'completed',
				last_snapshot_id: '',
				last_snapshot_size: 0,
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			}
		],
		recent_runs: [
			{
				id: 'run-failed',
				backup_id: 'backup-1',
				repo_id: 'repo-1',
				operation: 'backup',
				status: 'failed',
				exit_code: 1,
				error: 'disk full',
				started_at: CREATED_AT,
				finished_at: CREATED_AT,
				cancelable: false,
				summary: {}
			}
		],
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
		snapshot_counts: { 'repo-1': 5, 'repo-2': 2 },
		snapshot_summaries: [
			{ repo_id: 'repo-1', count: 5, available: true },
			{ repo_id: 'repo-2', count: 2, available: false }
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
			repos: 2,
			backups: 3,
			runs: 7,
			running: 0,
			interrupted: 0,
			failed: 1,
			jobs: 1,
			job_runs: 1,
			snapshots: 7
		},
		runs_last_24h: {
			total: 10,
			succeeded: 7,
			warnings: 2,
			failed: 1
		},
		next_scheduled_run: {
			backup_id: 'backup-3',
			backup_name: 'healthy-backup',
			next_run_at: '2026-01-02T04:00:00Z'
		},
		...overrides
	};
}

function recentRun(overrides: Partial<ActivityRunItem> = {}): ActivityRunItem {
	return {
		id: 'run-1',
		kind: 'backup',
		status: 'completed',
		operation: 'backup',
		target_type: 'backup',
		target_id: 'backup-1',
		target_name: 'nightly',
		backup_id: 'backup-1',
		job_id: null,
		run_number: null,
		has_log: true,
		cancelable: false,
		started_at: CREATED_AT,
		finished_at: CREATED_AT,
		error: '',
		steps_count: 0,
		step_operations: [],
		...overrides
	};
}

function fakeApi(snapshot: StateResponse, recent: ActivityRunItem[] = [recentRun()]): OverviewApi {
	return {
		getState: vi.fn(async () => snapshot),
		listRecentActivity: vi.fn(async () => recent),
		resumeAll: vi.fn(async () => ({ paused: false, affected_count: 2 }))
	};
}

describe('overview state', () => {
	it('uses cached snapshot counts and maps recent issues to resource detail routes', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state());
		await loadOverview(overview, api);
		expect(api.getState).toHaveBeenCalledOnce();
		expect(api.listRecentActivity).toHaveBeenCalledOnce();
		expect(overview.loading).toBe(false);
		expect(overview.error).toBeNull();
		expect(overview.stats.counts).toEqual({
			repositories: 2,
			backups: 3,
			runs: 7,
			snapshots: 7
		});
		expect(overview.stats.pendingApprovals.map((run) => run.id)).toEqual(['job-run-1']);
		expect(overview.stats.pendingSyncCount).toBe(2);
		expect(overview.stats.issues).toHaveLength(2);
		expect(overview.stats.issues[0]).toMatchObject({
			id: 'run-failed',
			kind: 'backup',
			href: '/backups/backup-1?run=run-failed',
			tone: 'danger'
		});
		expect(overview.stats.issues[1]).toMatchObject({
			id: 'job-warn',
			kind: 'job',
			href: '/jobs',
			tone: 'warning'
		});
		expect(overview.stats.warnings.join(' ')).toContain('hook returned HTTP 500');
		expect(overview.stats.errors.join(' ')).toContain('disk full');
		expect(overview.stats.recentRuns.map((run) => run.id)).toEqual(['run-1']);
		expect(overview.stats.recentRunsError).toBeNull();
	});

	it('aggregates backup health, cached storage share and 24h KPI data', async () => {
		const overview = createOverviewState();
		const snapshot = state();
		await loadOverview(overview, fakeApi(snapshot));
		expect(overview.stats.backupHealth).toEqual({
			total: 3,
			healthy: 1,
			failed: 1,
			warnings: 1
		});
		expect(overview.stats.failedBackupNames).toEqual(['nightly']);
		expect(overview.stats.storage).toEqual({ bytes: 1536, snapshots: 7, repositories: 2 });
		expect(overview.stats.runsLast24h).toEqual({
			total: 10,
			succeeded: 7,
			warnings: 2,
			failed: 1
		});
		expect(overview.stats.nextScheduledRun?.backup_name).toBe('healthy-backup');
		expect(overview.stats.repositoryStorage.map((repo) => repo.id)).toEqual(['repo-2', 'repo-1']);
		expect(overview.stats.repositoryStorage[0].unreachable).toBe(true);
		expect(overview.stats.repositoryStorage[1].sharePercent).toBeCloseTo(66.67, 1);
	});

	it('hides next_scheduled_run and reports paused state when backups are paused', async () => {
		const overview = createOverviewState();
		const snapshot = state({ backups_paused: true });
		await loadOverview(overview, fakeApi(snapshot));
		expect(overview.stats.backupsPaused).toBe(true);
		expect(overview.stats.nextScheduledRun).toBeNull();
	});

	it('keeps state available when recent activity fails', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state());
		api.listRecentActivity = vi.fn(async () => {
			throw new Error('activity down');
		});
		await loadOverview(overview, api);
		expect(overview.error).toBeNull();
		expect(overview.stats.recentRuns).toEqual([]);
		expect(overview.stats.recentRunsError).toBe('activity down');
	});

	it('aligns failed backup banner names with interrupted/canceled health counts', async () => {
		const snapshot = state({
			backups: [
				{
					id: 'backup-canceled',
					name: 'canceled-backup',
					repo_id: 'repo-1',
					source_id: 'source-1',
					managed_by: 'ui',
					sources: ['/data'],
					excludes: [],
					iexcludes: [],
					exclude_files: [],
					exclude_caches: false,
					exclude_if_present: [],
					exclude_larger_than: '',
					one_file_system: false,
					host: '',
					compression: 'auto',
					skip_if_unchanged: false,
					limit_upload: 0,
					limit_download: 0,
					read_concurrency: 0,
					tags: [],
					retention: {},
					last_run_status: 'canceled',
					last_snapshot_id: '',
					last_snapshot_size: 0,
					created_at: CREATED_AT,
					updated_at: CREATED_AT
				},
				{
					id: 'backup-interrupted',
					name: 'interrupted-backup',
					repo_id: 'repo-1',
					source_id: 'source-1',
					managed_by: 'ui',
					sources: ['/data'],
					excludes: [],
					iexcludes: [],
					exclude_files: [],
					exclude_caches: false,
					exclude_if_present: [],
					exclude_larger_than: '',
					one_file_system: false,
					host: '',
					compression: 'auto',
					skip_if_unchanged: false,
					limit_upload: 0,
					limit_download: 0,
					read_concurrency: 0,
					tags: [],
					retention: {},
					last_run_status: 'interrupted',
					last_snapshot_id: '',
					last_snapshot_size: 0,
					created_at: CREATED_AT,
					updated_at: CREATED_AT
				}
			],
			recent_issues: [],
			recent_runs: []
		});
		expect(FAILED_BACKUP_STATUSES).toEqual(['failed', 'canceled', 'interrupted']);
		expect(overviewBackupHealth(snapshot).failed).toBe(2);
		expect(overviewFailedBackupNames(snapshot)).toEqual([
			'canceled-backup',
			'interrupted-backup'
		]);
		const allFailed = state({
			backups: FAILED_BACKUP_STATUSES.map((status) => ({
				id: `backup-${status}`,
				name: `backup-${status}`,
				repo_id: 'repo-1',
				source_id: 'source-1',
				managed_by: 'ui',
				sources: ['/data'],
				excludes: [],
				iexcludes: [],
				exclude_files: [],
				exclude_caches: false,
				exclude_if_present: [],
				exclude_larger_than: '',
				one_file_system: false,
				host: '',
				compression: 'auto',
				skip_if_unchanged: false,
				limit_upload: 0,
				limit_download: 0,
				read_concurrency: 0,
				tags: [],
				retention: {},
				last_run_status: status,
				last_snapshot_id: '',
				last_snapshot_size: 0,
				created_at: CREATED_AT,
				updated_at: CREATED_AT
			})),
			recent_issues: [],
			recent_runs: []
		});
		expect(overviewBackupHealth(allFailed).failed).toBe(FAILED_BACKUP_STATUSES.length);
		expect(overviewFailedBackupNames(allFailed)).toEqual(
			FAILED_BACKUP_STATUSES.map((status) => `backup-${status}`)
		);
		const overview = createOverviewState();
		await loadOverview(overview, fakeApi(snapshot));
		expect(overview.stats.backupHealth.failed).toBe(2);
		expect(overview.stats.failedBackupNames).toHaveLength(2);
		expect(overview.stats.failedBackupNames.every((name) => name.trim().length > 0)).toBe(true);
		expect(overviewPageSource).toContain('stats.failedBackupNames');
	});

	it('does not derive the failure banner from non-backup failures', async () => {
		const snapshot = state({
			backups: [
				{
					id: 'backup-healthy',
					name: 'nightly',
					repo_id: 'repo-1',
					source_id: 'source-1',
					managed_by: 'ui',
					sources: ['/home'],
					excludes: [],
					iexcludes: [],
					exclude_files: [],
					exclude_caches: false,
					exclude_if_present: [],
					exclude_larger_than: '',
					one_file_system: false,
					host: '',
					compression: 'auto',
					skip_if_unchanged: false,
					limit_upload: 0,
					limit_download: 0,
					read_concurrency: 0,
					tags: [],
					retention: {},
					last_run_status: 'completed',
					last_snapshot_id: 'snap-1',
					last_snapshot_size: 1024,
					created_at: CREATED_AT,
					updated_at: CREATED_AT
				}
			],
			recent_issues: [
				{
					id: 'run-check-failed',
					kind: 'backup',
					name: 'Ad-hoc run',
					status: 'failed',
					operation: 'check',
					message: 'repository check failed',
					timestamp: CREATED_AT
				},
				{
					id: 'run-restore-failed',
					kind: 'backup',
					name: 'Ad-hoc run',
					status: 'failed',
					operation: 'restore',
					message: 'restore failed',
					timestamp: CREATED_AT
				}
			],
			recent_runs: [
				{
					id: 'run-check-failed',
					repo_id: 'repo-1',
					operation: 'check',
					status: 'failed',
					exit_code: 1,
					error: 'repository check failed',
					started_at: CREATED_AT,
					finished_at: CREATED_AT,
					cancelable: false,
					summary: {}
				},
				{
					id: 'run-forget-failed',
					repo_id: 'repo-1',
					operation: 'forget',
					status: 'failed',
					exit_code: 1,
					error: 'forget failed',
					started_at: CREATED_AT,
					finished_at: CREATED_AT,
					cancelable: false,
					summary: {}
				}
			]
		});
		expect(overviewBackupHealth(snapshot).failed).toBe(0);
		expect(overviewFailedBackupNames(snapshot)).toEqual([]);
		// overviewIssues() still surfaces the recent failures for other displays.
		expect(overviewIssues(snapshot).some((issue) => issue.id === 'run-check-failed')).toBe(true);
		const overview = createOverviewState();
		await loadOverview(overview, fakeApi(snapshot));
		expect(overview.stats.backupHealth.failed).toBe(0);
		expect(overview.stats.failedBackupNames).toEqual([]);
	});

	it('does not flag a failed backup that later succeeded on retry', async () => {
		const snapshot = state({
			backups: [
				{
					id: 'backup-1',
					name: 'nightly',
					repo_id: 'repo-1',
					source_id: 'source-1',
					managed_by: 'ui',
					sources: ['/home'],
					excludes: [],
					iexcludes: [],
					exclude_files: [],
					exclude_caches: false,
					exclude_if_present: [],
					exclude_larger_than: '',
					one_file_system: false,
					host: '',
					compression: 'auto',
					skip_if_unchanged: false,
					limit_upload: 0,
					limit_download: 0,
					read_concurrency: 0,
					tags: [],
					retention: {},
					last_run_status: 'completed',
					last_snapshot_id: 'snap-2',
					last_snapshot_size: 2048,
					created_at: CREATED_AT,
					updated_at: CREATED_AT
				}
			],
			recent_issues: [
				{
					id: 'run-old-failed',
					kind: 'backup',
					name: 'nightly',
					status: 'failed',
					operation: 'backup',
					message: 'disk full',
					timestamp: CREATED_AT
				}
			],
			recent_runs: [
				{
					id: 'run-old-failed',
					backup_id: 'backup-1',
					repo_id: 'repo-1',
					operation: 'backup',
					status: 'failed',
					exit_code: 1,
					error: 'disk full',
					started_at: CREATED_AT,
					finished_at: CREATED_AT,
					cancelable: false,
					summary: {}
				}
			]
		});
		expect(overviewBackupHealth(snapshot).failed).toBe(0);
		expect(overviewFailedBackupNames(snapshot)).toEqual([]);
		const overview = createOverviewState();
		await loadOverview(overview, fakeApi(snapshot));
		expect(overview.stats.backupHealth.failed).toBe(0);
		expect(overview.stats.failedBackupNames).toEqual([]);
	});

	it('keeps pause and pending signals when there are zero backups', async () => {
		const snapshot = state({
			backups: [],
			backups_paused: true,
			pending_sync_count: 1,
			counts: {
				repos: 1,
				backups: 0,
				runs: 2,
				running: 0,
				interrupted: 0,
				failed: 1,
				jobs: 1,
				job_runs: 1,
				snapshots: 1
			},
			recent_issues: [
				{
					id: 'run-check-failed',
					kind: 'backup',
					name: 'Ad-hoc run',
					status: 'failed',
					operation: 'check',
					message: 'repository check failed',
					timestamp: CREATED_AT
				}
			],
			recent_runs: []
		});
		const overview = createOverviewState();
		await loadOverview(overview, fakeApi(snapshot));
		expect(overview.stats.backupsPaused).toBe(true);
		expect(overview.stats.nextScheduledRun).toBeNull();
		expect(overview.stats.pendingSyncCount).toBe(1);
		expect(overview.stats.pendingApprovals).toHaveLength(1);
		expect(overview.stats.backupHealth.total).toBe(0);
		expect(overview.stats.failedBackupNames).toEqual([]);
	});

	it('shows the snapshot count as unavailable when snapshots_available is false', async () => {
		const overview = createOverviewState();
		const api = fakeApi(state({ snapshots_available: false }));
		await loadOverview(overview, api);
		expect(overview.stats.counts.snapshots).toBeNull();
		expect(overview.stats.storage.snapshots).toBe(7);
	});

	it('collects warning and error helpers defensively', () => {
		const source = state();
		expect(overviewIssues(source)).toHaveLength(2);
		expect(overviewWarnings(source)).toEqual(['nightly-job: hook returned HTTP 500']);
		expect(overviewErrors(source)).toEqual(['nightly failed: disk full']);
		expect(overviewBackupHealth(source)).toEqual({
			total: 3,
			healthy: 1,
			failed: 1,
			warnings: 1
		});
		expect(overviewRepositoryStorage(source).map((repo) => repo.lastStatus)).toEqual([
			'unreachable',
			'healthy'
		]);
	});

	it('renders banners, KPIs, recent activity, repository storage and empty guide from the new contract', () => {
		expect(overviewPageSource).toContain('overview.banner.failed');
		expect(overviewPageSource).toContain('overview.banner.failed.titleOne');
		expect(overviewPageSource).toContain('overview.banner.failed.titleMany');
		expect(overviewPageSource).toContain('overview.banner.paused');
		expect(overviewPageSource).toContain('overview.banner.pending');
		expect(overviewPageSource).toContain('stats.pendingApprovals.length > 0');
		expect(overviewPageSource).toContain('stats.pendingSyncCount > 0');
		expect(overviewPageSource).toContain('href="/gitops"');
		expect(overviewPageSource).toContain('href="/jobs"');
		expect(overviewPageSource).toContain('/backups?status=failed');
		expect(overviewPageSource).toContain("api.resumeAll()");
		expect(overviewPageSource).toContain('overview.kpi.healthy');
		expect(overviewPageSource).toContain('overview.kpi.storage');
		expect(overviewPageSource).toContain('overview.kpi.runs');
		expect(overviewPageSource).toContain('overview.kpi.next');
		expect(overviewPageSource).toContain('stats.recentRuns');
		expect(overviewPageSource).toContain('OverviewActivityRow');
		expect(overviewPageSource).toContain('overview.storage.cachedHint');
		expect(overviewPageSource).toContain('overview.empty.newBackup');
		expect(overviewPageSource).toContain('overview.empty.addRepo');
		expect(overviewPageSource).not.toContain('listSnapshots');
		expect(overviewPageSource).not.toContain(['Runs', 'View'].join(''));
	});

	it('renders banners independently of the empty-backup guide and prioritizes paused over empty in the KPI', () => {
		// The failure, pause and pending banners are not gated by !empty.
		expect(overviewPageSource).not.toContain('!empty');
		expect(overviewPageSource).toContain(
			'showFailureBanner || stats.backupsPaused || showPendingBanner'
		);
		// Next scheduled run KPI checks backupsPaused before empty.
		const kpiStart = overviewPageSource.indexOf('overview.kpi.next');
		expect(kpiStart).toBeGreaterThan(-1);
		const kpiSource = overviewPageSource.slice(kpiStart);
		const pausedIndex = kpiSource.indexOf('{#if stats.backupsPaused}');
		const emptyIndex = kpiSource.indexOf('{:else if empty}');
		expect(pausedIndex).toBeGreaterThan(-1);
		expect(emptyIndex).toBeGreaterThan(-1);
		expect(pausedIndex).toBeLessThan(emptyIndex);
		// The empty-state guide card is still rendered.
		expect(overviewPageSource).toContain("{#if empty}");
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
			]
		});

		const issues = overviewIssues(source);
		const warningIssue = issues.find((issue) => issue.id === 'run-missing-path');
		expect(warningIssue).toMatchObject({
			kind: 'backup',
			name: 'nightly',
			status: 'completed_with_warnings',
			tone: 'warning',
			href: '/backups/backup-1?run=run-missing-path'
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
