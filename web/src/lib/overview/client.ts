import { api } from '$lib/api/client';
import type { ActivityRunItem } from '$lib/runs/activity';
import type { OverviewApi, StateResponse } from './flow';
import type { components } from '$lib/api/schema';

type ErrorModel = components['schemas']['ErrorModel'];

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	return problem?.detail || problem?.title || `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: { data?: T; error?: unknown; response: Response }): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new Error(problemMessage(result.error, result.response.status));
	}
	return result.data;
}

export function createOverviewApi(): OverviewApi {
	return {
		async getState(): Promise<StateResponse> {
			return unwrap(await api.GET('/api/v1/state'));
		},

		async listRecentActivity(): Promise<ActivityRunItem[]> {
			const data = unwrap(
				await api.GET('/api/v1/activity/runs', {
					params: { query: { page: '1', page_size: '5' } }
				})
			);
			return data.items ?? [];
		},

		async resumeAll(): Promise<{ paused: boolean; affected_count: number }> {
			const data = unwrap(await api.POST('/api/v1/backups/resume-all'));
			return { paused: Boolean(data.paused), affected_count: data.affected_count };
		}
	};
}
