import { beforeEach, describe, expect, it, vi } from 'vitest';

type RouteHandler = (request: Request, url: URL) => Response;

function json(body: unknown, status = 200, contentType = 'application/json'): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'content-type': contentType }
	});
}

function installFetch(routes: Record<string, RouteHandler | Response | unknown>) {
	const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), 'http://drey.test'), init);
		const url = new URL(request.url, 'http://drey.test');
		const key = `${request.method} ${url.pathname}${url.search}`;
		const route =
			routes[key] ??
			routes[`${request.method} ${url.pathname}`] ??
			(() => json({ title: 'Not Found', detail: `no route ${key}` }, 404));
		if (route instanceof Response) return route;
		if (typeof route === 'function') return route(request, url);
		return json(route);
	});
	vi.stubGlobal('fetch', fetchMock);
	return fetchMock;
}

async function loadClient() {
	const [{ createBackupsV3Api }, { ApiError }] = await Promise.all([
		import('../src/lib/backups/v3/client'),
		import('../src/lib/backups/v3/model')
	]);
	return { api: createBackupsV3Api(), ApiError };
}

const BASE_BACKUP = {
	id: 'b1',
	name: 'home-documents',
	repo_id: 'r1',
	source_id: 's1',
	managed_by: 'ui',
	sources: ['/data/home'],
	excludes: [],
	tags: ['docs', 'daily'],
	retention: { keep_last: 3, keep_daily: 7, keep_yearly: 0 },
	schedule: {
		enabled: true,
		cron_expr: '0 */4 * * *',
		timezone: 'Asia/Shanghai',
		overlap_policy: 'skip',
		next_run_at: '2026-12-22T16:41:00Z',
		last_run_at: '2026-12-22T10:00:42Z'
	},
	created_at: '2026-12-20T00:00:00Z',
	updated_at: '2026-12-20T00:00:00Z'
};

const RUN_1 = {
	id: 'run-1',
	backup_id: 'b1',
	repo_id: 'r1',
	operation: 'backup',
	status: 'completed_with_warnings',
	started_at: '2026-12-22T10:00:00Z',
	finished_at: '2026-12-22T10:00:42Z',
	exit_code: 0,
	snapshot_id: 'snap-full-1',
	summary: {
		snapshot_id: 'snap-full-1',
		restic: {
			data_added: 2048,
			total_files_processed: 10,
			files_new: 3,
			files_changed: 2,
			files_unmodified: 5,
			total_duration: 42
		}
	},
	cancelable: false
};

describe('Backups V3 real OpenAPI adapter', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://drey.test');
	});

	it('maps real state, runs, snapshots and version into the V3 view model', async () => {
		installFetch({
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: 'v9.9.9', go_version: 'go1' },
				default_timezone: 'Asia/Shanghai',
				backups_paused: true,
				backups: [
					BASE_BACKUP,
					{
						...BASE_BACKUP,
						id: 'b2',
						name: 'm5-backup',
						source_id: '',
						agent_id: '  ag-legacy-1  ',
						managed_by: 'git:config-sync',
						tags: ['m5'],
						schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
					}
				],
				repositories: [{ id: 'r1', name: 'restic-rest-server' }],
				recent_runs: [],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': {
				sources: [{ id: 's1', name: 'Core', paths: ['/data/home'], excludes: [], managed_by: 'ui' }]
			},
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/runs?backup_id=b1': { runs: [RUN_1] },
			'GET /api/v1/runs?backup_id=b2': { runs: [] },
			'GET /api/v1/repos/r1/snapshots': {
				snapshots: [
					{
						id: 'snap-full-1',
						short_id: 'snap1',
						time: '2026-12-22T10:00:42Z',
						tags: ['daily'],
						is_latest: true,
						summary: {
							total_files_processed: 10,
							total_bytes_processed: 4096,
							files_new: 3,
							files_changed: 2
						}
					},
					{
						id: 'snap-other',
						short_id: 'other',
						time: '2026-12-21T10:00:00Z',
						tags: [],
						is_latest: false
					}
				]
			}
		});
		const { api } = await loadClient();
		const state = await api.getState();

		expect(state.backups_paused).toBe(true);
		expect(state.default_timezone).toBe('Asia/Shanghai');
		expect(state.version).toEqual({ component: 'drey-server', version: 'v9.9.9' });
		expect(state.sources).toEqual([{ id: 's1', name: 'Core' }]);
		expect(state.repositories).toEqual([{ id: 'r1', name: 'restic-rest-server' }]);

		const ui = state.backups.find((backup) => backup.id === 'b1')!;
		expect(ui.name).toBe('home-documents');
		expect(ui.source_name).toBe('Core');
		expect(ui.repo_name).toBe('restic-rest-server');
		expect(ui.managed_by).toBe('ui');
		expect(ui.agent_id).toBeUndefined();
		expect(ui.tags).toEqual(['docs', 'daily']);
		expect(ui.retention).toEqual({ keep_last: 3, keep_daily: 7 });
		expect(ui.schedule).toMatchObject({
			enabled: true,
			cron_expr: '0 */4 * * *',
			timezone: 'Asia/Shanghai',
			overlap_policy: 'skip',
			next_run_at: '2026-12-22T16:41:00Z'
		});
		expect(ui.status).toBe('warning');
		expect(ui.last_run).toMatchObject({
			id: 'run-1',
			status: 'warning',
			duration_ms: 42_000,
			summary: {
				snapshot_id: 'snap-full-1',
				data_added: 2048,
				total_files_processed: 10,
				files_new: 3,
				files_changed: 2,
				total_duration: 42
			}
		});
		expect(ui.last_snapshot).toEqual({
			id: 'snap-full-1',
			short_id: 'snap1',
			time: '2026-12-22T10:00:42Z',
			files: 10,
			size_bytes: 4096,
			added: 3,
			modified: 2,
			tags: ['daily']
		});
		expect(ui.snapshots.map((snapshot) => snapshot.id)).toEqual(['snap-full-1']);

		const gitops = state.backups.find((backup) => backup.id === 'b2')!;
		expect(gitops.agent_id).toBe('ag-legacy-1');
		expect(gitops.managed_by).toBe('git:config-sync');
		expect(gitops.schedule.enabled).toBe(false);
		expect(gitops.status).toBe('paused');
	});

	it('does not attribute sibling repo snapshots to a never-run backup in a shared repository', async () => {
		const target = {
			...BASE_BACKUP,
			id: 'b2',
			name: 'never-run-sibling',
			managed_by: 'git:config-sync',
			sources: ['/data/sibling'],
			tags: ['sibling'],
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		};
		installFetch({
			'GET /api/v1/backups/b2': target,
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: 'v9.9.9' },
				default_timezone: 'Asia/Shanghai',
				backups_paused: false,
				backups: [BASE_BACKUP, target],
				repositories: [{ id: 'r1', name: 'restic-rest-server' }],
				recent_runs: [],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': {
				sources: [{ id: 's1', name: 'Core', paths: ['/data/home'], excludes: [], managed_by: 'ui' }]
			},
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/runs?backup_id=b2': { runs: [] },
			'GET /api/v1/repos/r1/snapshots': {
				snapshots: [
					{
						id: 'snap-b1',
						short_id: 'snapb1',
						time: '2026-12-22T10:00:42Z',
						paths: ['/data/home'],
						tags: ['daily'],
						is_latest: true,
						summary: {
							total_files_processed: 10,
							total_bytes_processed: 4096,
							files_new: 3,
							files_changed: 2
						}
					}
				]
			}
		});
		const { api } = await loadClient();
		const backup = await api.getBackup('b2');

		expect(backup.runs).toEqual([]);
		expect(backup.snapshots).toEqual([]);
		expect(backup.last_snapshot).toBeUndefined();
	});

	it('keeps getBackup successful when auxiliary endpoints fail', async () => {
		const problem = (detail: string) =>
			json({ title: 'Internal Server Error', detail, status: 500 }, 500, 'application/problem+json');
		installFetch({
			'GET /api/v1/backups/b1': {
				...BASE_BACKUP,
				sources: ['/data/fallback']
			},
			'GET /api/v1/state': () => problem('state down'),
			'GET /api/v1/sources': () => problem('sources down'),
			'GET /api/v1/agents': () => problem('agents down'),
			'GET /api/v1/repos': () => problem('repos down'),
			'GET /api/v1/runs?backup_id=b1': () => problem('runs down'),
			'GET /api/v1/repos/r1/snapshots': () => problem('snapshots down')
		});
		const { api } = await loadClient();
		const backup = await api.getBackup('b1');
		expect(backup.id).toBe('b1');
		expect(backup.name).toBe('home-documents');
		expect(backup.source_id).toBe('s1');
		expect(backup.repo_id).toBe('r1');
		expect(backup.schedule.timezone).toBe('Asia/Shanghai');
		expect(backup.runs).toEqual([]);
		expect(backup.snapshots).toEqual([]);
	});

	it('treats repo backup count as unknown when state rejects and only keeps matching snapshots', async () => {
		const target = {
			...BASE_BACKUP,
			last_snapshot_id: '',
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		};
		installFetch({
			'GET /api/v1/backups/b1': target,
			'GET /api/v1/state': () => {
				throw new Error('state unavailable');
			},
			'GET /api/v1/sources': {
				sources: [{ id: 's1', name: 'Core', paths: ['/data/home'], excludes: [], managed_by: 'ui' }]
			},
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/repos': { repositories: [{ id: 'r1', name: 'restic-rest-server' }] },
			'GET /api/v1/runs?backup_id=b1': { runs: [] },
			'GET /api/v1/repos/r1/snapshots': {
				snapshots: [
					{
						id: 'snap-matching',
						short_id: 'match',
						time: '2026-12-22T10:00:42Z',
						paths: ['/data/home'],
						tags: ['other'],
						is_latest: true
					},
					{
						id: 'snap-sibling',
						short_id: 'sib',
						time: '2026-12-21T10:00:00Z',
						paths: ['/data/sibling'],
						tags: ['sibling'],
						is_latest: false
					}
				]
			}
		});
		const { api } = await loadClient();
		const backup = await api.getBackup('b1');

		expect(backup.runs).toEqual([]);
		expect(backup.snapshots.map((snapshot) => snapshot.id)).toEqual(['snap-matching']);
		expect(backup.last_snapshot?.id).toBe('snap-matching');
	});

	it('returns no snapshots when state rejects and the backup has no path/tag metadata', async () => {
		const target = {
			...BASE_BACKUP,
			sources: null,
			tags: null,
			last_snapshot_id: '',
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		};
		installFetch({
			'GET /api/v1/backups/b1': target,
			'GET /api/v1/state': () =>
				json({ title: 'Internal Server Error', detail: 'state down', status: 500 }, 500),
			'GET /api/v1/sources': { sources: [] },
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/repos': { repositories: [{ id: 'r1', name: 'restic-rest-server' }] },
			'GET /api/v1/runs?backup_id=b1': { runs: [] },
			'GET /api/v1/repos/r1/snapshots': {
				snapshots: [
					{
						id: 'snap-existing',
						short_id: 'exist',
						time: '2026-12-22T10:00:42Z',
						paths: ['/data/home'],
						tags: ['daily'],
						is_latest: true
					}
				]
			}
		});
		const { api } = await loadClient();
		const backup = await api.getBackup('b1');

		expect(backup.runs).toEqual([]);
		expect(backup.snapshots).toEqual([]);
		expect(backup.last_snapshot).toBeUndefined();
	});

	it('treats a missing backups list in state as unknown cardinality', async () => {
		const target = {
			...BASE_BACKUP,
			last_snapshot_id: '',
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		};
		installFetch({
			'GET /api/v1/backups/b1': target,
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: 'v9.9.9' },
				default_timezone: 'UTC',
				backups_paused: false,
				backups: null,
				repositories: [{ id: 'r1', name: 'restic-rest-server' }],
				recent_runs: [],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': { sources: [] },
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/runs?backup_id=b1': { runs: [] },
			'GET /api/v1/repos/r1/snapshots': {
				snapshots: [
					{
						id: 'snap-matching',
						short_id: 'match',
						time: '2026-12-22T10:00:42Z',
						paths: ['/data/home'],
						tags: [],
						is_latest: true
					},
					{
						id: 'snap-sibling',
						short_id: 'sib',
						time: '2026-12-21T10:00:00Z',
						paths: ['/data/sibling'],
						tags: [],
						is_latest: false
					}
				]
			}
		});
		const { api } = await loadClient();
		const backup = await api.getBackup('b1');

		expect(backup.snapshots.map((snapshot) => snapshot.id)).toEqual(['snap-matching']);
	});

	it('attributes all repo snapshots when state confirms a single-backup repository', async () => {
		const target = {
			...BASE_BACKUP,
			last_snapshot_id: '',
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		};
		installFetch({
			'GET /api/v1/backups/b1': target,
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: 'v9.9.9' },
				default_timezone: 'UTC',
				backups_paused: false,
				backups: [target],
				repositories: [{ id: 'r1', name: 'restic-rest-server' }],
				recent_runs: [],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': { sources: [] },
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/runs?backup_id=b1': { runs: [] },
			'GET /api/v1/repos/r1/snapshots': {
				snapshots: [
					{
						id: 'snap-new',
						short_id: 'new',
						time: '2026-12-22T10:00:42Z',
						paths: ['/data/other-a'],
						tags: [],
						is_latest: true
					},
					{
						id: 'snap-old',
						short_id: 'old',
						time: '2026-12-21T10:00:00Z',
						paths: ['/data/other-b'],
						tags: [],
						is_latest: false
					}
				]
			}
		});
		const { api } = await loadClient();
		const backup = await api.getBackup('b1');

		expect(backup.snapshots.map((snapshot) => snapshot.id)).toEqual(['snap-new', 'snap-old']);
		expect(backup.last_snapshot?.id).toBe('snap-new');
	});

	it('preserves parent_job_run links and run warnings for historical selection', async () => {
		const parentJobRun = {
			job_id: 'job-1',
			job_name: 'nightly-job',
			job_run_id: 'job-run-9',
			run_number: 3
		};
		const historicalRun = {
			...RUN_1,
			id: 'run-old',
			finished_at: '2026-12-21T10:00:42Z',
			parent_job_run: parentJobRun,
			summary: {
				...RUN_1.summary,
				warnings: [{ message: 'source path does not exist: /old/missing' }]
			}
		};
		installFetch({
			'GET /api/v1/backups/b1': { ...BASE_BACKUP, parent_job_run: parentJobRun },
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: 'v9.9.9', go_version: 'go1' },
				default_timezone: 'Asia/Shanghai',
				backups_paused: false,
				backups: [BASE_BACKUP],
				repositories: [{ id: 'r1', name: 'restic-rest-server' }],
				recent_runs: [],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': { sources: [{ id: 's1', name: 'Core', paths: ['/data/home'], excludes: [], managed_by: 'ui' }] },
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/runs?backup_id=b1': { runs: [RUN_1, historicalRun] },
			'GET /api/v1/repos/r1/snapshots': { snapshots: [] }
		});
		const { api } = await loadClient();
		const { selectBackupRun } = await import('../src/lib/backups/v3/model');
		const backup = await api.getBackup('b1');
		const selected = backup.runs.find((run) => run.id === 'run-old');
		expect(backup.last_run?.parent_job_run).toEqual(parentJobRun);
		expect(backup.parent_job_run).toEqual(parentJobRun);
		expect(selected?.parent_job_run).toEqual(parentJobRun);
		expect(selected?.warnings).toEqual(['source path does not exist: /old/missing']);
		expect(selectBackupRun(backup, 'run-old').historical).toBe(true);
		expect(selectBackupRun(backup, 'run-old').run?.id).toBe('run-old');
		expect(selectBackupRun(backup, '').run?.id).toBe('run-1');
		expect(selectBackupRun(backup, 'missing').historical).toBe(false);
	});

	it('preserves warning, canceled and interrupted run semantics in state and detail', async () => {
		const runs = [
			{ ...RUN_1, id: 'run-warning', status: 'completed_with_warnings' },
			{ ...RUN_1, id: 'run-canceled', status: 'canceled', error: 'run canceled' },
			{ ...RUN_1, id: 'run-interrupted', status: 'interrupted', error: 'run interrupted' }
		];
		installFetch({
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: 'v9.9.9' },
				default_timezone: 'UTC',
				backups_paused: false,
				backups: [BASE_BACKUP],
				repositories: [{ id: 'r1', name: 'restic-rest-server' }],
				recent_runs: [],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': { sources: [] },
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/runs?backup_id=b1': { runs },
			'GET /api/v1/repos/r1/snapshots': { snapshots: [] }
		});
		const { api } = await loadClient();
		const state = await api.getState();
		const backup = state.backups[0];
		expect(backup.runs.map((run) => run.status)).toEqual(['warning', 'canceled', 'interrupted']);
		expect(backup.status).toBe('warning');

		for (const [status, expected] of [
			['completed_with_warnings', 'warning'],
			['canceled', 'canceled'],
			['interrupted', 'interrupted'],
			['completed', 'success'],
			['failed', 'failed']
		] as const) {
			installFetch({
				'GET /api/v1/state': {
					version: { component: 'drey-server', version: 'v9.9.9' },
					default_timezone: 'UTC',
					backups_paused: false,
					backups: [BASE_BACKUP],
					repositories: [{ id: 'r1', name: 'restic-rest-server' }],
					recent_runs: [],
					snapshot_summaries: []
				},
				'GET /api/v1/sources': { sources: [] },
				'GET /api/v1/agents': { agents: [] },
				'GET /api/v1/runs?backup_id=b1': { runs: [{ ...RUN_1, status }] },
				'GET /api/v1/repos/r1/snapshots': { snapshots: [] }
			});
			const backupState = (await api.getState()).backups[0];
			expect(backupState.status).toBe(expected);
			expect(backupState.last_run?.status).toBe(expected);
		}
	});

	it('maps pause/resume and run-log responses', async () => {
		installFetch({
			'POST /api/v1/backups/pause-all': {
				paused: true,
				affected_count: 2,
				gitops_unaffected_count: 1
			},
			'POST /api/v1/backups/resume-all': { paused: false, affected_count: 2 },
			'GET /api/v1/runs/run-1/log': {
				run_id: 'run-1',
				content: '{"message_type":"summary"}\n',
				size_bytes: 28,
				available: true
			}
		});
		const { api } = await loadClient();
		await expect(api.pauseAll()).resolves.toEqual({
			paused: true,
			affected_count: 2,
			gitops_unaffected_count: 1
		});
		await expect(api.resumeAll()).resolves.toEqual({ paused: false, affected_count: 2 });
		await expect(api.getRunLog('run-1')).resolves.toEqual({
			run_id: 'run-1',
			content: '{"message_type":"summary"}\n',
			size_bytes: 28,
			available: true
		});
	});

	it('surfaces Huma problem details as ApiError with status codes', async () => {
		installFetch({
			'GET /api/v1/state': () =>
				json(
					{ title: 'Internal Server Error', detail: 'state unavailable', status: 500 },
					500,
					'application/problem+json'
				),
			'GET /api/v1/backups/missing': () =>
				json(
					{ title: 'Not Found', detail: 'resource not found', status: 404 },
					404,
					'application/problem+json'
				),
			'POST /api/v1/backups': () =>
				json(
					{ title: 'Conflict', detail: 'backup "x" already exists', status: 409 },
					409,
					'application/problem+json'
				),
			'GET /api/v1/runs/missing/log': () =>
				json(
					{ title: 'Not Found', detail: 'resource not found', status: 404 },
					404,
					'application/problem+json'
				)
		});
		const { api, ApiError } = await loadClient();

		const stateError = await api.getState().catch((error: unknown) => error);
		expect(stateError).toBeInstanceOf(ApiError);
		expect((stateError as InstanceType<typeof ApiError>).status).toBe(500);
		expect((stateError as Error).message).toBe('state unavailable');

		const backupError = await api.getBackup('missing').catch((error: unknown) => error);
		expect(backupError).toBeInstanceOf(ApiError);
		expect((backupError as InstanceType<typeof ApiError>).status).toBe(404);
		expect((backupError as Error).message).toBe('resource not found');

		const createError = await api
			.createBackup({
				name: 'x',
				source_id: 's1',
				repo_id: 'r1',
				tags: [],
				retention: {},
				schedule: {
					enabled: true,
					cron_expr: '0 3 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			})
			.catch((error: unknown) => error);
		expect(createError).toBeInstanceOf(ApiError);
		expect((createError as InstanceType<typeof ApiError>).status).toBe(409);
		expect((createError as Error).message).toBe('backup "x" already exists');

		const logError = await api.getRunLog('missing').catch((error: unknown) => error);
		expect(logError).toBeInstanceOf(ApiError);
		expect((logError as InstanceType<typeof ApiError>).status).toBe(404);
	});
});
