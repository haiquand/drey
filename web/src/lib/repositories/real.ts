/**
 * Real OpenAPI-backed adapter for the Repositories module.
 *
 * Maps generated schema payloads onto the frozen Wave 1B `RepositoryApi`
 * contract. Passwords are always masked and one-time token plaintext is only
 * surfaced through `TokenCreation.plaintext`, never stored on the token model.
 */
import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import {
	DEFAULT_REPO_DIR,
	RepositoryApiError,
	normalizeRepository,
	sanitizeRepository,
	sanitizeToken,
	type AgentGrantRef,
	type CopyRepositoryRequest,
	type CopyRepositoryResult,
	type CreateRepositoryRequest,
	type RepoBackupRef,
	type RepoToken,
	type Repository,
	type RepositoryApi,
	type RepositoryLastStatus,
	type RepositoryRunLog,
	type RepositoryRunSummary,
	type RepositoryUnlockResult,
	type TokenCreation,
	type UpdateRepositoryRequest,
	type ValidateRepositoryPathRequest,
	type ValidateRepositoryPathResponse
} from './flow';

type SchemaError = components['schemas']['ErrorModel'];
type SchemaRepository = components['schemas']['RepositoryResponse'];
type SchemaToken = components['schemas']['TokenResponse'];
type SchemaRun = components['schemas']['RunResponse'];
type SchemaRunLog = components['schemas']['RunLogResponse'];
type SchemaUnlock = components['schemas']['UnlockResponse'];
type SchemaBackup = components['schemas']['BackupResponse'];
type SchemaAgent = components['schemas']['AgentResponse'];
type SchemaGrant = components['schemas']['GrantResponse'];

interface ApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

function problemMessage(error: unknown, status: number, fallback?: string): string {
	const problem = error as SchemaError | undefined;
	if (problem && typeof problem === 'object') {
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	if (fallback) return fallback;
	if (status === 401) return 'Your session is no longer valid. Sign in again.';
	if (status === 409) return 'This repository is still referenced by a backup.';
	if (status >= 500) return `Control plane returned HTTP ${status}. Try again.`;
	return `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new RepositoryApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new RepositoryApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
}

function mapLastStatus(raw: string | undefined): RepositoryLastStatus {
	if (raw === 'healthy' || raw === 'unreachable' || raw === 'never_checked') return raw;
	return 'never_checked';
}

function mapRepository(raw: SchemaRepository): Repository {
	const repository: Repository = {
		...raw,
		type: raw.type,
		origin: raw.origin,
		rest_auth_enabled: Boolean(raw.rest_auth_enabled),
		rest_username: raw.rest_username ?? '',
		used_bytes: raw.used_bytes ?? 0,
		snapshot_count: raw.snapshot_count ?? 0,
		last_status: mapLastStatus(raw.last_status),
		last_error: raw.last_error ?? '',
		last_checked_at: raw.last_checked_at ?? null
	};
	return sanitizeRepository(normalizeRepository(repository));
}

function mapToken(raw: SchemaToken): RepoToken {
	const token: RepoToken = {
		id: raw.id,
		repo_id: raw.repo_id,
		name: raw.name,
		prefix: raw.prefix,
		fingerprint: raw.fingerprint,
		masked: raw.masked,
		append_only: true,
		created_at: raw.created_at
	};
	if (raw.revoked_at) token.revoked_at = raw.revoked_at;
	if (typeof raw.last_used_at === 'string' && raw.last_used_at.trim() !== '') {
		token.last_used_at = raw.last_used_at;
	}
	return sanitizeToken(token);
}

function mapRun(raw: SchemaRun): RepositoryRunSummary {
	return {
		id: raw.id,
		status: raw.status,
		...(typeof raw.exit_code === 'number' ? { exit_code: raw.exit_code } : {}),
		...(raw.error ? { error: raw.error } : {}),
		...(raw.operation ? { operation: raw.operation } : {}),
		...(raw.started_at ? { started_at: raw.started_at } : {}),
		...(raw.finished_at ? { finished_at: raw.finished_at } : {}),
		cancelable: Boolean(raw.cancelable)
	};
}

function mapBackup(raw: SchemaBackup): RepoBackupRef {
	const status = typeof raw.last_run_status === 'string' ? raw.last_run_status : '';
	return {
		id: raw.id,
		name: raw.name,
		repo_id: raw.repo_id ?? '',
		...(status ? { status } : {})
	};
}

function createBody(input: CreateRepositoryRequest): CreateRepositoryRequest {
	const body: CreateRepositoryRequest = {
		name: input.name,
		type: input.type,
		location: input.location,
		origin: input.origin,
		password: input.password,
		...(input.copy_chunker_params_from
			? { copy_chunker_params_from: input.copy_chunker_params_from }
			: {}),
		...(input.managed_by ? { managed_by: input.managed_by } : {})
	};
	if (input.type === 'rest') {
		body.rest_auth_enabled = Boolean(input.rest_auth_enabled);
		if (input.rest_auth_enabled) {
			if (input.rest_username !== undefined) body.rest_username = input.rest_username;
			if (input.rest_password !== undefined) body.rest_password = input.rest_password;
		}
	}
	return body;
}

function updateBody(input: UpdateRepositoryRequest): UpdateRepositoryRequest {
	return {
		...(input.name !== undefined ? { name: input.name } : {}),
		...(input.location !== undefined ? { location: input.location } : {}),
		...(input.password !== undefined ? { password: input.password } : {}),
		...(input.managed_by !== undefined ? { managed_by: input.managed_by } : {}),
		...(input.rest_auth_enabled !== undefined
			? { rest_auth_enabled: input.rest_auth_enabled }
			: {}),
		...(input.rest_username !== undefined ? { rest_username: input.rest_username } : {}),
		...(input.rest_password !== undefined ? { rest_password: input.rest_password } : {})
	};
}

export function createOpenApiRepositoriesApi(): RepositoryApi {
	return {
		async listRepositories(): Promise<Repository[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return (data.repositories ?? []).map(mapRepository);
		},

		async getRepository(id: string): Promise<Repository> {
			const data = unwrap(
				await api.GET('/api/v1/repos/{repoID}', { params: { path: { repoID: id } } })
			);
			return mapRepository(data);
		},

		async getDefaultRepoDir(): Promise<string> {
			const data = unwrap(await api.GET('/api/v1/state'));
			return data.default_repo_dir?.trim() || DEFAULT_REPO_DIR;
		},

		async createRepository(input: CreateRepositoryRequest): Promise<Repository> {
			const data = unwrap(
				await api.POST('/api/v1/repos', { body: createBody(input) })
			);
			return mapRepository(data);
		},

		async updateRepository(id: string, input: UpdateRepositoryRequest): Promise<Repository> {
			const data = unwrap(
				await api.PATCH('/api/v1/repos/{repoID}', {
					params: { path: { repoID: id } },
					body: updateBody(input)
				})
			);
			return mapRepository(data);
		},

		async deleteRepository(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/repos/{repoID}', {
				params: { path: { repoID: id } }
			});
			ensureOk(result);
		},

		async listTokens(repoId: string): Promise<RepoToken[]> {
			const data = unwrap(
				await api.GET('/api/v1/repos/{repoID}/tokens', {
					params: { path: { repoID: repoId } }
				})
			);
			return (data.tokens ?? []).map(mapToken);
		},

		async createToken(repoId: string, input: { name: string }): Promise<TokenCreation> {
			const data = unwrap(
				await api.POST('/api/v1/repos/{repoID}/tokens', {
					params: { path: { repoID: repoId } },
					body: { name: input.name }
				})
			);
			if (!data.token || !data.token.trim()) {
				throw new RepositoryApiError(
					'The control plane did not return the one-time token.',
					0
				);
			}
			return { token: mapToken(data), plaintext: data.token };
		},

		async revokeToken(repoId: string, tokenId: string): Promise<void> {
			const result = await api.DELETE('/api/v1/repos/{repoID}/tokens/{tokenID}', {
				params: { path: { repoID: repoId, tokenID: tokenId } }
			});
			ensureOk(result);
		},

		async validatePath(
			input: ValidateRepositoryPathRequest
		): Promise<ValidateRepositoryPathResponse> {
			const data = unwrap(
				await api.POST('/api/v1/repos/validate-path', { body: input })
			);
			return data;
		},

		async checkRepository(repoId: string, subset = '10%'): Promise<RepositoryRunSummary> {
			const data = unwrap(
				await api.POST('/api/v1/repos/{repoID}/check', {
					params: { path: { repoID: repoId } },
					body: { subset: subset.trim() || '10%' }
				})
			);
			return mapRun(data);
		},

		async copyRepository(
			repoId: string,
			input: CopyRepositoryRequest
		): Promise<CopyRepositoryResult> {
			const data = unwrap(
				await api.POST('/api/v1/repos/{repoID}/copy', {
					params: { path: { repoID: repoId } },
					body: {
						from_repo: input.from_repo.trim(),
						...(input.tags && input.tags.length > 0 ? { tags: input.tags } : {}),
						...(input.hosts && input.hosts.length > 0 ? { hosts: input.hosts } : {}),
						...(input.paths && input.paths.length > 0 ? { paths: input.paths } : {}),
						...(input.snapshot_ids && input.snapshot_ids.length > 0
							? { snapshot_ids: input.snapshot_ids }
							: {})
					}
				})
			);
			return {
				id: data.id,
				status: data.status,
				...(typeof data.exit_code === 'number' ? { exit_code: data.exit_code } : {}),
				...(data.error ? { error: data.error } : {}),
				operation: data.operation,
				started_at: data.started_at,
				...(data.finished_at ? { finished_at: data.finished_at } : {}),
				cancelable: Boolean(data.cancelable),
				copied_snapshots: data.copied_snapshots,
				...(data.snapshot_ids ? { snapshot_ids: data.snapshot_ids } : {})
			};
		},

		async unlockRepository(
			repoId: string,
			removeAll = false
		): Promise<RepositoryUnlockResult> {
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
		},

		async getMaintenanceLog(repoId: string): Promise<RepositoryRunLog> {
			const runsData = unwrap(
				await api.GET('/api/v1/runs', {
					params: { query: { repo_id: repoId, limit: '50' } }
				})
			);
			const maintenanceRun = (runsData.runs ?? []).find(
				(run) => run.operation === 'check' || run.operation === 'copy' || run.operation === 'unlock'
			);
			if (!maintenanceRun) {
				return { run_id: '', available: false, content: '', size_bytes: 0 };
			}
			const logData = unwrap<SchemaRunLog>(
				await api.GET('/api/v1/runs/{runID}/log', {
					params: { path: { runID: maintenanceRun.id } }
				})
			);
			return {
				run_id: logData.run_id || maintenanceRun.id,
				available: Boolean(logData.available),
				content: logData.content ?? '',
				size_bytes: typeof logData.size_bytes === 'number' ? logData.size_bytes : 0
			};
		},

		async listBackups(repoId?: string): Promise<RepoBackupRef[]> {
			const data = unwrap(await api.GET('/api/v1/backups'));
			const backups = (data.backups ?? []).map(mapBackup);
			return repoId ? backups.filter((backup) => backup.repo_id === repoId) : backups;
		},

		async listGrants(repoId: string): Promise<AgentGrantRef[]> {
			const agentsData = unwrap(await api.GET('/api/v1/agents'));
			const agents = (agentsData.agents ?? []) as SchemaAgent[];
			const results = await Promise.all(
				agents.map(async (agent) => {
					const grantsData = unwrap(
						await api.GET('/api/v1/agents/{agentID}/grants', {
							params: { path: { agentID: agent.id } }
						})
					);
					return (grantsData.grants ?? []).map(
						(grant: SchemaGrant): AgentGrantRef => ({
							id: grant.id,
							agent_id: grant.agent_id,
							agent_name: agent.name,
							repo_id: grant.repo_id,
							permission: grant.permission
						})
					);
				})
			);
			return results.flat().filter((grant) => grant.repo_id === repoId);
		}
	};
}
