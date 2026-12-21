import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreateBackupRequest,
	Backup,
	BackupAgent,
	BackupApi,
	Repository,
	Run,
	Source,
	UpdateBackupRequest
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

/** Typed OpenAPI adapter for backup and repository/source selector operations. */
export function createBackupsApi(): BackupApi {
	return {
		async listRepositories(): Promise<Repository[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return data.repositories ?? [];
		},

		async listSources(): Promise<Source[]> {
			const data = unwrap(await api.GET('/api/v1/sources'));
			return data.sources ?? [];
		},

		async listAgents(): Promise<BackupAgent[]> {
			const data = unwrap(await api.GET('/api/v1/agents'));
			return data.agents ?? [];
		},

		async listBackups(): Promise<Backup[]> {
			const data = unwrap(await api.GET('/api/v1/backups'));
			return data.backups ?? [];
		},

		async createBackup(input: CreateBackupRequest): Promise<Backup> {
			return unwrap(await api.POST('/api/v1/backups', { body: input }));
		},

		async updateBackup(id: string, input: UpdateBackupRequest): Promise<Backup> {
			return unwrap(
				await api.PATCH('/api/v1/backups/{backupID}', {
					params: { path: { backupID: id } },
					body: input
				})
			);
		},

		async deleteBackup(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/backups/{backupID}', {
				params: { path: { backupID: id } }
			});
			ensureOk(result);
		},

		async startBackup(id: string): Promise<Run> {
			return unwrap(
				await api.POST('/api/v1/backups/{backupID}/backup', {
					params: { path: { backupID: id } }
				})
			);
		}
	};
}
