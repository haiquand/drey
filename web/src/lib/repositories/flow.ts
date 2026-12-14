import type { components } from '$lib/api/schema';

export type Repository = components['schemas']['RepositoryResponse'];
export type RepoToken = components['schemas']['TokenResponse'];
export type CreateRepositoryRequest = components['schemas']['CreateRepositoryRequest'];
export type UpdateRepositoryRequest = components['schemas']['UpdateRepositoryRequest'];
export type CreateTokenRequest = components['schemas']['CreateTokenRequest'];
export type ValidateRepositoryPathRequest = components['schemas']['ValidateRepositoryPathRequest'];
export type ValidateRepositoryPathResponse = components['schemas']['ValidateRepositoryPathResponse'];

export type RepositoryType = 'local' | 'rest';
export type RepositoryOrigin = 'init' | 'attach';

/** The API always returns this value instead of the stored repository password. */
export const MASKED_PASSWORD = '***';

export interface RepositoryFormValues {
	name: string;
	type: RepositoryType;
	location: string;
	origin: RepositoryOrigin;
	password: string;
	managedBy: string;
}

export interface TokenCreation {
	/** Token metadata safe for the list and for keeping in component state. */
	token: RepoToken;
	/** Plaintext exists only in this return value and is never stored in state. */
	plaintext: string;
}

export interface RepositoryApi {
	listRepositories(): Promise<Repository[]>;
	createRepository(input: CreateRepositoryRequest): Promise<Repository>;
	updateRepository(id: string, input: UpdateRepositoryRequest): Promise<Repository>;
	deleteRepository(id: string): Promise<void>;
	listTokens(repoId: string): Promise<RepoToken[]>;
	createToken(repoId: string, input: CreateTokenRequest): Promise<TokenCreation>;
	revokeToken(repoId: string, tokenId: string): Promise<void>;
	validatePath(input: ValidateRepositoryPathRequest): Promise<ValidateRepositoryPathResponse>;
}

export interface RepositoriesState {
	loading: boolean;
	error: string | null;
	repositories: Repository[];
	selectedId: string | null;
	tokens: RepoToken[];
	tokensLoading: boolean;
	tokensError: string | null;
	mutating: boolean;
	tokenMutating: boolean;
}

export function createRepositoriesState(): RepositoriesState {
	return {
		loading: false,
		error: null,
		repositories: [],
		selectedId: null,
		tokens: [],
		tokensLoading: false,
		tokensError: null,
		mutating: false,
		tokenMutating: false
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

/** Defensive masking: never trust the API not to return a password. */
export function sanitizeRepository(repository: Repository): Repository {
	return { ...repository, password: MASKED_PASSWORD };
}

/**
 * Keep only token display metadata. The optional plaintext `token` field must
 * never end up in reactive state, storage, or a persisted cache.
 */
export function sanitizeToken(token: RepoToken): RepoToken {
	return {
		id: token.id,
		repo_id: token.repo_id,
		name: token.name,
		prefix: token.prefix,
		fingerprint: token.fingerprint,
		masked: token.masked,
		append_only: token.append_only,
		created_at: token.created_at,
		revoked_at: token.revoked_at
	};
}

export function tokenMasked(token: RepoToken): string {
	return token.masked || (token.prefix ? `${token.prefix}…` : MASKED_PASSWORD);
}

export function selectedRepository(state: RepositoriesState): Repository | undefined {
	return state.repositories.find((repository) => repository.id === state.selectedId);
}

function sortRepositories(repositories: Repository[]): Repository[] {
	return [...repositories].sort((left, right) => left.name.localeCompare(right.name));
}

/** Builds the locked init path from the control plane default repo directory. */
export function defaultInitLocation(defaultRepoDir: string, name: string): string {
	const dir = defaultRepoDir.trim().replace(/\/+$/, '');
	const folder = name.trim().replace(/^\/+/, '');
	if (!dir) return '';
	if (!folder) return '';
	return `${dir}/${folder}`;
}

export function suggestRepositoryNameFromPath(path: string): string {
	const cleaned = path.trim().replace(/[\\/]+$/, '');
	const index = Math.max(cleaned.lastIndexOf('/'), cleaned.lastIndexOf('\\'));
	const base = index >= 0 ? cleaned.slice(index + 1) : cleaned;
	return base === '.' || base === '..' ? '' : base;
}

/** Generates a high-entropy password suitable for a restic repository. */
export function generateStrongPassword(length = 28): string {
	const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%*-_+=';
	const size = Math.max(16, Math.min(96, Math.trunc(length)));
	const random = new Uint32Array(size);
	if (typeof globalThis.crypto?.getRandomValues === 'function') {
		globalThis.crypto.getRandomValues(random);
	} else {
		for (let index = 0; index < size; index += 1) {
			random[index] = Math.floor(Math.random() * 0xffffffff);
		}
	}
	let password = '';
	for (const value of random) password += alphabet[value % alphabet.length];
	return password;
}

export function toCreateRepositoryRequest(form: RepositoryFormValues): CreateRepositoryRequest {
	const managedBy = form.managedBy.trim();
	return {
		name: form.name.trim(),
		type: form.type,
		location: form.location.trim(),
		origin: form.origin,
		password: form.password,
		...(managedBy ? { managed_by: managedBy } : {})
	};
}

export function toUpdateRepositoryRequest(form: RepositoryFormValues): UpdateRepositoryRequest {
	const managedBy = form.managedBy.trim();
	return {
		name: form.name.trim(),
		location: form.location.trim(),
		...(managedBy ? { managed_by: managedBy } : {}),
		// An empty password field means "keep the current password".
		...(form.password.trim() !== '' ? { password: form.password } : {})
	};
}

export async function loadRepositories(state: RepositoriesState, api: RepositoryApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const repositories = sortRepositories((await api.listRepositories()).map(sanitizeRepository));
		state.repositories = repositories;
		const stillSelected = repositories.some((repository) => repository.id === state.selectedId);
		if (stillSelected && state.selectedId) {
			await loadTokens(state, api, state.selectedId);
			return;
		}
		state.selectedId = repositories[0]?.id ?? null;
		state.tokens = [];
		state.tokensError = null;
		if (state.selectedId) await loadTokens(state, api, state.selectedId);
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function selectRepository(state: RepositoriesState, api: RepositoryApi, id: string): Promise<void> {
	if (state.selectedId === id) return;
	state.selectedId = id;
	state.tokens = [];
	state.tokensError = null;
	await loadTokens(state, api, id);
}

export async function loadTokens(
	state: RepositoriesState,
	api: RepositoryApi,
	repoId = state.selectedId
): Promise<void> {
	if (!repoId) {
		state.tokens = [];
		state.tokensError = null;
		return;
	}
	state.tokensLoading = true;
	state.tokensError = null;
	try {
		const tokens = (await api.listTokens(repoId)).map(sanitizeToken);
		if (state.selectedId === repoId) state.tokens = tokens;
	} catch (error) {
		if (state.selectedId === repoId) state.tokensError = describeError(error);
	} finally {
		state.tokensLoading = false;
	}
}

export async function createRepository(
	state: RepositoriesState,
	api: RepositoryApi,
	form: RepositoryFormValues
): Promise<Repository | null> {
	state.mutating = true;
	state.error = null;
	try {
		const created = sanitizeRepository(await api.createRepository(toCreateRepositoryRequest(form)));
		state.repositories = sortRepositories([...state.repositories, created]);
		state.selectedId = created.id;
		state.tokens = [];
		state.tokensError = null;
		await loadTokens(state, api, created.id);
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateRepository(
	state: RepositoriesState,
	api: RepositoryApi,
	form: RepositoryFormValues,
	repositoryId = state.selectedId
): Promise<Repository | null> {
	if (!repositoryId) {
		state.error = 'Select a repository before editing it.';
		return null;
	}
	state.mutating = true;
	state.error = null;
	try {
		const updated = sanitizeRepository(
			await api.updateRepository(repositoryId, toUpdateRepositoryRequest(form))
		);
		state.repositories = sortRepositories(
			state.repositories.map((repository) => (repository.id === repositoryId ? updated : repository))
		);
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteRepository(
	state: RepositoriesState,
	api: RepositoryApi,
	repositoryId = state.selectedId
): Promise<boolean> {
	if (!repositoryId) {
		state.error = 'Select a repository before deleting it.';
		return false;
	}
	state.mutating = true;
	state.error = null;
	try {
		await api.deleteRepository(repositoryId);
		state.repositories = state.repositories.filter((repository) => repository.id !== repositoryId);
		if (state.selectedId === repositoryId) {
			state.selectedId = state.repositories[0]?.id ?? null;
			state.tokens = [];
			state.tokensError = null;
			if (state.selectedId) await loadTokens(state, api, state.selectedId);
		}
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function createToken(
	state: RepositoriesState,
	api: RepositoryApi,
	input: { name: string; appendOnly: boolean }
): Promise<TokenCreation | null> {
	const repoId = state.selectedId;
	if (!repoId) {
		state.tokensError = 'Select a repository before creating a token.';
		return null;
	}
	state.tokenMutating = true;
	state.tokensError = null;
	try {
		const created = await api.createToken(repoId, {
			name: input.name.trim(),
			append_only: input.appendOnly
		});
		const safeToken = sanitizeToken(created.token);
		state.tokens = [safeToken, ...state.tokens.filter((token) => token.id !== safeToken.id)];
		return { token: safeToken, plaintext: created.plaintext };
	} catch (error) {
		state.tokensError = describeError(error);
		return null;
	} finally {
		state.tokenMutating = false;
	}
}

export async function revokeToken(
	state: RepositoriesState,
	api: RepositoryApi,
	tokenId: string
): Promise<boolean> {
	const repoId = state.selectedId;
	if (!repoId) {
		state.tokensError = 'Select a repository before revoking a token.';
		return false;
	}
	state.tokenMutating = true;
	state.tokensError = null;
	try {
		await api.revokeToken(repoId, tokenId);
		const revokedAt = new Date().toISOString();
		state.tokens = state.tokens.map((token) =>
			token.id === tokenId ? { ...sanitizeToken(token), revoked_at: revokedAt } : token
		);
		return true;
	} catch (error) {
		state.tokensError = describeError(error);
		return false;
	} finally {
		state.tokenMutating = false;
	}
}
