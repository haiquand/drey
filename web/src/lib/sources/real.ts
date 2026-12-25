/**
 * Real OpenAPI-backed adapter for the Sources module.
 *
 * Maps the generated schema payloads onto the frozen Wave 1B `SourcesApi`
 * contract while preserving `SourceApiError` status/messages (including 409
 * delete conflicts with the referencing backup names).
 */
import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import {
	SourceApiError,
	type CreateSourceRequest,
	type FsTreeEntry,
	type FsTreeResponse,
	type Source,
	type SourceBackupRef,
	type SourcesApi,
	type UpdateSourceRequest
} from './flow';

type SchemaError = components['schemas']['ErrorModel'];
type SchemaSource = components['schemas']['SourceResponse'];
type SchemaFsTree = components['schemas']['FsTreeResponse'];
type SchemaBackup = components['schemas']['BackupResponse'];
type SchemaRepository = components['schemas']['RepositoryResponse'];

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
	if (status === 409) return 'This source is still referenced by a backup.';
	if (status >= 500) return `Control plane returned HTTP ${status}. Try again.`;
	return `Request failed with HTTP ${status}.`;
}

function problemCode(error: unknown): string {
	const problem = error as SchemaError | undefined;
	if (problem && typeof problem === 'object' && typeof problem.title === 'string') {
		return problem.title.trim();
	}
	return '';
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new SourceApiError(
			problemMessage(result.error, result.response.status),
			result.response.status,
			problemCode(result.error)
		);
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new SourceApiError(
			problemMessage(result.error, result.response.status),
			result.response.status,
			problemCode(result.error)
		);
	}
}

function mapSource(raw: SchemaSource): Source {
	const source: Source = {
		id: raw.id,
		name: raw.name,
		managed_by: raw.managed_by,
		paths: [...(raw.paths ?? [])],
		excludes: [...(raw.excludes ?? [])],
		created_at: raw.created_at,
		updated_at: raw.updated_at
	};
	const agentId = typeof raw.agent_id === 'string' ? raw.agent_id.trim() : '';
	if (agentId) {
		source.agent_id = agentId;
	}
	if (Array.isArray(raw.missing_paths) && raw.missing_paths.length > 0) {
		source.missing_paths = [...raw.missing_paths];
	}
	return source;
}

function mapEntry(raw: FsTreeEntry): FsTreeEntry {
	const entry: FsTreeEntry = {
		name: raw.name,
		path: raw.path,
		is_dir: Boolean(raw.is_dir),
		has_children: Boolean(raw.has_children)
	};
	if (typeof raw.size === 'number' && Number.isFinite(raw.size)) entry.size = raw.size;
	return entry;
}

function mapBackup(raw: SchemaBackup, repoNames: Map<string, string>): SourceBackupRef {
	const repoId = raw.repo_id ?? '';
	const repoName = repoId ? repoNames.get(repoId) : undefined;
	const status = typeof raw.last_run_status === 'string' ? raw.last_run_status : '';
	return {
		id: raw.id,
		name: raw.name,
		source_id: raw.source_id ?? '',
		...(status ? { status } : {}),
		...(repoName ? { repo_name: repoName } : {})
	};
}

export function createOpenApiSourcesApi(): SourcesApi {
	return {
		async listSources(): Promise<Source[]> {
			const data = unwrap(await api.GET('/api/v1/sources'));
			return (data.sources ?? []).map(mapSource);
		},

		async getSource(id: string): Promise<Source> {
			const data = unwrap(
				await api.GET('/api/v1/sources/{id}', { params: { path: { id } } })
			);
			return mapSource(data);
		},

		async createSource(input: CreateSourceRequest): Promise<Source> {
			const agentId = input.agent_id?.trim() ?? '';
			const body: CreateSourceRequest = {
				name: input.name ?? '',
				paths: [...(input.paths ?? [])],
				excludes: [...(input.excludes ?? [])],
				...(agentId ? { agent_id: agentId } : {}),
				...(input.managed_by ? { managed_by: input.managed_by } : {})
			};
			const data = unwrap(await api.POST('/api/v1/sources', { body }));
			return mapSource(data);
		},

		async updateSource(id: string, input: UpdateSourceRequest): Promise<Source> {
			const body: UpdateSourceRequest = {
				...(input.name !== undefined ? { name: input.name } : {}),
				...(input.paths !== undefined ? { paths: [...input.paths] } : {}),
				...(input.excludes !== undefined ? { excludes: [...input.excludes] } : {}),
				...(input.agent_id !== undefined ? { agent_id: input.agent_id.trim() } : {}),
				...(input.managed_by !== undefined ? { managed_by: input.managed_by } : {})
			};
			const data = unwrap(
				await api.PUT('/api/v1/sources/{id}', {
					params: { path: { id } },
					body
				})
			);
			return mapSource(data);
		},

		async deleteSource(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/sources/{id}', {
				params: { path: { id } }
			});
			ensureOk(result);
		},

		async browseTree(path?: string, includeFiles = false): Promise<FsTreeResponse> {
			const trimmed = path?.trim();
			const result = await api.GET('/api/v1/fs/tree', {
				params: {
					query: {
						...(trimmed ? { path: trimmed } : {}),
						include_files: Boolean(includeFiles)
					}
				}
			});
			const data = unwrap<SchemaFsTree>(result);
			return {
				path: data.path || trimmed || '/',
				entries: (data.entries ?? []).map(mapEntry),
				truncated: Boolean(data.truncated)
			};
		},

		async browseAgentTree(
			agentId: string,
			path?: string,
			includeFiles = false
		): Promise<FsTreeResponse> {
			const trimmed = path?.trim();
			const result = await api.GET('/api/v1/agents/{agentID}/fs/tree', {
				params: {
					path: { agentID: agentId },
					query: {
						...(trimmed ? { path: trimmed } : {}),
						include_files: Boolean(includeFiles)
					}
				}
			});
			const data = unwrap<SchemaFsTree>(result);
			return {
				path: data.path || trimmed || '/',
				entries: (data.entries ?? []).map(mapEntry),
				truncated: Boolean(data.truncated)
			};
		},

		async getDefaultSourceDir(): Promise<string> {
			const data = unwrap(await api.GET('/api/v1/state'));
			return data.default_source_dir?.trim() || '/';
		},

		async listBackups(): Promise<SourceBackupRef[]> {
			const [backupResult, repoResult] = await Promise.all([
				api.GET('/api/v1/backups'),
				api.GET('/api/v1/repos')
			]);
			const backups = unwrap(backupResult).backups ?? [];
			const repoNames = new Map<string, string>();
			if (!repoResult.error && repoResult.response.ok && repoResult.data) {
				for (const repo of (repoResult.data.repositories ?? []) as SchemaRepository[]) {
					repoNames.set(repo.id, repo.name);
				}
			}
			return backups.map((backup) => mapBackup(backup, repoNames));
		}
	};
}
