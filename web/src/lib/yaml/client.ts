import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	EntityYamlApi,
	EntityYamlKind,
	YamlApplyResponse,
	YamlPlanResponse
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

function confirmationBody(confirmRepoName?: string): { confirm_repo_name?: string } {
	const trimmed = confirmRepoName?.trim();
	return trimmed ? { confirm_repo_name: trimmed } : {};
}

/** Typed OpenAPI adapter for declarative entity and bundle YAML endpoints. */
export function createEntityYamlApi(): EntityYamlApi {
	return {
		async getEntityYaml(kind: EntityYamlKind, id: string): Promise<string> {
			switch (kind) {
				case 'repos': {
					const data = unwrap(
						await api.GET('/api/v1/repos/{id}/yaml', { params: { path: { id } } })
					);
					return data.yaml;
				}
				case 'sources': {
					const data = unwrap(
						await api.GET('/api/v1/sources/{id}/yaml', { params: { path: { id } } })
					);
					return data.yaml;
				}
				case 'backups': {
					const data = unwrap(
						await api.GET('/api/v1/backups/{id}/yaml', { params: { path: { id } } })
					);
					return data.yaml;
				}
				case 'hooks': {
					const data = unwrap(
						await api.GET('/api/v1/hooks/{id}/yaml', { params: { path: { id } } })
					);
					return data.yaml;
				}
			}
		},

		async importEntityYaml(
			kind: EntityYamlKind,
			yaml: string,
			confirmRepoName?: string
		): Promise<void> {
			const body = { yaml, ...confirmationBody(confirmRepoName) };
			switch (kind) {
				case 'repos':
					ensureOk(await api.POST('/api/v1/repos/yaml', { body }));
					return;
				case 'sources':
					ensureOk(await api.POST('/api/v1/sources/yaml', { body }));
					return;
				case 'backups':
					ensureOk(await api.POST('/api/v1/backups/yaml', { body }));
					return;
				case 'hooks':
					ensureOk(await api.POST('/api/v1/hooks/yaml', { body }));
					return;
			}
		},

		async updateEntityYaml(
			kind: EntityYamlKind,
			id: string,
			yaml: string,
			confirmRepoName?: string
		): Promise<void> {
			const body = { yaml, ...confirmationBody(confirmRepoName) };
			switch (kind) {
				case 'repos':
					ensureOk(
						await api.PUT('/api/v1/repos/{id}/yaml', { params: { path: { id } }, body })
					);
					return;
				case 'sources':
					ensureOk(
						await api.PUT('/api/v1/sources/{id}/yaml', { params: { path: { id } }, body })
					);
					return;
				case 'backups':
					ensureOk(
						await api.PUT('/api/v1/backups/{id}/yaml', { params: { path: { id } }, body })
					);
					return;
				case 'hooks':
					ensureOk(
						await api.PUT('/api/v1/hooks/{id}/yaml', { params: { path: { id } }, body })
					);
					return;
			}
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
