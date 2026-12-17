import type { components } from '$lib/api/schema';
import {
	createLatestRequestGuard,
	type LatestRequestGuard
} from '$lib/async/latest-request';
import {
	buildScheduleRequest,
	emptyScheduleForm,
	scheduleToForm,
	type ScheduleFormValues,
	type ScheduleRequest
} from '$lib/schedule';

export type Job = components['schemas']['JobResponse'];
export type JobRun = components['schemas']['JobRunResponse'];
export type JobStepRun = components['schemas']['JobStepRunResponse'];
export type JobTriggerResult = components['schemas']['JobRunTriggerResponse'];
export type CreateJobRequest = components['schemas']['CreateJobRequest'];
export type UpdateJobRequest = components['schemas']['UpdateJobRequest'];
export type ImportJobYAMLRequest = components['schemas']['ImportJobYAMLRequest'];
export type UpdateJobYAMLRequest = components['schemas']['UpdateJobYAMLRequest'];
export type FormatJobYAMLRequest = components['schemas']['FormatJobYAMLRequest'];
export type JobYAMLResponse = components['schemas']['JobYAMLResponse'];

export type JobMode = 'graph' | 'stages';
export type StepAction = 'plan' | 'backup' | 'check' | 'forget' | 'approval';

export const JOB_MODES: { value: JobMode; label: string; hint: string }[] = [
	{ value: 'graph', label: 'graph', hint: 'Steps with explicit dependencies (depends).' },
	{ value: 'stages', label: 'stages', hint: 'Ordered stages; every stage waits for the previous one.' }
];

export const STEP_ACTIONS: StepAction[] = ['plan', 'backup', 'check', 'forget', 'approval'];

export const HOOK_TRIGGERS = ['on_start', 'on_success', 'on_failure'] as const;
export type HookTrigger = (typeof HOOK_TRIGGERS)[number];

export interface HookSelection {
	on_start: string[];
	on_success: string[];
	on_failure: string[];
}

export interface JobFormValues {
	name: string;
	mode: JobMode;
	/** Pretty-printed JSON definition (steps for graph, stages for stages). */
	definition: string;
	hooks: HookSelection;
	schedule: ScheduleFormValues;
}

export type JobApi = {
	listJobs(): Promise<Job[]>;
	createJob(input: CreateJobRequest): Promise<Job>;
	updateJob(id: string, input: UpdateJobRequest): Promise<Job>;
	deleteJob(id: string): Promise<void>;
	runJob(id: string): Promise<JobTriggerResult>;
	importJobYaml?(yaml: string): Promise<Job>;
	importJobYAML?(yaml: string): Promise<Job>;
	updateJobYaml?(id: string, yaml: string): Promise<Job>;
	updateJobYAML?(id: string, yaml: string): Promise<Job>;
	formatJobYaml?(yaml: string): Promise<string>;
	formatJobYAML?(yaml: string): Promise<string>;
	getJobYaml?(id: string): Promise<string>;
	getJobYAML?(id: string): Promise<string>;
	listRuns(): Promise<JobRun[]>;
	getRun(id: string): Promise<JobRun>;
	cancelRun(id: string): Promise<JobRun>;
	approveStep(runId: string, stepId: string, approvedBy: string): Promise<JobStepRun>;
	rejectStep(
		runId: string,
		stepId: string,
		rejectedBy: string,
		reason: string
	): Promise<JobStepRun>;
};

export interface JobsState {
	loading: boolean;
	error: string | null;
	jobs: Job[];
	mutating: boolean;
	runningId: string | null;
	notice: string | null;
}

export interface JobYamlState {
	loading: boolean;
	error: string | null;
	yaml: string;
	jobId: string | null;
}

export interface JobRunState {
	loading: boolean;
	error: string | null;
	runs: JobRun[];
	selected: JobRun | null;
	selectedLoading: boolean;
	canceling: boolean;
	decidingStepId: string | null;
	actionError: string | null;
	notice: string | null;
}

export function createJobsState(): JobsState {
	return {
		loading: false,
		error: null,
		jobs: [],
		mutating: false,
		runningId: null,
		notice: null
	};
}

export function createJobYamlState(): JobYamlState {
	return {
		loading: false,
		error: null,
		yaml: '',
		jobId: null
	};
}

export function createJobRunState(): JobRunState {
	return {
		loading: false,
		error: null,
		runs: [],
		selected: null,
		selectedLoading: false,
		canceling: false,
		decidingStepId: null,
		actionError: null,
		notice: null
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

export function jobTemplate(mode: JobMode): string {
	const definition =
		mode === 'stages'
			? {
					stages: [
						{ name: 'backup', steps: [{ id: 'backup', action: 'backup' }] },
						{ name: 'verify', steps: [{ id: 'check', action: 'check' }] }
					]
				}
			: {
					steps: [
						{ id: 'backup', action: 'backup' },
						{ id: 'check', action: 'check', depends: ['backup'] }
					]
				};
	return JSON.stringify(definition, null, 2);
}

export function jobYamlTemplate(): string {
	return `version: 1
name: nightly-verify
on:
  cron: "0 3 * * *"
  timezone: UTC
  overlap: skip
steps:
  - id: approve
    uses: approval
    with:
      timeout: 24h
      message: Start nightly verification
  - id: verify
    uses: check
    with:
      repo_name: main-repo
      read_data_subset: 10%
`;
}

export const JOB_POLL_INTERVAL_MS = 2000;

export function isActiveJobStatus(status: string): boolean {
	return status === 'pending' || status === 'running' || status === 'waiting_approval';
}

export function hasActiveJobRuns(runs: JobRun[]): boolean {
	return runs.some(
		(run) =>
			isActiveJobStatus(run.status) ||
			(run.steps ?? []).some((step) => isActiveJobStatus(step.status))
	);
}

export interface JobRunPollerOptions {
	intervalMs?: number;
	poll: () => Promise<void> | void;
}

export interface JobRunPoller {
	start(): void;
	stop(): void;
	isActive(): boolean;
	pollNow(): Promise<void>;
}

/**
 * Creates a guarded timer that polls at a fixed interval (2s by default).
 * Only the newest poll may re-arm the timer, stop() aborts pending results and
 * clears the timer, and polling never overlaps itself.
 */
export function createJobRunPoller(options: JobRunPollerOptions): JobRunPoller {
	const intervalMs = options.intervalMs ?? JOB_POLL_INTERVAL_MS;
	const guard = createLatestRequestGuard();
	let timer: ReturnType<typeof setTimeout> | null = null;
	let active = false;

	function clearTimer(): void {
		if (timer === null) return;
		clearTimeout(timer);
		timer = null;
	}

	function arm(): void {
		if (!active || timer !== null) return;
		timer = setTimeout(() => {
			timer = null;
			void pollNow();
		}, intervalMs);
	}

	async function pollNow(): Promise<void> {
		if (!active) return;
		const { token } = guard.next();
		try {
			await options.poll();
		} catch {
			// Loaders persist their own error state; keep polling until stopped.
		} finally {
			if (active && guard.isLatest(token)) arm();
		}
	}

	return {
		start(): void {
			if (active) return;
			active = true;
			arm();
		},
		stop(): void {
			active = false;
			guard.reset();
			clearTimer();
		},
		isActive(): boolean {
			return active;
		},
		pollNow
	};
}

export function emptyHookSelection(): HookSelection {
	return { on_start: [], on_success: [], on_failure: [] };
}

export function emptyJobForm(mode: JobMode = 'graph'): JobFormValues {
	return {
		name: '',
		mode,
		definition: jobTemplate(mode),
		hooks: emptyHookSelection(),
		schedule: emptyScheduleForm()
	};
}

/** Normalizes the stored hooks map into the form's per-trigger id lists. */
export function hooksFromJob(hooks: Record<string, unknown> | null | undefined): HookSelection {
	const selection = emptyHookSelection();
	if (!hooks) return selection;
	for (const trigger of HOOK_TRIGGERS) {
		const value = hooks[trigger];
		const ids: string[] = [];
		if (Array.isArray(value)) {
			for (const entry of value) {
				if (typeof entry === 'string' && entry.trim() !== '') ids.push(entry.trim());
			}
		} else if (typeof value === 'string' && value.trim() !== '') {
			ids.push(value.trim());
		}
		selection[trigger] = [...new Set(ids)];
	}
	return selection;
}

/** Produces the hooks map persisted on the job (always all triggers). */
export function buildHooksMap(selection: HookSelection): Record<string, string[]> {
	const hooks: Record<string, string[]> = {};
	for (const trigger of HOOK_TRIGGERS) {
		hooks[trigger] = [...new Set((selection[trigger] ?? []).map((id) => id.trim()).filter(Boolean))];
	}
	return hooks;
}

export function jobToForm(job: Job): JobFormValues {
	const mode: JobMode = job.mode === 'stages' ? 'stages' : 'graph';
	return {
		name: job.name,
		mode,
		definition: JSON.stringify(job.definition ?? jobTemplate(mode), null, 2),
		hooks: hooksFromJob(job.hooks),
		schedule: scheduleToForm(job.schedule)
	};
}

export type DefinitionParse =
	| { ok: true; definition: Record<string, unknown> }
	| { ok: false; error: string };

const STEP_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_.-]*$/;
const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

function validateStep(raw: unknown, index: number, seen: Set<string>): string | null {
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
		return `Step ${index + 1} must be a JSON object.`;
	}
	const step = raw as Record<string, unknown>;
	const id = typeof step.id === 'string' ? step.id.trim() : '';
	if (!id) return `Step ${index + 1} is missing a non-empty "id".`;
	if (CONTROL_CHARS.test(id)) return `Step "${id}" contains control characters.`;
	if (!STEP_ID_PATTERN.test(id)) {
		return `Step id "${id}" must start with a letter or number and contain only letters, numbers, ".", "_" or "-".`;
	}
	if (seen.has(id)) return `Duplicate step id "${id}".`;
	seen.add(id);
	const action = typeof step.action === 'string' ? step.action.trim() : '';
	if (!STEP_ACTIONS.includes(action as StepAction)) {
		return `Step "${id}" has invalid action "${action}"; expected ${STEP_ACTIONS.join(', ')}.`;
	}
	if (step.depends !== undefined) {
		const depends = step.depends;
		const entries = Array.isArray(depends) ? depends : [depends];
		for (const entry of entries) {
			if (typeof entry !== 'string' || !STEP_ID_PATTERN.test(entry.trim())) {
				return `Step "${id}" has an invalid dependency; use a step id string or array of ids.`;
			}
		}
	}
	return null;
}

function normalizeStageSteps(raw: unknown): unknown[] | null {
	if (Array.isArray(raw)) return raw;
	if (raw && typeof raw === 'object' && Array.isArray((raw as Record<string, unknown>).steps)) {
		return (raw as Record<string, unknown>).steps as unknown[];
	}
	return null;
}

/**
 * Parses and validates a job definition document. The API compiles the
 * definition again, but the form must catch malformed JSON and obvious shape
 * mistakes before submitting.
 */
export function parseJobDefinition(raw: string, mode: JobMode): DefinitionParse {
	let parsed: unknown;
	try {
		parsed = JSON.parse(raw);
	} catch (error) {
		return {
			ok: false,
			error: `Definition is not valid JSON: ${error instanceof Error ? error.message : 'parse error'}`
		};
	}
	if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
		return { ok: false, error: 'Definition must be a JSON object.' };
	}
	const definition = parsed as Record<string, unknown>;
	const seen = new Set<string>();

	if (mode === 'stages') {
		const stages = definition.stages;
		if (!Array.isArray(stages) || stages.length === 0) {
			return { ok: false, error: 'Stages mode needs a non-empty "stages" array.' };
		}
		for (const [stageIndex, stage] of stages.entries()) {
			const steps = normalizeStageSteps(stage);
			if (!steps || steps.length === 0) {
				return { ok: false, error: `Stage ${stageIndex + 1} needs a non-empty "steps" array.` };
			}
			for (const [stepIndex, step] of steps.entries()) {
				const problem = validateStep(step, stepIndex, seen);
				if (problem) return { ok: false, error: `Stage ${stageIndex + 1}: ${problem}` };
			}
		}
		return { ok: true, definition };
	}

	const steps = definition.steps;
	if (!Array.isArray(steps) || steps.length === 0) {
		return { ok: false, error: 'Graph mode needs a non-empty "steps" array.' };
	}
	for (const [index, step] of steps.entries()) {
		const problem = validateStep(step, index, seen);
		if (problem) return { ok: false, error: problem };
	}
	for (const step of steps as Record<string, unknown>[]) {
		const depends = step.depends;
		if (depends === undefined || depends === null) continue;
		const entries = Array.isArray(depends) ? depends : [depends];
		for (const entry of entries) {
			if (!seen.has(String(entry))) {
				return { ok: false, error: `Step "${String(step.id)}" depends on unknown step "${String(entry)}".` };
			}
		}
	}
	return { ok: true, definition };
}

export type JobPayloadResult =
	| { ok: true; payload: CreateJobRequest }
	| { ok: false; error: string };

export function buildJobPayload(values: JobFormValues): JobPayloadResult {
	const name = values.name.trim();
	if (!name) return { ok: false, error: 'Job name is required.' };
	if (CONTROL_CHARS.test(name)) return { ok: false, error: 'Job name contains control characters.' };
	if (values.mode !== 'graph' && values.mode !== 'stages') {
		return { ok: false, error: 'Choose the graph or stages mode.' };
	}
	const parsed = parseJobDefinition(values.definition, values.mode);
	if (!parsed.ok) return parsed;
	const schedule = buildScheduleRequest(values.schedule);
	if (!schedule.ok) return { ok: false, error: schedule.error };
	return {
		ok: true,
		payload: {
			name,
			mode: values.mode,
			definition: parsed.definition,
			hooks: buildHooksMap(values.hooks),
			schedule: schedule.payload
		}
	};
}

/** Update requests accept the same fields as create, all optional on the wire. */
export function toUpdateJobRequest(payload: CreateJobRequest): UpdateJobRequest {
	return {
		name: payload.name,
		mode: payload.mode,
		definition: payload.definition,
		hooks: payload.hooks,
		schedule: payload.schedule
	};
}

export function jobSteps(job: Job): number {
	const definition = job.definition ?? {};
	if (job.mode === 'stages' && Array.isArray(definition.stages)) {
		return definition.stages.reduce<number>((total, stage) => {
			return total + (normalizeStageSteps(stage)?.length ?? 0);
		}, 0);
	}
	return Array.isArray(definition.steps) ? definition.steps.length : 0;
}

export function jobHookCount(job: Job): number {
	const selection = hooksFromJob(job.hooks);
	return HOOK_TRIGGERS.reduce((total, trigger) => total + selection[trigger].length, 0);
}

export function jobSummary(job: Job): string {
	const steps = jobSteps(job);
	const hooks = jobHookCount(job);
	return `${steps} step${steps === 1 ? '' : 's'} · ${hooks} hook${hooks === 1 ? '' : 's'}`;
}

export type StatusTone = 'default' | 'success' | 'warning' | 'muted' | 'danger';

export function runStatusMeta(status: string): { label: string; tone: StatusTone } {
	switch (status) {
		case 'running':
			return { label: 'Running', tone: 'default' };
		case 'waiting_approval':
			return { label: 'Waiting approval', tone: 'warning' };
		case 'completed':
			return { label: 'Completed', tone: 'success' };
		case 'completed_with_warnings':
			return { label: 'Completed with warnings', tone: 'warning' };
		case 'failed':
			return { label: 'Failed', tone: 'danger' };
		case 'canceled':
			return { label: 'Canceled', tone: 'muted' };
		case 'interrupted':
			return { label: 'Interrupted', tone: 'danger' };
		default:
			return { label: status, tone: 'muted' };
	}
}

export function stepStatusMeta(status: string): { label: string; tone: StatusTone } {
	switch (status) {
		case 'pending':
			return { label: 'Pending', tone: 'muted' };
		case 'running':
			return { label: 'Running', tone: 'default' };
		case 'waiting_approval':
			return { label: 'Waiting approval', tone: 'warning' };
		case 'completed':
			return { label: 'Completed', tone: 'success' };
		case 'completed_with_warnings':
			return { label: 'Warnings', tone: 'warning' };
		case 'failed':
			return { label: 'Failed', tone: 'danger' };
		case 'skipped':
			return { label: 'Skipped', tone: 'muted' };
		case 'timed_out':
			return { label: 'Timed out', tone: 'danger' };
		case 'canceled':
			return { label: 'Canceled', tone: 'muted' };
		case 'interrupted':
			return { label: 'Interrupted', tone: 'danger' };
		default:
			return { label: status, tone: 'muted' };
	}
}

export function canCancelRun(run: JobRun | null | undefined): boolean {
	return run?.status === 'running' || run?.status === 'waiting_approval';
}

export function needsApproval(step: JobStepRun | null | undefined): boolean {
	return step?.status === 'waiting_approval';
}

export function shortRunID(id: string | null | undefined): string {
	if (!id) return '—';
	return id.length > 12 ? id.slice(0, 8) : id;
}

const dateFormatter = new Intl.DateTimeFormat(undefined, {
	dateStyle: 'medium',
	timeStyle: 'short'
});

export function formatTimestamp(value: string | null | undefined): string {
	if (!value) return '—';
	const date = new Date(value);
	return Number.isNaN(date.getTime()) ? value : dateFormatter.format(date);
}

export function formatDuration(
	startedAt: string | null | undefined,
	finishedAt: string | null | undefined
): string {
	if (!startedAt) return '—';
	const start = new Date(startedAt).getTime();
	const end = finishedAt ? new Date(finishedAt).getTime() : Date.now();
	if (Number.isNaN(start) || Number.isNaN(end) || end < start) return '—';
	const totalSeconds = Math.max(0, Math.round((end - start) / 1000));
	const minutes = Math.floor(totalSeconds / 60);
	const seconds = totalSeconds % 60;
	return minutes > 0 ? `${minutes}m ${seconds}s` : `${seconds}s`;
}

export function outputJSON(output: Record<string, unknown> | null | undefined): string {
	if (!output || Object.keys(output).length === 0) return '';
	try {
		return JSON.stringify(output, null, 2);
	} catch {
		return '';
	}
}

function sortJobs(jobs: Job[]): Job[] {
	return [...jobs].sort((left, right) => left.name.localeCompare(right.name));
}

const jobListGuards = new WeakMap<JobsState, LatestRequestGuard>();

function jobListGuard(state: JobsState): LatestRequestGuard {
	let guard = jobListGuards.get(state);
	if (!guard) {
		guard = createLatestRequestGuard();
		jobListGuards.set(state, guard);
	}
	return guard;
}

export async function loadJobs(state: JobsState, api: JobApi): Promise<void> {
	const guard = jobListGuard(state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token);
	state.loading = true;
	state.error = null;
	try {
		const jobs = await api.listJobs();
		if (!isCurrent()) return;
		state.jobs = sortJobs(jobs);
	} catch (error) {
		if (!isCurrent()) return;
		state.error = describeError(error);
	} finally {
		if (isCurrent()) state.loading = false;
	}
}

export async function createJob(
	state: JobsState,
	api: JobApi,
	values: JobFormValues
): Promise<Job | null> {
	const built = buildJobPayload(values);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const created = await api.createJob(built.payload);
		state.jobs = sortJobs([...state.jobs, created]);
		state.notice = `Job ${created.name} created.`;
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateJob(
	state: JobsState,
	api: JobApi,
	id: string,
	values: JobFormValues
): Promise<Job | null> {
	const built = buildJobPayload(values);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const updated = await api.updateJob(id, toUpdateJobRequest(built.payload));
		state.jobs = sortJobs(
			state.jobs.map((job) => (job.id === id ? updated : job))
		);
		state.notice = `Job ${updated.name} updated.`;
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteJob(
	state: JobsState,
	api: JobApi,
	id: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		await api.deleteJob(id);
		state.jobs = state.jobs.filter((job) => job.id !== id);
		state.notice = 'Job deleted.';
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function runJob(
	state: JobsState,
	api: JobApi,
	id: string
): Promise<JobTriggerResult | null> {
	state.runningId = id;
	state.error = null;
	state.notice = null;
	try {
		const result = await api.runJob(id);
		state.notice = `Job run ${result.job_run_id} queued.`;
		return result;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.runningId = null;
	}
}

function yamlImporter(api: JobApi): (yaml: string) => Promise<Job> {
	const importer = api.importJobYaml ?? api.importJobYAML;
	if (!importer) {
		throw new Error('Job YAML import is not available in this client.');
	}
	return (yaml: string) => importer.call(api, yaml);
}

function yamlLoader(api: JobApi): (id: string) => Promise<string> {
	const loader = api.getJobYaml ?? api.getJobYAML;
	if (!loader) {
		throw new Error('Job YAML preview is not available in this client.');
	}
	return (id: string) => loader.call(api, id);
}

export async function importJobYaml(
	state: JobsState,
	api: JobApi,
	yaml: string
): Promise<Job | null> {
	if (!yaml || yaml.trim() === '') {
		state.error = 'Paste a Job YAML document first.';
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const created = await yamlImporter(api)(yaml);
		state.jobs = sortJobs([
			...state.jobs.filter((job) => job.id !== created.id && job.name !== created.name),
			created
		]);
		state.notice = `Job ${created.name} imported from YAML.`;
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function fetchJobYaml(api: JobApi, id: string): Promise<string> {
	return yamlLoader(api)(id);
}

function yamlUpdater(api: JobApi): (id: string, yaml: string) => Promise<Job> {
	const updater = api.updateJobYaml ?? api.updateJobYAML;
	if (!updater) {
		throw new Error('Job YAML update is not available in this client.');
	}
	return (id: string, yaml: string) => updater.call(api, id, yaml);
}

function yamlFormatter(api: JobApi): (yaml: string) => Promise<string> {
	const formatter = api.formatJobYaml ?? api.formatJobYAML;
	if (!formatter) {
		throw new Error('Job YAML formatting is not available in this client.');
	}
	return (yaml: string) => formatter.call(api, yaml);
}

export async function updateJobYaml(
	state: JobsState,
	api: JobApi,
	id: string,
	yaml: string
): Promise<Job | null> {
	if (!yaml || yaml.trim() === '') {
		state.error = 'Paste a Job YAML document first.';
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const updated = await yamlUpdater(api)(id, yaml);
		state.jobs = sortJobs(
			state.jobs.some((job) => job.id === id)
				? state.jobs.map((job) => (job.id === id ? updated : job))
				: [...state.jobs, updated]
		);
		state.notice = `Job ${updated.name} updated from YAML.`;
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function formatJobYaml(api: JobApi, yaml: string): Promise<string> {
	if (!yaml || yaml.trim() === '') {
		throw new Error('Paste a Job YAML document first.');
	}
	return yamlFormatter(api)(yaml);
}

const jobYamlGuards = new WeakMap<JobYamlState, LatestRequestGuard>();

function jobYamlGuard(state: JobYamlState): LatestRequestGuard {
	let guard = jobYamlGuards.get(state);
	if (!guard) {
		guard = createLatestRequestGuard();
		jobYamlGuards.set(state, guard);
	}
	return guard;
}

export async function loadJobYaml(
	state: JobYamlState,
	api: JobApi,
	id: string
): Promise<string | null> {
	const guard = jobYamlGuard(state);
	const { token } = guard.next();
	const isCurrent = () => state.jobId === id && guard.isLatest(token);
	if (state.jobId !== id) {
		state.yaml = '';
		state.jobId = id;
	}
	state.loading = true;
	state.error = null;
	try {
		const yaml = await yamlLoader(api)(id);
		if (!isCurrent()) return null;
		state.yaml = yaml;
		return yaml;
	} catch (error) {
		if (isCurrent()) {
			state.yaml = '';
			state.error = describeError(error);
		}
		return null;
	} finally {
		if (isCurrent()) state.loading = false;
	}
}

const jobRunGuards = new WeakMap<JobRunState, LatestRequestGuard>();

function jobRunGuard(state: JobRunState): LatestRequestGuard {
	let guard = jobRunGuards.get(state);
	if (!guard) {
		guard = createLatestRequestGuard();
		jobRunGuards.set(state, guard);
	}
	return guard;
}

export async function loadJobRuns(
	state: JobRunState,
	api: JobApi
): Promise<void> {
	const guard = jobRunGuard(state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token);
	state.loading = true;
	state.error = null;
	try {
		const runs = await api.listRuns();
		if (!isCurrent()) return;
		state.runs = runs;
	} catch (error) {
		if (!isCurrent()) return;
		state.error = describeError(error);
	} finally {
		if (isCurrent()) state.loading = false;
	}
}

export async function selectJobRun(
	state: JobRunState,
	api: JobApi,
	id: string
): Promise<JobRun | null> {
	state.selectedLoading = true;
	state.actionError = null;
	try {
		const run = await api.getRun(id);
		state.selected = run;
		state.runs = state.runs.some((candidate) => candidate.id === run.id)
			? state.runs.map((candidate) => (candidate.id === run.id ? run : candidate))
			: [run, ...state.runs];
		return run;
	} catch (error) {
		state.actionError = describeError(error);
		return null;
	} finally {
		state.selectedLoading = false;
	}
}

export async function cancelJobRun(
	state: JobRunState,
	api: JobApi,
	id: string
): Promise<boolean> {
	state.canceling = true;
	state.actionError = null;
	state.notice = null;
	try {
		const run = await api.cancelRun(id);
		state.selected = state.selected?.id === run.id ? run : state.selected;
		state.runs = state.runs.map((candidate) => (candidate.id === run.id ? run : candidate));
		state.notice = 'Cancel requested. The job engine is stopping the run.';
		return true;
	} catch (error) {
		state.actionError = describeError(error);
		return false;
	} finally {
		state.canceling = false;
	}
}

function updateDecidedStep(state: JobRunState, step: JobStepRun): void {
	if (!state.selected) return;
	const steps = state.selected.steps ?? [];
	state.selected = {
		...state.selected,
		steps: steps.some((candidate) => candidate.id === step.id)
			? steps.map((candidate) => (candidate.id === step.id ? step : candidate))
			: [...steps, step]
	};
}

export async function approveJobStep(
	state: JobRunState,
	api: JobApi,
	runId: string,
	stepId: string,
	approvedBy: string
): Promise<boolean> {
	const actor = approvedBy.trim();
	if (!actor) {
		state.actionError = 'Enter who is approving this step.';
		return false;
	}
	state.decidingStepId = stepId;
	state.actionError = null;
	state.notice = null;
	try {
		const step = await api.approveStep(runId, stepId, actor);
		updateDecidedStep(state, step);
		state.notice = `Step ${stepId} approved by ${actor}.`;
		return true;
	} catch (error) {
		state.actionError = describeError(error);
		return false;
	} finally {
		state.decidingStepId = null;
	}
}

export async function rejectJobStep(
	state: JobRunState,
	api: JobApi,
	runId: string,
	stepId: string,
	rejectedBy: string,
	reason: string
): Promise<boolean> {
	const actor = rejectedBy.trim();
	const message = reason.trim();
	if (!actor) {
		state.actionError = 'Enter who is rejecting this step.';
		return false;
	}
	if (!message) {
		state.actionError = 'Enter a rejection reason.';
		return false;
	}
	state.decidingStepId = stepId;
	state.actionError = null;
	state.notice = null;
	try {
		const step = await api.rejectStep(runId, stepId, actor, message);
		updateDecidedStep(state, step);
		state.notice = `Step ${stepId} rejected by ${actor}.`;
		return true;
	} catch (error) {
		state.actionError = describeError(error);
		return false;
	} finally {
		state.decidingStepId = null;
	}
}

// Acronym-friendly aliases kept for callers that spell YAML in upper case.
export const importJobYAML = importJobYaml;
export const updateJobYAML = updateJobYaml;
export const formatJobYAML = formatJobYaml;
export const loadJobYAML = loadJobYaml;
export const fetchJobYAML = fetchJobYaml;
