/**
 * Frozen frontend view-model contract for Backups V3.
 *
 * Pages consume the generated OpenAPI adapter in `./client`; the test-only
 * fixture lives under `tests/fixtures/mock`.
 */

export type OverlapPolicy = 'skip' | 'queue';
export type BackupRunStatus =
	| 'running'
	| 'success'
	| 'warning'
	| 'failed'
	| 'canceled'
	| 'interrupted';
export type BackupDisplayStatus =
	| 'success'
	| 'warning'
	| 'failed'
	| 'canceled'
	| 'interrupted'
	| 'running'
	| 'paused'
	| 'idle';

export interface RetentionPolicy {
	keep_last?: number;
	keep_daily?: number;
	keep_weekly?: number;
	keep_monthly?: number;
	keep_yearly?: number;
}

export interface BackupSchedule {
	enabled: boolean;
	cron_expr: string;
	timezone: string;
	overlap_policy: OverlapPolicy;
	next_run_at?: string;
	last_run_at?: string;
}

export interface ParentJobRun {
	job_id: string | null;
	job_name: string;
	job_run_id: string;
	run_number: number;
}

export type CompressionMode = 'auto' | 'off' | 'max';

export interface BackupRunSummary {
	snapshot_id?: string;
	skipped_no_changes?: boolean;
	data_added?: number;
	total_files_processed?: number;
	files_new?: number;
	files_changed?: number;
	files_unmodified?: number;
	total_duration?: number;
}

export interface BackupRunRecord {
	id: string;
	backup_id: string;
	operation: 'backup';
	status: BackupRunStatus;
	started_at: string;
	finished_at?: string;
	duration_ms?: number;
	exit_code?: number;
	error?: string;
	cancelable?: boolean;
	summary?: BackupRunSummary;
	warnings?: string[];
	parent_job_run?: ParentJobRun;
	log_lines?: string[];
}

export interface BackupSnapshot {
	id: string;
	short_id: string;
	time: string;
	files: number;
	size_bytes: number;
	added: number;
	modified: number;
	tags: string[];
}

export interface BackupRecord {
	id: string;
	name: string;
	source_id: string;
	source_name: string;
	repo_id: string;
	repo_name: string;
	/** Legacy inline Agent binding on the backup row when source.agent_id is unset. */
	agent_id?: string;
	managed_by: string;
	tags: string[];
	excludes?: string[];
	iexcludes?: string[];
	exclude_files?: string[];
	exclude_caches?: boolean;
	exclude_if_present?: string[];
	exclude_larger_than?: string;
	one_file_system?: boolean;
	host?: string;
	compression?: CompressionMode;
	skip_if_unchanged?: boolean;
	limit_upload?: number;
	limit_download?: number;
	read_concurrency?: number;
	retention: RetentionPolicy;
	schedule: BackupSchedule;
	status: BackupDisplayStatus;
	run_progress?: number;
	run_speed?: string;
	parent_job_run?: ParentJobRun;
	last_run?: BackupRunRecord;
	last_snapshot?: BackupSnapshot;
	snapshots: BackupSnapshot[];
	runs: BackupRunRecord[];
}

export interface SourceOption {
	id: string;
	name: string;
	agent_id?: string;
}

export interface RepositoryOption {
	id: string;
	name: string;
}

export interface BackupStateResponse {
	backups_paused: boolean;
	gitops_only?: boolean;
	default_timezone: string;
	version: {
		component: string;
		version: string;
	};
	backups: BackupRecord[];
	sources: SourceOption[];
	repositories: RepositoryOption[];
}

export interface PauseAllResponse {
	paused: true;
	affected_count: number;
	gitops_unaffected_count: number;
}

export interface ResumeAllResponse {
	paused: false;
	affected_count: number;
}

export interface RunLogResponse {
	run_id: string;
	content: string;
	size_bytes: number;
	available: boolean;
}

export interface BackupWriteInput {
	name: string;
	source_id: string;
	repo_id: string;
	tags: string[];
	excludes?: string[];
	iexcludes?: string[];
	exclude_files?: string[];
	exclude_caches?: boolean;
	exclude_if_present?: string[];
	exclude_larger_than?: string;
	one_file_system?: boolean;
	host?: string;
	compression?: CompressionMode;
	skip_if_unchanged?: boolean;
	limit_upload?: number;
	limit_download?: number;
	read_concurrency?: number;
	retention: RetentionPolicy;
	schedule: {
		enabled: boolean;
		cron_expr: string;
		timezone: string;
		overlap_policy: OverlapPolicy;
	};
}

export type RunLogStreamEvent =
	| { type: 'log'; line: string }
	| { type: 'done'; status: BackupRunStatus }
	| { type: 'error'; message: string };

export interface BackupsV3Api {
	getState(): Promise<BackupStateResponse>;
	listBackups(): Promise<BackupRecord[]>;
	getBackup(id: string): Promise<BackupRecord>;
	createBackup(input: BackupWriteInput): Promise<BackupRecord>;
	updateBackup(id: string, input: BackupWriteInput): Promise<BackupRecord>;
	deleteBackup(id: string): Promise<void>;
	setBackupEnabled(id: string, enabled: boolean): Promise<BackupRecord>;
	startBackup(id: string): Promise<BackupRunRecord>;
	stopBackup(id: string): Promise<BackupRecord>;
	pauseAll(): Promise<PauseAllResponse>;
	resumeAll(): Promise<ResumeAllResponse>;
	getRunLog(runId: string): Promise<RunLogResponse>;
	streamRunLog(
		runId: string,
		handlers: {
			onEvent: (event: RunLogStreamEvent) => void;
			signal?: AbortSignal;
		}
	): Promise<void>;
	/** Mock-only live update notifier; real adapter may poll/SSE instead. */
	subscribe?: (listener: () => void) => () => void;
}

export class ApiError extends Error {
	status: number;
	constructor(message: string, status = 500) {
		super(message);
		this.name = 'ApiError';
		this.status = status;
	}
}

/** `managed_by` counts as GitOps only when prefixed with `git:`. */
export function isGitOpsManaged(managedBy: string | null | undefined): boolean {
	return (managedBy ?? '').trim().startsWith('git:');
}

/** Everything not marked `git:*` is owner-editable in the Web UI. */
export function isUiEditable(managedBy: string | null | undefined): boolean {
	return !isGitOpsManaged(managedBy);
}

/**
 * Resolves the run shown on Backup detail. Supplying `?run=<id>` selects that
 * historical run when present; otherwise the latest run is used.
 */
export function selectBackupRun(
	record: Pick<BackupRecord, 'runs' | 'last_run'>,
	runId: string | null | undefined
): { run: BackupRunRecord | undefined; historical: boolean } {
	const requested = (runId ?? '').trim();
	if (requested) {
		const match =
			record.runs.find((run) => run.id === requested) ??
			(record.last_run?.id === requested ? record.last_run : undefined);
		if (match) return { run: match, historical: true };
	}
	return { run: record.last_run ?? record.runs[0], historical: false };
}
