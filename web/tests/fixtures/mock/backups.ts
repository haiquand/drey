/**
 * Test-only in-memory Backups V3 fixture matching the frozen contract.
 *
 * Production pages use the real generated OpenAPI adapter in
 * `src/lib/backups/v3/client.ts`; nothing under `src/lib` imports this fixture.
 */
import { ApiError } from '$lib/backups/v3/model';
import type {
	BackupRecord,
	BackupRunRecord,
	BackupRunStatus,
	BackupSnapshot,
	BackupStateResponse,
	BackupWriteInput,
	BackupsV3Api,
	PauseAllResponse,
	RepositoryOption,
	ResumeAllResponse,
	RunLogResponse,
	RunLogStreamEvent,
	SourceOption
} from '$lib/backups/v3/model';
import { computeNextRunIso } from '$lib/backups/v3/cron';
import { isGitOpsManaged } from '$lib/backups/v3/model';

const HOUR = 60 * 60 * 1000;
const MINUTE = 60 * 1000;
const GB = 1024 * 1024 * 1024;
const MB = 1024 * 1024;

function iso(ms: number): string {
	return new Date(ms).toISOString();
}

function clock(ms: number): string {
	return new Date(ms).toISOString().slice(11, 19);
}

function shortId(seed: number): string {
	const value = (seed * 2654435761) >>> 0;
	return value.toString(16).padStart(8, '0').slice(0, 8);
}

function clone<T>(value: T): T {
	return JSON.parse(JSON.stringify(value)) as T;
}

function uuid(prefix: string, counter: number): string {
	const native =
		typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
			? crypto.randomUUID()
			: `${Date.now()}-${counter}`;
	return `${prefix}-${native}`;
}

function makeSnapshot(
	now: number,
	offsetMs: number,
	seed: number,
	files: number,
	sizeBytes: number,
	added: number,
	modified: number,
	tags: string[]
): BackupSnapshot {
	return {
		id: `snap-${seed}-${shortId(seed)}`,
		short_id: shortId(seed),
		time: iso(now - offsetMs),
		files,
		size_bytes: sizeBytes,
		added,
		modified,
		tags
	};
}

function makeRun(input: {
	now: number;
	backupId: string;
	status: BackupRunStatus;
	finishedOffsetMs: number;
	durationMs?: number;
	error?: string;
	logLines: string[];
	summary?: BackupRunRecord['summary'];
	warnings?: string[];
	parent_job_run?: BackupRunRecord['parent_job_run'];
	seed: number;
}): BackupRunRecord {
	const finished = input.now - input.finishedOffsetMs;
	const durationMs = input.durationMs ?? 42_000;
	return {
		id: `run-${input.seed}-${shortId(input.seed)}`,
		backup_id: input.backupId,
		operation: 'backup',
		status: input.status,
		started_at: iso(finished - durationMs),
		finished_at: iso(finished),
		duration_ms: durationMs,
		exit_code: input.status === 'failed' || input.status === 'interrupted' ? 1 : 0,
		error: input.error,
		cancelable: false,
		summary: input.summary,
		warnings: input.warnings,
		parent_job_run: input.parent_job_run,
		log_lines: input.logLines
	};
}

interface MockBackupsState {
	paused: boolean;
	backups: BackupRecord[];
	sources: SourceOption[];
	repositories: RepositoryOption[];
	defaultTimezone: string;
	version: { component: string; version: string };
	runIndex: Map<string, BackupRunRecord>;
	logListeners: Map<string, Set<(event: RunLogStreamEvent) => void>>;
	timers: Map<string, ReturnType<typeof setInterval>>;
	changeListeners: Set<() => void>;
	counter: number;
}

function createInitialState(now: number): MockBackupsState {
	const sources: SourceOption[] = [
		{ id: 'source-core', name: 'Core' },
		{ id: 'source-workspaces', name: 'Workspaces' },
		{ id: 'source-media', name: 'Media' },
		{ id: 'source-system', name: 'System' },
		{ id: 'source-m5', name: 'm5-source' }
	];
	const repositories: RepositoryOption[] = [
		{ id: 'repo-restic', name: 'restic-rest-server' },
		{ id: 'repo-b2', name: 'rclone-b2-eu' },
		{ id: 'repo-usb', name: 'local-usb-vault' },
		{ id: 'repo-nas', name: 'sftp-nas-mirror' },
		{ id: 'repo-m5', name: 'm5-managed-repo' }
	];

	const homeSnapshot1 = makeSnapshot(now, 19 * MINUTE, 101, 14208, 42.8 * GB, 14, 3, [
		'docs',
		'daily'
	]);
	const homeSnapshot2 = makeSnapshot(now, 4 * HOUR, 102, 14194, 42.7 * GB, 9, 5, [
		'docs',
		'daily'
	]);
	const homeRun = makeRun({
		now,
		backupId: 'b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202',
		status: 'success',
		finishedOffsetMs: 19 * MINUTE,
		durationMs: 42_000,
		seed: 201,
		summary: {
			snapshot_id: homeSnapshot1.short_id,
			data_added: 128 * MB,
			total_files_processed: 14208,
			files_new: 14,
			files_changed: 3,
			files_unmodified: 14191,
			total_duration: 42
		},
		logLines: [
			`${clock(now - 20 * MINUTE)} [INFO] Starting backup "home-documents" (Core -> restic-rest-server)`,
			`${clock(now - 20 * MINUTE)} [INFO] Tags: [docs, daily]`,
			`${clock(now - 19.6 * MINUTE)} [ADD ] /home/kai/documents/design-spec-v3.md (18 KB)`,
			`${clock(now - 19 * MINUTE)} [DONE] Files: 14 new, 3 changed, 14,191 unmodified`,
			`${clock(now - 19 * MINUTE)} [DONE] Added to repository: +128.4 MiB`,
			`${clock(now - 19 * MINUTE)} [DONE] Snapshot ${homeSnapshot1.short_id} saved in 42s`
		]
	});
	const homeJobRun = makeRun({
		now,
		backupId: 'b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202',
		status: 'warning',
		finishedOffsetMs: 4 * HOUR,
		durationMs: 55_000,
		seed: 206,
		summary: {
			snapshot_id: homeSnapshot2.short_id,
			data_added: 96 * MB,
			total_files_processed: 14194,
			files_new: 9,
			files_changed: 5,
			files_unmodified: 14180,
			total_duration: 55
		},
		warnings: ['source path does not exist: /home/kai/old-archive'],
		parent_job_run: {
			job_id: 'job-core',
			job_name: 'core-weekly-job',
			job_run_id: 'job-run-core-7',
			run_number: 7
		},
		logLines: [
			`${clock(now - 4 * HOUR - 55_000)} [INFO] Starting backup "home-documents" (Core -> restic-rest-server)`,
			`${clock(now - 4 * HOUR - 50_000)} [WARN] source path does not exist: /home/kai/old-archive`,
			`${clock(now - 4 * HOUR)} [DONE] Snapshot ${homeSnapshot2.short_id} saved in 55s`
		]
	});
	const homeCanceledRun = makeRun({
		now,
		backupId: 'b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202',
		status: 'canceled',
		finishedOffsetMs: 8 * HOUR,
		durationMs: 3_000,
		error: 'run canceled',
		seed: 207,
		logLines: [
			`${clock(now - 8 * HOUR)} [INFO] Starting backup "home-documents" (Core -> restic-rest-server)`,
			`${clock(now - 8 * HOUR)} [STOP] Backup stopped by user`
		]
	});
	const homeInterruptedRun = makeRun({
		now,
		backupId: 'b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202',
		status: 'interrupted',
		finishedOffsetMs: 12 * HOUR,
		durationMs: 11_000,
		error: 'run interrupted: server restarted before the run finished',
		seed: 208,
		logLines: [
			`${clock(now - 12 * HOUR)} [INFO] Starting backup "home-documents" (Core -> restic-rest-server)`,
			`${clock(now - 12 * HOUR + 11_000)} [ERR ] Fatal: run interrupted: server restarted before the run finished`
		]
	});
	const projectSnapshot = makeSnapshot(now, 41 * MINUTE, 111, 12410, 6.4 * GB, 24, 67, ['code']);
	const projectRun = makeRun({
		now,
		backupId: 'b2c3d4e5-2222-4f10-8e2a-1c9d0b44e303',
		status: 'success',
		finishedOffsetMs: 41 * MINUTE,
		durationMs: 18_000,
		seed: 202,
		summary: {
			snapshot_id: projectSnapshot.short_id,
			data_added: 46 * MB,
			total_files_processed: 12410,
			files_new: 24,
			files_changed: 67,
			files_unmodified: 12319,
			total_duration: 18
		},
		logLines: [
			`${clock(now - 42 * MINUTE)} [INFO] Starting backup "project-workspaces" (Workspaces -> rclone-b2-eu)`,
			`${clock(now - 41 * MINUTE)} [DONE] Files: 24 new, 67 changed, 12,319 unmodified`,
			`${clock(now - 41 * MINUTE)} [DONE] Snapshot ${projectSnapshot.short_id} saved in 18s`
		]
	});
	const mediaSnapshot = makeSnapshot(now, 6 * HOUR, 121, 44820, 318.2 * GB, 186, 12, [
		'media',
		'photos'
	]);
	const mediaRun = makeRun({
		now,
		backupId: 'b3d4e5f6-3333-4f10-8e2a-1c9d0b44e404',
		status: 'failed',
		finishedOffsetMs: 11 * HOUR,
		durationMs: 2_000,
		error: 'Target USB disk /mnt/usb-vault not mounted',
		seed: 203,
		summary: { data_added: 0, total_files_processed: 0, files_new: 0, files_changed: 0 },
		logLines: [
			`${clock(now - 11 * HOUR)} [INFO] Starting backup "media-library" (Media -> local-usb-vault)`,
			`${clock(now - 11 * HOUR)} [INFO] Checking target repository /mnt/usb-vault/restic-repo`,
			`${clock(now - 11 * HOUR + 1000)} [ERR ] Fatal: stat /mnt/usb-vault/restic-repo/config: no such file or directory`,
			`${clock(now - 11 * HOUR + 1000)} [ERR ] Target USB disk /mnt/usb-vault not mounted`
		]
	});
	const systemSnapshot = makeSnapshot(now, 2 * HOUR, 131, 3124, 1.8 * GB, 4, 9, ['infra']);
	const systemRun = makeRun({
		now,
		backupId: 'b4e5f6a7-4444-4f10-8e2a-1c9d0b44e505',
		status: 'success',
		finishedOffsetMs: 2 * HOUR,
		durationMs: 9_000,
		seed: 204,
		summary: {
			snapshot_id: systemSnapshot.short_id,
			data_added: 2.1 * MB,
			total_files_processed: 3124,
			files_new: 4,
			files_changed: 9,
			files_unmodified: 3111,
			total_duration: 9
		},
		logLines: [
			`${clock(now - 2 * HOUR)} [INFO] Starting backup "system-configs" (System -> sftp-nas-mirror)`,
			`${clock(now - 2 * HOUR)} [DONE] Files: 4 new, 9 changed, 3,111 unmodified`,
			`${clock(now - 2 * HOUR)} [DONE] Snapshot ${systemSnapshot.short_id} saved in 9s`
		]
	});
	const m5Snapshot = makeSnapshot(now, 5 * HOUR, 141, 6842, 12.1 * GB, 11, 2, ['m5', 'manual']);
	const m5Run = makeRun({
		now,
		backupId: 'b9b4e1c02-7a3d-4f10-8e2a-1c9d0b44e101',
		status: 'success',
		finishedOffsetMs: 5 * HOUR,
		durationMs: 78_000,
		seed: 205,
		summary: {
			snapshot_id: m5Snapshot.short_id,
			data_added: 84 * MB,
			total_files_processed: 6842,
			files_new: 11,
			files_changed: 2,
			files_unmodified: 6829,
			total_duration: 78
		},
		logLines: [
			`${clock(now - 5 * HOUR)} [INFO] Starting backup "m5-backup" (m5-source -> m5-managed-repo)`,
			`${clock(now - 5 * HOUR)} [INFO] Tags: [m5, manual]`,
			`${clock(now - 5 * HOUR)} [DONE] Files: 11 new, 2 changed, 6,829 unmodified`,
			`${clock(now - 5 * HOUR)} [DONE] Snapshot ${m5Snapshot.short_id} saved in 1m 18s`
		]
	});

	const backups: BackupRecord[] = [
		{
			id: 'b1a2c3d4-1111-4f10-8e2a-1c9d0b44e202',
			name: 'home-documents',
			source_id: 'source-core',
			source_name: 'Core',
			repo_id: 'repo-restic',
			repo_name: 'restic-rest-server',
			managed_by: 'ui',
			tags: ['docs', 'daily'],
			retention: { keep_daily: 7, keep_weekly: 4, keep_monthly: 2 },
			schedule: {
				enabled: true,
				cron_expr: '0 */4 * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'skip',
				next_run_at: iso(now + 3 * HOUR + 41 * MINUTE),
				last_run_at: homeRun.finished_at
			},
			status: 'success',
			last_run: homeRun,
			last_snapshot: homeSnapshot1,
			snapshots: [homeSnapshot1, homeSnapshot2],
			runs: [homeRun, homeJobRun, homeCanceledRun, homeInterruptedRun]
		},
		{
			id: 'b2c3d4e5-2222-4f10-8e2a-1c9d0b44e303',
			name: 'project-workspaces',
			source_id: 'source-workspaces',
			source_name: 'Workspaces',
			repo_id: 'repo-b2',
			repo_name: 'rclone-b2-eu',
			managed_by: 'ui',
			tags: ['code'],
			retention: { keep_last: 24, keep_daily: 7 },
			schedule: {
				enabled: true,
				cron_expr: '0 * * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'queue',
				next_run_at: iso(now + 18 * MINUTE),
				last_run_at: projectRun.finished_at
			},
			status: 'success',
			last_run: projectRun,
			last_snapshot: projectSnapshot,
			snapshots: [projectSnapshot],
			runs: [projectRun]
		},
		{
			id: 'b3d4e5f6-3333-4f10-8e2a-1c9d0b44e404',
			name: 'media-library',
			source_id: 'source-media',
			source_name: 'Media',
			repo_id: 'repo-usb',
			repo_name: 'local-usb-vault',
			managed_by: 'ui',
			tags: ['media', 'photos'],
			retention: { keep_daily: 7, keep_weekly: 4, keep_monthly: 6, keep_yearly: 1 },
			schedule: {
				enabled: true,
				cron_expr: '0 2 * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'skip',
				next_run_at: iso(now + 14 * HOUR),
				last_run_at: mediaRun.finished_at
			},
			status: 'failed',
			last_run: mediaRun,
			last_snapshot: mediaSnapshot,
			snapshots: [mediaSnapshot],
			runs: [mediaRun]
		},
		{
			id: 'b4e5f6a7-4444-4f10-8e2a-1c9d0b44e505',
			name: 'system-configs',
			source_id: 'source-system',
			source_name: 'System',
			repo_id: 'repo-nas',
			repo_name: 'sftp-nas-mirror',
			managed_by: 'ui',
			tags: ['infra'],
			retention: { keep_daily: 14, keep_monthly: 3 },
			schedule: {
				enabled: true,
				cron_expr: '0 */6 * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'skip',
				next_run_at: iso(now + 5 * HOUR + 12 * MINUTE),
				last_run_at: systemRun.finished_at
			},
			status: 'success',
			last_run: systemRun,
			last_snapshot: systemSnapshot,
			snapshots: [systemSnapshot],
			runs: [systemRun]
		},
		{
			id: 'b9b4e1c02-7a3d-4f10-8e2a-1c9d0b44e101',
			name: 'm5-backup',
			source_id: 'source-m5',
			source_name: 'm5-source',
			repo_id: 'repo-m5',
			repo_name: 'm5-managed-repo',
			managed_by: 'git:config-sync',
			tags: ['m5', 'manual'],
			retention: { keep_last: 3 },
			schedule: {
				enabled: true,
				cron_expr: '0 3 * * *',
				timezone: 'Asia/Shanghai',
				overlap_policy: 'skip',
				next_run_at: iso(now + 14 * HOUR),
				last_run_at: m5Run.finished_at
			},
			status: 'success',
			last_run: m5Run,
			last_snapshot: m5Snapshot,
			snapshots: [m5Snapshot],
			runs: [m5Run]
		}
	];

	const state: MockBackupsState = {
		paused: false,
		backups,
		sources,
		repositories,
		defaultTimezone: 'Asia/Shanghai',
		version: { component: 'drey-server', version: 'v0.0.1' },
		runIndex: new Map(),
		logListeners: new Map(),
		timers: new Map(),
		changeListeners: new Set(),
		counter: 1000
	};
	for (const backup of backups) {
		for (const run of backup.runs) state.runIndex.set(run.id, run);
	}
	return state;
}

export class MockBackupsApi implements BackupsV3Api {
	private state: MockBackupsState;
	private now: number;

	constructor(now: number = Date.now()) {
		this.now = now;
		this.state = createInitialState(now);
	}

	reset(now: number = this.now): void {
		for (const timer of this.state.timers.values()) clearInterval(timer);
		this.now = now;
		this.state = createInitialState(now);
	}

	private emitChange(): void {
		for (const listener of this.state.changeListeners) listener();
	}

	private notifyRun(runId: string, event: RunLogStreamEvent): void {
		const listeners = this.state.logListeners.get(runId);
		if (!listeners) return;
		for (const listener of [...listeners]) listener(event);
	}

	private appendRunLog(runId: string, line: string): void {
		const run = this.state.runIndex.get(runId);
		if (!run) return;
		if (!run.log_lines) run.log_lines = [];
		run.log_lines.push(line);
		this.notifyRun(runId, { type: 'log', line });
	}

	private findBackup(id: string): BackupRecord {
		const backup = this.state.backups.find((item) => item.id === id);
		if (!backup) throw new ApiError('Backup not found.', 404);
		return backup;
	}

	private ensureEditable(backup: BackupRecord): void {
		if (isGitOpsManaged(backup.managed_by)) {
			throw new ApiError('Backup is managed by GitOps and is read-only.', 403);
		}
	}

	private ensureUniqueName(name: string, selfId?: string): void {
		const trimmed = name.trim();
		const duplicate = this.state.backups.some(
			(item) => item.id !== selfId && item.name.trim() === trimmed
		);
		if (duplicate) throw new ApiError('Backup name is already in use.', 409);
	}

	private buildBackupFromInput(
		id: string,
		managedBy: string,
		input: BackupWriteInput,
		existing?: BackupRecord
	): BackupRecord {
		const source = this.state.sources.find((item) => item.id === input.source_id);
		const repository = this.state.repositories.find((item) => item.id === input.repo_id);
		const schedule = {
			enabled: input.schedule.enabled,
			cron_expr: input.schedule.cron_expr,
			timezone: input.schedule.timezone,
			overlap_policy: input.schedule.overlap_policy,
			next_run_at:
				input.schedule.enabled && input.schedule.cron_expr.trim()
					? computeNextRunIso(
							input.schedule.cron_expr,
							input.schedule.timezone,
							new Date(this.now)
						)
					: undefined,
			last_run_at: existing?.schedule?.last_run_at
		};
		const status = input.schedule.enabled
			? existing?.last_run?.status === 'failed'
				? 'failed'
				: existing?.status === 'paused' || existing?.status === 'running'
					? 'success'
					: (existing?.status ?? 'success')
			: 'paused';
		return {
			id,
			name: input.name.trim(),
			source_id: input.source_id,
			source_name: source?.name ?? input.source_id,
			repo_id: input.repo_id,
			repo_name: repository?.name ?? input.repo_id,
			managed_by: managedBy,
			tags: [...input.tags],
			retention: { ...input.retention },
			schedule,
			status,
			last_run: existing?.last_run,
			last_snapshot: existing?.last_snapshot,
			snapshots: existing?.snapshots ?? [],
			runs: existing?.runs ?? []
		};
	}

	async getState(): Promise<BackupStateResponse> {
		return {
			backups_paused: this.state.paused,
			default_timezone: this.state.defaultTimezone,
			version: { ...this.state.version },
			backups: this.state.backups.map((backup) => clone(backup)),
			sources: clone(this.state.sources),
			repositories: clone(this.state.repositories)
		};
	}

	async listBackups(): Promise<BackupRecord[]> {
		return this.state.backups.map((backup) => clone(backup));
	}

	async getBackup(id: string): Promise<BackupRecord> {
		return clone(this.findBackup(id));
	}

	async createBackup(input: BackupWriteInput): Promise<BackupRecord> {
		this.ensureUniqueName(input.name);
		this.state.counter += 1;
		const backup = this.buildBackupFromInput(
			uuid('backup', this.state.counter),
			'ui',
			input
		);
		this.state.backups.push(backup);
		this.emitChange();
		return clone(backup);
	}

	async updateBackup(id: string, input: BackupWriteInput): Promise<BackupRecord> {
		const current = this.findBackup(id);
		this.ensureEditable(current);
		this.ensureUniqueName(input.name, id);
		const updated = this.buildBackupFromInput(current.id, current.managed_by, input, current);
		const index = this.state.backups.findIndex((item) => item.id === id);
		this.state.backups[index] = updated;
		for (const run of updated.runs) this.state.runIndex.set(run.id, run);
		this.emitChange();
		return clone(updated);
	}

	async deleteBackup(id: string): Promise<void> {
		const current = this.findBackup(id);
		this.ensureEditable(current);
		for (const run of current.runs) {
			const timer = this.state.timers.get(run.id);
			if (timer) {
				clearInterval(timer);
				this.state.timers.delete(run.id);
			}
			this.state.runIndex.delete(run.id);
		}
		this.state.backups = this.state.backups.filter((item) => item.id !== id);
		this.emitChange();
	}

	async setBackupEnabled(id: string, enabled: boolean): Promise<BackupRecord> {
		const backup = this.findBackup(id);
		this.ensureEditable(backup);
		if (enabled && !backup.schedule.cron_expr.trim()) {
			throw new ApiError('Cron expression is required to enable the schedule.', 400);
		}
		backup.schedule.enabled = enabled;
		backup.schedule.next_run_at =
			enabled
				? computeNextRunIso(backup.schedule.cron_expr, backup.schedule.timezone, new Date(this.now))
				: undefined;
		if (!enabled) {
			backup.status = 'paused';
		} else if (backup.status === 'paused') {
			const lastStatus = backup.last_run?.status;
			backup.status =
				lastStatus === 'failed' ||
				lastStatus === 'warning' ||
				lastStatus === 'canceled' ||
				lastStatus === 'interrupted'
					? lastStatus
					: 'success';
		}
		this.emitChange();
		return clone(backup);
	}

	async startBackup(id: string): Promise<BackupRunRecord> {
		const backup = this.findBackup(id);
		if (backup.status === 'running' && backup.last_run) {
			return clone(backup.last_run);
		}
		this.state.counter += 1;
		const started = this.now;
		const run: BackupRunRecord = {
			id: uuid('run', this.state.counter),
			backup_id: backup.id,
			operation: 'backup',
			status: 'running',
			started_at: iso(started),
			cancelable: true,
			log_lines: [
				`${clock(started)} [INFO] Starting backup "${backup.name}" (${backup.source_name} -> ${backup.repo_name})`,
				...(backup.tags.length > 0
					? [`${clock(started)} [INFO] Tags: [${backup.tags.join(', ')}]`]
					: [])
			]
		};
		this.state.runIndex.set(run.id, run);
		backup.runs.unshift(run);
		backup.last_run = run;
		backup.status = 'running';
		backup.run_progress = 0;
		backup.run_speed = '0.0 MB/s';
		backup.schedule.last_run_at = run.started_at;
		this.emitChange();

		let progress = 0;
		const timer = setInterval(() => {
			const current = this.state.backups.find((item) => item.id === id);
			if (!current || current.status !== 'running') {
				clearInterval(timer);
				this.state.timers.delete(run.id);
				return;
			}
			progress = Math.min(100, progress + 25);
			current.run_progress = progress;
			current.run_speed = `${(18 + progress * 0.32).toFixed(1)} MB/s`;
			if (progress === 25) {
				this.appendRunLog(
					run.id,
					`${clock(this.now)} [ADD ] ${current.source_name} files changed (${current.source_name})`
				);
			}
			if (progress >= 100) {
				clearInterval(timer);
				this.state.timers.delete(run.id);
				this.finishRun(current, run);
			}
			this.emitChange();
		}, 180);
		this.state.timers.set(run.id, timer);
		return clone(run);
	}

	private finishRun(backup: BackupRecord, run: BackupRunRecord): void {
		const finished = this.now + 1000;
		run.status = 'success';
		run.finished_at = iso(finished);
		run.duration_ms = Math.max(1000, finished - new Date(run.started_at).getTime());
		run.exit_code = 0;
		run.cancelable = false;
		backup.status = 'success';
		backup.run_progress = undefined;
		backup.run_speed = undefined;
		this.state.counter += 1;
		const previous = backup.last_snapshot;
		const added = 12;
		const modified = 3;
		const snapshot: BackupSnapshot = {
			id: `snap-${this.state.counter}-${shortId(this.state.counter)}`,
			short_id: shortId(this.state.counter),
			time: iso(Date.now()),
			files: (previous?.files ?? 0) + added,
			size_bytes: (previous?.size_bytes ?? 0) + 18 * MB,
			added,
			modified,
			tags: [...backup.tags]
		};
		const snapshotTime = new Date().toISOString();
		snapshot.time = snapshotTime;
		run.summary = {
			snapshot_id: snapshot.short_id,
			data_added: 18 * MB,
			total_files_processed: snapshot.files,
			files_new: added,
			files_changed: modified,
			files_unmodified: Math.max(0, snapshot.files - added - modified),
			total_duration: Math.max(1, Math.round((run.duration_ms ?? 1000) / 1000))
		};
		run.finished_at = snapshotTime;
		backup.last_snapshot = snapshot;
		backup.snapshots = [snapshot, ...backup.snapshots];
		backup.last_run = run;
		backup.schedule.last_run_at = run.started_at;
		backup.schedule.next_run_at = backup.schedule.enabled
			? computeNextRunIso(backup.schedule.cron_expr, backup.schedule.timezone, new Date())
			: undefined;
		this.appendRunLog(
			run.id,
			`${clock(Date.now())} [DONE] Files: ${added} new, ${modified} changed, ${Math.max(0, snapshot.files - added - modified)} unmodified`
		);
		this.appendRunLog(
			run.id,
			`${clock(Date.now())} [DONE] Snapshot ${snapshot.short_id} saved in ${Math.max(1, Math.round((run.duration_ms ?? 1000) / 1000))}s`
		);
		this.notifyRun(run.id, { type: 'done', status: 'success' });
	}

	async stopBackup(id: string): Promise<BackupRecord> {
		const backup = this.findBackup(id);
		const run = backup.last_run;
		if (run && run.status === 'running') {
			const timer = this.state.timers.get(run.id);
			if (timer) {
				clearInterval(timer);
				this.state.timers.delete(run.id);
			}
			run.status = 'success';
			run.finished_at = new Date().toISOString();
			run.cancelable = false;
			run.duration_ms =
				new Date(run.finished_at).getTime() - new Date(run.started_at).getTime();
			this.appendRunLog(run.id, `${clock(Date.now())} [STOP] Backup stopped by user`);
			backup.status = 'success';
			backup.run_progress = undefined;
			backup.run_speed = undefined;
			this.notifyRun(run.id, { type: 'done', status: 'success' });
			this.emitChange();
		}
		return clone(backup);
	}

	async pauseAll(): Promise<PauseAllResponse> {
		this.state.paused = true;
		const affected = this.state.backups.filter((backup) => !isGitOpsManaged(backup.managed_by)).length;
		const unaffected = this.state.backups.filter((backup) => isGitOpsManaged(backup.managed_by)).length;
		this.emitChange();
		return { paused: true, affected_count: affected, gitops_unaffected_count: unaffected };
	}

	async resumeAll(): Promise<ResumeAllResponse> {
		this.state.paused = false;
		const affected = this.state.backups.filter((backup) => !isGitOpsManaged(backup.managed_by)).length;
		this.emitChange();
		return { paused: false, affected_count: affected };
	}

	async getRunLog(runId: string): Promise<RunLogResponse> {
		const run = this.state.runIndex.get(runId);
		if (!run) throw new ApiError('Run log not found.', 404);
		const content = (run.log_lines ?? []).join('\n') + (run.log_lines?.length ? '\n' : '');
		const sizeBytes =
			typeof TextEncoder !== 'undefined'
				? new TextEncoder().encode(content).length
				: content.length;
		return {
			run_id: runId,
			content,
			size_bytes: sizeBytes,
			available: content.length > 0
		};
	}

	streamRunLog(
		runId: string,
		handlers: {
			onEvent: (event: RunLogStreamEvent) => void;
			signal?: AbortSignal;
		}
	): Promise<void> {
		const { onEvent, signal } = handlers;
		const run = this.state.runIndex.get(runId);
		if (!run) {
			onEvent({ type: 'error', message: 'Run log not found.' });
			return Promise.resolve();
		}
		for (const line of run.log_lines ?? []) {
			onEvent({ type: 'log', line });
		}
		if (run.status !== 'running') {
			onEvent({ type: 'done', status: run.status });
			return Promise.resolve();
		}
		return new Promise<void>((resolve) => {
			let settled = false;
			const cleanup = () => {
				const listeners = this.state.logListeners.get(runId);
				if (listeners) {
					listeners.delete(listener);
					if (listeners.size === 0) this.state.logListeners.delete(runId);
				}
				signal?.removeEventListener('abort', onAbort);
			};
			const finish = () => {
				if (settled) return;
				settled = true;
				cleanup();
				resolve();
			};
			const listener = (event: RunLogStreamEvent) => {
				if (event.type === 'log') {
					onEvent({ type: 'log', line: event.line });
				} else if (event.type === 'done') {
					onEvent({ type: 'done', status: event.status });
					finish();
				} else {
					onEvent(event);
					finish();
				}
			};
			const onAbort = () => finish();
			if (signal?.aborted) {
				finish();
				return;
			}
			const listeners = this.state.logListeners.get(runId) ?? new Set();
			listeners.add(listener);
			this.state.logListeners.set(runId, listeners);
			signal?.addEventListener('abort', onAbort);
		});
	}

	subscribe(listener: () => void): () => void {
		this.state.changeListeners.add(listener);
		return () => this.state.changeListeners.delete(listener);
	}
}

export const mockBackupsApi = new MockBackupsApi();
