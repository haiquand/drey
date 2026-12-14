import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreateHookRequest,
	Hook,
	HookApi,
	HookTestResult,
	TransientHookTestRequest,
	UpdateHookRequest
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

/** Typed OpenAPI adapter for generic HTTP hooks. */
export function createHooksApi(): HookApi {
	return {
		async listHooks(): Promise<Hook[]> {
			const data = unwrap(await api.GET('/api/v1/hooks'));
			return data.hooks ?? [];
		},

		async createHook(input: CreateHookRequest): Promise<Hook> {
			return unwrap(await api.POST('/api/v1/hooks', { body: input }));
		},

		async updateHook(id: string, input: UpdateHookRequest): Promise<Hook> {
			return unwrap(
				await api.PUT('/api/v1/hooks/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteHook(id: string): Promise<void> {
			ensureOk(
				await api.DELETE('/api/v1/hooks/{id}', {
					params: { path: { id } }
				})
			);
		},

		async testHook(id: string): Promise<HookTestResult> {
			return unwrap(
				await api.POST('/api/v1/hooks/{id}/test', {
					params: { path: { id } }
				})
			);
		},

		async testHookConfig(input: TransientHookTestRequest): Promise<HookTestResult> {
			return unwrap(await api.POST('/api/v1/hooks/test', { body: input }));
		}
	};
}
