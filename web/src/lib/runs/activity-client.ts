import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	ActivityApi,
	ActivityRunFilter,
	ActivityRunPage,
	AuditPage,
	AuditQuery
} from './activity';

type ErrorModel = components['schemas']['ErrorModel'];

interface ApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

export class ActivityApiError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'ActivityApiError';
		this.status = status;
	}
}

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	if (problem && typeof problem === 'object') {
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	if (status === 401) return 'Your session is no longer valid. Sign in again.';
	return `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new ActivityApiError(problemMessage(result.error, result.response.status), result.response.status);
	}
	return result.data;
}

export function createActivityApi(): ActivityApi {
	return {
		async listRuns(filter: ActivityRunFilter): Promise<ActivityRunPage> {
			const query: {
				kind: string;
				status: string;
				q?: string;
				page: string;
				page_size: string;
			} = {
				kind: filter.kind,
				status: filter.status,
				page: String(Math.max(1, Math.trunc(filter.page))),
				page_size: String(Math.max(1, Math.trunc(filter.pageSize)))
			};
			const search = filter.q.trim();
			if (search) query.q = search;
			const data = unwrap(await api.GET('/api/v1/activity/runs', { params: { query } }));
			return {
				items: data.items ?? [],
				total: data.total,
				page: data.page,
				page_size: data.page_size
			};
		},

		async cancelRun(id: string): Promise<unknown> {
			return unwrap(
				await api.POST('/api/v1/runs/{runID}/cancel', {
					params: { path: { runID: id } }
				})
			);
		},

		async cancelJobRun(id: string): Promise<unknown> {
			return unwrap(
				await api.POST('/api/v1/job-runs/{id}/cancel', {
					params: { path: { id } }
				})
			);
		},

		async getRunLog(id: string) {
			return unwrap(
				await api.GET('/api/v1/runs/{runID}/log', {
					params: { path: { runID: id } }
				})
			);
		},

		async listAudits(query: AuditQuery): Promise<AuditPage> {
			const params: {
				limit: string;
				offset: string;
				resource_type?: string;
				resource_types?: string;
				q?: string;
			} = {
				limit: String(Math.max(1, Math.trunc(query.limit))),
				offset: String(Math.max(0, Math.trunc(query.offset)))
			};
			if (query.resource_type) params.resource_type = query.resource_type;
			if (query.resource_types && query.resource_types.length > 0) {
				params.resource_types = query.resource_types.join(',');
			}
			const search = (query.q ?? '').trim();
			if (search) params.q = search;
			const data = unwrap(await api.GET('/api/v1/audits', { params: { query: params } }));
			return {
				audits: data.audits ?? [],
				total: data.total
			};
		}
	};
}
