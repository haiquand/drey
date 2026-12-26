/**
 * Real OpenAPI-backed adapter for the Backups V3 view model.
 *
 * All data comes from the generated client (`schema.d.ts` / openapi-fetch):
 * - `GET /api/v1/state` + `/sources` + `/agents` + per-backup runs/snapshots
 * - backup CRUD, enable toggles, manual start/cancel
 * - global pause/resume and persisted run logs (historical GET + live SSE)
 */
import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import { SSEParser, parseRunEvent } from '$lib/runs/sse';
import { runWarnings } from '$lib/runs/flow';
import {
	ApiError,
	type BackupRecord,
	type BackupRunRecord,
	type BackupRunStatus,
	type BackupRunSummary,
	type BackupSchedule,
	type BackupSnapshot,
	type BackupStateResponse,
	type BackupsV3Api,
	type BackupWriteInput,
	type OverlapPolicy,
	type ParentJobRun,
	type PauseAllResponse,
	type RepositoryOption,
	type RetentionPolicy,
	type ResumeAllResponse,
	type RunLogResponse,
	type RunLogStreamEvent,
	type SourceOption
} from './model';

type RealBackup = components['schemas']['BackupResponse'];
type RealRun = components['schemas']['RunResponse'];
type RealSnapshot = components['schemas']['SnapshotResponse'];
type RealSource = components['schemas']['SourceResponse'];
type RealRepository = components['schemas']['RepositoryResponse'];
type RealAgent = components['schemas']['AgentResponse'];
type RealState = components['schemas']['StateResponse'];
type RealParentJobRun = components['schemas']['ParentJobRunResponse'];
type ErrorModel = components['schemas']['ErrorModel'];

interface ApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	if (problem && typeof problem === 'object') {
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	if (status === 401) return 'Your session is no longer valid. Sign in again.';
	return `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new ApiError(problemMessage(result.error, result.response.status), result.response.status);
	}
	return result.data;
}

function unwrapOptional<T>(result: ApiResult<T>): T | undefined {
	if (result.error || !result.response.ok) return undefined;
	return result.data;
}

function asNumber(value: unknown): number | undefined {
	if (typeof value === 'number' && Number.isFinite(value)) return value;
	if (typeof value === 'string' && value.trim() !== '') {
		const parsed = Number(value);
		if (Number.isFinite(parsed)) return parsed;
	}
	return undefined;
}

function asRecord(value: unknown): Record<string, unknown> | undefined {
	return value && typeof value === 'object' && !Array.isArray(value)
		? (value as Record<string, unknown>)
		: undefined;
}

function asString(value: unknown): string | undefined {
	return typeof value === 'string' && value.trim() ? value.trim() : undefined;
}

function mapRetention(raw: unknown): RetentionPolicy {
	const source = asRecord(raw) ?? {};
	const policy: RetentionPolicy = {};
	const keys: (keyof RetentionPolicy)[] = [
		'keep_last',
		'keep_daily',
		'keep_weekly',
		'keep_monthly',
		'keep_yearly'
	];
	for (const key of keys) {
		const value = asNumber(source[key]);
		if (value !== undefined && value > 0) policy[key] = Math.trunc(value);
	}
	return policy;
}

function mapSchedule(raw: RealBackup['schedule'], defaultTimezone: string): BackupSchedule {
	if (!raw) {
		return {
			enabled: false,
			cron_expr: '',
			timezone: defaultTimezone || 'UTC',
			overlap_policy: 'skip'
		};
	}
	return {
		enabled: Boolean(raw.enabled),
		cron_expr: raw.cron_expr ?? '',
		timezone: raw.timezone || defaultTimezone || 'UTC',
		overlap_policy: raw.overlap_policy === 'queue' ? 'queue' : 'skip',
		next_run_at: raw.next_run_at ?? undefined,
		last_run_at: raw.last_run_at ?? undefined
	};
}

function mapRunStatus(status: string): BackupRunStatus {
	if (status === 'running') return 'running';
	switch (status) {
		case 'completed':
		case 'success':
			return 'success';
		case 'completed_with_warnings':
		case 'warning':
			return 'warning';
		case 'canceled':
			return 'canceled';
		case 'interrupted':
			return 'interrupted';
		default:
			return 'failed';
	}
}

function mapRunSummary(run: RealRun): BackupRunSummary | undefined {
	const outer = asRecord(run.summary) ?? {};
	const restic = asRecord(outer.restic) ?? outer;
	const summary: BackupRunSummary = {};
	const snapshotId =
		asString(run.snapshot_id) ?? asString(outer.snapshot_id) ?? asString(restic.snapshot_id);
	if (snapshotId) summary.snapshot_id = snapshotId;
	if (outer.skipped_no_changes === true || restic.skipped_no_changes === true) {
		summary.skipped_no_changes = true;
	}
	const dataAdded = asNumber(restic.data_added) ?? asNumber(outer.data_added);
	if (dataAdded !== undefined) summary.data_added = dataAdded;
	const totalFiles =
		asNumber(restic.total_files_processed) ?? asNumber(outer.total_files_processed);
	if (totalFiles !== undefined) summary.total_files_processed = totalFiles;
	const filesNew = asNumber(restic.files_new) ?? asNumber(outer.files_new);
	if (filesNew !== undefined) summary.files_new = filesNew;
	const filesChanged = asNumber(restic.files_changed) ?? asNumber(outer.files_changed);
	if (filesChanged !== undefined) summary.files_changed = filesChanged;
	const filesUnmodified = asNumber(restic.files_unmodified) ?? asNumber(outer.files_unmodified);
	if (filesUnmodified !== undefined) summary.files_unmodified = filesUnmodified;
	const totalDuration = asNumber(restic.total_duration) ?? asNumber(outer.total_duration);
	if (totalDuration !== undefined) summary.total_duration = totalDuration;
	return Object.keys(summary).length > 0 ? summary : undefined;
}


function mapParentJobRun(raw: RealParentJobRun | null | undefined): ParentJobRun | undefined {
	if (!raw) return undefined;
	return {
		job_id: raw.job_id ?? null,
		job_name: raw.job_name,
		job_run_id: raw.job_run_id,
		run_number: raw.run_number
	};
}

function runWarningMessages(run: RealRun): string[] {
	return runWarnings({ summary: run.summary });
}

function mapRun(run: RealRun): BackupRunRecord {
	const started = Date.parse(run.started_at);
	const finished = run.finished_at ? Date.parse(run.finished_at) : Number.NaN;
	const durationMs =
		Number.isFinite(started) && Number.isFinite(finished)
			? Math.max(0, finished - started)
			: undefined;
	return {
		id: run.id,
		backup_id: run.backup_id ?? '',
		operation: 'backup',
		status: mapRunStatus(run.status),
		started_at: run.started_at,
		finished_at: run.finished_at ?? undefined,
		duration_ms: durationMs,
		exit_code: run.exit_code ?? undefined,
		error: run.error || undefined,
		cancelable: Boolean(run.cancelable),
		summary: mapRunSummary(run),
		warnings: runWarningMessages(run),
		parent_job_run: mapParentJobRun(run.parent_job_run)
	};
}

function mapSnapshot(snapshot: RealSnapshot): BackupSnapshot {
	const summary = snapshot.summary;
	return {
		id: snapshot.id,
		short_id: snapshot.short_id || snapshot.id.slice(0, 8),
		time: snapshot.time,
		files: summary?.total_files_processed ?? 0,
		size_bytes: summary?.total_bytes_processed ?? summary?.data_added ?? 0,
		added: summary?.files_new ?? 0,
		modified: summary?.files_changed ?? 0,
		tags: snapshot.tags ?? []
	};
}

function runSnapshotIds(runs: RealRun[]): Set<string> {
	const ids = new Set<string>();
	for (const run of runs) {
		if (run.snapshot_id) ids.add(run.snapshot_id);
		const summary = asRecord(run.summary) ?? {};
		const restic = asRecord(summary.restic) ?? summary;
		const id = asString(summary.snapshot_id) ?? asString(restic.snapshot_id);
		if (id) ids.add(id);
	}
	return ids;
}

function snapshotsForBackup(
	backup: RealBackup,
	runs: RealRun[],
	repoSnapshots: RealSnapshot[],
	repoBackupCount: number | null
): BackupSnapshot[] {
	const ids = runSnapshotIds(runs);
	let selected: RealSnapshot[];
	if (ids.size > 0) {
		selected = repoSnapshots.filter(
			(snapshot) => ids.has(snapshot.id) || ids.has(snapshot.short_id ?? '')
		);
	} else if (repoBackupCount === 1) {
		// Only a known single-backup repository can safely attribute snapshots
		// that lack identifying run metadata to this backup.
		selected = repoSnapshots;
	} else {
		// Shared repository (>= 2 backups) or unknown repo backup count (`null`):
		// never assume every repo snapshot belongs to this backup. Match only on
		// the backup record's own source paths or tags; if neither is available,
		// nothing matches and the result is an empty snapshot list.
		const backupPaths = new Set(backup.sources ?? []);
		const backupTags = new Set(backup.tags ?? []);
		selected = repoSnapshots.filter((snapshot) => {
			const paths = snapshot.paths ?? [];
			const tags = snapshot.tags ?? [];
			return (
				paths.some((entry) => backupPaths.has(entry)) ||
				tags.some((tag) => backupTags.has(tag))
			);
		});
	}
	return selected
		.map(mapSnapshot)
		.sort((left, right) => Date.parse(right.time) - Date.parse(left.time));
}

interface MappingContext {
	defaultTimezone: string;
	sources: Map<string, SourceOption>;
	repositories: Map<string, RepositoryOption>;
	agents: Map<string, string>;
	runsByBackup: Map<string, RealRun[]>;
	snapshotsByRepo: Map<string, RealSnapshot[]>;
	/** `null` means the repo's backup cardinality is unknown, not zero/one. */
	repoBackupCounts: Map<string, number | null>;
}

function countBackupsByRepo(backups: RealBackup[]): Map<string, number | null> {
	const counts = new Map<string, number | null>();
	for (const backup of backups) {
		const repoId = backup.repo_id ?? '';
		counts.set(repoId, (counts.get(repoId) ?? 0) + 1);
	}
	return counts;
}

function baseStatus(
	backup: RealBackup,
	lastRun: BackupRunRecord | undefined,
	schedule: BackupSchedule
): BackupRecord['status'] {
	if (lastRun?.status === 'running') return 'running';
	if (lastRun?.status === 'failed') return 'failed';
	if (lastRun?.status === 'warning') return 'warning';
	if (lastRun?.status === 'canceled') return 'canceled';
	if (lastRun?.status === 'interrupted') return 'interrupted';
	if (!schedule.enabled) return 'paused';
	if (lastRun?.status === 'success') return 'success';
	return 'idle';
}

function mapBackup(backup: RealBackup, ctx: MappingContext): BackupRecord {
	const runsRaw = ctx.runsByBackup.get(backup.id) ?? [];
	const runs = runsRaw.map(mapRun);
	const schedule = mapSchedule(backup.schedule, ctx.defaultTimezone);
	const parentJobRun = mapParentJobRun(backup.parent_job_run);
	if (runs[0] && parentJobRun && !runs[0].parent_job_run) {
		runs[0] = { ...runs[0], parent_job_run: parentJobRun };
	}
	const lastRun = runs[0];
	const snapshots = snapshotsForBackup(
		backup,
		runsRaw,
		ctx.snapshotsByRepo.get(backup.repo_id ?? '') ?? [],
		ctx.repoBackupCounts.get(backup.repo_id ?? '') ?? null
	);
	const sourceName =
		ctx.sources.get(backup.source_id ?? '')?.name ??
		ctx.agents.get(backup.agent_id ?? '') ??
		backup.sources?.[0] ??
		'—';
	const repoName = ctx.repositories.get(backup.repo_id ?? '')?.name ?? backup.repo_id ?? '—';
	const inlineAgentId = typeof backup.agent_id === 'string' ? backup.agent_id.trim() : '';
	return {
		id: backup.id,
		name: backup.name,
		source_id: backup.source_id ?? '',
		source_name: sourceName,
		repo_id: backup.repo_id ?? '',
		repo_name: repoName,
		...(inlineAgentId ? { agent_id: inlineAgentId } : {}),
		managed_by: backup.managed_by || 'ui',
		tags: backup.tags ?? [],
		excludes: backup.excludes ?? [],
		iexcludes: backup.iexcludes ?? [],
		exclude_files: backup.exclude_files ?? [],
		exclude_caches: Boolean(backup.exclude_caches),
		exclude_if_present: backup.exclude_if_present ?? [],
		exclude_larger_than: backup.exclude_larger_than ?? '',
		one_file_system: Boolean(backup.one_file_system),
		host: backup.host ?? '',
		compression: backup.compression === 'off' || backup.compression === 'max' ? backup.compression : 'auto',
		skip_if_unchanged: Boolean(backup.skip_if_unchanged),
		limit_upload: backup.limit_upload ?? 0,
		limit_download: backup.limit_download ?? 0,
		read_concurrency: backup.read_concurrency ?? 0,
		retention: mapRetention(backup.retention),
		schedule,
		status: baseStatus(backup, lastRun, schedule),
		parent_job_run: parentJobRun,
		last_run: lastRun,
		last_snapshot: snapshots[0],
		snapshots,
		runs
	};
}

function mapSourceOption(source: RealSource): SourceOption {
	const agentId = typeof source.agent_id === 'string' ? source.agent_id.trim() : '';
	return agentId
		? { id: source.id, name: source.name, agent_id: agentId }
		: { id: source.id, name: source.name };
}

async function loadSources(): Promise<RealSource[]> {
	try {
		const result = await api.GET('/api/v1/sources');
		const data = unwrapOptional(result);
		return data?.sources ?? [];
	} catch {
		return [];
	}
}

async function loadAgents(): Promise<RealAgent[]> {
	try {
		const result = await api.GET('/api/v1/agents');
		const data = unwrapOptional(result);
		return data?.agents ?? [];
	} catch {
		return [];
	}
}

async function loadRunsForBackup(backupId: string): Promise<RealRun[]> {
	const result = await api.GET('/api/v1/runs', {
		params: { query: { backup_id: backupId } }
	});
	return unwrap(result).runs ?? [];
}

async function loadRepoSnapshots(
	repoId: string,
	state?: RealState
): Promise<RealSnapshot[]> {
	try {
		const result = await api.GET('/api/v1/repos/{repoID}/snapshots', {
			params: { path: { repoID: repoId } }
		});
		const data = unwrapOptional(result);
		if (data) return data.snapshots ?? [];
	} catch {
		// Fall back to the state summary below.
	}
	const summary = (state?.snapshot_summaries ?? []).find((entry) => entry.repo_id === repoId);
	return summary?.latest ? [summary.latest] : [];
}

async function loadRepositoriesFallback(): Promise<RealRepository[]> {
	try {
		const result = await api.GET('/api/v1/repos');
		return unwrapOptional(result)?.repositories ?? [];
	} catch {
		return [];
	}
}

async function loadBackupRecord(id: string): Promise<BackupRecord> {
	// The single-backup endpoint is the success criterion. Auxiliary context
	// (state/sources/agents/runs/snapshots) is best-effort so an unrelated
	// endpoint failure never turns an existing backup into "not found".
	const backup = unwrap(
		await api.GET('/api/v1/backups/{backupID}', {
			params: { path: { backupID: id } }
		})
	);
	const stateResult = await api.GET('/api/v1/state').catch(() => undefined);
	const state =
		stateResult && !stateResult.error && stateResult.response.ok
			? stateResult.data
			: undefined;
	const [sources, agents, repositories, runs, snapshots] = await Promise.all([
		loadSources(),
		loadAgents(),
		state?.repositories ? Promise.resolve(state.repositories) : loadRepositoriesFallback(),
		loadRunsForBackup(backup.id).catch(
			() => (state?.recent_runs ?? []).filter((run) => run.backup_id === backup.id)
		),
		backup.repo_id ? loadRepoSnapshots(backup.repo_id, state) : Promise.resolve([])
	]);
	const repoId = backup.repo_id ?? '';
	const stateBackups = Array.isArray(state?.backups) ? state.backups : null;
	// Only trust the state backups list for repository cardinality when the
	// request succeeded and actually includes this backup. If state failed or
	// the backups list is unavailable/incomplete, represent the count as unknown
	// (`null`) instead of manufacturing a single-backup repository.
	const repoBackupCounts: Map<string, number | null> =
		stateBackups && stateBackups.some((entry) => entry.id === backup.id)
			? countBackupsByRepo(stateBackups)
			: new Map([[repoId, null]]);
	const ctx: MappingContext = {
		defaultTimezone: state?.default_timezone || 'UTC',
		sources: new Map(
			sources.map((source) => [source.id, mapSourceOption(source)])
		),
		repositories: new Map(
			repositories.map((repo: RealRepository) => [repo.id, { id: repo.id, name: repo.name }])
		),
		agents: new Map(agents.map((agent) => [agent.id, agent.name])),
		runsByBackup: new Map([[backup.id, runs]]),
		snapshotsByRepo: new Map([[repoId, snapshots]]),
		repoBackupCounts
	};
	return mapBackup(backup, ctx);
}

async function buildState(): Promise<BackupStateResponse> {
	const state = unwrap(await api.GET('/api/v1/state'));
	const backups = state.backups ?? [];
	const repos = state.repositories ?? [];
	const repoIds = [...new Set(repos.map((repo) => repo.id))];
	const [sources, agents, runsEntries, snapshotEntries] = await Promise.all([
		loadSources(),
		loadAgents(),
		Promise.all(backups.map(async (backup) => [backup.id, await loadRunsForBackup(backup.id)] as const)),
		Promise.all(repoIds.map(async (repoId) => [repoId, await loadRepoSnapshots(repoId, state)] as const))
	]);

	const sourcesMap = new Map<string, SourceOption>(
		sources.map((source) => [source.id, mapSourceOption(source)])
	);
	const repositoriesMap = new Map<string, RepositoryOption>(
		repos.map((repo: RealRepository) => [repo.id, { id: repo.id, name: repo.name }])
	);
	const agentsMap = new Map<string, string>(agents.map((agent) => [agent.id, agent.name]));
	const runsByBackup = new Map<string, RealRun[]>(runsEntries);
	const snapshotsByRepo = new Map<string, RealSnapshot[]>(snapshotEntries);
	const repoBackupCounts = countBackupsByRepo(backups);

	const ctx: MappingContext = {
		defaultTimezone: state.default_timezone || 'UTC',
		sources: sourcesMap,
		repositories: repositoriesMap,
		agents: agentsMap,
		runsByBackup,
		snapshotsByRepo,
		repoBackupCounts
	};

	return {
		backups_paused: Boolean(state.backups_paused),
		gitops_only: Boolean(state.gitops_only),
		default_timezone: state.default_timezone || 'UTC',
		version: {
			component: state.version?.component ?? 'drey-server',
			version: state.version?.version ?? ''
		},
		backups: backups.map((backup) => mapBackup(backup, ctx)),
		sources: [...sourcesMap.values()],
		repositories: [...repositoriesMap.values()]
	};
}

function writeInputToSchedule(input: BackupWriteInput): {
	enabled: boolean;
	cron_expr?: string;
	timezone: string;
	overlap_policy: OverlapPolicy;
} {
	return {
		enabled: input.schedule.enabled,
		cron_expr: input.schedule.cron_expr.trim(),
		timezone: input.schedule.timezone.trim() || 'UTC',
		overlap_policy: input.schedule.overlap_policy
	};
}

function writeInputToPayload(input: BackupWriteInput) {
	const schedule = writeInputToSchedule(input);
	return {
		name: input.name.trim(),
		source_id: input.source_id.trim(),
		repo_id: input.repo_id.trim(),
		tags: input.tags,
		...(input.excludes !== undefined ? { excludes: input.excludes } : {}),
		...(input.iexcludes !== undefined ? { iexcludes: input.iexcludes } : {}),
		...(input.exclude_files !== undefined ? { exclude_files: input.exclude_files } : {}),
		...(input.exclude_caches !== undefined ? { exclude_caches: input.exclude_caches } : {}),
		...(input.exclude_if_present !== undefined ? { exclude_if_present: input.exclude_if_present } : {}),
		...(input.exclude_larger_than !== undefined ? { exclude_larger_than: input.exclude_larger_than } : {}),
		...(input.one_file_system !== undefined ? { one_file_system: input.one_file_system } : {}),
		...(input.host !== undefined ? { host: input.host } : {}),
		...(input.compression !== undefined ? { compression: input.compression } : {}),
		...(input.skip_if_unchanged !== undefined ? { skip_if_unchanged: input.skip_if_unchanged } : {}),
		...(input.limit_upload !== undefined ? { limit_upload: input.limit_upload } : {}),
		...(input.limit_download !== undefined ? { limit_download: input.limit_download } : {}),
		...(input.read_concurrency !== undefined ? { read_concurrency: input.read_concurrency } : {}),
		retention: input.retention as Record<string, unknown>,
		schedule
	};
}

function logEventLine(event: ReturnType<typeof parseRunEvent>): string | null {
	if (!event) return null;
	const stamp = event.time
		? new Date(event.time).toISOString().slice(11, 19)
		: new Date().toISOString().slice(11, 19);
	const message = event.message?.trim() ?? '';
	switch (event.type) {
		case 'run.started':
			return `${stamp} [INFO] ${message || 'Backup run started'}`;
		case 'run.progress': {
			const percent =
				typeof event.progress?.percent_done === 'number'
					? Math.round(event.progress.percent_done * 100)
					: null;
			const detail = message || (percent !== null ? `${percent}%` : 'running');
			return `${stamp} [PROG] ${detail}`;
		}
		case 'run.summary': {
			const bytes = event.summary?.data_added;
			const files = event.summary?.total_files_processed;
			const parts: string[] = [];
			if (typeof bytes === 'number') parts.push(`${bytes} bytes added`);
			if (typeof files === 'number') parts.push(`${files} files processed`);
			return `${stamp} [DONE] ${message || parts.join(', ') || 'Backup summary recorded'}`;
		}
		case 'run.warning':
			return `${stamp} [WARN] ${message || 'Run warning'}`;
		case 'run.completed':
			return `${stamp} [DONE] ${message || 'Backup completed'}`;
		case 'run.failed':
			return `${stamp} [ERR ] ${event.error?.trim() || message || 'Backup failed'}`;
		default:
			return message ? `${stamp} [INFO] ${message}` : null;
	}
}

/**
 * The backend run event stream only emits run.completed / run.failed terminal
 * events (internal/api/events.go). Persisted canceled/interrupted runs are
 * loaded through REST detail/state instead, so SSE terminal mapping stays
 * limited to completed (success or warning) versus failed.
 */
function eventTerminalStatus(event: NonNullable<ReturnType<typeof parseRunEvent>>): BackupRunStatus {
	if (event.type === 'run.completed') {
		return event.status === 'completed_with_warnings' ? 'warning' : 'success';
	}
	return 'failed';
}

export function createBackupsV3Api(): BackupsV3Api {
	return {
		async getState(): Promise<BackupStateResponse> {
			return buildState();
		},

		async listBackups(): Promise<BackupRecord[]> {
			return (await buildState()).backups;
		},

		async getBackup(id: string): Promise<BackupRecord> {
			return loadBackupRecord(id);
		},

		async createBackup(input: BackupWriteInput): Promise<BackupRecord> {
			const created = unwrap(
				await api.POST('/api/v1/backups', {
					body: writeInputToPayload(input)
				})
			);
			return loadBackupRecord(created.id);
		},

		async updateBackup(id: string, input: BackupWriteInput): Promise<BackupRecord> {
			const updated = unwrap(
				await api.PATCH('/api/v1/backups/{backupID}', {
					params: { path: { backupID: id } },
					body: writeInputToPayload(input)
				})
			);
			return loadBackupRecord(updated.id);
		},

		async deleteBackup(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/backups/{backupID}', {
				params: { path: { backupID: id } }
			});
			if (result.error || !result.response.ok) {
				throw new ApiError(problemMessage(result.error, result.response.status), result.response.status);
			}
		},

		async setBackupEnabled(id: string, enabled: boolean): Promise<BackupRecord> {
			unwrap(
				await api.PATCH('/api/v1/backups/{backupID}', {
					params: { path: { backupID: id } },
					body: { schedule: { enabled } }
				})
			);
			return loadBackupRecord(id);
		},

		async startBackup(id: string): Promise<BackupRunRecord> {
			const run = unwrap(
				await api.POST('/api/v1/backups/{backupID}/backup', {
					params: { path: { backupID: id } }
				})
			);
			return mapRun(run);
		},

		async stopBackup(id: string): Promise<BackupRecord> {
			const record = await loadBackupRecord(id);
			const active = record.runs.find((run) => run.status === 'running');
			if (active) {
				const result = await api.POST('/api/v1/runs/{runID}/cancel', {
					params: { path: { runID: active.id } }
				});
				if (result.error || !result.response.ok) {
					throw new ApiError(problemMessage(result.error, result.response.status), result.response.status);
				}
			}
			return loadBackupRecord(id);
		},

		async pauseAll(): Promise<PauseAllResponse> {
			const data = unwrap(await api.POST('/api/v1/backups/pause-all'));
			return {
				paused: true,
				affected_count: data.affected_count,
				gitops_unaffected_count: data.gitops_unaffected_count
			};
		},

		async resumeAll(): Promise<ResumeAllResponse> {
			const data = unwrap(await api.POST('/api/v1/backups/resume-all'));
			return {
				paused: false,
				affected_count: data.affected_count
			};
		},

		async getRunLog(runId: string): Promise<RunLogResponse> {
			const data = unwrap(
				await api.GET('/api/v1/runs/{runID}/log', {
					params: { path: { runID: runId } }
				})
			);
			return {
				run_id: data.run_id,
				content: data.content,
				size_bytes: data.size_bytes,
				available: data.available
			};
		},

		async streamRunLog(
			runId: string,
			handlers: {
				onEvent: (event: RunLogStreamEvent) => void;
				signal?: AbortSignal;
			}
		): Promise<void> {
			const { onEvent, signal } = handlers;
			const base = (import.meta.env?.VITE_API_BASE_URL ?? '').replace(/\/+$/, '');
			const url = `${base}/api/v1/runs/${encodeURIComponent(runId)}/events`;
			const headers: Record<string, string> = { Accept: 'text/event-stream' };

			let response: Response;
			try {
				response = await fetch(url, {
					method: 'GET',
					headers,
					credentials: 'include',
					signal
				});
			} catch (error) {
				if (signal?.aborted) return;
				throw error;
			}
			if (!response.ok) {
				throw new ApiError(`Run log stream failed with HTTP ${response.status}`, response.status);
			}
			if (!response.body) {
				throw new ApiError('The control plane returned an empty event stream.', 500);
			}

			const reader = response.body.getReader();
			const decoder = new TextDecoder();
			const parser = new SSEParser();
			const dispatch = (frames: ReturnType<SSEParser['push']>): boolean => {
				for (const frame of frames) {
					const event = parseRunEvent(frame);
					if (!event) continue;
					const line = logEventLine(event);
					if (line) onEvent({ type: 'log', line });
					if (event.type === 'run.completed' || event.type === 'run.failed') {
						onEvent({ type: 'done', status: eventTerminalStatus(event) });
						return true;
					}
				}
				return false;
			};
			const cancelReader = () => void reader.cancel().catch(() => undefined);
			const onAbort = () => cancelReader();
			if (signal) {
				if (signal.aborted) {
					cancelReader();
					reader.releaseLock();
					return;
				}
				signal.addEventListener('abort', onAbort, { once: true });
			}
			try {
				while (!signal?.aborted) {
					const { done, value } = await reader.read();
					if (done) break;
					if (dispatch(parser.push(decoder.decode(value, { stream: true })))) {
						cancelReader();
						return;
					}
				}
				const tail = decoder.decode();
				dispatch([...parser.push(tail), ...parser.flush()]);
			} finally {
				signal?.removeEventListener('abort', onAbort);
				reader.releaseLock();
			}
		},

		subscribe(listener: () => void): () => void {
			const timer = setInterval(listener, 5000);
			return () => clearInterval(timer);
		}
	};
}

export const backupsV3Api: BackupsV3Api = createBackupsV3Api();
