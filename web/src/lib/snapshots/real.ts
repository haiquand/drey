/**
 * Real OpenAPI-backed adapter for the Snapshots module.
 *
 * Maps `components['schemas']` payloads onto the frozen Wave 1B view contract
 * in `flow.ts` and preserves `SnapshotApiError` status/messages for the UI.
 */
import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import {
	DEFAULT_SNAPSHOT_PAGE_LIMIT,
	SNAPSHOT_RESOLVE_PAGE_LIMIT,
	SnapshotApiError,
	mapSnapshotListPage,
	totalSnapshotPages,
	type OfflineRepo,
	type SnapshotBackupOption,
	type SnapshotListItem,
	type SnapshotListPage,
	type SnapshotListQuery,
	type SnapshotRepoOption,
	type SnapshotRunLog,
	type SnapshotRunSummary,
	type SnapshotTreeNode,
	type SnapshotTreeResponse,
	type SnapshotUnlockResult,
	type SnapshotsApi
} from './flow';

type SchemaError = components['schemas']['ErrorModel'];
type SchemaAllSnapshots = components['schemas']['AllSnapshotsResponse'];
type SchemaSnapshotTree = components['schemas']['SnapshotTreeResponse'];
type SchemaTreeNode = components['schemas']['TreeNode'];
type SchemaRun = components['schemas']['RunResponse'];
type SchemaRunLog = components['schemas']['RunLogResponse'];
type SchemaUnlock = components['schemas']['UnlockResponse'];
type SchemaRepository = components['schemas']['RepositoryResponse'];
type SchemaBackup = components['schemas']['BackupResponse'];
type SchemaSource = components['schemas']['SourceResponse'];

interface ApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

function problemMessage(error: unknown, status: number): string {
	const problem = error as SchemaError | undefined;
	if (problem && typeof problem === 'object') {
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	if (status === 401) return 'Your session is no longer valid. Sign in again.';
	if (status >= 500) return `Control plane returned HTTP ${status}. Try again.`;
	return `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new SnapshotApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new SnapshotApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
}

function mapRepoStatus(raw: string | undefined): SnapshotRepoOption['last_status'] {
	if (raw === 'healthy' || raw === 'unreachable' || raw === 'never_checked') return raw;
	return undefined;
}

function mapRepo(raw: SchemaRepository): SnapshotRepoOption {
	const status = mapRepoStatus(raw.last_status);
	return {
		id: raw.id,
		name: raw.name,
		...(status ? { last_status: status } : {})
	};
}

function mapBackup(raw: SchemaBackup, sourceNames: Map<string, string>): SnapshotBackupOption {
	const sourceName = raw.source_id ? sourceNames.get(raw.source_id) : undefined;
	return {
		id: raw.id,
		name: raw.name,
		...(sourceName ? { source_name: sourceName } : {})
	};
}

function mapTreeNode(raw: SchemaTreeNode): SnapshotTreeNode {
	return {
		name: raw.name,
		path: raw.path,
		type: raw.type,
		...(typeof raw.size === 'number' ? { size: raw.size } : {}),
		...(typeof raw.mtime === 'string' ? { mtime: raw.mtime } : {})
	};
}

function mapRun(raw: SchemaRun): SnapshotRunSummary {
	return {
		id: raw.id,
		...(raw.repo_id ? { repo_id: raw.repo_id } : {}),
		status: raw.status,
		...(typeof raw.exit_code === 'number' ? { exit_code: raw.exit_code } : {}),
		...(raw.error ? { error: raw.error } : {}),
		...(raw.started_at ? { started_at: raw.started_at } : {}),
		...(raw.finished_at ? { finished_at: raw.finished_at } : {}),
		...(raw.operation ? { operation: raw.operation } : {}),
		cancelable: Boolean(raw.cancelable)
	};
}

function mapRunLog(raw: SchemaRunLog): SnapshotRunLog {
	return {
		run_id: raw.run_id,
		available: Boolean(raw.available),
		content: raw.content ?? '',
		size_bytes: typeof raw.size_bytes === 'number' ? raw.size_bytes : 0
	};
}

function placeholderSnapshot(
	repoId: string,
	snapshotId: string,
	offline: OfflineRepo
): SnapshotListItem {
	return {
		id: snapshotId,
		short_id: snapshotId.slice(0, 8),
		repo_id: repoId,
		repo_name: offline.repo_name,
		backup_id: '',
		backup_name: '',
		source_name: '',
		retention_summary: '',
		run_id: '',
		origin: 'drey',
		tags: [],
		time: '',
		files: 0,
		size_bytes: 0,
		added: 0,
		modified: 0,
		deleted: 0
	};
}

export function createOpenApiSnapshotsApi(): SnapshotsApi {
	const listSnapshots = async (query: SnapshotListQuery = {}): Promise<SnapshotListPage> => {
		const result = await api.GET('/api/v1/snapshots', {
			params: {
				query: {
					...(query.repo_id ? { repo_id: query.repo_id } : {}),
					...(query.backup_id ? { backup_id: query.backup_id } : {}),
					...(query.page !== undefined ? { page: String(query.page) } : {}),
					...(query.limit !== undefined ? { limit: String(query.limit) } : {})
				}
			}
		});
		const data = unwrap<SchemaAllSnapshots>(result);
		return mapSnapshotListPage(data as unknown as Record<string, unknown>);
	};

	return {
		async listRepositories(): Promise<SnapshotRepoOption[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return (data.repositories ?? []).map(mapRepo);
		},

		async listBackups(): Promise<SnapshotBackupOption[]> {
			const [backupData, sourceData] = await Promise.all([
				api.GET('/api/v1/backups'),
				api.GET('/api/v1/sources')
			]);
			const backups = unwrap(backupData).backups ?? [];
			const sourceNames = new Map<string, string>();
			if (!sourceData.error && sourceData.response.ok && sourceData.data) {
				for (const source of (sourceData.data.sources ?? []) as SchemaSource[]) {
					sourceNames.set(source.id, source.name);
				}
			}
			return backups.map((backup) => mapBackup(backup, sourceNames));
		},

		listSnapshots,

		async resolveSnapshot(repoId: string, snapshotId: string) {
			let page = 1;
			let lastPage = 1;
			let offline: OfflineRepo | undefined;
			while (page <= lastPage) {
				const result = await listSnapshots({
					repo_id: repoId,
					page,
					limit: SNAPSHOT_RESOLVE_PAGE_LIMIT
				});
				if (!offline) {
					offline = result.offline_repos.find((entry) => entry.repo_id === repoId);
				}
				const found = result.items.find(
					(item) => item.id === snapshotId || item.short_id === snapshotId
				);
				if (found) {
					return {
						snapshot: found,
						offlineError: offline
							? offline.error || 'Repository is offline or unreachable.'
							: null
					};
				}
				lastPage = totalSnapshotPages(result.total, result.limit || DEFAULT_SNAPSHOT_PAGE_LIMIT);
				if (result.items.length === 0) break;
				page += 1;
			}
			if (offline) {
				return {
					snapshot: placeholderSnapshot(repoId, snapshotId, offline),
					offlineError: offline.error || 'Repository is offline or unreachable.'
				};
			}
			return null;
		},

		async listSnapshotTree(
			repoId: string,
			snapshotId: string,
			path: string
		): Promise<SnapshotTreeResponse> {
			const result = await api.GET('/api/v1/repos/{repoID}/snapshots/{snapId}/tree', {
				params: {
					path: { repoID: repoId, snapId: snapshotId },
					query: { path }
				}
			});
			const data = unwrap<SchemaSnapshotTree>(result);
			return {
				path: data.path || path,
				nodes: (data.nodes ?? []).map(mapTreeNode)
			};
		},

		async getRunLog(runId: string): Promise<SnapshotRunLog> {
			const data = unwrap(
				await api.GET('/api/v1/runs/{runID}/log', {
					params: { path: { runID: runId } }
				})
			);
			return mapRunLog(data);
		},

		async startRestore(
			repoId: string,
			body: { snapshot_id: string; target: string }
		): Promise<SnapshotRunSummary> {
			const data = unwrap(
				await api.POST('/api/v1/repos/{repoID}/restore', {
					params: { path: { repoID: repoId } },
					body
				})
			);
			return mapRun(data);
		},

		async unlockRepository(repoId: string, removeAll = false): Promise<SnapshotUnlockResult> {
			const data = unwrap<SchemaUnlock>(
				await api.POST('/api/v1/repos/{repoID}/unlock', {
					params: { path: { repoID: repoId } },
					body: { remove_all: Boolean(removeAll) }
				})
			);
			return {
				status: data.status,
				exit_code: data.exit_code,
				...(data.output ? { output: data.output } : {})
			};
		}
	};
}
