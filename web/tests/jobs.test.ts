import { afterEach, describe, expect, it, vi } from 'vitest';
import jobDetailSource from '../src/routes/jobs/[id]/+page.svelte?raw';
import jobYamlPageSource from '../src/routes/jobs/[id]/yaml/+page.svelte?raw';
import jobsPageSource from '../src/routes/jobs/+page.svelte?raw';
import jobLegacyRunSource from '../src/routes/jobs/runs/[id]/+page.svelte?raw';
import jobFlowDagSource from '../src/lib/components/jobs/JobFlowDag.svelte?raw';
import jobHooksStripSource from '../src/lib/components/jobs/JobHooksStrip.svelte?raw';
import jobYamlBlockSource from '../src/lib/components/jobs/JobYamlBlock.svelte?raw';
import {
	approveJobStep,
	assembleStepLogLines,
	buildHooksMap,
	buildJobGraph,
	buildJobPayload,
	cancelJobRun,
	canCancelRun,
	createJob,
	createJobRunPoller,
	createJobRunState,
	createJobYamlState,
	createJobsState,
	deleteJob,
	emptyHookSelection,
	emptyJobForm,
	extractJobSteps,
	fetchJobRunLog,
	fetchJobYaml,
	filterJobsByStatus,
	filterLogLines,
	formatJobYaml,
	formatRunNumber,
	hasActiveJobRuns,
	highlightLogParts,
	hooksFromJob,
	importJobYaml,
	inlineHookLabel,
	isHistoryRun,
	isActiveJobStatus,
	JOB_POLL_INTERVAL_MS,
	jobHookCount,
	jobHookDisplays,
	jobHookStripItems,
	jobListCounts,
	jobModeShortKey,
	jobSteps,
	jobSummary,
	jobTemplate,
	jobToForm,
	jobYamlTemplate,
	loadJobRuns,
	loadJobs,
	layoutJobGraph,
	latestRunMap,
	loadJobYaml,
	needsApproval,
	outputJSON,
	parseJobDefinition,
	pollJobRunDetail,
	recentRunsForDropdown,
	rejectJobStep,
	runBelongsToJob,
	runJob,
	runStatusMeta,
	sanitizeStepOutput,
	sanitizeWarningMessage,
	selectJobRun,
	sortJobRunsNewestFirst,
	stepStatusMeta,
	UNRESOLVED_HOOK_LABEL,
	updateJob,
	updateJobYaml,
	visibleStepLog,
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
		run_number: 1,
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
		getJob: vi.fn(async (id: string) => jobs.find((item) => item.id === id) ?? job({ id })),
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
		updateJobYaml: vi.fn(async (id: string, yaml: string) => {
			const existing = jobs.find((item) => item.id === id) ?? job({ id });
			const nameMatch = /^name:\s*(.+)$/m.exec(yaml);
			const updated = job({
				...existing,
				name: nameMatch?.[1]?.trim() || existing.name
			});
			const index = jobs.findIndex((item) => item.id === id);
			if (index >= 0) jobs[index] = updated;
			else jobs.push(updated);
			return updated;
		}),
		formatJobYaml: vi.fn(async (yaml: string) => `${yaml.trim()}\n`),
		getJobYaml: vi.fn(async (id: string) => `version: 1\nname: ${id}\n`),
		listRuns: vi.fn(async (query) => {
			const filtered = query?.jobId
				? runs.filter((item) => item.job_id === query.jobId)
				: runs;
			const limit = query?.limit ?? filtered.length;
			return filtered.slice(0, limit).map((item) => ({ ...item }));
		}),
		getRun: vi.fn(async (id) => ({ ...(runs.find((item) => item.id === id) ?? run()), id })),
		getRunLog: vi.fn(async (runId: string) => ({
			run_id: runId,
			available: true,
			content: 'line one\nline two',
			size_bytes: 20
		})),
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

describe('Jobs Wave 3 source contracts', () => {
	it('renders the read-only Jobs list with filters and run/cancel actions but no YAML edit dialog', () => {
		expect(jobsPageSource).toContain("i18n.t('jobs.title')");
		expect(jobsPageSource).toContain('jobListCounts');
		expect(jobsPageSource).toContain('filterJobsByStatus');
		expect(jobsPageSource).toContain('jobFlowSummary');
		expect(jobsPageSource).toContain('createJobRunPoller');
		expect(jobsPageSource).toContain('hasActiveJobRuns');
		expect(jobsPageSource).toContain('cancelJobRun');
		expect(jobsPageSource).toContain('stopPoller');
		expect(jobsPageSource).toContain('destroyed = true');
		expect(jobsPageSource).toContain('let destroyed = false;');
		expect(jobsPageSource).not.toContain(['JobYaml', 'Dialog'].join(''));
		expect(jobsPageSource).not.toContain('Create job');
		expect(jobsPageSource).not.toContain('Edit job');
		expect(jobsPageSource).not.toContain('toLocaleString');
		expect(jobsPageSource).not.toContain('new Intl');
		expect(jobsPageSource).not.toContain('{#if gitManaged}');
		expect(jobsPageSource).toContain('event.target !== event.currentTarget');
	});

	it('renders the detail DAG, run history dropdown, logs filter, approval banner and hooks strip', () => {
		expect(jobDetailSource).toContain('JobFlowDag');
		expect(jobDetailSource).toContain('JobHooksStrip');
		expect(jobDetailSource).toContain('ApprovalDialog');
		expect(jobDetailSource).toContain('pollJobRunDetail');
		expect(jobDetailSource).toContain('createJobRunPoller');
		expect(jobDetailSource).toContain('stopPoller');
		expect(jobDetailSource).toContain('filterLogLines');
		expect(jobDetailSource).toContain('highlightLogParts');
		expect(jobDetailSource).toContain('recentRunsForDropdown');
		expect(jobDetailSource).toContain("i18n.t('jobs.detail.viewAllActivity')");
		expect(jobDetailSource).toContain('href="/activity"');
		expect(jobDetailSource).toContain("searchParams.get('run')");
		expect(jobDetailSource).toContain('loadStepLog');
		expect(jobDetailSource).toContain('fetchJobRunLog');
		expect(jobDetailSource).toContain('ApprovalDialog');
		expect(jobDetailSource).not.toContain(['JobYaml', 'Dialog'].join(''));
		expect(jobDetailSource).not.toContain('toLocaleString');
		expect(jobDetailSource).not.toContain('new Intl');
		expect(jobFlowDagSource).toContain('layoutJobGraph');
		expect(jobFlowDagSource).toContain('<svg');
		expect(jobFlowDagSource).toContain('data-flow-node');
		expect(jobHooksStripSource).toContain('jobHookStripItems');
		expect(jobHooksStripSource).toContain('hookCatalog');
		expect(jobHooksStripSource).toContain('catalogError');
		expect(jobDetailSource).toContain('createHooksApi');
		expect(jobDetailSource).toContain('hooksApi.listHooks()');
		expect(jobDetailSource).toContain('logLoadedRunId');
		expect(jobDetailSource).toContain('visibleStepLog');
		expect(jobDetailSource).toContain('data-log-error');
		expect(jobDetailSource).toContain('runBelongsToJob');
	});

	it('renders the read-only YAML page with highlighting and copy, and redirects legacy run links', () => {
		expect(jobYamlPageSource).toContain('JobYamlBlock');
		expect(jobYamlPageSource).toContain('copyTextToClipboard');
		expect(jobYamlPageSource).toContain("i18n.t('jobs.yaml.copied')");
		expect(jobYamlPageSource).not.toContain(['JobYaml', 'Dialog'].join(''));
		expect(jobYamlPageSource).not.toContain('Textarea');
		expect(jobYamlPageSource).not.toContain('Edit YAML');
		expect(jobYamlBlockSource).toContain('data-slot="code-block"');
		expect(jobYamlBlockSource).toContain('tokenizeYamlLine');
		expect(jobLegacyRunSource).toContain("goto(`/jobs/");
		expect(jobLegacyRunSource).toContain('?run=');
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

	it('guards YAML page rendering on the current job id', () => {
		expect(jobYamlPageSource).toContain('id !== jobId');
		expect(jobYamlPageSource).toContain('api.getJob(id)');
	});
});

describe('unified job YAML editor flow', () => {
	it('provides a helpful valid version 1 YAML template with all built-in actions', () => {
		const template = jobYamlTemplate();
		expect(template).toContain('version: 1');
		expect(template).toContain('uses: approval');
		expect(template).toContain('uses: check');
		expect(template).toContain('repo_name');
		expect(template.endsWith('\n')).toBe(true);
	});

	it('updates an existing job from YAML and merges the result into state', async () => {
		const state = createJobsState();
		const api = createFakeApi();
		await loadJobs(state, api);
		const updated = await updateJobYaml(
			state,
			api,
			'proc-1',
			'version: 1\nname: renamed-via-yaml\nsteps:\n  - id: a\n    uses: approval\n'
		);
		expect(updated).not.toBeNull();
		expect(api.updateJobYaml).toHaveBeenCalledWith(
			'proc-1',
			'version: 1\nname: renamed-via-yaml\nsteps:\n  - id: a\n    uses: approval\n'
		);
		expect(state.mutating).toBe(false);
		expect(state.notice).toContain('renamed-via-yaml');
		expect(state.jobs.find((item) => item.id === 'proc-1')?.name).toBe('renamed-via-yaml');
		expect(state.jobs).toHaveLength(1);
	});

	it('rejects blank YAML and unwinds mutating state on API failure', async () => {
		const state = createJobsState();
		const api = createFakeApi();
		expect(await updateJobYaml(state, api, 'proc-1', '   ')).toBeNull();
		expect(state.error).toContain('Paste');
		expect(api.updateJobYaml).not.toHaveBeenCalled();
		expect(state.mutating).toBe(false);

		api.updateJobYaml = vi.fn(async () => {
			throw new Error('invalid job YAML: missing repo_name');
		});
		expect(await updateJobYaml(state, api, 'proc-1', 'version: 1\nname: bad\n')).toBeNull();
		expect(state.error).toBe('invalid job YAML: missing repo_name');
		expect(state.mutating).toBe(false);
	});

	it('formats and validates YAML offline before saving', async () => {
		const api = createFakeApi();
		await expect(formatJobYaml(api, 'version: 1\nname: x\n')).resolves.toBe(
			'version: 1\nname: x\n'
		);
		expect(api.formatJobYaml).toHaveBeenCalledWith('version: 1\nname: x\n');
		await expect(formatJobYaml(api, '  ')).rejects.toThrow('Paste');

		api.formatJobYaml = vi.fn(async () => {
			throw new Error('invalid job YAML: unknown action');
		});
		await expect(formatJobYaml(api, 'uses: sh')).rejects.toThrow('unknown action');
	});

});

describe('job run auto-refresh polling', () => {
	afterEach(() => {
		vi.useRealTimers();
	});

	it('detects pending, running and waiting_approval statuses in runs and steps', () => {
		expect(JOB_POLL_INTERVAL_MS).toBe(2000);
		expect(isActiveJobStatus('pending')).toBe(true);
		expect(isActiveJobStatus('running')).toBe(true);
		expect(isActiveJobStatus('waiting_approval')).toBe(true);
		expect(isActiveJobStatus('completed')).toBe(false);
		expect(hasActiveJobRuns([run({ status: 'completed', steps: [] })])).toBe(false);
		expect(hasActiveJobRuns([run({ status: 'failed', steps: [] })])).toBe(false);
		expect(hasActiveJobRuns([run({ status: 'running' })])).toBe(true);
		expect(hasActiveJobRuns([run({ status: 'completed', steps: [step({ status: 'pending' })] })])).toBe(true);
		expect(hasActiveJobRuns([run({ status: 'waiting_approval' })])).toBe(true);
	});

	it('polls every 2000ms, stops on stop(), and clears the timer', async () => {
		vi.useFakeTimers();
		const poll = vi.fn(async () => {});
		const poller = createJobRunPoller({ poll });
		expect(poller.isActive()).toBe(false);
		poller.start();
		expect(poller.isActive()).toBe(true);
		expect(vi.getTimerCount()).toBe(1);
		expect(poll).not.toHaveBeenCalled();

		await vi.advanceTimersByTimeAsync(2000);
		expect(poll).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(2000);
		expect(poll).toHaveBeenCalledTimes(2);

		poller.stop();
		expect(poller.isActive()).toBe(false);
		expect(vi.getTimerCount()).toBe(0);
		await vi.advanceTimersByTimeAsync(8000);
		expect(poll).toHaveBeenCalledTimes(2);
	});

	it('uses a latest-request guard so stale poll completions do not re-arm the timer', async () => {
		vi.useFakeTimers();
		const first = deferred<void>();
		const second = deferred<void>();
		const poll = vi
			.fn()
			.mockImplementationOnce(() => first.promise)
			.mockImplementationOnce(() => second.promise);
		const poller = createJobRunPoller({ poll });
		poller.start();
		const firstPoll = poller.pollNow();
		const secondPoll = poller.pollNow();
		expect(poll).toHaveBeenCalledTimes(2);
		second.resolve();
		await secondPoll;
		expect(vi.getTimerCount()).toBe(1);
		first.resolve();
		await firstPoll;
		expect(vi.getTimerCount()).toBe(1);
		poller.stop();
		expect(vi.getTimerCount()).toBe(0);
	});

	it('guards job run list fetches against out-of-order responses', async () => {
		const state = createJobRunState();
		const api = createFakeApi();
		const first = deferred<JobRun[]>();
		const second = deferred<JobRun[]>();
		api.listRuns = vi
			.fn()
			.mockImplementationOnce(() => first.promise)
			.mockImplementationOnce(() => second.promise);
		const stale = loadJobRuns(state, api);
		const latest = loadJobRuns(state, api);
		second.resolve([run({ id: 'newer', status: 'completed' })]);
		await latest;
		first.resolve([run({ id: 'older', status: 'running' })]);
		await stale;
		expect(state.runs.map((item) => item.id)).toEqual(['newer']);
		expect(state.loading).toBe(false);
	});

	it('does not schedule timers when a poll finishes after stop or pollNow is called after teardown', async () => {
		vi.useFakeTimers();
		const pending = deferred<void>();
		const poll = vi.fn(() => pending.promise);
		const poller = createJobRunPoller({ poll });
		poller.start();
		const inFlight = poller.pollNow();
		poller.stop();
		pending.resolve();
		await inFlight;
		expect(vi.getTimerCount()).toBe(0);
		await poller.pollNow();
		expect(poll).toHaveBeenCalledTimes(1);
		expect(poller.isActive()).toBe(false);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('poller stops scheduling after the polling callback reports terminal state', async () => {
		vi.useFakeTimers();
		const state = createJobRunState();
		const api = createFakeApi();
		api.listRuns = vi.fn(async () => [run({ status: 'completed', steps: [] })]);
		let poller: ReturnType<typeof createJobRunPoller> | null = null;
		poller = createJobRunPoller({
			poll: async () => {
				await loadJobRuns(state, api);
				if (!hasActiveJobRuns(state.runs)) poller?.stop();
			}
		});
		poller.start();
		await vi.advanceTimersByTimeAsync(2000);
		expect(api.listRuns).toHaveBeenCalledTimes(1);
		expect(poller.isActive()).toBe(false);
		expect(vi.getTimerCount()).toBe(0);
	});
});



describe('Jobs Wave 3 flow helpers', () => {
	function runAt(number: number, status: string, jobId = 'proc-1', extra: Partial<JobRun> = {}): JobRun {
		return run({
			id: `run-${number}`,
			run_number: number,
			status,
			job_id: jobId,
			started_at: new Date(Date.parse(CREATED_AT) + number * 60_000).toISOString(),
			...extra
		});
	}

	it('builds per-job recent-5 dropdown history and run numbers', () => {
		const runs = [3, 1, 5, 2, 8, 7, 6, 4].map((number) => runAt(number, 'completed'));
		const sorted = sortJobRunsNewestFirst(runs);
		expect(sorted.map((item) => item.run_number)).toEqual([8, 7, 6, 5, 4, 3, 2, 1]);
		const recent = recentRunsForDropdown(runs);
		expect(recent).toHaveLength(5);
		expect(recent.map((item) => formatRunNumber(item))).toEqual(['#8', '#7', '#6', '#5', '#4']);
		expect(formatRunNumber(runAt(42, 'completed'))).toBe('#42');
	});

	it('computes list counts and filters from each job latest run only', () => {
		const jobs = [
			job({ id: 'j-run', name: 'run-job' }),
			job({ id: 'j-wait', name: 'wait-job' }),
			job({ id: 'j-fail', name: 'fail-job' }),
			job({ id: 'j-ok', name: 'ok-job' })
		];
		const runs = [
			runAt(1, 'completed', 'j-run'),
			runAt(2, 'running', 'j-run'),
			runAt(1, 'waiting_approval', 'j-wait'),
			runAt(1, 'completed', 'j-fail'),
			runAt(2, 'failed', 'j-fail'),
			runAt(1, 'completed', 'j-ok')
		];
		expect(jobListCounts(jobs, runs)).toEqual({ all: 4, running: 1, waiting: 1, failed: 1 });
		expect(filterJobsByStatus(jobs, runs, 'running').map((item) => item.id)).toEqual(['j-run']);
		expect(filterJobsByStatus(jobs, runs, 'waiting').map((item) => item.id)).toEqual(['j-wait']);
		expect(filterJobsByStatus(jobs, runs, 'failed').map((item) => item.id)).toEqual(['j-fail']);
		expect(filterJobsByStatus(jobs, runs, 'all')).toHaveLength(4);
		expect(latestRunMap(runs).get('j-fail')?.run_number).toBe(2);
	});

	it('extracts graph and stages definitions with action/uses aliases', () => {
		const compiled = {
			...job(),
			definition: {
				steps: [
					{
						id: 'backup',
						uses: 'backup',
						with: { backup_name: 'docs' },
						timeout: '2h',
						retry: { limit: 2, interval: '30s' }
					},
					{ id: 'verify', action: 'check', depends: ['backup'], timeout_sec: 90, retry_policy: { limit: 1, interval_sec: 15 } }
				]
			}
		} as Job;
		const steps = extractJobSteps(compiled);
		expect(steps).toHaveLength(2);
		expect(steps[0]).toMatchObject({ id: 'backup', action: 'backup', params: { backup_name: 'docs' }, timeout: '2h' });
		expect(steps[1]).toMatchObject({ id: 'verify', action: 'check', depends: ['backup'], timeout: '1m 30s' });
		expect(steps[1].retry).toMatchObject({ limit: 1, interval: '15s' });

		const staged = {
			...job(),
			mode: 'stages',
			definition: {
				stages: [
					{ name: 'first', steps: [{ id: 'a', action: 'backup' }, { id: 'b', action: 'check' }] },
					{ name: 'second', steps: [{ id: 'c', action: 'forget' }] }
				]
			}
		} as Job;
		expect(extractJobSteps(staged).map((item) => item.id)).toEqual(['a', 'b', 'c']);
	});

	it('builds safe DAG edges for graph shows, stages and fallback chains', () => {
		const graphJob = {
			...job(),
			definition: {
				steps: [
					{ id: 'a', action: 'backup', depends: [] },
					{ id: 'b', action: 'backup', depends: [] },
					{ id: 'c', action: 'check', depends: ['a', 'b'] },
					{ id: 'd', action: 'forget', depends: ['c'] }
				]
			}
		} as Job;
		const graph = buildJobGraph(graphJob);
		expect(graph.edges).toEqual([
			{ from: 'a', to: 'c' },
			{ from: 'b', to: 'c' },
			{ from: 'c', to: 'd' }
		]);
		expect(graph.isDag).toBe(true);
		expect(jobModeShortKey(graphJob)).toBe('jobs.list.modeDagShort');
		const layout = layoutJobGraph(graphJob);
		expect(layout.nodes).toHaveLength(4);
		expect(layout.edges).toHaveLength(3);
		expect(Number.isFinite(layout.width)).toBe(true);
		expect(Number.isFinite(layout.height)).toBe(true);
		expect(layout.nodes.every((node) => Number.isFinite(node.x) && Number.isFinite(node.y))).toBe(true);

		const stagedJob = {
			...job(),
			mode: 'stages',
			definition: {
				stages: [
					{ steps: [{ id: 'a', action: 'backup' }, { id: 'b', action: 'backup' }] },
					{ steps: [{ id: 'c', action: 'check' }] }
				]
			}
		} as Job;
		const staged = buildJobGraph(stagedJob);
		expect(staged.edges).toEqual([
			{ from: 'a', to: 'c' },
			{ from: 'b', to: 'c' }
		]);
		expect(staged.isDag).toBe(true);

		const linearJob = {
			...job(),
			definition: {
				steps: [
					{ id: 'a', action: 'backup' },
					{ id: 'b', action: 'check' },
					{ id: 'c', action: 'forget' }
				]
			}
		} as Job;
		const linear = buildJobGraph(linearJob);
		expect(linear.edges).toEqual([
			{ from: 'a', to: 'b' },
			{ from: 'b', to: 'c' }
		]);
		expect(linear.isDag).toBe(false);
		expect(jobModeShortKey(linearJob)).toBe('jobs.list.modeLinearShort');
	});

	it('drops missing dependencies and cycle-closing edges without throwing', () => {
		const broken = {
			...job(),
			definition: {
				steps: [
					{ id: 'a', action: 'backup', depends: ['missing'] },
					{ id: 'b', action: 'check', depends: ['c'] },
					{ id: 'c', action: 'forget', depends: ['b'] }
				]
			}
		} as Job;
		const graph = buildJobGraph(broken);
		expect(graph.steps).toHaveLength(3);
		expect(graph.edges).toHaveLength(1);
		expect(layoutJobGraph(broken).nodes).toHaveLength(3);
	});

	it('resolves named hook IDs to names and masks inline HTTP hook paths/queries/secrets', () => {
		const hookJob = {
			...job(),
			hooks: {
				on_start: ['hook-uuid-uptime'],
				on_success: [
					{
						http: {
							url: 'https://hooks.example.com/secret/path?token=super-secret',
							method: 'post',
							secret: 'never-render'
						}
					},
					{
						name: 'named-inline',
						enabled: false,
						http: { url: 'https://hooks.example.com/step', method: 'PUT' }
					}
				],
				on_failure: [
					{ http: { url: 'https://alerts.example.com/path', method: 'GET' } },
					'hook-uuid-missing'
				]
			}
		} as Job;
		const catalog = [{ id: 'hook-uuid-uptime', name: 'uptime-kuma' }];
		const displays = jobHookDisplays(hookJob, catalog);
		expect(displays.on_start[0]).toMatchObject({
			label: 'uptime-kuma',
			kind: 'named',
			hookId: 'hook-uuid-uptime'
		});
		expect(displays.on_success[0]).toMatchObject({ label: 'POST hooks.example.com', kind: 'inline' });
		expect(displays.on_success[1]).toMatchObject({ label: 'named-inline', enabled: false });
		expect(displays.on_failure[0]).toMatchObject({ label: 'GET alerts.example.com' });
		expect(displays.on_failure[1]).toMatchObject({
			label: UNRESOLVED_HOOK_LABEL,
			hookId: 'hook-uuid-missing',
			unresolved: true
		});
		expect(displays.on_failure[1].label).not.toContain('hook-uuid-missing');
		const raw = JSON.stringify(Object.values(displays).flat().map((item) => item.label));
		expect(raw).not.toContain('/secret/path');
		expect(raw).not.toContain('super-secret');
		expect(raw).not.toContain('never-render');
		expect(raw).not.toContain('hook-uuid-uptime');
		expect(inlineHookLabel({ url: 'https://user:pass@hooks.example.com/path?x=1' })).toBe(
			'POST hooks.example.com'
		);
	});

	it('derives hook strip status by hook_id first and sanitizes warning tooltips', () => {
		const hookJob = {
			...job(),
			hooks: {
				on_start: ['hook-start-id'],
				on_success: [{ http: { url: 'https://hooks.example.com/hook', method: 'POST' } }],
				on_failure: ['hook-fail-id']
			}
		} as Job;
		const catalog = [
			{ id: 'hook-start-id', name: 'start-hook' },
			{ id: 'hook-fail-id', name: 'failure-hook' }
		];
		const warningsRun = run({
			status: 'completed_with_warnings',
			warnings: [
				{
					hook_id: 'hook-start-id',
					hook_name: 'old-hook-label',
					trigger: 'on_start',
					status_code: 502,
					message: 'start delivery failed https://hooks.example.com/start?token=start-secret',
					at: CREATED_AT
				},
				{
					hook_id: 'inline',
					hook_name: 'POST hooks.example.com',
					trigger: 'on_success',
					status_code: 500,
					message: 'delivery failed to https://hooks.example.com/hook?token=abc',
					at: CREATED_AT
				}
			]
		});
		const items = jobHookStripItems(hookJob, warningsRun, catalog);
		const startItem = items.find((item) => item.label === 'start-hook');
		expect(startItem?.hookId).toBe('hook-start-id');
		expect(startItem?.status).toBe('warning');
		expect(startItem?.tooltip).toContain('HTTP 502');
		expect(startItem?.tooltip).not.toContain('token=start-secret');
		expect(startItem?.tooltip).not.toContain('/start');
		const warning = items.find((item) => item.label === 'POST hooks.example.com');
		expect(warning?.status).toBe('warning');
		expect(warning?.tooltip).toContain('HTTP 500');
		expect(warning?.tooltip).not.toContain('token=abc');
		expect(warning?.tooltip).not.toContain('.com/hook');
		expect(items.find((item) => item.label === 'failure-hook')?.status).toBe('not_applicable');
		expect(jobHookStripItems(hookJob, null, catalog).every((item) => item.status === 'pending')).toBe(true);
		const unresolvedItems = jobHookStripItems(hookJob, null, []);
		expect(unresolvedItems.every((item) => !item.label.includes('hook-'))).toBe(true);
		expect(
			unresolvedItems.filter((item) => item.kind === 'named').every((item) => item.unresolved)
		).toBe(true);
		expect(sanitizeWarningMessage('failed https://hooks.example.com/a/b?secret=1')).toBe(
			'failed https://hooks.example.com'
		);
	});

	it('assembles, filters and highlights step logs while masking output secrets', () => {
		const lines = assembleStepLogLines({
			persistedLog: {
				run_id: 'r1',
				available: true,
				content: 'Alpha line\nbeta line\nERROR failure',
				size_bytes: 30
			},
			output: { bytes: 1024, token: 'super-secret', nested: { password: 'pw' } },
			errorMsg: 'boom'
		});
		expect(lines[0]).toBe('Alpha line');
		expect(lines.join('\n')).toContain('"bytes": 1024');
		expect(lines.join('\n')).not.toContain('super-secret');
		expect(lines.join('\n')).not.toContain('"pw"');
		expect(lines.some((line) => line.includes('***'))).toBe(true);
		expect(lines[lines.length - 1]).toBe('boom');

		const filtered = filterLogLines(lines, 'LINE');
		expect(filtered.map((entry) => entry.index)).toEqual(
			lines.map((line, index) => (line.toLowerCase().includes('line') ? index + 1 : 0)).filter(Boolean)
		);
		expect(highlightLogParts('Alpha LINE beta', 'line')).toEqual([
			{ text: 'Alpha ', match: false },
			{ text: 'LINE', match: true },
			{ text: ' beta', match: false }
		]);
		expect(sanitizeStepOutput({ secret: 'x', nested: { API_KEY: 'y' } })).toEqual({
			secret: '***',
			nested: { API_KEY: '***' }
		});
		expect(assembleStepLogLines({ persistedLog: { run_id: 'r', available: false, content: 'hidden', size_bytes: 6 }, output: null, errorMsg: '' })).toEqual([]);
	});

	it('polls detail runs without switching away from a selected history run and stops on terminal', async () => {
		const api = createFakeApi();
		const current = runAt(2, 'running', 'proc-1');
		const historical = runAt(1, 'completed', 'proc-1');
		const byId = new Map<string, JobRun>([
			[current.id, current],
			[historical.id, historical]
		]);
		api.listRuns = vi.fn(async () => [
			{ ...current, steps: null },
			{ ...historical, steps: null }
		]);
		api.getRun = vi.fn(async (id: string) => ({ ...(byId.get(id) ?? current) }));
		api.getRunLog = vi.fn(async (runId: string) => ({
			run_id: runId,
			available: true,
			content: 'log',
			size_bytes: 3
		}));

		const active = await pollJobRunDetail({
			api,
			jobId: 'proc-1',
			selectedRunId: historical.id
		});
		expect(active.run?.id).toBe(historical.id);
		expect(active.runs.map((item) => item.id)).toEqual([current.id, historical.id]);
		expect(active.active).toBe(true);

		byId.set(current.id, runAt(2, 'completed', 'proc-1'));
		api.listRuns = vi.fn(async () => [
			{ ...runAt(2, 'completed', 'proc-1'), steps: null },
			{ ...historical, steps: null }
		]);
		const terminal = await pollJobRunDetail({
			api,
			jobId: 'proc-1',
			selectedRunId: historical.id
		});
		expect(terminal.run?.id).toBe(historical.id);
		expect(terminal.active).toBe(false);
		expect(isHistoryRun(terminal.run, terminal.runs[0])).toBe(true);
		expect(await fetchJobRunLog(api, historical.id)).toMatchObject({ available: true, content: 'log' });
		expect(await fetchJobRunLog(api, '')).toBeNull();
	});
});


describe('Jobs review regression helpers', () => {
	it('only accepts deep-linked runs that belong to the current job', () => {
		expect(runBelongsToJob(run({ job_id: 'proc-1' }), 'proc-1')).toBe(true);
		expect(runBelongsToJob(run({ job_id: 'other-job' }), 'proc-1')).toBe(false);
		expect(runBelongsToJob(run({ job_id: undefined }), 'proc-1')).toBe(false);
		expect(runBelongsToJob(run({ job_id: 'proc-1' }), '')).toBe(false);
		expect(runBelongsToJob(null, 'proc-1')).toBe(false);
	});

	it('hides stale step logs until requested and loaded run ids both match selection', () => {
		const fetched = {
			run_id: 'run-new',
			available: true,
			content: 'fresh log',
			size_bytes: 9
		};
		expect(
			visibleStepLog({
				selectedStepRunId: 'run-new',
				requestedRunId: 'run-new',
				loadedRunId: 'run-new',
				log: fetched
			})
		).toEqual(fetched);
		expect(
			visibleStepLog({
				selectedStepRunId: 'run-new',
				requestedRunId: 'run-new',
				loadedRunId: 'run-old',
				log: { ...fetched, run_id: 'run-old', content: 'stale log' }
			})
		).toBeNull();
		expect(
			visibleStepLog({
				selectedStepRunId: 'run-new',
				requestedRunId: 'run-old',
				loadedRunId: 'run-new',
				log: fetched
			})
		).toBeNull();
		expect(
			visibleStepLog({
				selectedStepRunId: 'run-new',
				requestedRunId: 'run-new',
				loadedRunId: '',
				log: null
			})
		).toBeNull();
		expect(
			visibleStepLog({
				selectedStepRunId: '',
				requestedRunId: 'run-new',
				loadedRunId: 'run-new',
				log: fetched
			})
		).toBeNull();
	});

	it('guards list keydown and shows YAML badges for all jobs', () => {
		expect(jobsPageSource).toContain('event.target !== event.currentTarget');
		expect(jobsPageSource).toContain("href={`/jobs/${encodeURIComponent(job.id)}/yaml`}");
		expect(jobsPageSource).not.toContain('{#if gitManaged}');
		expect(jobDetailSource).toContain('logLoadedRunId');
		expect(jobDetailSource).toContain('data-log-error');
	});
});
