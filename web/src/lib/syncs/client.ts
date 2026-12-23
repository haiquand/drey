import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	ApplyGitSyncRequest,
	ApplyResult,
	AuditFilter,
	AuditLog,
	CreateGitSyncRequest,
	GitProviderSummary,
	GitSync,
	ManagedEntity,
	SopsKeyStatus,
	SyncPlan,
	SyncsApi,
	UpdateGitSyncRequest
} from './flow';

type ErrorModel = components['schemas']['ErrorModel'];

interface ApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

/** Typed API error that keeps the HTTP status for 409/404 UI handling. */
export class SyncApiError extends Error {
	readonly status: number;

	constructor(message: string, status: number) {
		super(message);
		this.name = 'SyncApiError';
		this.status = status;
	}
}

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	return problem?.detail || problem?.title || `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new SyncApiError(problemMessage(result.error, result.response.status), result.response.status);
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new SyncApiError(problemMessage(result.error, result.response.status), result.response.status);
	}
}

function auditQuery(filter: AuditFilter = {}): {
	resource_type?: string;
	resource_id?: string;
	action?: string;
	limit?: string;
} {
	const query: {
		resource_type?: string;
		resource_id?: string;
		action?: string;
		limit?: string;
	} = {};
	if (filter.resource_type) query.resource_type = filter.resource_type;
	if (filter.resource_id) query.resource_id = filter.resource_id;
	if (filter.action) query.action = filter.action;
	if (filter.limit !== undefined && Number.isFinite(filter.limit)) {
		query.limit = String(filter.limit);
	}
	return query;
}

function toManagedEntity(item: {
	id?: string;
	name?: string;
	managed_by?: string;
}): ManagedEntity {
	return {
		id: item.id ?? '',
		name: item.name ?? '',
		managed_by: item.managed_by ?? ''
	};
}

/** Typed OpenAPI adapter for GitOps syncs, unified audits and managed-resource discovery. */
export function createSyncsApi(): SyncsApi {
	const client: SyncsApi = {
		async listSyncs(): Promise<GitSync[]> {
			const data = unwrap(await api.GET('/api/v1/syncs'));
			return data.syncs ?? [];
		},

		async getSync(id: string): Promise<GitSync> {
			return unwrap(
				await api.GET('/api/v1/syncs/{id}', {
					params: { path: { id } }
				})
			);
		},

		async createSync(input: CreateGitSyncRequest): Promise<GitSync> {
			return unwrap(await api.POST('/api/v1/syncs', { body: input }));
		},

		async updateSync(id: string, input: UpdateGitSyncRequest): Promise<GitSync> {
			return unwrap(
				await api.PATCH('/api/v1/syncs/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteSync(id: string): Promise<void> {
			ensureOk(
				await api.DELETE('/api/v1/syncs/{id}', {
					params: { path: { id } }
				})
			);
		},

		async planSync(id: string): Promise<SyncPlan> {
			return unwrap(
				await api.POST('/api/v1/syncs/{id}/plan', {
					params: { path: { id } }
				})
			);
		},

		async applySync(id: string, input: ApplyGitSyncRequest): Promise<ApplyResult> {
			return unwrap(
				await api.POST('/api/v1/syncs/{id}/apply', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async rotateWebhookSecret(id: string): Promise<GitSync> {
			return unwrap(
				await api.POST('/api/v1/syncs/{id}/rotate-webhook-secret', {
					params: { path: { id } }
				})
			);
		},

		async listSyncAudits(id: string, limit?: number): Promise<AuditLog[]> {
			const query: { limit?: string } = {};
			if (limit !== undefined && Number.isFinite(limit)) query.limit = String(limit);
			const data = unwrap(
				await api.GET('/api/v1/syncs/{id}/audits', {
					params: { path: { id }, query }
				})
			);
			return data.audits ?? [];
		},

		async listAudits(filter?: AuditFilter): Promise<AuditLog[]> {
			const data = unwrap(
				await api.GET('/api/v1/audits', {
					params: { query: auditQuery(filter) }
				})
			);
			return data.audits ?? [];
		},

		async listGitProviders(): Promise<GitProviderSummary[]> {
			const data = unwrap(await api.GET('/api/v1/git-providers'));
			return data.providers ?? [];
		},

		async getSopsKeyStatus(): Promise<SopsKeyStatus> {
			return unwrap(await api.GET('/api/v1/settings/sops-key'));
		},

		async listRepositories(): Promise<ManagedEntity[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return (data.repositories ?? []).map(toManagedEntity);
		},

		async listSources(): Promise<ManagedEntity[]> {
			const data = unwrap(await api.GET('/api/v1/sources'));
			return (data.sources ?? []).map(toManagedEntity);
		},

		async listBackups(): Promise<ManagedEntity[]> {
			const data = unwrap(await api.GET('/api/v1/backups'));
			return (data.backups ?? []).map(toManagedEntity);
		}
	};
	return client;
}
