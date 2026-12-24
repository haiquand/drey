import {
	isGitOpsManaged,
	type BackupDisplayStatus,
	type BackupRecord,
	type BackupRunStatus
} from './model';

/**
 * Display statuses counted as "failed" by both Overview and the Backups list.
 * Keeping one shared definition prevents the Overview failure banner / count
 * from drifting away from `/backups?status=failed`.
 */
export const FAILED_BACKUP_STATUSES = ['failed', 'canceled', 'interrupted'] as const;

const FAILED_BACKUP_STATUS_SET = new Set<string>(FAILED_BACKUP_STATUSES);

export function isFailedBackupStatus(status: string | null | undefined): boolean {
	return FAILED_BACKUP_STATUS_SET.has((status ?? '').trim().toLowerCase());
}

export type BackupListFilter =
	| 'all'
	| 'success'
	| 'warning'
	| 'failed'
	| 'running'
	| 'paused';

export function matchesBackupListFilter(
	status: BackupDisplayStatus,
	filter: BackupListFilter
): boolean {
	if (filter === 'all') return true;
	if (filter === 'failed') return isFailedBackupStatus(status);
	return status === filter;
}

export function summarizeBackupListStatuses(
	statuses: readonly BackupDisplayStatus[]
): Record<BackupListFilter, number> {
	const counts: Record<BackupListFilter, number> = {
		all: statuses.length,
		success: 0,
		warning: 0,
		failed: 0,
		running: 0,
		paused: 0
	};
	for (const status of statuses) {
		if (status === 'success') counts.success += 1;
		else if (isFailedBackupStatus(status)) counts.failed += 1;
		else if (status === 'warning') counts.warning += 1;
		else if (status === 'running') counts.running += 1;
		else if (status === 'paused') counts.paused += 1;
	}
	return counts;
}

/**
 * Resolves the status shown in the UI from the persisted backup status plus the
 * global scheduling pause flag.
 *
 * Rules:
 * - An in-flight run always wins (`running`).
 * - Terminal run semantics stay visible even while global pause is on and in
 *   disabled schedules: `failed`, `warning` (completed_with_warnings),
 *   `canceled` and `interrupted` are never collapsed into success/failed.
 * - A disabled schedule is `paused` (manual-only).
 * - Global pause only affects UI-managed backups; GitOps-managed backups are
 *   unaffected and never become paused from the global pause flag.
 */
export function resolveBackupDisplayStatus(
	backup: Pick<BackupRecord, 'status' | 'managed_by' | 'schedule'>,
	backupsPaused: boolean
): BackupDisplayStatus {
	const gitops = isGitOpsManaged(backup.managed_by);
	if (backup.status === 'running') return 'running';
	if (backup.status === 'failed') return 'failed';
	if (backup.status === 'warning') return 'warning';
	if (backup.status === 'canceled') return 'canceled';
	if (backup.status === 'interrupted') return 'interrupted';
	if (!backup.schedule?.enabled) return 'paused';
	if (!gitops && backupsPaused) return 'paused';
	if (backup.status === 'paused') return gitops ? 'success' : 'paused';
	return backup.status;
}

/** Maps a run's preserved status to the display badge status. */
export function runDisplayStatus(status: BackupRunStatus): BackupDisplayStatus {
	switch (status) {
		case 'running':
			return 'running';
		case 'success':
			return 'success';
		case 'warning':
			return 'warning';
		case 'failed':
			return 'failed';
		case 'canceled':
			return 'canceled';
		case 'interrupted':
			return 'interrupted';
	}
}

/** Whether the Next Scheduled presentation should show Paused (UI-managed only). */
export function isPausedForSchedule(
	backup: Pick<BackupRecord, 'managed_by' | 'schedule'>,
	backupsPaused: boolean
): boolean {
	return backupsPaused && !isGitOpsManaged(backup.managed_by) && Boolean(backup.schedule?.enabled);
}
