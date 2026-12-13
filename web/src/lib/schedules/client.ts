import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreateScheduleRequest,
	Procedure,
	Schedule,
	ScheduleApi,
	UpdateScheduleRequest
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

/** Typed OpenAPI adapter for schedules and the procedure selector. */
export function createSchedulesApi(): ScheduleApi {
	return {
		async listSchedules(): Promise<Schedule[]> {
			const data = unwrap(await api.GET('/api/v1/schedules'));
			return data.schedules ?? [];
		},

		async listProcedures(): Promise<Procedure[]> {
			const data = unwrap(await api.GET('/api/v1/procedures'));
			return data.procedures ?? [];
		},

		async createSchedule(input: CreateScheduleRequest): Promise<Schedule> {
			return unwrap(await api.POST('/api/v1/schedules', { body: input }));
		},

		async updateSchedule(id: string, input: UpdateScheduleRequest): Promise<Schedule> {
			return unwrap(
				await api.PUT('/api/v1/schedules/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteSchedule(id: string): Promise<void> {
			ensureOk(
				await api.DELETE('/api/v1/schedules/{id}', {
					params: { path: { id } }
				})
			);
		}
	};
}
