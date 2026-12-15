import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import {
	SourceApiError,
	type CreateSourceRequest,
	type FsTreeResponse,
	type Source,
	type SourcesApi,
	type UpdateSourceRequest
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
		throw new SourceApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new SourceApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
}

/** Typed OpenAPI adapter for Source CRUD and server-side directory browsing. */
export function createSourcesApi(): SourcesApi {
	return {
		async listSources(): Promise<Source[]> {
			const data = unwrap(await api.GET('/api/v1/sources'));
			return data.sources ?? [];
		},

		async createSource(input: CreateSourceRequest): Promise<Source> {
			return unwrap(await api.POST('/api/v1/sources', { body: input }));
		},

		async updateSource(id: string, input: UpdateSourceRequest): Promise<Source> {
			return unwrap(
				await api.PUT('/api/v1/sources/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteSource(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/sources/{id}', {
				params: { path: { id } }
			});
			ensureOk(result);
		},

		async browseTree(path?: string, includeFiles = false): Promise<FsTreeResponse> {
			const query: { path?: string; include_files?: boolean } = {};
			if (path) query.path = path;
			if (includeFiles) query.include_files = true;
			const data = unwrap(await api.GET('/api/v1/fs/tree', { params: { query } }));
			return {
				path: data.path,
				entries: data.entries ?? [],
				truncated: data.truncated
			};
		}
	};
}
