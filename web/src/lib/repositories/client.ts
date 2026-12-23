/**
 * Repositories client swap point.
 *
 * Wave 1B default factory returns the module-local mock implementation so all
 * pages/components work without Wave 1A's backend. Wave 2 replaces only this
 * factory body with the real OpenAPI adapter returning the same `RepositoryApi`
 * interface.
 */
import { createOpenApiRepositoriesApi } from './real';
import type { RepositoryApi } from './flow';

export type {
	AgentGrantRef,
	CreateRepositoryRequest,
	RepoBackupRef,
	RepoToken,
	Repository,
	RepositoryApi,
	RepositoryDraft,
	RepositoryFormValues,
	RepositoryLastStatus,
	RepositoryOrigin,
	RepositoryRunLog,
	RepositoryRunSummary,
	RepositoryType,
	RepositoryUnlockResult,
	TokenCreation,
	UpdateRepositoryRequest,
	ValidateRepositoryPathRequest,
	ValidateRepositoryPathResponse
} from './flow';

export function createRepositoriesApi(): RepositoryApi {
	return createOpenApiRepositoriesApi();
}
