/**
 * Frozen frontend view-model contract for Backups V3.
 *
 * Wave 1B uses the isolated mock implementation in `$lib/mock`; Wave 2 swaps
 * these adapters to the generated OpenAPI client without changing the pages.
 */

export type OverlapPolicy = 'skip' | 'queue';
export type BackupRunStatus = 'running' | 'success' | 'failed';
export type BackupDisplayStatus = 'success' | 'failed' | 'running' | 'paused' | 'idle';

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

export interface BackupRunSummary {
	snapshot_id?: string;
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
	managed_by: string;
	tags: string[];
	retention: RetentionPolicy;
	schedule: BackupSchedule;
	status: BackupDisplayStatus;
	run_progress?: number;
	run_speed?: string;
	last_run?: BackupRunRecord;
	last_snapshot?: BackupSnapshot;
	snapshots: BackupSnapshot[];
	runs: BackupRunRecord[];
}

export interface SourceOption {
	id: string;
	name: string;
}

export interface RepositoryOption {
	id: string;
	name: string;
}

export interface BackupStateResponse {
	backups_paused: boolean;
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
