import type { components } from '$lib/api/schema';
import { createLatestRequestGuard, type LatestRequestGuard } from '$lib/async/latest-request';
import type { Repository } from '$lib/backups/flow';
import type { BackupDisplayStatus } from '$lib/backups/v3/model';
import { i18n, translate, type Locale } from '$lib/i18n/index.svelte';
import type { MessageKey } from '$lib/i18n/en';

export type Agent = components['schemas']['AgentResponse'];
export type AgentGrant = components['schemas']['GrantResponse'];
export type CreateAgentRequest = components['schemas']['CreateAgentRequest'];
export type UpsertGrantRequest = components['schemas']['UpsertGrantRequest'];
type SchemaAgentDetail = components['schemas']['AgentDetailResponse'];
export type AgentBoundSource = components['schemas']['AgentBoundSourceResponse'];
export type AgentBoundBackup = components['schemas']['AgentBoundBackupResponse'];

/** Agent repository access is strictly locked to append-only at every layer. */
export type GrantPermission = 'append_only';
export const APPEND_ONLY_PERMISSION: GrantPermission = 'append_only';

export type AgentDetail = Omit<SchemaAgentDetail, 'bound_sources' | 'bound_backups'> & {
	bound_sources: AgentBoundSource[];
	bound_backups: AgentBoundBackup[];
};

export type AgentStatusKind = 'online' | 'offline' | 'waiting' | 'revoked';
export type AgentStatusLabelKey =
	| 'agents.status.online'
	| 'agents.status.offline'
	| 'agents.status.waiting'
	| 'agents.status.revoked';
export type AgentNameValidationCode = 'ok' | 'required' | 'invalid' | 'duplicate';
export type AgentNameErrorCode = Exclude<AgentNameValidationCode, 'ok'>;

export const AGENT_NAME_ERROR_KEYS: Record<AgentNameErrorCode, MessageKey> = {
	required: 'agents.validation.nameRequired',
	invalid: 'agents.validation.nameInvalid',
	duplicate: 'agents.validation.nameDuplicate'
};

/** Resolves a validation code through the shared i18n dictionary (zh/en symmetric). */
export function agentNameErrorMessage(
	code: AgentNameErrorCode,
	name = '',
	locale: Locale = i18n.locale
): string {
	return translate(locale, AGENT_NAME_ERROR_KEYS[code], { name: name.trim() });
}

export interface AgentTokenCreation {
	/** Sanitised agent metadata; never contains the one-time plaintext token. */
	agent: Agent;
	/** Plaintext token exists only in this return value and is never persisted. */
	token: string;
}

export interface DeleteAgentResult {
	ok: boolean;
	conflict: boolean;
	error: string | null;
}

export interface AgentApi {
	listAgents(): Promise<Agent[]>;
	getAgent(agentId: string): Promise<AgentDetail>;
	listRepositories(): Promise<Repository[]>;
	createAgent(input: CreateAgentRequest): Promise<AgentTokenCreation>;
	revokeAgent(id: string): Promise<Agent>;
	deleteAgent(id: string): Promise<void>;
	listGrants(agentId: string): Promise<AgentGrant[]>;
	upsertGrant(agentId: string, repoId: string, permission: GrantPermission): Promise<AgentGrant>;
	deleteGrant(agentId: string, repoId: string): Promise<void>;
}

export interface AgentDeleteBlockInfo {
	sourceCount: number;
	backupCount: number;
	total: number;
	sourceNames: string[];
	backupNames: string[];
}

export interface AgentsState {
	loading: boolean;
	error: string | null;
	agents: Agent[];
	repositories: Repository[];
	details: Record<string, AgentDetail>;
	mutating: boolean;
	grantsAgentId: string | null;
	grants: AgentGrant[];
	grantsLoading: boolean;
	grantsError: string | null;
	grantMutating: boolean;
	detailLoading: boolean;
	detailError: string | null;
	detailNotFound: boolean;
}

const grantsGuards = new WeakMap<AgentsState, LatestRequestGuard>();

function grantsGuardFor(state: AgentsState): LatestRequestGuard {
	let guard = grantsGuards.get(state);
	if (!guard) {
		guard = createLatestRequestGuard();
		grantsGuards.set(state, guard);
	}
	return guard;
}

function recomputeGrantedRepoCount(state: AgentsState, agentId: string): void {
	if (state.grantsAgentId !== agentId) return;
	const count = state.grants.filter((grant) => grant.agent_id === agentId).length;
	state.agents = state.agents.map((agent) =>
		agent.id === agentId ? { ...agent, granted_repo_count: count } : agent
	);
	const detail = state.details[agentId];
	if (detail) {
		state.details = {
			...state.details,
			[agentId]: { ...detail, granted_repo_count: count }
		};
	}
}

export function createAgentsState(): AgentsState {
	return {
		loading: false,
		error: null,
		agents: [],
		repositories: [],
		details: {},
		mutating: false,
		grantsAgentId: null,
		grants: [],
		grantsLoading: false,
		grantsError: null,
		grantMutating: false,
		detailLoading: false,
		detailError: null,
		detailNotFound: false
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

/** Extracts an HTTP status from adapter errors without coupling to the client module. */
export function errorStatus(error: unknown): number {
	if (!error || typeof error !== 'object') return 0;
	const raw = (error as { status?: unknown }).status;
	const status = typeof raw === 'number' ? raw : Number(raw);
	return Number.isFinite(status) ? status : 0;
}

/**
 * Defensive scrubbing: the create response is the only place the API returns a
 * plaintext token. List/detail state and persisted caches must never keep it.
 */
export function sanitizeAgent(agent: Agent): Agent {
	const safe: Agent = { ...agent };
	delete safe.token;
	return safe;
}

export function sanitizeAgentDetail(detail: AgentDetail): AgentDetail {
	const { token: _token, ...rest } = detail as AgentDetail & { token?: string };
	return {
		...rest,
		bound_sources: Array.isArray(detail.bound_sources)
			? detail.bound_sources.map((source) => ({ ...source }))
			: [],
		bound_backups: Array.isArray(detail.bound_backups)
			? detail.bound_backups.map((backup) => ({ ...backup }))
			: []
	};
}

export function sortAgents(agents: Agent[]): Agent[] {
	return [...agents].sort((left, right) => left.name.localeCompare(right.name));
}

export function agentStatusKind(
	agent: Pick<Agent, 'online' | 'revoked_at' | 'last_seen_at'>
): AgentStatusKind {
	if (agent.revoked_at) return 'revoked';
	if (agent.online) return 'online';
	if (!agent.last_seen_at) return 'waiting';
	return 'offline';
}

export function agentStatusMeta(
	agent: Pick<Agent, 'online' | 'revoked_at' | 'last_seen_at'>
): {
	kind: AgentStatusKind;
	label: 'Online' | 'Offline' | 'Waiting for first connection' | 'Revoked';
	labelKey: AgentStatusLabelKey;
	tone: 'success' | 'muted' | 'outline' | 'revoked';
} {
	const kind = agentStatusKind(agent);
	switch (kind) {
		case 'online':
			return {
				kind,
				label: 'Online',
				labelKey: 'agents.status.online',
				tone: 'success'
			};
		case 'waiting':
			return {
				kind,
				label: 'Waiting for first connection',
				labelKey: 'agents.status.waiting',
				tone: 'outline'
			};
		case 'revoked':
			return {
				kind,
				label: 'Revoked',
				labelKey: 'agents.status.revoked',
				tone: 'revoked'
			};
		default:
			return {
				kind,
				label: 'Offline',
				labelKey: 'agents.status.offline',
				tone: 'muted'
			};
	}
}

/** Masked token display in the unified `drey_ag_••••xxxx` form. */
export function agentTokenMask(agent: Pick<Agent, 'masked' | 'token_prefix'>): string {
	const raw = (agent.masked || agent.token_prefix || '').trim();
	const suffix = raw
		.replace(/^drey_ag_/i, '')
		.replace(/…$/u, '')
		.replace(/^•+$/u, '')
		.trim();
	return suffix ? `drey_ag_••••${suffix}` : 'drey_ag_••••';
}

export function agentPlatform(agent: Pick<Agent, 'os' | 'arch'>): string {
	return [agent.os.trim(), agent.arch.trim()].filter((part) => part !== '').join(' / ');
}

export function agentHostSummary(agent: Pick<Agent, 'hostname' | 'os' | 'arch' | 'version'>): string {
	const platform = [agent.os, agent.arch].filter((part) => part.trim() !== '').join('/');
	const parts = [agent.hostname.trim(), platform, agent.version.trim()].filter((part) => part !== '');
	return parts.length > 0 ? parts.join(' · ') : 'No host information yet';
}

export function hasAgentHostInfo(
	agent: Pick<Agent, 'hostname' | 'os' | 'arch' | 'version'>
): boolean {
	return [agent.hostname, agent.os, agent.arch, agent.version].some(
		(part) => part.trim() !== ''
	);
}

/**
 * Reports whether an Agent version differs from the Server version.
 * Returns false whenever either version is missing/blank so unknown versions
 * never trigger a noisy update pill.
 */
export function isAgentUpdateAvailable(
	agentVersion: string | null | undefined,
	serverVersion: string | null | undefined
): boolean {
	const agent = (agentVersion ?? '').trim();
	const server = (serverVersion ?? '').trim();
	if (!agent || !server) return false;
	return agent !== server;
}

/** Normalizes the server's advisory `missing_paths` hint from a bound source. */
export function sourceMissingPaths(
	source: Pick<AgentBoundSource, 'missing_paths'> | null | undefined
): string[] {
	const raw = source?.missing_paths;
	if (!Array.isArray(raw)) return [];
	return raw.filter((path): path is string => typeof path === 'string' && path.trim() !== '');
}

export function hasMissingSourcePaths(
	source: Pick<AgentBoundSource, 'missing_paths'> | null | undefined
): boolean {
	return sourceMissingPaths(source).length > 0;
}

/** Normalises the site root URL and strips an accidentally appended WS path. */
export function normalizeServerOrigin(origin: string): string {
	let value = origin.trim().replace(/\/+$/, '');
	value = value.replace(/\/api\/v1\/agents\/ws$/i, '');
	return value.replace(/\/+$/, '');
}

function shellSingleQuote(value: string): string {
	return `'${value.replace(/'/g, `'\\''`)}'`;
}

function startupTargets(origin: string, token: string): { server: string; token: string } {
	const server = normalizeServerOrigin(origin) || '<drey-server-url>';
	const value = token.trim() || '<token>';
	return { server, token: value };
}

/** Copyable CLI startup command; credentials only travel through env vars. */
export function agentCliCommand(origin: string, token: string): string {
	const targets = startupTargets(origin, token);
	return [
		`export DREY_AGENT_TOKEN=${shellSingleQuote(targets.token)}`,
		`export DREY_SERVER_URL=${shellSingleQuote(targets.server)}`,
		'drey-agent'
	].join('\n');
}

/** Copyable Docker startup command; image and read-only mount follow AG1. */
export function agentDockerCommand(origin: string, token: string): string {
	const targets = startupTargets(origin, token);
	return [
		'docker run -d \\',
		'  --name drey-agent \\',
		'  --restart unless-stopped \\',
		`  -e DREY_AGENT_TOKEN=${shellSingleQuote(targets.token)} \\`,
		`  -e DREY_SERVER_URL=${shellSingleQuote(targets.server)} \\`,
		'  -v /path/to/backup:/data:ro \\',
		'  ghcr.io/haiquand/drey-agent:latest'
	].join('\n');
}

export type AgentStartupMode = 'cli' | 'docker';

export function agentStartupCommand(
	origin: string,
	token: string,
	mode: AgentStartupMode = 'cli'
): string {
	return mode === 'docker' ? agentDockerCommand(origin, token) : agentCliCommand(origin, token);
}

export const AGENT_NAME_PATTERN = /^[a-z0-9][a-z0-9_-]*$/;

export function validateAgentName(
	name: string,
	agents: readonly Pick<Agent, 'id' | 'name'>[],
	selfId?: string
): AgentNameValidationCode {
	const trimmed = name.trim();
	if (!trimmed) return 'required';
	if (!AGENT_NAME_PATTERN.test(trimmed)) return 'invalid';
	const duplicate = agents.some(
		(agent) =>
			agent.id !== selfId && agent.name.trim().toLowerCase() === trimmed.toLowerCase()
	);
	return duplicate ? 'duplicate' : 'ok';
}

/** Repository grants are locked to append_only; legacy input never leaks through. */
export function normalizePermission(_raw: string | undefined): GrantPermission {
	return APPEND_ONLY_PERMISSION;
}

export function grantPermissionLabel(_permission: string): 'append_only' {
	return 'append_only';
}

export function grantableRepositories(repositories: readonly Repository[]): Repository[] {
	return repositories
		.filter((repository) => {
			const type = (repository.type ?? '').trim().toLowerCase();
			return type === 'local' || type === 'rest';
		})
		.sort((left, right) => left.name.localeCompare(right.name));
}

export function grantRepoName(repositories: Repository[], repoId: string): string {
	return repositories.find((repository) => repository.id === repoId)?.name ?? repoId;
}

export function agentName(agents: { id: string; name: string }[], agentId: string | undefined): string {
	if (!agentId) return 'Local (Server)';
	return agents.find((agent) => agent.id === agentId)?.name ?? agentId;
}

export function selectedGrant(
	grants: AgentGrant[],
	repoId: string,
	agentId?: string
): AgentGrant | undefined {
	return grants.find(
		(grant) => grant.repo_id === repoId && (agentId === undefined || grant.agent_id === agentId)
	);
}

export function agentDeleteBlockInfo(
	detail: Pick<AgentDetail, 'bound_sources' | 'bound_backups'> | null | undefined
): AgentDeleteBlockInfo {
	const sources = Array.isArray(detail?.bound_sources) ? detail.bound_sources : [];
	const backups = Array.isArray(detail?.bound_backups) ? detail.bound_backups : [];
	return {
		sourceCount: sources.length,
		backupCount: backups.length,
		total: sources.length + backups.length,
		sourceNames: sources.map((source) => source.name),
		backupNames: backups.map((backup) => backup.name)
	};
}

export function isAgentDeleteBlocked(
	detail: Pick<AgentDetail, 'bound_sources' | 'bound_backups'> | null | undefined
): boolean {
	return agentDeleteBlockInfo(detail).total > 0;
}

/** Maps a backup's persisted last_run_status to the shared display badge status. */
export function boundBackupDisplayStatus(lastStatus: string | null | undefined): BackupDisplayStatus {
	const status = (lastStatus ?? '').trim().toLowerCase();
	if (status === 'running') return 'running';
	if (status === 'failed') return 'failed';
	if (status === 'interrupted') return 'interrupted';
	if (status === 'canceled') return 'canceled';
	if (status === 'completed_with_warnings' || status === 'warning') return 'warning';
	if (status === 'completed' || status === 'success') return 'success';
	if (status === 'paused') return 'paused';
	return 'idle';
}

export async function loadAgents(state: AgentsState, api: AgentApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [agents, repositories] = await Promise.all([
			api.listAgents(),
			api.listRepositories()
		]);
		const safeAgents = sortAgents(agents.map(sanitizeAgent));

		// The list contract has no bound-resource fields; fetch detail for revoked
		// agents so quick-delete can be disabled with a precise tooltip. Keep the
		// list uncommitted until every prefetch settles so there is no render
		// window where a bound revoked row briefly offers an actionable delete.
		const revoked = safeAgents.filter((agent) => Boolean(agent.revoked_at));
		const details: Record<string, AgentDetail> = {};
		await Promise.all(
			revoked.map(async (agent) => {
				try {
					details[agent.id] = sanitizeAgentDetail(await api.getAgent(agent.id));
				} catch {
					// Detail fetch failure keeps delete actionable; the backend 409 is handled.
				}
			})
		);
		state.agents = safeAgents;
		state.repositories = [...repositories].sort((left, right) =>
			left.name.localeCompare(right.name)
		);
		state.details = details;
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function loadAgentDetail(
	state: AgentsState,
	api: AgentApi,
	agentId: string
): Promise<AgentDetail | null> {
	state.detailLoading = true;
	state.detailError = null;
	state.detailNotFound = false;
	try {
		const [detail, repositories] = await Promise.all([
			api.getAgent(agentId),
			api.listRepositories()
		]);
		const safeDetail = sanitizeAgentDetail(detail);
		state.details = { ...state.details, [agentId]: safeDetail };
		state.repositories = [...repositories].sort((left, right) =>
			left.name.localeCompare(right.name)
		);
		await loadGrants(state, api, agentId);
		return safeDetail;
	} catch (error) {
		const status = errorStatus(error);
		const message = describeError(error);
		if (status === 404 || /not found/i.test(message)) {
			state.detailNotFound = true;
		} else {
			state.detailError = message;
		}
		return null;
	} finally {
		state.detailLoading = false;
	}
}

export async function createAgent(
	state: AgentsState,
	api: AgentApi,
	name: string
): Promise<AgentTokenCreation | null> {
	const trimmed = name.trim();
	const validation = validateAgentName(trimmed, state.agents);
	if (validation !== 'ok') {
		state.error = agentNameErrorMessage(validation, trimmed);
		return null;
	}
	state.mutating = true;
	state.error = null;
	try {
		const created = await api.createAgent({ name: trimmed });
		const agent = sanitizeAgent(created.agent);
		state.agents = sortAgents([
			...state.agents.filter((existing) => existing.id !== agent.id),
			agent
		]);
		return { agent, token: created.token };
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function revokeAgent(
	state: AgentsState,
	api: AgentApi,
	agentId: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	try {
		const revoked = sanitizeAgent(await api.revokeAgent(agentId));
		state.agents = sortAgents(
			state.agents.map((agent) => (agent.id === agentId ? revoked : agent))
		);
		const detail = state.details[agentId];
		if (detail) {
			state.details = {
				...state.details,
				[agentId]: { ...detail, ...revoked }
			};
		}
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function deleteAgent(
	state: AgentsState,
	api: AgentApi,
	agentId: string
): Promise<DeleteAgentResult> {
	state.mutating = true;
	state.error = null;
	try {
		await api.deleteAgent(agentId);
		state.agents = state.agents.filter((agent) => agent.id !== agentId);
		if (state.details[agentId]) {
			const { [agentId]: _removed, ...rest } = state.details;
			state.details = rest;
		}
		if (state.grantsAgentId === agentId) {
			grantsGuardFor(state).reset();
			state.grantsAgentId = null;
			state.grants = [];
			state.grantsLoading = false;
		}
		return { ok: true, conflict: false, error: null };
	} catch (error) {
		const message = describeError(error);
		const conflict = errorStatus(error) === 409 || /is still bound to/i.test(message);
		state.error = message;
		return { ok: false, conflict, error: message };
	} finally {
		state.mutating = false;
	}
}

export async function loadGrants(
	state: AgentsState,
	api: AgentApi,
	agentId: string
): Promise<void> {
	const guard = grantsGuardFor(state);
	const ticket = guard.next();
	const switchingAgent = state.grantsAgentId !== agentId;
	state.grantsAgentId = agentId;
	if (switchingAgent) state.grants = [];
	state.grantsLoading = true;
	state.grantsError = null;
	try {
		const grants = await api.listGrants(agentId);
		if (!guard.isLatest(ticket.token) || state.grantsAgentId !== agentId) return;
		state.grants = [...grants].sort((left, right) => left.repo_id.localeCompare(right.repo_id));
	} catch (error) {
		if (!guard.isLatest(ticket.token) || state.grantsAgentId !== agentId) return;
		state.grants = [];
		state.grantsError = describeError(error);
	} finally {
		if (guard.isLatest(ticket.token) && state.grantsAgentId === agentId) {
			state.grantsLoading = false;
		}
	}
}

export async function saveGrant(
	state: AgentsState,
	api: AgentApi,
	agentId: string,
	repoId: string,
	_requestedPermission?: string
): Promise<AgentGrant | null> {
	if (!repoId) {
		state.grantsError = 'Choose a repository to grant.';
		return null;
	}
	state.grantMutating = true;
	state.grantsError = null;
	try {
		// Always send append_only, regardless of any legacy caller input.
		const saved = await api.upsertGrant(agentId, repoId, APPEND_ONLY_PERMISSION);
		// Invalidate any in-flight grants load so its stale response (and its
		// loading reset) cannot overwrite the freshly persisted grant.
		grantsGuardFor(state).next();
		state.grantsLoading = false;
		if (state.grantsAgentId === agentId) {
			state.grants = [
				...state.grants.filter(
					(grant) => !(grant.agent_id === agentId && grant.repo_id === repoId)
				),
				{ ...saved, permission: APPEND_ONLY_PERMISSION }
			].sort((left, right) => left.repo_id.localeCompare(right.repo_id));
		}
		recomputeGrantedRepoCount(state, agentId);
		return { ...saved, permission: APPEND_ONLY_PERMISSION };
	} catch (error) {
		state.grantsError = describeError(error);
		return null;
	} finally {
		state.grantMutating = false;
	}
}

export async function deleteGrant(
	state: AgentsState,
	api: AgentApi,
	agentId: string,
	repoId: string
): Promise<boolean> {
	state.grantMutating = true;
	state.grantsError = null;
	try {
		await api.deleteGrant(agentId, repoId);
		// Same race protection as saveGrant: a load started before this delete
		// must not resurrect the removed grant or reset the loading state.
		grantsGuardFor(state).next();
		state.grantsLoading = false;
		if (state.grantsAgentId === agentId) {
			state.grants = state.grants.filter(
				(grant) => !(grant.agent_id === agentId && grant.repo_id === repoId)
			);
		}
		recomputeGrantedRepoCount(state, agentId);
		return true;
	} catch (error) {
		state.grantsError = describeError(error);
		return false;
	} finally {
		state.grantMutating = false;
	}
}
