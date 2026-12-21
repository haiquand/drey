import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type { Repository } from '$lib/backups/flow';
import type {
	Agent,
	AgentApi,
	AgentGrant,
	AgentTokenCreation,
	CreateAgentRequest,
	GrantPermission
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

/** Typed OpenAPI adapter for the remote Agent control plane. */
export function createAgentsApi(): AgentApi {
	return {
		async listAgents(): Promise<Agent[]> {
			const data = unwrap(await api.GET('/api/v1/agents'));
			return data.agents ?? [];
		},

		async listRepositories(): Promise<Repository[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return data.repositories ?? [];
		},

		async createAgent(input: CreateAgentRequest): Promise<AgentTokenCreation> {
			const data = unwrap(await api.POST('/api/v1/agents', { body: input }));
			const { token, ...metadata } = data;
			if (!token) {
				throw new Error('The control plane did not return the one-time agent token.');
			}
			return { agent: metadata as Agent, token };
		},

		async revokeAgent(id: string): Promise<Agent> {
			return unwrap(
				await api.POST('/api/v1/agents/{agentID}/revoke', {
					params: { path: { agentID: id } }
				})
			);
		},

		async deleteAgent(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/agents/{agentID}', {
				params: { path: { agentID: id } }
			});
			ensureOk(result);
		},

		async listGrants(agentId: string): Promise<AgentGrant[]> {
			const data = unwrap(
				await api.GET('/api/v1/agents/{agentID}/grants', {
					params: { path: { agentID: agentId } }
				})
			);
			return data.grants ?? [];
		},

		async upsertGrant(
			agentId: string,
			repoId: string,
			permission: GrantPermission
		): Promise<AgentGrant> {
			return unwrap(
				await api.PUT('/api/v1/agents/{agentID}/grants/{repoID}', {
					params: { path: { agentID: agentId, repoID: repoId } },
					body: { permission }
				})
			);
		},

		async deleteGrant(agentId: string, repoId: string): Promise<void> {
			const result = await api.DELETE('/api/v1/agents/{agentID}/grants/{repoID}', {
				params: { path: { agentID: agentId, repoID: repoId } }
			});
			ensureOk(result);
		}
	};
}
