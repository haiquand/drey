import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type { Backup, Repository, Run, RunAgent, RunApi } from './flow';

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

/** Typed OpenAPI adapter for the runs history, detail and cancel actions. */
export function createRunsApi(): RunApi {
	return {
		async listRuns(): Promise<Run[]> {
			const data = unwrap(await api.GET('/api/v1/runs'));
			return data.runs ?? [];
		},

		async getRun(id: string): Promise<Run> {
			return unwrap(
				await api.GET('/api/v1/runs/{runID}', { params: { path: { runID: id } } })
			);
		},

		async cancelRun(id: string): Promise<Run> {
			return unwrap(
				await api.POST('/api/v1/runs/{runID}/cancel', {
					params: { path: { runID: id } }
				})
			);
		},

		async listBackups(): Promise<Backup[]> {
			const data = unwrap(await api.GET('/api/v1/backups'));
			return data.backups ?? [];
		},

		async listRepositories(): Promise<Repository[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return data.repositories ?? [];
		},

		async listAgents(): Promise<RunAgent[]> {
			const data = unwrap(await api.GET('/api/v1/agents'));
			return data.agents ?? [];
		}
	};
}
