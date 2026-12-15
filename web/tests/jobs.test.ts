import { describe, expect, it, vi } from 'vitest';
import codeBlockSource from '../src/lib/components/ui/code-block/code-block.svelte?raw';
import importYamlDialogSource from '../src/routes/jobs/ImportYamlDialog.svelte?raw';
import jobDetailSource from '../src/routes/jobs/[id]/+page.svelte?raw';
import jobFormSource from '../src/routes/jobs/JobFormDialog.svelte?raw';
import jobRunSource from '../src/routes/jobs/runs/[id]/+page.svelte?raw';
import {
	approveJobStep,
	buildHooksMap,
	buildJobPayload,
	cancelJobRun,
	canCancelRun,
	createJob,
	createJobRunState,
	createJobYamlState,
	createJobsState,
	deleteJob,
	emptyHookSelection,
	emptyJobForm,
	fetchJobYaml,
	hooksFromJob,
	importJobYaml,
	loadJobRuns,
	loadJobs,
	loadJobYaml,
	needsApproval,
	outputJSON,
	parseJobDefinition,
	jobHookCount,
	jobSteps,
	jobSummary,
	jobTemplate,
	jobToForm,
	rejectJobStep,
	runJob,
	runStatusMeta,
	selectJobRun,
	stepStatusMeta,
	updateJob,
	type Job,
	type JobApi,
	type JobRun,
	type JobStepRun
} from '../src/lib/jobs/flow';
import { emptyScheduleForm } from '../src/lib/schedule';

const CREATED_AT = '2026-01-02T03:04:05Z';

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

function job(overrides: Partial<Job> = {}): Job {
	return {
		id: 'proc-1',
		name: 'nightly',
		mode: 'graph',
		definition: {
			steps: [
				{ id: 'backup', action: 'backup' },
				{ id: 'check', action: 'check', depends: ['backup'] }
			]
		},
		hooks: { on_start: [], on_success: ['hook-1'], on_failure: [] },
		managed_by: 'ui',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function step(overrides: Partial<JobStepRun> = {}): JobStepRun {
	return {
		id: 'step-run-1',
		job_run_id: 'run-1',
		step_id: 'backup',
		action: 'backup',
		status: 'waiting_approval',
		attempt: 1,
		output: { bytes: 1024 },
		...overrides
	};
}

function run(overrides: Partial<JobRun> = {}): JobRun {
	return {
		id: 'run-1',
		job_id: 'proc-1',
		trigger: 'manual',
		status: 'waiting_approval',
		started_at: CREATED_AT,
		steps: [step()],
		warnings: [],
		...overrides
	};
}

function createFakeApi(initial: Job[] = [job()]): JobApi {
	let counter = initial.length;
	const jobs = initial.map((item) => ({ ...item }));
	const runs: JobRun[] = [run()];
	return {
		listJobs: vi.fn(async () => jobs.map((item) => ({ ...item }))),
		createJob: vi.fn(async (input) => {
			const created = job({
				id: `created-${++counter}`,
				name: input.name,
				mode: input.mode,
				definition: input.definition,
				hooks: input.hooks ?? {}
			});
			jobs.push(created);
			return created;
		}),
		updateJob: vi.fn(async (id, input) => {
			const updated = job({
				id,
				name: input.name ?? 'nightly',
				mode: input.mode ?? 'graph',
				definition: input.definition ?? { steps: [] },
				hooks: input.hooks ?? {}
			});
			const index = jobs.findIndex((item) => item.id === id);
			if (index >= 0) jobs[index] = updated;
			return updated;
		}),
		deleteJob: vi.fn(async (id) => {
			const index = jobs.findIndex((item) => item.id === id);
			if (index >= 0) jobs.splice(index, 1);
		}),
		runJob: vi.fn(async () => ({ job_run_id: 'run-2' })),
		importJobYaml: vi.fn(async (yaml: string) => {
			const created = job({
				id: `imported-${++counter}`,
				name: 'imported',
				mode: 'graph',
				definition: {
					steps: [{ id: 'run_photos', action: 'backup', params: { backup_id: `bkp-${yaml.length}` } }]
				},
				hooks: {}
			});
			jobs.push(created);
			return created;
		}),
		getJobYaml: vi.fn(async (id: string) => `version: 1\nname: ${id}\n`),
		listRuns: vi.fn(async () => runs.map((item) => ({ ...item }))),
		getRun: vi.fn(async (id) => ({ ...(runs.find((item) => item.id === id) ?? run()), id })),
		cancelRun: vi.fn(async (id) => ({ ...(runs.find((item) => item.id === id) ?? run()), id, status: 'canceled' })),
		approveStep: vi.fn(async (runId, stepId, approvedBy) =>
			step({ job_run_id: runId, step_id: stepId, status: 'completed', approved_by: approvedBy })
		),
		rejectStep: vi.fn(async (runId, stepId, rejectedBy) =>
			step({
				job_run_id: runId,
				step_id: stepId,
				status: 'failed',
				approved_by: rejectedBy,
				error_msg: 'rejected'
			})
		)
	};
}

describe('job UX source contracts', () => {
	it('embeds cron fields in the job form', () => {
		expect(jobFormSource).toContain('ScheduleFields');
	});

	it('renders hook warnings prominently on the run detail page', () => {
		expect(jobRunSource).toContain('Hook warnings');
		expect(jobRunSource).toContain('runState.selected.warnings');
		expect(jobRunSource).toContain('warning.message');
	});

	it('provides a YAML import dialog and readonly CodeBlock preview', () => {
		expect(importYamlDialogSource).toContain('Job YAML');
		expect(importYamlDialogSource).toContain('Textarea');
		expect(jobDetailSource).toContain('CodeBlock');
		expect(jobDetailSource).toContain('loadJobYaml');
		expect(codeBlockSource).toContain('navigator.clipboard');
		expect(codeBlockSource).toContain('Copy code');
	});
});

describe('job definition validation', () => {
	it('accepts a graph definition and returns the parsed object', () => {
		const parsed = parseJobDefinition(jobTemplate('graph'), 'graph');
		expect(parsed.ok).toBe(true);
		if (!parsed.ok) return;
		expect(Array.isArray(parsed.definition.steps)).toBe(true);
	});

	it('accepts object stages and array stages with steps', () => {
		const objectStages = JSON.stringify({
			stages: [
				{ name: 'backup', steps: [{ id: 'backup', action: 'backup' }] },
				{ name: 'check', steps: [{ id: 'check', action: 'check' }] }
			]
		});
		expect(parseJobDefinition(objectStages, 'stages').ok).toBe(true);
		const arrayStages = JSON.stringify({
			stages: [[{ id: 'backup', action: 'backup' }], [{ id: 'check', action: 'check' }]]
		});
		expect(parseJobDefinition(arrayStages, 'stages').ok).toBe(true);
	});

	it('rejects malformed JSON, wrong mode shapes and bad steps', () => {
		expect(parseJobDefinition('{', 'graph')).toEqual({
			ok: false,
			error: expect.stringContaining('not valid JSON')
		});
		expect(parseJobDefinition('[]', 'graph').ok).toBe(false);
		expect(parseJobDefinition('{}', 'graph').ok).toBe(false);
		expect(parseJobDefinition('{}', 'stages').ok).toBe(false);
		expect(
			parseJobDefinition('{"steps":[{"id":"a","action":"explode"}]}', 'graph').ok
		).toBe(false);
		expect(
			parseJobDefinition('{"steps":[{"id":"a","action":"backup"},{"id":"a","action":"check"}]}', 'graph').ok
		).toBe(false);
		expect(
			parseJobDefinition('{"steps":[{"id":"a","action":"backup","depends":["missing"]}]}', 'graph').ok
		).toBe(false);
		expect(
			parseJobDefinition('{"steps":[{"id":"bad id","action":"backup"}]}', 'graph').ok
		).toBe(false);
		expect(
			parseJobDefinition('{"stages":[{"steps":[]}]}', 'stages').ok
		).toBe(false);
	});
});

describe('job payloads and form mapping', () => {
	it('builds a create payload with trimmed name and lifecycle hook ids', () => {
		const values = {
			name: '  nightly  ',
			mode: 'graph' as const,
			definition: jobTemplate('graph'),
			hooks: {
				on_start: [' hook-1 ', 'hook-1'],
				on_success: ['hook-2'],
				on_failure: []
			},
			schedule: emptyScheduleForm()
		};
		const built = buildJobPayload(values);
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.payload.name).toBe('nightly');
		expect(built.payload.mode).toBe('graph');
		expect(built.payload.hooks).toEqual({
			on_start: ['hook-1'],
			on_success: ['hook-2'],
			on_failure: []
		});
	});

	it('builds and maps embedded cron schedules', () => {
		const built = buildJobPayload({
			...emptyJobForm(),
			name: 'scheduled',
			schedule: {
				enabled: true,
				cronExpr: '0 2 * * *',
				timezone: 'Europe/Berlin',
				overlapPolicy: 'queue'
			}
		});
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.payload.schedule).toEqual({
			enabled: true,
			cron_expr: '0 2 * * *',
			timezone: 'Europe/Berlin',
			overlap_policy: 'queue'
		});
		const mapped = jobToForm(
			job({
				schedule: {
					enabled: true,
					cron_expr: '0 2 * * *',
					timezone: 'Europe/Berlin',
					overlap_policy: 'queue'
				}
			})
		);
		expect(mapped.schedule).toEqual({
			enabled: true,
			cronExpr: '0 2 * * *',
			timezone: 'Europe/Berlin',
			overlapPolicy: 'queue'
		});
	});

	it('rejects a missing name and invalid definitions', () => {
		expect(buildJobPayload({ ...emptyJobForm(), name: '   ' }).ok).toBe(false);
		expect(
			buildJobPayload({ ...emptyJobForm(), name: 'x', definition: 'not json' }).ok
		).toBe(false);
		expect(
			buildJobPayload({ ...emptyJobForm('stages'), name: 'x', definition: '{}' }).ok
		).toBe(false);
	});

	it('maps stored jobs back into the form and counts steps/hooks', () => {
		const source = job();
		const form = jobToForm(source);
		expect(form.name).toBe('nightly');
		expect(form.mode).toBe('graph');
		expect(JSON.parse(form.definition)).toEqual(source.definition);
		expect(form.hooks.on_success).toEqual(['hook-1']);
		expect(jobSteps(source)).toBe(2);
		expect(jobHookCount(source)).toBe(1);
		expect(jobSummary(source)).toBe('2 steps · 1 hook');
	});

	it('counts steps across stages and normalizes sparse hook maps', () => {
		const staged = job({
			mode: 'stages',
			definition: {
				stages: [
					{ name: 'a', steps: [{ id: 'backup', action: 'backup' }] },
					{ name: 'b', steps: [{ id: 'check', action: 'check' }, { id: 'forget', action: 'forget' }] }
				]
			},
			hooks: { on_failure: 'hook-1' }
		});
		expect(jobSteps(staged)).toBe(3);
		expect(hooksFromJob(staged.hooks).on_failure).toEqual(['hook-1']);
		expect(buildHooksMap(emptyHookSelection())).toEqual({
			on_start: [],
			on_success: [],
			on_failure: []
		});
	});
});

describe('job list actions', () => {
	it('loads and sorts jobs', async () => {
		const state = createJobsState();
		const api = createFakeApi([
			job({ id: 'b', name: 'zeta' }),
			job({ id: 'a', name: 'alpha' })
		]);
		await loadJobs(state, api);
		expect(state.loading).toBe(false);
		expect(state.jobs.map((item) => item.name)).toEqual(['alpha', 'zeta']);
	});

	it('creates, updates and deletes jobs while unwinding flags', async () => {
		const state = createJobsState();
		const api = createFakeApi([]);
		const created = await createJob(state, api, {
			name: 'new',
			mode: 'graph',
			definition: jobTemplate('graph'),
			hooks: emptyHookSelection(),
			schedule: emptyScheduleForm()
		});
		expect(created).not.toBeNull();
		expect(state.mutating).toBe(false);
		expect(state.notice).toContain('created');

		const updated = await updateJob(state, api, created?.id ?? '', {
			name: 'renamed',
			mode: 'graph',
			definition: jobTemplate('graph'),
			hooks: emptyHookSelection(),
			schedule: emptyScheduleForm()
		});
		expect(updated?.name).toBe('renamed');
		expect(state.mutating).toBe(false);

		expect(await deleteJob(state, api, updated?.id ?? '')).toBe(true);
		expect(state.jobs).toHaveLength(0);
	});

	it('keeps mutating false and reports validation/API errors', async () => {
		const state = createJobsState();
		const api = createFakeApi([]);
		expect(await createJob(state, api, { ...emptyJobForm(), name: '' })).toBeNull();
		expect(state.mutating).toBe(false);
		expect(state.error).toContain('name');

		api.createJob = vi.fn(async () => {
			throw new Error('API down');
		});
		expect(
			await createJob(state, api, {
				name: 'x',
				mode: 'graph',
				definition: jobTemplate('graph'),
				hooks: emptyHookSelection(),
				schedule: emptyScheduleForm()
			})
		).toBeNull();
		expect(state.error).toBe('API down');
		expect(state.mutating).toBe(false);
	});

	it('triggers a manual run and clears runningId in finally', async () => {
		const state = createJobsState();
		const api = createFakeApi();
		const result = await runJob(state, api, 'proc-1');
		expect(result?.job_run_id).toBe('run-2');
		expect(state.runningId).toBeNull();
		expect(state.notice).toContain('run-2');

		api.runJob = vi.fn(async () => {
			throw new Error('engine unavailable');
		});
		expect(await runJob(state, api, 'proc-1')).toBeNull();
		expect(state.runningId).toBeNull();
		expect(state.error).toBe('engine unavailable');
	});
});

describe('job run detail and approvals', () => {
	it('loads runs, selects one and reports status helpers', async () => {
		const state = createJobRunState();
		const api = createFakeApi();
		await loadJobRuns(state, api);
		expect(state.loading).toBe(false);
		expect(state.runs).toHaveLength(1);

		const selected = await selectJobRun(state, api, 'run-1');
		expect(selected?.status).toBe('waiting_approval');
		expect(state.selectedLoading).toBe(false);
		expect(canCancelRun(state.selected)).toBe(true);
		expect(needsApproval(state.selected?.steps?.[0])).toBe(true);
		expect(runStatusMeta('completed').tone).toBe('success');
		expect(stepStatusMeta('timed_out').tone).toBe('danger');
	});

	it('cancels a run and always clears the canceling flag', async () => {
		const state = createJobRunState();
		const api = createFakeApi();
		await loadJobRuns(state, api);
		await selectJobRun(state, api, 'run-1');

		expect(await cancelJobRun(state, api, 'run-1')).toBe(true);
		expect(state.canceling).toBe(false);
		expect(state.selected?.status).toBe('canceled');

		api.cancelRun = vi.fn(async () => {
			throw new Error('already finished');
		});
		expect(await cancelJobRun(state, api, 'run-1')).toBe(false);
		expect(state.canceling).toBe(false);
		expect(state.actionError).toBe('already finished');
	});

	it('validates approval inputs and patches the decided step', async () => {
		const state = createJobRunState();
		const api = createFakeApi();
		await loadJobRuns(state, api);
		await selectJobRun(state, api, 'run-1');

		expect(await approveJobStep(state, api, 'run-1', 'backup', '   ')).toBe(false);
		expect(state.actionError).toContain('approving');
		expect(await rejectJobStep(state, api, 'run-1', 'backup', 'alice', '  ')).toBe(false);
		expect(state.actionError).toContain('reason');

		expect(await approveJobStep(state, api, 'run-1', 'backup', ' alice ')).toBe(true);
		expect(api.approveStep).toHaveBeenCalledWith('run-1', 'backup', 'alice');
		expect(state.selected?.steps?.[0].status).toBe('completed');
		expect(state.selected?.steps?.[0].approved_by).toBe('alice');
		expect(state.decidingStepId).toBeNull();
		expect(state.notice).toContain('approved');

		const rejected = await rejectJobStep(state, api, 'run-1', 'backup', 'bob', 'too risky');
		expect(rejected).toBe(true);
		expect(api.rejectStep).toHaveBeenCalledWith('run-1', 'backup', 'bob', 'too risky');
		expect(state.selected?.steps?.[0].status).toBe('failed');
	});

	it('keeps decidingStepId cleared when the approval API fails', async () => {
		const state = createJobRunState();
		const api = createFakeApi();
		await loadJobRuns(state, api);
		await selectJobRun(state, api, 'run-1');
		api.approveStep = vi.fn(async () => {
			throw new Error('approval expired');
		});
		expect(await approveJobStep(state, api, 'run-1', 'backup', 'alice')).toBe(false);
		expect(state.decidingStepId).toBeNull();
		expect(state.actionError).toBe('approval expired');
	});

	it('renders step output defensively', () => {
		expect(outputJSON({ bytes: 1 })).toContain('"bytes"');
		expect(outputJSON({})).toBe('');
		expect(outputJSON(null)).toBe('');
	});
});


describe('job YAML import and preview', () => {
	it('imports YAML and merges the created job into state', async () => {
		const state = createJobsState();
		const api = createFakeApi([]);
		const document = 'version: 1\nname: imported\n';
		const created = await importJobYaml(state, api, document);
		expect(created).not.toBeNull();
		expect(api.importJobYaml).toHaveBeenCalledWith(document);
		expect(state.mutating).toBe(false);
		expect(state.error).toBeNull();
		expect(state.jobs.some((item) => item.id === created?.id)).toBe(true);
		expect(state.notice).toContain('imported');
	});

	it('rejects blank YAML and unwinds mutating on API failure', async () => {
		const state = createJobsState();
		const api = createFakeApi([]);
		expect(await importJobYaml(state, api, '   ')).toBeNull();
		expect(state.error).toContain('Paste');
		expect(api.importJobYaml).not.toHaveBeenCalled();

		api.importJobYaml = vi.fn(async () => {
			throw new Error('invalid job YAML: unknown field');
		});
		expect(await importJobYaml(state, api, 'version: 1\nname: bad\n')).toBeNull();
		expect(state.error).toBe('invalid job YAML: unknown field');
		expect(state.mutating).toBe(false);
	});

	it('loads and renders job YAML preview state', async () => {
		const state = createJobYamlState();
		const api = createFakeApi();
		expect(await fetchJobYaml(api, 'proc-1')).toBe('version: 1\nname: proc-1\n');
		const yaml = await loadJobYaml(state, api, 'proc-1');
		expect(yaml).toBe('version: 1\nname: proc-1\n');
		expect(state.loading).toBe(false);
		expect(state.jobId).toBe('proc-1');
		expect(state.yaml).toContain('version: 1');
		expect(state.error).toBeNull();

		api.getJobYaml = vi.fn(async () => {
			throw new Error('job not found');
		});
		expect(await loadJobYaml(state, api, 'missing')).toBeNull();
		expect(state.loading).toBe(false);
		expect(state.error).toBe('job not found');
	});
});


describe('job YAML preview state isolation', () => {
	it('clears stale YAML when switching job ids and after load errors', async () => {
		const state = createJobYamlState();
		const api = createFakeApi();
		await loadJobYaml(state, api, 'proc-1');
		expect(state.jobId).toBe('proc-1');
		expect(state.yaml).toContain('proc-1');

		api.getJobYaml = vi.fn(async (id: string) => `version: 1\nname: ${id}\n`);
		await loadJobYaml(state, api, 'proc-2');
		expect(state.jobId).toBe('proc-2');
		expect(state.yaml).toContain('proc-2');
		expect(state.yaml).not.toContain('proc-1');

		api.getJobYaml = vi.fn(async () => {
			throw new Error('job not found');
		});
		expect(await loadJobYaml(state, api, 'proc-3')).toBeNull();
		expect(state.jobId).toBe('proc-3');
		expect(state.yaml).toBe('');
		expect(state.error).toBe('job not found');
	});

	it('ignores a stale A resolution after A -> B -> A when the newer A has settled', async () => {
		const state = createJobYamlState();
		const api = createFakeApi();
		const firstA = deferred<string>();
		const latestA = deferred<string>();
		api.getJobYaml = vi
			.fn()
			.mockImplementationOnce(() => firstA.promise)
			.mockImplementationOnce(async () => 'version: 1\nname: B\n')
			.mockImplementationOnce(() => latestA.promise);

		const stale = loadJobYaml(state, api, 'A');
		await loadJobYaml(state, api, 'B');
		const latest = loadJobYaml(state, api, 'A');
		latestA.resolve('version: 1\nname: A latest\n');
		await expect(latest).resolves.toBe('version: 1\nname: A latest\n');
		expect(state).toMatchObject({
			jobId: 'A',
			yaml: 'version: 1\nname: A latest\n',
			loading: false,
			error: null
		});

		firstA.resolve('version: 1\nname: A stale\n');
		await expect(stale).resolves.toBeNull();
		expect(state.yaml).toBe('version: 1\nname: A latest\n');
		expect(state.loading).toBe(false);
		expect(state.error).toBeNull();
	});

	it('ignores a stale A rejection after A -> B -> A when the newer A has settled', async () => {
		const state = createJobYamlState();
		const api = createFakeApi();
		const firstA = deferred<string>();
		const latestA = deferred<string>();
		api.getJobYaml = vi
			.fn()
			.mockImplementationOnce(() => firstA.promise)
			.mockImplementationOnce(async () => 'version: 1\nname: B\n')
			.mockImplementationOnce(() => latestA.promise);

		const stale = loadJobYaml(state, api, 'A');
		await loadJobYaml(state, api, 'B');
		const latest = loadJobYaml(state, api, 'A');
		latestA.resolve('version: 1\nname: A latest\n');
		await expect(latest).resolves.toBe('version: 1\nname: A latest\n');

		firstA.reject(new Error('stale A failed'));
		await expect(stale).resolves.toBeNull();
		expect(state.jobId).toBe('A');
		expect(state.yaml).toBe('version: 1\nname: A latest\n');
		expect(state.loading).toBe(false);
		expect(state.error).toBeNull();
	});

	it('guards detail rendering on the current job id', () => {
		expect(jobDetailSource).toContain('yamlState.jobId === jobId');
	});
});
