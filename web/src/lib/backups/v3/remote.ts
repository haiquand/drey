import { agentStatusKind, type Agent, type AgentGrant } from '$lib/agents/flow';
import type { SourceOption } from './model';

export type RemoteAgentState = 'none' | 'online' | 'offline' | 'waiting' | 'revoked' | 'unknown';

export type GrantCheckState =
	| 'not_applicable'
	| 'loading'
	| 'authorized'
	| 'unauthorized'
	| 'error';

export interface ResolvedBackupRemoteAgent {
	agentId: string;
	agent: Agent | null;
	agentName: string;
	status: RemoteAgentState;
	origin?: 'source' | 'backup';
}

/**
 * Resolves the read-only execution host for a Backup. Prefers the selected
 * Source's `agent_id` and falls back to a legacy inline `backup.agent_id` when
 * the Source does not specify one. Returns `{ agentId: '', status: 'none' }`
 * when neither binds an Agent.
 */
export function resolveBackupRemoteAgent(
	source: Pick<SourceOption, 'agent_id'> | null | undefined,
	agents: readonly Agent[],
	fallbackAgentId?: string | null
): ResolvedBackupRemoteAgent {
	const sourceAgentId = (source?.agent_id ?? '').trim();
	const backupAgentId = (fallbackAgentId ?? '').trim();
	const agentId = sourceAgentId || backupAgentId;
	if (!agentId) {
		return { agentId: '', agent: null, agentName: '', status: 'none' };
	}
	const origin: 'source' | 'backup' = sourceAgentId ? 'source' : 'backup';
	const agent = agents.find((item) => item.id === agentId) ?? null;
	if (!agent) {
		return { agentId, agent: null, agentName: agentId, status: 'unknown', origin };
	}
	return {
		agentId,
		agent,
		agentName: agent.name.trim() || agentId,
		status: agentStatusKind(agent),
		origin
	};
}

/**
 * Determines whether the target repository is authorized for a remote Source's
 * Agent. Revoked agents return `not_applicable` so the revoked warning remains
 * primary instead of showing an authorization link for an unusable token.
 */
export function resolveGrantCheckState(input: {
	agentId: string;
	repoId: string;
	status: RemoteAgentState;
	grants: readonly AgentGrant[] | undefined;
	loading: boolean;
	error: boolean;
	agentsUnavailable?: boolean;
}): GrantCheckState {
	const agentId = input.agentId.trim();
	const repoId = input.repoId.trim();
	if (!agentId || !repoId || input.status === 'none' || input.status === 'revoked') {
		return 'not_applicable';
	}
	if (input.agentsUnavailable) return 'not_applicable';
	if (input.error) return 'error';
	if (input.loading || !Array.isArray(input.grants)) return 'loading';
	const granted = input.grants.some(
		(grant) => grant.agent_id === agentId && grant.repo_id === repoId
	);
	return granted ? 'authorized' : 'unauthorized';
}
