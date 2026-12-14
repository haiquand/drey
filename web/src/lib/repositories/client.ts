import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreateRepositoryRequest,
	CreateTokenRequest,
	RepoToken,
	Repository,
	RepositoryApi,
	TokenCreation,
	UpdateRepositoryRequest,
	ValidateRepositoryPathRequest,
	ValidateRepositoryPathResponse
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

/** Typed OpenAPI adapter used by the repositories store and its unit tests. */
export function createRepositoriesApi(): RepositoryApi {
	return {
		async listRepositories(): Promise<Repository[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return data.repositories ?? [];
		},

		async createRepository(input: CreateRepositoryRequest): Promise<Repository> {
			return unwrap(await api.POST('/api/v1/repos', { body: input }));
		},

		async updateRepository(id: string, input: UpdateRepositoryRequest): Promise<Repository> {
			return unwrap(
				await api.PATCH('/api/v1/repos/{repoID}', {
					params: { path: { repoID: id } },
					body: input
				})
			);
		},

		async deleteRepository(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/repos/{repoID}', {
				params: { path: { repoID: id } }
			});
			ensureOk(result);
		},

		async listTokens(repoId: string): Promise<RepoToken[]> {
			const data = unwrap(
				await api.GET('/api/v1/repos/{repoID}/tokens', {
					params: { path: { repoID: repoId } }
				})
			);
			return data.tokens ?? [];
		},

		async createToken(repoId: string, input: CreateTokenRequest): Promise<TokenCreation> {
			const data = unwrap(
				await api.POST('/api/v1/repos/{repoID}/tokens', {
					params: { path: { repoID: repoId } },
					body: input
				})
			);
			const { token: plaintext, ...metadata } = data;
			if (!plaintext) {
				throw new Error('The control plane did not return the one-time token.');
			}
			return { token: metadata as RepoToken, plaintext };
		},

		async revokeToken(repoId: string, tokenId: string): Promise<void> {
			const result = await api.DELETE('/api/v1/repos/{repoID}/tokens/{tokenID}', {
				params: { path: { repoID: repoId, tokenID: tokenId } }
			});
			ensureOk(result);
		},

		async validatePath(input: ValidateRepositoryPathRequest): Promise<ValidateRepositoryPathResponse> {
			return unwrap(await api.POST('/api/v1/repos/validate-path', { body: input }));
		}
	};
}
