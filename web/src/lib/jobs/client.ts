import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';
import type {
	CreateJobRequest,
	Job,
	JobApi,
	JobRun,
	JobRunLog,
	JobRunQuery,
	JobStepRun,
	JobTriggerResult,
	UpdateJobRequest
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

/** Typed OpenAPI adapter for jobs and job runs. */
export function createJobsApi(): JobApi {
	return {
		async listJobs(): Promise<Job[]> {
			const data = unwrap(await api.GET('/api/v1/jobs'));
			return data.jobs ?? [];
		},

		async getJob(id: string): Promise<Job> {
			return unwrap(
				await api.GET('/api/v1/jobs/{id}', {
					params: { path: { id } }
				})
			);
		},

		async createJob(input: CreateJobRequest): Promise<Job> {
			return unwrap(await api.POST('/api/v1/jobs', { body: input }));
		},

		async updateJob(id: string, input: UpdateJobRequest): Promise<Job> {
			return unwrap(
				await api.PUT('/api/v1/jobs/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteJob(id: string): Promise<void> {
			ensureOk(
				await api.DELETE('/api/v1/jobs/{id}', {
					params: { path: { id } }
				})
			);
		},

		async runJob(id: string): Promise<JobTriggerResult> {
			return unwrap(
				await api.POST('/api/v1/jobs/{id}/run', {
					params: { path: { id } }
				})
			);
		},

		async importJobYaml(yaml: string): Promise<Job> {
			return unwrap(await api.POST('/api/v1/jobs/import-yaml', { body: { yaml } }));
		},

		async importJobYAML(yaml: string): Promise<Job> {
			return unwrap(await api.POST('/api/v1/jobs/import-yaml', { body: { yaml } }));
		},

		async updateJobYaml(id: string, yaml: string): Promise<Job> {
			return unwrap(
				await api.PUT('/api/v1/jobs/{id}/yaml', {
					params: { path: { id } },
					body: { yaml }
				})
			);
		},

		async updateJobYAML(id: string, yaml: string): Promise<Job> {
			return unwrap(
				await api.PUT('/api/v1/jobs/{id}/yaml', {
					params: { path: { id } },
					body: { yaml }
				})
			);
		},

		async formatJobYaml(yaml: string): Promise<string> {
			const data = unwrap(await api.POST('/api/v1/jobs/format-yaml', { body: { yaml } }));
			return data.yaml;
		},

		async formatJobYAML(yaml: string): Promise<string> {
			const data = unwrap(await api.POST('/api/v1/jobs/format-yaml', { body: { yaml } }));
			return data.yaml;
		},

		async getJobYaml(id: string): Promise<string> {
			const data = unwrap(
				await api.GET('/api/v1/jobs/{id}/yaml', {
					params: { path: { id } }
				})
			);
			return data.yaml;
		},

		async getJobYAML(id: string): Promise<string> {
			const data = unwrap(
				await api.GET('/api/v1/jobs/{id}/yaml', {
					params: { path: { id } }
				})
			);
			return data.yaml;
		},

		async listRuns(query?: JobRunQuery): Promise<JobRun[]> {
			const params: { job_id?: string; limit?: string } = {};
			if (query?.jobId) params.job_id = query.jobId;
			if (query?.limit !== undefined && Number.isFinite(query.limit)) {
				params.limit = String(Math.trunc(query.limit));
			}
			const data = unwrap(
				await api.GET('/api/v1/job-runs', {
					params: { query: params }
				})
			);
			return data.runs ?? [];
		},

		async getRun(id: string): Promise<JobRun> {
			return unwrap(
				await api.GET('/api/v1/job-runs/{id}', {
					params: { path: { id } }
				})
			);
		},

		async getRunLog(runId: string): Promise<JobRunLog> {
			return unwrap(
				await api.GET('/api/v1/runs/{runID}/log', {
					params: { path: { runID: runId } }
				})
			);
		},

		async cancelRun(id: string): Promise<JobRun> {
			return unwrap(
				await api.POST('/api/v1/job-runs/{id}/cancel', {
					params: { path: { id } }
				})
			);
		},

		async approveStep(
			runId: string,
			stepId: string,
			approvedBy: string
		): Promise<JobStepRun> {
			return unwrap(
				await api.POST('/api/v1/job-runs/{id}/steps/{step_id}/approve', {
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
		): Promise<JobStepRun> {
			return unwrap(
				await api.POST('/api/v1/job-runs/{id}/steps/{step_id}/reject', {
					params: { path: { id: runId, step_id: stepId } },
					body: { rejected_by: rejectedBy, reason }
				})
			);
		}
	};
}
