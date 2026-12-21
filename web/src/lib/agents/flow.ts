import type { components } from '$lib/api/schema';
import { createLatestRequestGuard, type LatestRequestGuard } from '$lib/async/latest-request';
import type { Repository } from '$lib/backups/flow';

export type Agent = components['schemas']['AgentResponse'];
export type AgentGrant = components['schemas']['GrantResponse'];
export type CreateAgentRequest = components['schemas']['CreateAgentRequest'];
export type UpsertGrantRequest = components['schemas']['UpsertGrantRequest'];

export type GrantPermission = 'append_only' | 'full';

export interface AgentTokenCreation {
	/** Sanitised agent metadata; never contains the one-time plaintext token. */
	agent: Agent;
	/** Plaintext token exists only in this return value and is never persisted. */
	token: string;
}

export interface AgentApi {
	listAgents(): Promise<Agent[]>;
	listRepositories(): Promise<Repository[]>;
	createAgent(input: CreateAgentRequest): Promise<AgentTokenCreation>;
	revokeAgent(id: string): Promise<Agent>;
	deleteAgent(id: string): Promise<void>;
	listGrants(agentId: string): Promise<AgentGrant[]>;
	upsertGrant(agentId: string, repoId: string, permission: GrantPermission): Promise<AgentGrant>;
	deleteGrant(agentId: string, repoId: string): Promise<void>;
}

export interface AgentsState {
	loading: boolean;
	error: string | null;
	agents: Agent[];
	repositories: Repository[];
	mutating: boolean;
	grantsAgentId: string | null;
	grants: AgentGrant[];
	grantsLoading: boolean;
	grantsError: string | null;
	grantMutating: boolean;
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

function countGrantsForAgent(grants: AgentGrant[], agentId: string): number {
	return grants.filter((grant) => grant.agent_id === agentId).length;
}

function recomputeGrantedRepoCount(state: AgentsState, agentId: string): void {
	if (state.grantsAgentId !== agentId) return;
	const count = countGrantsForAgent(state.grants, agentId);
	state.agents = state.agents.map((agent) =>
		agent.id === agentId ? { ...agent, granted_repo_count: count } : agent
	);
}

export function createAgentsState(): AgentsState {
	return {
		loading: false,
		error: null,
		agents: [],
		repositories: [],
		mutating: false,
		grantsAgentId: null,
		grants: [],
		grantsLoading: false,
		grantsError: null,
		grantMutating: false
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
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

export function sortAgents(agents: Agent[]): Agent[] {
	return [...agents].sort((left, right) => left.name.localeCompare(right.name));
}

export function agentStatusMeta(agent: Pick<Agent, 'online' | 'revoked_at'>): {
	label: 'Online' | 'Offline' | 'Revoked';
	variant: 'success' | 'muted' | 'danger';
} {
	if (agent.revoked_at) return { label: 'Revoked', variant: 'danger' };
	if (agent.online) return { label: 'Online', variant: 'success' };
	return { label: 'Offline', variant: 'muted' };
}

export function agentHostSummary(agent: Pick<Agent, 'hostname' | 'os' | 'arch' | 'version'>): string {
	const platform = [agent.os, agent.arch].filter((part) => part.trim() !== '').join('/');
	const parts = [agent.hostname.trim(), platform, agent.version.trim()].filter((part) => part !== '');
	return parts.length > 0 ? parts.join(' · ') : 'No host information yet';
}

export function normalizeServerOrigin(origin: string): string {
	return origin.trim().replace(/\/+$/, '');
}

/** Builds the copyable drey-agent startup command shown after token creation. */
export function agentStartupCommand(origin: string, token: string): string {
	const server = normalizeServerOrigin(origin) || '<drey-server-url>';
	const value = token.trim() || '<token>';
	return `drey-agent --server ${server} --token ${value}`;
}

export function normalizePermission(raw: string | undefined): GrantPermission {
	return raw === 'full' ? 'full' : 'append_only';
}

export function grantPermissionLabel(permission: string): string {
	return normalizePermission(permission) === 'full' ? 'Full' : 'Append only';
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

export async function loadAgents(state: AgentsState, api: AgentApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [agents, repositories] = await Promise.all([
			api.listAgents(),
			api.listRepositories()
		]);
		state.agents = sortAgents(agents.map(sanitizeAgent));
		state.repositories = [...repositories].sort((left, right) =>
			left.name.localeCompare(right.name)
		);
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createAgent(
	state: AgentsState,
	api: AgentApi,
	name: string
): Promise<AgentTokenCreation | null> {
	const trimmed = name.trim();
	if (!trimmed) {
		state.error = 'Agent name is required.';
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
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	try {
		await api.deleteAgent(agentId);
		state.agents = state.agents.filter((agent) => agent.id !== agentId);
		if (state.grantsAgentId === agentId) {
			grantsGuardFor(state).reset();
			state.grantsAgentId = null;
			state.grants = [];
			state.grantsLoading = false;
		}
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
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
	permission: GrantPermission
): Promise<AgentGrant | null> {
	if (!repoId) {
		state.grantsError = 'Choose a repository to grant.';
		return null;
	}
	state.grantMutating = true;
	state.grantsError = null;
	try {
		const saved = await api.upsertGrant(agentId, repoId, permission);
		// Invalidate any in-flight grants load so its stale response (and its
		// loading reset) cannot overwrite the freshly persisted grant.
		grantsGuardFor(state).next();
		state.grantsLoading = false;
		if (state.grantsAgentId === agentId) {
			state.grants = [
				...state.grants.filter(
					(grant) => !(grant.agent_id === agentId && grant.repo_id === repoId)
				),
				saved
			].sort((left, right) => left.repo_id.localeCompare(right.repo_id));
		}
		recomputeGrantedRepoCount(state, agentId);
		return saved;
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
