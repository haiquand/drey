import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	ApplyGitSyncRequest,
	ApplyResult,
	AuditFilter,
	AuditLog,
	CreateGitSyncRequest,
	DetachEntityKind,
	GitSync,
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

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	return problem?.detail || problem?.title || `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new Error(problemMessage(result.error, result.response.status));
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new Error(problemMessage(result.error, result.response.status));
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

/** Typed OpenAPI adapter for GitOps syncs, unified audits and entity detach. */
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

		async detachRepository(id: string): Promise<void> {
			ensureOk(
				await api.POST('/api/v1/repos/{repoID}/detach', {
					params: { path: { repoID: id } }
				})
			);
		},

		async detachSource(id: string): Promise<void> {
			ensureOk(
				await api.POST('/api/v1/sources/{id}/detach', {
					params: { path: { id } }
				})
			);
		},

		async detachBackup(id: string): Promise<void> {
			ensureOk(
				await api.POST('/api/v1/backups/{backupID}/detach', {
					params: { path: { backupID: id } }
				})
			);
		},

		async detachHook(id: string): Promise<void> {
			ensureOk(
				await api.POST('/api/v1/hooks/{id}/detach', {
					params: { path: { id } }
				})
			);
		},

		async detachJob(id: string): Promise<void> {
			ensureOk(
				await api.POST('/api/v1/jobs/{id}/detach', {
					params: { path: { id } }
				})
			);
		},

		async detachEntity(kind: DetachEntityKind, id: string): Promise<void> {
			switch (kind) {
				case 'repos':
					return client.detachRepository(id);
				case 'sources':
					return client.detachSource(id);
				case 'backups':
					return client.detachBackup(id);
				case 'hooks':
					return client.detachHook(id);
				case 'jobs':
					return client.detachJob(id);
			}
		}
	};
	return client;
}
