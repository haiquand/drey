import type { components } from '$lib/api/schema';

type SchemaRepository = components['schemas']['RepositoryResponse'];
type SchemaToken = components['schemas']['TokenResponse'];
type SchemaValidatePathRequest = components['schemas']['ValidateRepositoryPathRequest'];
type SchemaValidatePathResponse = components['schemas']['ValidateRepositoryPathResponse'];

export type RepositoryType = 'local' | 'rest';
export type RepositoryOrigin = 'init' | 'attach';
export type RepositoryLastStatus = 'never_checked' | 'healthy' | 'unreachable';

export interface Repository extends Omit<SchemaRepository, 'type' | 'origin' | 'last_checked_at'> {
	type: RepositoryType | string;
	origin: RepositoryOrigin | string;
	rest_auth_enabled?: boolean;
	rest_username?: string;
	used_bytes?: number;
	snapshot_count?: number;
	last_status?: RepositoryLastStatus;
	last_error?: string;
	last_checked_at?: string | null;
}

export interface RepoToken extends Omit<SchemaToken, 'masked'> {
	masked: string;
	last_used_at?: string;
}

export interface CreateRepositoryRequest {
	name: string;
	type: RepositoryType | string;
	location: string;
	origin: RepositoryOrigin | string;
	password: string;
	copy_chunker_params_from?: string;
	managed_by?: string;
	rest_auth_enabled?: boolean;
	rest_username?: string;
	rest_password?: string;
}

export interface CopyRepositoryRequest {
	from_repo: string;
	tags?: string[];
	hosts?: string[];
	paths?: string[];
	snapshot_ids?: string[];
}

export interface CopyRepositoryResult extends RepositoryRunSummary {
	copied_snapshots: number;
	snapshot_ids?: string[];
}

export interface UpdateRepositoryRequest {
	name?: string;
	location?: string;
	password?: string;
	managed_by?: string;
	rest_auth_enabled?: boolean;
	rest_username?: string;
	rest_password?: string;
}

export type ValidateRepositoryPathRequest = SchemaValidatePathRequest;
export type ValidateRepositoryPathResponse = SchemaValidatePathResponse;

export interface TokenCreation {
	token: RepoToken;
	/** Plaintext exists only in this return value and is never stored in state. */
	plaintext: string;
}

export interface RepoBackupRef {
	id: string;
	name: string;
	status?: string;
	repo_id: string;
}

export interface AgentGrantRef {
	id: string;
	agent_id: string;
	agent_name?: string;
	repo_id: string;
	permission: string;
}

export interface RepositoryRunSummary {
	id: string;
	status: string;
	exit_code?: number;
	error?: string;
	operation?: string;
	started_at?: string;
	finished_at?: string;
	cancelable?: boolean;
}

export interface RepositoryRunLog {
	run_id: string;
	available: boolean;
	content: string;
	size_bytes: number;
}

export interface RepositoryUnlockResult {
	status: string;
	exit_code: number;
	output?: string;
}

export interface RepositoryApi {
	listRepositories(): Promise<Repository[]>;
	getRepository(id: string): Promise<Repository>;
	getDefaultRepoDir(): Promise<string>;
	createRepository(input: CreateRepositoryRequest): Promise<Repository>;
	updateRepository(id: string, input: UpdateRepositoryRequest): Promise<Repository>;
	deleteRepository(id: string): Promise<void>;
	listTokens(repoId: string): Promise<RepoToken[]>;
	createToken(repoId: string, input: { name: string }): Promise<TokenCreation>;
	revokeToken(repoId: string, tokenId: string): Promise<void>;
	validatePath(input: ValidateRepositoryPathRequest): Promise<ValidateRepositoryPathResponse>;
	checkRepository(repoId: string, subset?: string): Promise<RepositoryRunSummary>;
	copyRepository?(repoId: string, input: CopyRepositoryRequest): Promise<CopyRepositoryResult>;
	unlockRepository(repoId: string, removeAll?: boolean): Promise<RepositoryUnlockResult>;
	getMaintenanceLog(repoId: string): Promise<RepositoryRunLog>;
	listBackups(repoId?: string): Promise<RepoBackupRef[]>;
	listGrants(repoId: string): Promise<AgentGrantRef[]>;
}

export const MASKED_PASSWORD = '***';
export const DEFAULT_REPO_DIR = '/var/lib/drey/restic-repos';

export class RepositoryApiError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'RepositoryApiError';
		this.status = status;
	}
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
	if (error && typeof error === 'object') {
		const problem = error as { detail?: unknown; title?: unknown };
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	return 'The request failed. Check the connection and try again.';
}

/** Normalizes optional frozen-contract fields with explicit defaults. */
export function normalizeRepository(repository: Repository): Repository {
	return {
		...repository,
		rest_auth_enabled: Boolean(repository.rest_auth_enabled),
		rest_username: repository.rest_username ?? '',
		used_bytes: repository.used_bytes ?? 0,
		snapshot_count: repository.snapshot_count ?? 0,
		last_status: repository.last_status ?? 'never_checked',
		last_error: repository.last_error ?? '',
		last_checked_at: repository.last_checked_at ?? null
	};
}

/** Defensive masking: never trust the API not to return a password. */
export function sanitizeRepository(repository: Repository): Repository {
	return { ...normalizeRepository(repository), password: MASKED_PASSWORD };
}

/** Keep only token display metadata; strips any one-time plaintext. */
export function sanitizeToken(token: RepoToken): RepoToken {
	const safe: RepoToken = {
		id: token.id,
		repo_id: token.repo_id,
		name: token.name,
		prefix: token.prefix,
		fingerprint: token.fingerprint,
		masked: token.masked,
		append_only: true,
		created_at: token.created_at,
		revoked_at: token.revoked_at
	};
	if (typeof token.last_used_at === 'string' && token.last_used_at.trim() !== '') {
		safe.last_used_at = token.last_used_at;
	}
	return safe;
}

export function tokenMasked(token: Pick<RepoToken, 'masked' | 'prefix'>): string {
	return token.masked || (token.prefix ? `${token.prefix}••••` : MASKED_PASSWORD);
}

export function activeTokens(tokens: readonly RepoToken[]): RepoToken[] {
	return tokens.filter((token) => !token.revoked_at);
}

export function selectedRepository(state: RepositoriesState): Repository | undefined {
	return state.repositories.find((repository) => repository.id === state.selectedId);
}

function sortRepositories(repositories: Repository[]): Repository[] {
	return [...repositories].sort((left, right) => left.name.localeCompare(right.name));
}

/** Builds a default local init path from the server repo directory. */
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

/** Generates a high-entropy password (default 20 chars, mixed classes). */
export function generateStrongPassword(length = 20): string {
	const upper = 'ABCDEFGHJKLMNPQRSTUVWXYZ';
	const lower = 'abcdefghijkmnopqrstuvwxyz';
	const digits = '23456789';
	const symbols = '!@#$%^&*-_+=';
	const all = upper + lower + digits + symbols;
	const size = Math.max(8, Math.min(96, Math.trunc(length)));
	const random = new Uint32Array(size);
	if (typeof globalThis.crypto?.getRandomValues === 'function') {
		globalThis.crypto.getRandomValues(random);
	} else {
		for (let index = 0; index < size; index += 1) {
			random[index] = Math.floor(Math.random() * 0xffffffff);
		}
	}
	const chars = [
		upper[random[0] % upper.length],
		lower[random[1] % lower.length],
		digits[random[2] % digits.length],
		symbols[random[3] % symbols.length]
	];
	for (let index = 4; index < size; index += 1) {
		chars.push(all[random[index] % all.length]);
	}
	for (let index = chars.length - 1; index > 0; index -= 1) {
		const swap = random[index] % (index + 1);
		[chars[index], chars[swap]] = [chars[swap], chars[index]];
	}
	return chars.join('');
}

export interface RepositoryDraft {
	name: string;
	type: RepositoryType;
	origin: RepositoryOrigin;
	location: string;
	customPath: boolean;
	password: string;
	confirmPassword: string;
	restAuthEnabled: boolean;
	restUsername: string;
	restPassword: string;
	copyChunkerParamsFrom: string;
	managedBy: string;
}

export interface RepositoryFormValues {
	name: string;
	type: RepositoryType;
	location: string;
	origin: RepositoryOrigin;
	password: string;
	copyChunkerParamsFrom?: string;
	managedBy: string;
	restAuthEnabled?: boolean;
	restUsername?: string;
	restPassword?: string;
}

export function emptyRepositoryDraft(): RepositoryDraft {
	return {
		name: '',
		type: 'local',
		origin: 'init',
		location: '',
		customPath: false,
		password: '',
		confirmPassword: '',
		restAuthEnabled: false,
		restUsername: '',
		restPassword: '',
		copyChunkerParamsFrom: '',
		managedBy: 'ui'
	};
}

export function repositoryToDraft(repository: Repository): RepositoryDraft {
	const normalized = normalizeRepository(repository);
	return {
		name: normalized.name,
		type: normalized.type === 'rest' ? 'rest' : 'local',
		origin: normalized.origin === 'attach' ? 'attach' : 'init',
		location: normalized.location,
		customPath: true,
		password: '',
		confirmPassword: '',
		restAuthEnabled: Boolean(normalized.rest_auth_enabled),
		restUsername: normalized.rest_username ?? '',
		restPassword: '',
		copyChunkerParamsFrom: '',
		managedBy: normalized.managed_by ?? 'ui'
	};
}

export function cloneRepositoryDraft(draft: RepositoryDraft): RepositoryDraft {
	return { ...draft };
}

export function isRepositoryDraftDirty(draft: RepositoryDraft, initial: RepositoryDraft): boolean {
	return (
		draft.name !== initial.name ||
		draft.type !== initial.type ||
		draft.origin !== initial.origin ||
		draft.location !== initial.location ||
		draft.customPath !== initial.customPath ||
		draft.password !== initial.password ||
		draft.confirmPassword !== initial.confirmPassword ||
		draft.restAuthEnabled !== initial.restAuthEnabled ||
		draft.restUsername !== initial.restUsername ||
		draft.restPassword !== initial.restPassword ||
		draft.copyChunkerParamsFrom !== initial.copyChunkerParamsFrom ||
		draft.managedBy !== initial.managedBy
	);
}

export type RepositoryNameCode = 'required' | 'duplicate' | null;

export function validateRepositoryName(
	name: string,
	repositories: readonly Pick<Repository, 'id' | 'name'>[],
	selfId?: string | null
): RepositoryNameCode {
	const trimmed = name.trim();
	if (!trimmed) return 'required';
	const duplicate = repositories.some(
		(repo) =>
			repo.id !== selfId && repo.name.trim().toLowerCase() === trimmed.toLowerCase()
	);
	return duplicate ? 'duplicate' : null;
}

export function locationHasEmbeddedCredentials(location: string): boolean {
	const trimmed = location.trim();
	const restMatch = /^rest:(https?:\/\/)([^/]+)/i.exec(trimmed);
	const httpMatch = /^(https?:\/\/)([^/]+)/i.exec(trimmed);
	const authority = (restMatch?.[2] ?? httpMatch?.[2] ?? '').trim();
	return authority.includes('@');
}

export interface PathValidationState {
	loading: boolean;
	error: boolean;
	result: ValidateRepositoryPathResponse | null;
}

export type RepositoryDraftHint =
	| 'nameRequired'
	| 'nameDuplicate'
	| 'locationRequired'
	| 'locationCredentials'
	| 'validating'
	| 'pathInvalid'
	| 'authIncomplete'
	| 'passwordRequired'
	| 'passwordMismatch'
	| 'ready';

export interface RepositoryDraftValidation {
	valid: boolean;
	hint: RepositoryDraftHint;
	restAuthError: string | null;
	passwordError: string | null;
}

export function isPathValidForOrigin(
	result: ValidateRepositoryPathResponse | null,
	origin: RepositoryOrigin
): boolean {
	if (!result) return true;
	return origin === 'init' ? Boolean(result.valid_for_init) : Boolean(result.valid_for_attach);
}

export function validateRepositoryDraft(
	draft: RepositoryDraft,
	options: {
		mode: 'new' | 'config';
		repositories: readonly Pick<Repository, 'id' | 'name'>[];
		selfId?: string | null;
		path?: PathValidationState;
	}
): RepositoryDraftValidation {
	const isNew = options.mode === 'new';
	const nameCode = validateRepositoryName(draft.name, options.repositories, options.selfId);
	const pathState = options.path ?? { loading: false, error: false, result: null };
	const restAuthIncomplete =
		draft.type === 'rest' &&
		draft.restAuthEnabled &&
		(!draft.restUsername.trim() || (isNew && !draft.restPassword.trim()));
	const passwordError = isNew
		? !draft.password.trim()
			? 'required'
			: draft.password !== draft.confirmPassword
				? 'mismatch'
				: null
		: draft.password !== draft.confirmPassword
			? 'mismatch'
			: null;
	if (nameCode === 'required') {
		return { valid: false, hint: 'nameRequired', restAuthError: null, passwordError };
	}
	if (nameCode === 'duplicate') {
		return { valid: false, hint: 'nameDuplicate', restAuthError: null, passwordError };
	}
	if (!draft.location.trim()) {
		return { valid: false, hint: 'locationRequired', restAuthError: null, passwordError };
	}
	if (draft.type === 'rest' && locationHasEmbeddedCredentials(draft.location)) {
		return { valid: false, hint: 'locationCredentials', restAuthError: null, passwordError };
	}
	if (isNew && draft.type === 'local') {
		if (pathState.loading) {
			return { valid: false, hint: 'validating', restAuthError: null, passwordError };
		}
		if (pathState.error) {
			return { valid: false, hint: 'pathInvalid', restAuthError: null, passwordError };
		}
		if (pathState.result && !isPathValidForOrigin(pathState.result, draft.origin)) {
			return { valid: false, hint: 'pathInvalid', restAuthError: null, passwordError };
		}
	}
	if (restAuthIncomplete) {
		return { valid: false, hint: 'authIncomplete', restAuthError: 'auth', passwordError };
	}
	if (passwordError === 'required') {
		return { valid: false, hint: 'passwordRequired', restAuthError: null, passwordError };
	}
	if (passwordError === 'mismatch') {
		return { valid: false, hint: 'passwordMismatch', restAuthError: null, passwordError };
	}
	return { valid: true, hint: 'ready', restAuthError: null, passwordError: null };
}

export function toCreateRepositoryRequest(
	form: RepositoryFormValues | RepositoryDraft
): CreateRepositoryRequest {
	const managedBy = form.managedBy.trim();
	const copyFrom = (form.copyChunkerParamsFrom ?? '').trim();
	const restAuthEnabled = Boolean(form.restAuthEnabled);
	const request: CreateRepositoryRequest = {
		name: form.name.trim(),
		type: form.type,
		location: form.location.trim(),
		origin: form.origin,
		password: form.password,
		...(form.origin === 'init' && copyFrom ? { copy_chunker_params_from: copyFrom } : {}),
		...(managedBy ? { managed_by: managedBy } : {})
	};
	if (form.type === 'rest') {
		request.rest_auth_enabled = restAuthEnabled;
		if (restAuthEnabled) {
			request.rest_username = (form.restUsername ?? '').trim();
			if (form.restPassword?.trim()) request.rest_password = form.restPassword;
		}
	}
	return request;
}

export function toUpdateRepositoryRequest(
	form: RepositoryFormValues | RepositoryDraft
): UpdateRepositoryRequest {
	const managedBy = form.managedBy.trim();
	const request: UpdateRepositoryRequest = {
		name: form.name.trim(),
		...(managedBy ? { managed_by: managedBy } : {}),
		...(form.password.trim() !== '' ? { password: form.password } : {})
	};
	// Local repository location is immutable after creation (locked in UI).
	if (form.type !== 'local') {
		request.location = form.location.trim();
	}
	if (form.type === 'rest') {
		const restAuthEnabled = Boolean(form.restAuthEnabled);
		request.rest_auth_enabled = restAuthEnabled;
		if (restAuthEnabled) {
			request.rest_username = (form.restUsername ?? '').trim();
			if (form.restPassword?.trim()) request.rest_password = form.restPassword;
		}
	}
	return request;
}

function formatYamlScalar(value: string): string {
	const trimmed = value.trim();
	if (!trimmed) return "''";
	if (/^[A-Za-z0-9_./:-]+$/.test(trimmed)) return trimmed;
	return `'${trimmed.replace(/'/g, "''")}'`;
}

/** Read-only canonical Repository YAML preview; passwords are always masked. */
export function repositoryToCanonicalYaml(
	draft: Pick<
		RepositoryDraft,
		'name' | 'type' | 'location' | 'restAuthEnabled' | 'restUsername'
	> & { copyChunkerParamsFrom?: string }
): string {
	const name = draft.name.trim() || 'untitled-repo';
	const location = draft.location.trim() || DEFAULT_REPO_DIR;
	const lines = [
		'version: 1',
		'repositories:',
		`  - name: ${formatYamlScalar(name)}`,
		`    type: ${draft.type}`,
		`    location: ${formatYamlScalar(location)}`,
		'    password: "REPLACE_WITH_PASSWORD"'
	];
	if (draft.copyChunkerParamsFrom?.trim()) {
		lines.push(`    copy_chunker_params_from: ${formatYamlScalar(draft.copyChunkerParamsFrom)}`);
	}
	if (draft.type === 'rest' && draft.restAuthEnabled) {
		lines.push('    rest_auth_enabled: true');
		lines.push(`    rest_username: ${formatYamlScalar(draft.restUsername.trim() || 'drey-sync')}`);
		lines.push('    rest_password: "REPLACE_WITH_PASSWORD"');
	}
	return `${lines.join('\n')}\n`;
}

export function resticCliSnippet(repoName: string, fullToken: string, origin = ''): string {
	const fallback = 'https://drey.local';
	const normalized = origin.trim() && origin.trim() !== 'null' && !origin.trim().startsWith('file:')
		? origin.trim().replace(/\/+$/, '')
		: fallback;
	return [
		`export RESTIC_REPOSITORY="rest:${normalized}/rest/${repoName}/"`,
		`export RESTIC_REST_USERNAME="drey"`,
		`export RESTIC_REST_PASSWORD="${fullToken}"`,
		`export RESTIC_PASSWORD="<your-repo-password>"`
	].join('\n');
}

/** Derives the dynamic delete cascade warning payload for a repository. */
/** Deletion is blocked whenever any Backup still references the repository. */
export function canDeleteRepository(linkedBackupCount: number): boolean {
	return linkedBackupCount <= 0;
}

export function isDeleteConfirmBlocked(options: {
	matches: boolean;
	busy: boolean;
	loadingCascade: boolean;
	linkedBackupCount: number;
}): boolean {
	return (
		options.busy ||
		options.loadingCascade ||
		!options.matches ||
		!canDeleteRepository(options.linkedBackupCount)
	);
}

export function deriveDeleteCascade(
	tokens: readonly RepoToken[],
	grants: readonly AgentGrantRef[],
	repoId?: string
): { tokens: RepoToken[]; grants: AgentGrantRef[] } {
	return {
		tokens: activeTokens(tokens).filter((token) => !repoId || token.repo_id === repoId),
		grants: grants.filter((grant) => !repoId || grant.repo_id === repoId)
	};
}

export function cascadeTokenNames(cascade: { tokens: readonly RepoToken[] }): string[] {
	return cascade.tokens.map((token) => token.name);
}

export function cascadeGrantNames(cascade: { grants: readonly AgentGrantRef[] }): string[] {
	return cascade.grants.map((grant) => grant.agent_name?.trim() || grant.agent_id);
}

export function repositoryLastStatusLabelKey(status: RepositoryLastStatus | undefined): string {
	if (status === 'healthy') return 'repositories.status.healthy';
	if (status === 'unreachable') return 'repositories.status.unreachable';
	return 'repositories.status.neverChecked';
}

export async function loadRepositories(state: RepositoriesState, api: RepositoryApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const repositories = sortRepositories(
			(await api.listRepositories()).map((repository) =>
				sanitizeRepository(normalizeRepository(repository))
			)
		);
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

export async function selectRepository(
	state: RepositoriesState,
	api: RepositoryApi,
	id: string
): Promise<void> {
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
	form: RepositoryFormValues | RepositoryDraft
): Promise<Repository | null> {
	state.mutating = true;
	state.error = null;
	try {
		const created = sanitizeRepository(
			normalizeRepository(await api.createRepository(toCreateRepositoryRequest(form)))
		);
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
	form: RepositoryFormValues | RepositoryDraft,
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
			normalizeRepository(
				await api.updateRepository(repositoryId, toUpdateRepositoryRequest(form))
			)
		);
		state.repositories = sortRepositories(
			state.repositories.map((repository) =>
				repository.id === repositoryId ? updated : repository
			)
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
		state.repositories = state.repositories.filter(
			(repository) => repository.id !== repositoryId
		);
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
	input: { name: string }
): Promise<TokenCreation | null> {
	const repoId = state.selectedId;
	if (!repoId) {
		state.tokensError = 'Select a repository before creating a token.';
		return null;
	}
	state.tokenMutating = true;
	state.tokensError = null;
	try {
		const created = await api.createToken(repoId, { name: input.name.trim() });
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
