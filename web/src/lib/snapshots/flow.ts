/**
 * Frozen Wave 1B contract types and pure helpers for the Snapshots module.
 *
 * The module talks to a single injected `SnapshotsApi` client. Wave 2 replaces
 * the mock factory in `mock.ts` with the real OpenAPI-backed implementation
 * without touching any page or component.
 */

import type { MessageKey } from '$lib/i18n/en';

export type SnapshotOrigin = 'drey' | 'external';

export interface SnapshotListItem {
	id: string;
	short_id: string;
	repo_id: string;
	repo_name: string;
	backup_id: string;
	backup_name: string;
	source_name: string;
	retention_summary: string;
	run_id: string;
	origin: SnapshotOrigin;
	tags: string[];
	time: string;
	files: number;
	size_bytes: number;
	added: number;
	modified: number;
	deleted: number;
}

export interface OfflineRepo {
	repo_id: string;
	repo_name: string;
	error: string;
}

export interface SnapshotListPage {
	items: SnapshotListItem[];
	total: number;
	page: number;
	limit: number;
	offline_repos: OfflineRepo[];
}

export interface SnapshotListQuery {
	repo_id?: string;
	backup_id?: string;
	page?: number;
	limit?: number;
}

export interface SnapshotRepoOption {
	id: string;
	name: string;
	last_status?: 'never_checked' | 'healthy' | 'unreachable';
}

export interface SnapshotBackupOption {
	id: string;
	name: string;
	source_name?: string;
}

export interface SnapshotTreeNode {
	name: string;
	path: string;
	type: string;
	size?: number;
	mtime?: string;
}

export interface SnapshotTreeResponse {
	path: string;
	nodes: SnapshotTreeNode[];
	truncated?: boolean;
}

export interface SnapshotRunLog {
	run_id: string;
	available: boolean;
	content: string;
	size_bytes: number;
}

export interface SnapshotRunSummary {
	id: string;
	repo_id?: string;
	status: string;
	exit_code?: number;
	error?: string;
	started_at?: string;
	finished_at?: string;
	operation?: string;
	cancelable?: boolean;
}

export interface SnapshotUnlockResult {
	status: string;
	exit_code: number;
	output?: string;
}

export interface SnapshotsApi {
	listRepositories(): Promise<SnapshotRepoOption[]>;
	listBackups(): Promise<SnapshotBackupOption[]>;
	listSnapshots(query: SnapshotListQuery): Promise<SnapshotListPage>;
	resolveSnapshot(
		repoId: string,
		snapshotId: string
	): Promise<{ snapshot: SnapshotListItem; offlineError: string | null } | null>;
	listSnapshotTree(repoId: string, snapshotId: string, path: string): Promise<SnapshotTreeResponse>;
	getRunLog(runId: string): Promise<SnapshotRunLog>;
	startRestore(repoId: string, body: { snapshot_id: string; target: string }): Promise<SnapshotRunSummary>;
	unlockRepository(repoId: string, removeAll?: boolean): Promise<SnapshotUnlockResult>;
}

export const DEFAULT_SNAPSHOT_PAGE_LIMIT = 20;
export const SNAPSHOT_RESOLVE_PAGE_LIMIT = 100;

export class SnapshotApiError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'SnapshotApiError';
		this.status = status;
	}
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	if (error && typeof error === 'object') {
		const problem = error as { detail?: unknown; title?: unknown };
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	return 'The request failed. Check the connection and try again.';
}

export function apiErrorMessage(error: unknown, status = 0): string {
	if (error && typeof error === 'object') {
		const problem = error as { detail?: unknown; title?: unknown };
		if (typeof problem.detail === 'string' && problem.detail) return problem.detail;
		if (typeof problem.title === 'string' && problem.title) return problem.title;
	}
	if (status === 401) return 'Your session is no longer valid. Sign in again.';
	if (status >= 500) return `Control plane returned HTTP ${status}. Try again.`;
	return `Request failed with HTTP ${status}.`;
}

export function actionErrorMessage(error: unknown): string {
	if (error instanceof SnapshotApiError) return error.message;
	if (error instanceof Error && error.message.trim()) return error.message;
	return 'Cannot reach the control plane. Check the connection and try again.';
}

function asString(value: unknown, fallback = ''): string {
	return typeof value === 'string' ? value : fallback;
}

function asNumber(value: unknown, fallback = 0): number {
	return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

function asStringArray(value: unknown): string[] {
	return Array.isArray(value) ? value.filter((entry): entry is string => typeof entry === 'string') : [];
}

/** Defensively maps an API item so missing optional fields get stable defaults. */
export function mapSnapshotListItem(raw: Record<string, unknown>): SnapshotListItem {
	const id = asString(raw.id);
	const origin = raw.origin === 'external' ? 'external' : 'drey';
	return {
		id,
		short_id: asString(raw.short_id) || id.slice(0, 8),
		repo_id: asString(raw.repo_id),
		repo_name: asString(raw.repo_name),
		backup_id: asString(raw.backup_id),
		backup_name: asString(raw.backup_name),
		source_name: asString(raw.source_name),
		retention_summary: asString(raw.retention_summary),
		run_id: asString(raw.run_id),
		origin,
		tags: asStringArray(raw.tags),
		time: asString(raw.time),
		files: asNumber(raw.files),
		size_bytes: asNumber(raw.size_bytes),
		added: asNumber(raw.added),
		modified: asNumber(raw.modified),
		deleted: asNumber(raw.deleted)
	};
}

export function mapOfflineRepo(raw: Record<string, unknown>): OfflineRepo {
	return {
		repo_id: asString(raw.repo_id),
		repo_name: asString(raw.repo_name),
		error: asString(raw.error)
	};
}

export function mapSnapshotListPage(raw: Record<string, unknown>): SnapshotListPage {
	const itemsRaw = Array.isArray(raw.items) ? raw.items : [];
	const offlineRaw = Array.isArray(raw.offline_repos) ? raw.offline_repos : [];
	return {
		items: itemsRaw
			.filter((item): item is Record<string, unknown> => Boolean(item && typeof item === 'object'))
			.map(mapSnapshotListItem),
		total: asNumber(raw.total, itemsRaw.length),
		page: Math.max(1, Math.trunc(asNumber(raw.page, 1))),
		limit: Math.max(1, Math.trunc(asNumber(raw.limit, DEFAULT_SNAPSHOT_PAGE_LIMIT))),
		offline_repos: offlineRaw
			.filter((repo): repo is Record<string, unknown> => Boolean(repo && typeof repo === 'object'))
			.map(mapOfflineRepo)
	};
}

export function totalSnapshotPages(total: number, limit: number): number {
	if (!Number.isFinite(total) || total <= 0) return 1;
	const size = Number.isFinite(limit) && limit > 0 ? Math.trunc(limit) : DEFAULT_SNAPSHOT_PAGE_LIMIT;
	return Math.max(1, Math.ceil(total / size));
}

export function clampSnapshotPage(page: number, totalPages: number): number {
	if (!Number.isFinite(page)) return 1;
	return Math.min(Math.max(1, Math.trunc(page)), Math.max(1, totalPages));
}

export function snapshotPageSummary(page: number, limit: number, total: number): {
	page: number;
	totalPages: number;
	hasPrev: boolean;
	hasNext: boolean;
} {
	const totalPages = totalSnapshotPages(total, limit);
	const current = clampSnapshotPage(page, totalPages);
	return {
		page: current,
		totalPages,
		hasPrev: current > 1,
		hasNext: current < totalPages
	};
}

/** Local mock-side filtering mirroring the server-side list query. */
export function filterSnapshotItems(
	items: readonly SnapshotListItem[],
	query: Pick<SnapshotListQuery, 'repo_id' | 'backup_id'>
): SnapshotListItem[] {
	return items.filter((item) => {
		if (query.repo_id && item.repo_id !== query.repo_id) return false;
		if (query.backup_id && item.backup_id !== query.backup_id) return false;
		return true;
	});
}

export function sortSnapshotsNewestFirst(items: readonly SnapshotListItem[]): SnapshotListItem[] {
	return [...items].sort((left, right) => {
		const rightTime = Date.parse(right.time);
		const leftTime = Date.parse(left.time);
		if (Number.isNaN(leftTime) && Number.isNaN(rightTime)) return left.id.localeCompare(right.id);
		if (Number.isNaN(leftTime)) return 1;
		if (Number.isNaN(rightTime)) return -1;
		return rightTime - leftTime || right.id.localeCompare(left.id);
	});
}

export function snapshotRowKey(snapshot: Pick<SnapshotListItem, 'repo_id' | 'id'>): string {
	return `${snapshot.repo_id}:${snapshot.id}`;
}

export function isExternalSnapshot(snapshot: Pick<SnapshotListItem, 'origin'>): boolean {
	return snapshot.origin === 'external';
}

export function snapshotMappingLabel(
	snapshot: Pick<SnapshotListItem, 'origin' | 'source_name' | 'repo_name'>,
	externalMappingLabel: string
): string {
	if (snapshot.origin === 'external') return externalMappingLabel;
	const source = snapshot.source_name.trim();
	const repo = snapshot.repo_name.trim();
	if (!source && !repo) return '—';
	if (!source) return repo;
	if (!repo) return source;
	return `${source} → ${repo}`;
}

export function snapshotRetentionVisible(snapshot: Pick<SnapshotListItem, 'origin' | 'retention_summary'>): boolean {
	return snapshot.origin !== 'external' && snapshot.retention_summary.trim() !== '';
}

export function snapshotBackupConfigHref(
	snapshot: Pick<SnapshotListItem, 'backup_id'>
): string | null {
	const id = snapshot.backup_id.trim();
	return id ? `/backups/${encodeURIComponent(id)}/config` : null;
}

/**
 * Resolves one snapshot metadata item by paging the cross-repository list
 * endpoint for the given repository. Keeps the detail route independent from
 * any single-repository payload shape.
 */
export async function resolveSnapshotMetadata(
	api: Pick<SnapshotsApi, 'listSnapshots'>,
	repoId: string,
	snapshotId: string,
	pageLimit = SNAPSHOT_RESOLVE_PAGE_LIMIT
): Promise<{ snapshot: SnapshotListItem; offlineError: string | null } | null> {
	let page = 1;
	let lastPage = 1;
	let offlineError: string | null = null;
	while (page <= lastPage) {
		const result = await api.listSnapshots({
			repo_id: repoId,
			page,
			limit: pageLimit
		});
		if (!offlineError) {
			const offline = result.offline_repos.find((entry) => entry.repo_id === repoId);
			if (offline) offlineError = offline.error || 'Repository is offline or unreachable.';
		}
		const found = result.items.find(
			(item) => item.id === snapshotId || item.short_id === snapshotId
		);
		if (found) return { snapshot: found, offlineError };
		lastPage = totalSnapshotPages(result.total, result.limit);
		if (result.items.length === 0) break;
		page += 1;
	}
	return null;
}

export function sortSnapshotTreeNodes(nodes: readonly SnapshotTreeNode[]): SnapshotTreeNode[] {
	return [...nodes].sort((left, right) => {
		const leftDir = isSnapshotTreeDirectory(left);
		const rightDir = isSnapshotTreeDirectory(right);
		if (leftDir !== rightDir) return leftDir ? -1 : 1;
		return left.name.localeCompare(right.name);
	});
}

export function isSnapshotTreeDirectory(node: Pick<SnapshotTreeNode, 'type'>): boolean {
	return node.type === 'dir' || node.type === 'snapshot';
}

export interface DownloadGuardState {
	active: string | null;
}

/** Prevents double-clicks on the same or any other row while a download runs. */
export function beginSnapshotDownload(
	state: DownloadGuardState,
	path: string
): { state: DownloadGuardState; started: boolean } {
	if (state.active !== null) return { state, started: false };
	return { state: { active: path }, started: true };
}

export function finishSnapshotDownload(state: DownloadGuardState, path: string): DownloadGuardState {
	return state.active === path ? { active: null } : state;
}

export type RestoreErrorCode =
	| 'noSnapshot'
	| 'targetRequired'
	| 'targetControl'
	| 'targetAbsolute'
	| 'targetParent';

export function restoreTargetErrorCode(raw: string): RestoreErrorCode | null {
	const target = raw.trim();
	if (!target) return 'targetRequired';
	if (/[\u0000-\u001f\u007f]/.test(target)) return 'targetControl';
	if (!target.startsWith('/')) return 'targetAbsolute';
	if (target.split(/[\\/]/).includes('..')) return 'targetParent';
	return null;
}

export function restoreTargetError(raw: string): string | null {
	const target = raw.trim();
	const code = restoreTargetErrorCode(target);
	if (code === 'targetRequired') return 'Enter an absolute target path.';
	if (code === 'targetControl') return 'The target path must not contain control characters.';
	if (code === 'targetAbsolute') return 'The target path must be absolute (start with "/").';
	if (code === 'targetParent') return 'The target path must not contain ".." segments.';
	return null;
}

export function restorePlanErrorCode(draft: RestoreDraft): RestoreErrorCode | null {
	if (!draft.snapshotId.trim()) return 'noSnapshot';
	return restoreTargetErrorCode(draft.target);
}

export interface RestoreDraft {
	snapshotId: string;
	target: string;
}

export interface RestorePlan {
	payload: { snapshot_id: string; target: string };
	summary: string;
}

export type RestorePlanning =
	| { ok: true; plan: RestorePlan }
	| { ok: false; error: string };

export function planRestore(draft: RestoreDraft): RestorePlanning {
	const snapshotId = draft.snapshotId.trim();
	if (!snapshotId) return { ok: false, error: 'Choose a snapshot to restore.' };
	const targetError = restoreTargetError(draft.target);
	if (targetError) return { ok: false, error: targetError };
	const target = draft.target.trim().replace(/\/+$/, '') || '/';
	return {
		ok: true,
		plan: {
			payload: { snapshot_id: snapshotId, target },
			summary: `Entire snapshot → ${target}`
		}
	};
}

export function sanitizeRestoreDetail(raw: unknown): string {
	if (typeof raw !== 'string') return '';
	const cleaned = raw
		.replace(/[\u0000-\u001f\u007f]+/g, ' ')
		.replace(/\s+/g, ' ')
		.trim();
	if (!cleaned) return '';
	return cleaned.length > 240 ? `${cleaned.slice(0, 237)}…` : cleaned;
}

export function restoreErrorFeedback(
	error: unknown,
	translate: (key: MessageKey, params?: Record<string, string | number>) => string
): string {
	const status = error instanceof SnapshotApiError ? error.status : 0;
	const detail = sanitizeRestoreDetail(
		error instanceof Error
			? error.message
			: error && typeof error === 'object'
				? ((error as { detail?: unknown; message?: unknown }).detail ??
					(error as { message?: unknown }).message)
				: error
	);
	switch (status) {
		case 401:
			return translate('snapshots.restore.errors.sessionExpired');
		case 403:
			return translate('snapshots.restore.errors.forbidden');
		case 404:
			return translate('snapshots.restore.errors.notFound');
		case 409:
			return translate('snapshots.restore.errors.conflict');
		case 429:
			return translate('snapshots.restore.errors.rateLimited');
		case 503:
			return translate('snapshots.restore.errors.unavailable');
		default:
			if (status >= 500) {
				return translate('snapshots.restore.errors.serverError', { status });
			}
			if (!detail || /^Request failed with HTTP \d+\.$/.test(detail)) {
				return translate('snapshots.restore.failed');
			}
			return `${translate('snapshots.restore.failed')}: ${detail}`;
	}
}

export function restoreFeedback(run: Pick<SnapshotRunSummary, 'id' | 'status'>): string {
	return `Restore queued as run ${run.id} (${run.status}). Follow it on the Runs page.`;
}

export function unlockFeedback(result: SnapshotUnlockResult): string {
	const output = result.output?.trim();
	const base = `Repository unlock finished with status ${result.status} (exit code ${result.exit_code}).`;
	return output ? `${base} ${output}` : base;
}

export function formatSnapshotChangeCounts(snapshot: Pick<SnapshotListItem, 'added' | 'modified' | 'deleted'>): {
	added: number;
	modified: number;
	deleted: number;
} {
	return {
		added: Math.max(0, snapshot.added),
		modified: Math.max(0, snapshot.modified),
		deleted: Math.max(0, snapshot.deleted)
	};
}

export function resolveSnapshotRunLogMessage(log: SnapshotRunLog | null): string | null {
	if (!log || !log.available || !log.content.trim()) return null;
	return log.content;
}
