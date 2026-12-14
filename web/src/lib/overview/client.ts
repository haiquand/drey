import { api } from '$lib/api/client';
import type { OverviewApi, StateResponse } from './flow';
import type { components } from '$lib/api/schema';

type ErrorModel = components['schemas']['ErrorModel'];

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	return problem?.detail || problem?.title || `Request failed with HTTP ${status}.`;
}

export function createOverviewApi(): OverviewApi {
	return {
		async getState(): Promise<StateResponse> {
			const { data, error, response } = await api.GET('/api/v1/state');
			if (error || !response.ok || !data) throw new Error(problemMessage(error, response.status));
			return data;
		},

		async listSnapshots(repoID: string): Promise<components['schemas']['SnapshotResponse'][]> {
			const { data, error, response } = await api.GET('/api/v1/repos/{repoID}/snapshots', {
				params: { path: { repoID } }
			});
			if (error || !response.ok || !data) throw new Error(problemMessage(error, response.status));
			return data.snapshots ?? [];
		}
	};
}
