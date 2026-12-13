import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreatePlanRequest,
	Plan,
	PlanApi,
	Repository,
	Run,
	UpdatePlanRequest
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

/** Typed OpenAPI adapter for plan and repository-selector operations. */
export function createPlansApi(): PlanApi {
	return {
		async listRepositories(): Promise<Repository[]> {
			const data = unwrap(await api.GET('/api/v1/repos'));
			return data.repositories ?? [];
		},

		async listPlans(): Promise<Plan[]> {
			const data = unwrap(await api.GET('/api/v1/plans'));
			return data.plans ?? [];
		},

		async createPlan(input: CreatePlanRequest): Promise<Plan> {
			return unwrap(await api.POST('/api/v1/plans', { body: input }));
		},

		async updatePlan(id: string, input: UpdatePlanRequest): Promise<Plan> {
			return unwrap(
				await api.PATCH('/api/v1/plans/{planID}', {
					params: { path: { planID: id } },
					body: input
				})
			);
		},

		async deletePlan(id: string): Promise<void> {
			const result = await api.DELETE('/api/v1/plans/{planID}', {
				params: { path: { planID: id } }
			});
			ensureOk(result);
		},

		async startPlanBackup(id: string): Promise<Run> {
			return unwrap(
				await api.POST('/api/v1/plans/{planID}/backup', {
					params: { path: { planID: id } }
				})
			);
		}
	};
}
