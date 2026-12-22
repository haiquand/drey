import { isGitOpsManaged, type BackupDisplayStatus, type BackupRecord } from './model';

/**
 * Resolves the status shown in the UI from the persisted backup status plus the
 * global scheduling pause flag.
 *
 * Rules:
 * - An in-flight run always wins (`running`).
 * - A failed latest run stays visible (`failed`) even while global pause is on,
 *   so the failed row accent/error text and Failed filter/count are preserved.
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
	if (!backup.schedule?.enabled) return 'paused';
	if (!gitops && backupsPaused) return 'paused';
	if (backup.status === 'paused') return gitops ? 'success' : 'paused';
	return backup.status;
}

/** Whether the Next Scheduled presentation should show Paused (UI-managed only). */
export function isPausedForSchedule(
	backup: Pick<BackupRecord, 'managed_by' | 'schedule'>,
	backupsPaused: boolean
): boolean {
	return backupsPaused && !isGitOpsManaged(backup.managed_by) && Boolean(backup.schedule?.enabled);
}
