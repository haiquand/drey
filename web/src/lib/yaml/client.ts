import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type { HookYamlApi, YamlApplyResponse, YamlPlanResponse } from './flow';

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

function confirmationBody(confirmRepoName?: string): { confirm_repo_name?: string } {
	const trimmed = confirmRepoName?.trim();
	return trimmed ? { confirm_repo_name: trimmed } : {};
}

/** Typed OpenAPI adapter for hook YAML and bundle plan/apply endpoints. */
export function createHookYamlApi(): HookYamlApi {
	return {
		async getHookYaml(id: string): Promise<string> {
			const data = unwrap(
				await api.GET('/api/v1/hooks/{id}/yaml', { params: { path: { id } } })
			);
			return data.yaml;
		},

		async importHookYaml(yaml: string, confirmRepoName?: string): Promise<void> {
			const body = { yaml, ...confirmationBody(confirmRepoName) };
			ensureOk(await api.POST('/api/v1/hooks/yaml', { body }));
		},

		async updateHookYaml(
			id: string,
			yaml: string,
			confirmRepoName?: string
		): Promise<void> {
			const body = { yaml, ...confirmationBody(confirmRepoName) };
			ensureOk(
				await api.PUT('/api/v1/hooks/{id}/yaml', { params: { path: { id } }, body })
			);
		},

		async formatYaml(yaml: string): Promise<string> {
			const data = unwrap(await api.POST('/api/v1/yaml/format', { body: { yaml } }));
			return data.yaml;
		},

		async planYaml(yaml: string): Promise<YamlPlanResponse> {
			return unwrap(await api.POST('/api/v1/yaml/plan', { body: { yaml } }));
		},

		async applyYaml(yaml: string, confirmRepoNames: string[] = []): Promise<YamlApplyResponse> {
			const names = confirmRepoNames.map((name) => name.trim()).filter(Boolean);
			return unwrap(
				await api.POST('/api/v1/yaml/apply', {
					body: {
						yaml,
						...(names.length > 0 ? { confirm_repo_names: names } : {})
					}
				})
			);
		},

		async getAllowInitNonemptyDir(): Promise<boolean> {
			const data = unwrap(await api.GET('/api/v1/state'));
			return Boolean(data.allow_init_nonempty_dir);
		}
	};
}
