import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreateProcedureRequest,
	Procedure,
	ProcedureApi,
	ProcedureRun,
	ProcedureStepRun,
	ProcedureTriggerResult,
	UpdateProcedureRequest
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

/** Typed OpenAPI adapter for procedures and procedure runs. */
export function createProceduresApi(): ProcedureApi {
	return {
		async listProcedures(): Promise<Procedure[]> {
			const data = unwrap(await api.GET('/api/v1/procedures'));
			return data.procedures ?? [];
		},

		async createProcedure(input: CreateProcedureRequest): Promise<Procedure> {
			return unwrap(await api.POST('/api/v1/procedures', { body: input }));
		},

		async updateProcedure(id: string, input: UpdateProcedureRequest): Promise<Procedure> {
			return unwrap(
				await api.PUT('/api/v1/procedures/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteProcedure(id: string): Promise<void> {
			ensureOk(
				await api.DELETE('/api/v1/procedures/{id}', {
					params: { path: { id } }
				})
			);
		},

		async runProcedure(id: string): Promise<ProcedureTriggerResult> {
			return unwrap(
				await api.POST('/api/v1/procedures/{id}/run', {
					params: { path: { id } }
				})
			);
		},

		async listRuns(): Promise<ProcedureRun[]> {
			const data = unwrap(await api.GET('/api/v1/procedure-runs'));
			return data.runs ?? [];
		},

		async getRun(id: string): Promise<ProcedureRun> {
			return unwrap(
				await api.GET('/api/v1/procedure-runs/{id}', {
					params: { path: { id } }
				})
			);
		},

		async cancelRun(id: string): Promise<ProcedureRun> {
			return unwrap(
				await api.POST('/api/v1/procedure-runs/{id}/cancel', {
					params: { path: { id } }
				})
			);
		},

		async approveStep(
			runId: string,
			stepId: string,
			approvedBy: string
		): Promise<ProcedureStepRun> {
			return unwrap(
				await api.POST('/api/v1/procedure-runs/{id}/steps/{step_id}/approve', {
					params: { path: { id: runId, step_id: stepId } },
					body: { approved_by: approvedBy }
				})
			);
		},

		async rejectStep(
			runId: string,
			stepId: string,
			rejectedBy: string,
			reason: string
		): Promise<ProcedureStepRun> {
			return unwrap(
				await api.POST('/api/v1/procedure-runs/{id}/steps/{step_id}/reject', {
					params: { path: { id: runId, step_id: stepId } },
					body: { rejected_by: rejectedBy, reason }
				})
			);
		}
	};
}
