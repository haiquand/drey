import dagre from '@dagrejs/dagre';
import type { components } from '$lib/api/schema';
import type { MessageKey } from '$lib/i18n/en';
import { preferences } from '$lib/preferences.svelte';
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
export type JobRunWarning = components['schemas']['JobRunWarning'];
export type JobRunLog = components['schemas']['RunLogResponse'];
export type JobRunListResponse = components['schemas']['JobRunListResponse'];
export type JobYamlResponse = components['schemas']['JobYAMLResponse'];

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

export interface JobRunQuery {
	jobId?: string;
	limit?: number;
}

export type JobApi = {
	listJobs(): Promise<Job[]>;
	getJob(id: string): Promise<Job>;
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
	listRuns(query?: JobRunQuery): Promise<JobRun[]>;
	getRun(id: string): Promise<JobRun>;
	getRunLog(runId: string): Promise<JobRunLog>;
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

export function formatTimestamp(value: string | null | undefined, now?: Date): string {
	if (!value) return '—';
	return preferences.formatTimestamp(value, { now });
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
	api: JobApi,
	query?: JobRunQuery
): Promise<void> {
	const guard = jobRunGuard(state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token);
	state.loading = true;
	state.error = null;
	try {
		const runs = query ? await api.listRuns(query) : await api.listRuns();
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

// ---------------------------------------------------------------------------
// Jobs Wave 3 helpers: read-only list/detail presentation, DAG layout, hooks,
// step logs and polling. These helpers stay pure so the Svelte pages and the
// vitest suite exercise the same behavior.
// ---------------------------------------------------------------------------

export const JOB_RUN_RECENT_LIMIT = 5;
export const JOB_RUN_LIST_LIMIT = 50;
export const JOB_GRAPH_NODE_WIDTH = 216;
export const JOB_GRAPH_NODE_HEIGHT = 92;
export const JOB_GRAPH_NODE_GAP = 18;
export const JOB_GRAPH_RANK_GAP = 56;
export const JOB_LOG_POLL_INTERVAL_MS = 2000;

const JOB_KIND_CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

export function isTerminalJobRunStatus(status: string | null | undefined): boolean {
	switch ((status ?? '').trim()) {
		case 'completed':
		case 'completed_with_warnings':
		case 'failed':
		case 'canceled':
		case 'interrupted':
			return true;
		default:
			return false;
	}
}

export function isRunningJobRunStatus(status: string | null | undefined): boolean {
	return (status ?? '').trim() === 'running';
}

export function isWaitingJobRunStatus(status: string | null | undefined): boolean {
	return (status ?? '').trim() === 'waiting_approval';
}

export function formatRunNumber(run: Pick<JobRun, 'run_number'> | null | undefined): string {
	const value = Number(run?.run_number ?? 0);
	if (!Number.isFinite(value) || value <= 0) return '#—';
	return `#${Math.trunc(value)}`;
}

export function sortJobRunsNewestFirst(runs: readonly JobRun[]): JobRun[] {
	return [...runs].sort((left, right) => {
		const leftNumber = Number(left.run_number ?? 0);
		const rightNumber = Number(right.run_number ?? 0);
		if (leftNumber !== rightNumber) return rightNumber - leftNumber;
		const leftTime = Date.parse(left.started_at ?? '');
		const rightTime = Date.parse(right.started_at ?? '');
		if (!Number.isNaN(leftTime) && !Number.isNaN(rightTime) && leftTime !== rightTime) {
			return rightTime - leftTime;
		}
		return (right.id ?? '').localeCompare(left.id ?? '');
	});
}

export function latestRunForJob(runs: readonly JobRun[], jobId: string): JobRun | null {
	const matches = (runs ?? []).filter((run) => (run.job_id ?? '') === jobId);
	if (matches.length === 0) return null;
	return sortJobRunsNewestFirst(matches)[0] ?? null;
}

export function latestRunMap(runs: readonly JobRun[]): Map<string, JobRun> {
	const sorted = sortJobRunsNewestFirst(runs);
	const map = new Map<string, JobRun>();
	for (const run of sorted) {
		const jobId = (run.job_id ?? '').trim();
		if (!jobId || map.has(jobId)) continue;
		map.set(jobId, run);
	}
	return map;
}

export type JobStatusFilter = 'all' | 'running' | 'waiting' | 'failed';

export interface JobListCounts {
	all: number;
	running: number;
	waiting: number;
	failed: number;
}

export function jobListCounts(jobs: readonly Job[], runs: readonly JobRun[]): JobListCounts {
	const latest = latestRunMap(runs);
	const counts: JobListCounts = { all: jobs.length, running: 0, waiting: 0, failed: 0 };
	for (const job of jobs) {
		const status = latest.get(job.id)?.status ?? '';
		if (isRunningJobRunStatus(status) || status === 'pending') counts.running += 1;
		else if (isWaitingJobRunStatus(status)) counts.waiting += 1;
		else if (status === 'failed') counts.failed += 1;
	}
	return counts;
}

export function filterJobsByStatus(
	jobs: readonly Job[],
	runs: readonly JobRun[],
	filter: JobStatusFilter
): Job[] {
	if (filter === 'all') return [...jobs];
	const latest = latestRunMap(runs);
	return jobs.filter((job) => {
		const status = latest.get(job.id)?.status ?? '';
		if (filter === 'running') return isRunningJobRunStatus(status) || status === 'pending';
		if (filter === 'waiting') return isWaitingJobRunStatus(status);
		if (filter === 'failed') return status === 'failed';
		return true;
	});
}

export function recentRunsForDropdown(
	runs: readonly JobRun[],
	limit = JOB_RUN_RECENT_LIMIT
): JobRun[] {
	return sortJobRunsNewestFirst(runs).slice(0, Math.max(0, limit));
}

export function runStatusKey(status: string | null | undefined): MessageKey {
	switch ((status ?? '').trim()) {
		case 'pending':
			return 'jobs.status.pending';
		case 'running':
			return 'jobs.status.running';
		case 'waiting_approval':
			return 'jobs.status.waitingApproval';
		case 'completed':
			return 'jobs.status.completed';
		case 'completed_with_warnings':
			return 'jobs.status.completedWithWarnings';
		case 'failed':
			return 'jobs.status.failed';
		case 'canceled':
			return 'jobs.status.canceled';
		case 'interrupted':
			return 'jobs.status.interrupted';
		default:
			return 'jobs.status.never';
	}
}

export function stepStatusKey(status: string | null | undefined): MessageKey {
	switch ((status ?? '').trim()) {
		case 'pending':
			return 'jobs.status.pending';
		case 'running':
			return 'jobs.status.running';
		case 'waiting_approval':
			return 'jobs.status.waitingApproval';
		case 'completed':
			return 'jobs.status.completed';
		case 'completed_with_warnings':
			return 'jobs.status.completedWithWarnings';
		case 'failed':
			return 'jobs.status.failed';
		case 'skipped':
			return 'jobs.status.skipped';
		case 'timed_out':
			return 'jobs.status.timedOut';
		case 'canceled':
			return 'jobs.status.canceled';
		case 'interrupted':
			return 'jobs.status.interrupted';
		default:
			return 'jobs.status.pending';
	}
}

export type JobStatusTone = 'neutral' | 'success' | 'warning' | 'danger' | 'muted';

export function jobRunTone(status: string | null | undefined): JobStatusTone {
	switch ((status ?? '').trim()) {
		case 'running':
		case 'pending':
			return 'neutral';
		case 'waiting_approval':
			return 'warning';
		case 'completed':
			return 'success';
		case 'completed_with_warnings':
			return 'warning';
		case 'failed':
		case 'interrupted':
			return 'danger';
		case 'canceled':
		case 'skipped':
		case 'timed_out':
			return 'muted';
		default:
			return 'muted';
	}
}

export interface JobStepDef {
	id: string;
	action: string;
	depends: string[];
	hasExplicitDepends: boolean;
	params: Record<string, unknown>;
	timeout?: string;
	timeoutSec?: number;
	retry?: Record<string, unknown>;
	continueOn?: string;
	stageIndex?: number;
	stageName?: string;
	raw: Record<string, unknown>;
}

function asRecord(value: unknown): Record<string, unknown> | null {
	return value && typeof value === 'object' && !Array.isArray(value)
		? (value as Record<string, unknown>)
		: null;
}

function asStringArray(value: unknown): string[] {
	if (typeof value === 'string') {
		const trimmed = value.trim();
		return trimmed ? [trimmed] : [];
	}
	if (!Array.isArray(value)) return [];
	return value
		.map((entry) => (typeof entry === 'string' ? entry.trim() : ''))
		.filter((entry) => entry.length > 0);
}

function normalizeDepends(value: unknown): { values: string[]; explicit: boolean } {
	if (value === undefined || value === null) return { values: [], explicit: false };
	if (Array.isArray(value) || typeof value === 'string') {
		return { values: asStringArray(value), explicit: true };
	}
	return { values: [], explicit: false };
}

function stepTimeoutFromRaw(raw: Record<string, unknown>): {
	timeout?: string;
	timeoutSec?: number;
} {
	const timeoutSec = raw.timeout_sec;
	if (typeof timeoutSec === 'number' && Number.isFinite(timeoutSec) && timeoutSec > 0) {
		const total = Math.trunc(timeoutSec);
		const hours = Math.floor(total / 3600);
		const minutes = Math.floor((total % 3600) / 60);
		const seconds = total % 60;
		const parts: string[] = [];
		if (hours > 0) parts.push(`${hours}h`);
		if (minutes > 0) parts.push(`${minutes}m`);
		if (seconds > 0 || parts.length === 0) parts.push(`${seconds}s`);
		return { timeout: parts.join(' '), timeoutSec: total };
	}
	if (typeof raw.timeout === 'string' && raw.timeout.trim()) {
		return { timeout: raw.timeout.trim() };
	}
	return {};
}

function normalizeRetry(raw: Record<string, unknown>): Record<string, unknown> | undefined {
	const retryPolicy = asRecord(raw.retry_policy);
	const retry = asRecord(raw.retry);
	const source = retryPolicy ?? retry;
	if (!source) return undefined;
	const out: Record<string, unknown> = {};
	const limit = typeof source.limit === 'number' ? source.limit : undefined;
	if (limit !== undefined && Number.isFinite(limit)) out.limit = Math.trunc(limit);
	if (typeof source.interval === 'string' && source.interval.trim()) {
		out.interval = source.interval.trim();
	} else if (typeof source.interval_sec === 'number' && Number.isFinite(source.interval_sec)) {
		out.intervalSec = Math.trunc(source.interval_sec);
		out.interval = `${Math.trunc(source.interval_sec)}s`;
	}
	if (typeof source.backoff === 'string' && source.backoff.trim()) {
		out.backoff = source.backoff.trim();
	}
	return Object.keys(out).length > 0 ? out : undefined;
}

function normalizeContinueOn(value: unknown): string | undefined {
	const values = asStringArray(value);
	return values.length > 0 ? values.join(', ') : undefined;
}

function normalizeStepDef(
	raw: unknown,
	options: { stageIndex?: number; stageName?: string } = {}
): JobStepDef | null {
	const record = asRecord(raw);
	if (!record) return null;
	const id = typeof record.id === 'string' ? record.id.trim() : '';
	if (!id || JOB_KIND_CONTROL_CHARS.test(id)) return null;
	const actionValue =
		typeof record.action === 'string'
			? record.action
			: typeof record.uses === 'string'
				? record.uses
				: '';
	const action = actionValue.trim() || 'unknown';
	const params = asRecord(record.params) ?? asRecord(record.with) ?? {};
	const depends = normalizeDepends(record.depends !== undefined ? record.depends : record.needs);
	const timeout = stepTimeoutFromRaw(record);
	const continueOn = normalizeContinueOn(record.continue_on);
	const def: JobStepDef = {
		id,
		action,
		depends: depends.values,
		hasExplicitDepends: depends.explicit,
		params: { ...params },
		raw: record
	};
	if (timeout.timeout !== undefined) def.timeout = timeout.timeout;
	if (timeout.timeoutSec !== undefined) def.timeoutSec = timeout.timeoutSec;
	const retry = normalizeRetry(record);
	if (retry) def.retry = retry;
	if (continueOn) def.continueOn = continueOn;
	if (options.stageIndex !== undefined) def.stageIndex = options.stageIndex;
	if (options.stageName) def.stageName = options.stageName;
	return def;
}

function definitionStages(definition: Record<string, unknown>): unknown[] {
	if (!Array.isArray(definition.stages)) return [];
	return definition.stages;
}

/**
 * Extracts normalized steps from both graph (`steps`) and stages
 * (`stages[].steps` / `stages[][]`) job definitions.
 */
export function extractJobSteps(job: Pick<Job, 'definition'> | null | undefined): JobStepDef[] {
	const definition = asRecord(job?.definition);
	if (!definition) return [];
	const steps: JobStepDef[] = [];
	if (Array.isArray(definition.steps)) {
		for (const raw of definition.steps) {
			const normalized = normalizeStepDef(raw);
			if (normalized) steps.push(normalized);
		}
	}
	for (const [stageIndex, rawStage] of definitionStages(definition).entries()) {
		const stageRecord = asRecord(rawStage);
		const stageName =
			stageRecord && typeof stageRecord.name === 'string' ? stageRecord.name.trim() : '';
		const rawSteps = Array.isArray(rawStage)
			? rawStage
			: stageRecord && Array.isArray(stageRecord.steps)
				? stageRecord.steps
				: [];
		for (const rawStep of rawSteps) {
			const normalized = normalizeStepDef(rawStep, {
				stageIndex,
				stageName: stageName || undefined
			});
			if (normalized) steps.push(normalized);
		}
	}
	return steps;
}

export interface JobGraphNode extends JobStepDef {
	deps: string[];
}

export interface JobGraphEdge {
	from: string;
	to: string;
}

export interface JobGraph {
	steps: JobGraphNode[];
	edges: JobGraphEdge[];
	isDag: boolean;
}

function wouldCreateCycle(edges: readonly JobGraphEdge[], from: string, to: string): boolean {
	if (from === to) return true;
	const adjacency = new Map<string, string[]>();
	for (const edge of edges) {
		const list = adjacency.get(edge.from) ?? [];
		list.push(edge.to);
		adjacency.set(edge.from, list);
	}
	const stack = [to];
	const seen = new Set<string>();
	while (stack.length > 0) {
		const current = stack.pop() as string;
		if (current === from) return true;
		if (seen.has(current)) continue;
		seen.add(current);
		for (const next of adjacency.get(current) ?? []) stack.push(next);
	}
	return false;
}

/**
 * Builds a safe acyclic DAG for graph and stages definitions. Missing
 * dependencies and cycles are dropped defensively so the UI can still render
 * an imported or hand-edited definition without crashing.
 */
export function buildJobGraph(job: Pick<Job, 'mode' | 'definition'> | null | undefined): JobGraph {
	const extracted = extractJobSteps(job);
	const ids = new Set(extracted.map((step) => step.id));
	const anyExplicit = extracted.some((step) => step.hasExplicitDepends);
	let sequentialFallback = false;
	if ((job?.mode ?? 'graph') !== 'stages' && !anyExplicit) sequentialFallback = true;

	const nodes: JobGraphNode[] = [];
	const edges: JobGraphEdge[] = [];
	const stageBuckets = new Map<number, string[]>();
	for (const step of extracted) {
		if (step.stageIndex !== undefined) {
			const bucket = stageBuckets.get(step.stageIndex) ?? [];
			bucket.push(step.id);
			stageBuckets.set(step.stageIndex, bucket);
		}
	}
	const stageOrder = [...stageBuckets.keys()].sort((left, right) => left - right);
	const priorStagesByIndex = new Map<number, string[]>();
	let accumulated: string[] = [];
	for (const stageIndex of stageOrder) {
		priorStagesByIndex.set(stageIndex, [...accumulated]);
		accumulated = [...accumulated, ...(stageBuckets.get(stageIndex) ?? [])];
	}

	for (const [index, step] of extracted.entries()) {
		const requested: string[] = [];
		if (step.stageIndex !== undefined) {
			requested.push(...(priorStagesByIndex.get(step.stageIndex) ?? []));
		}
		if (step.hasExplicitDepends) {
			requested.push(...step.depends);
		} else if (sequentialFallback && index > 0) {
			requested.push(extracted[index - 1].id);
		}
		const deps: string[] = [];
		for (const dep of requested) {
			if (!dep || dep === step.id || !ids.has(dep) || deps.includes(dep)) continue;
			if (wouldCreateCycle(edges, dep, step.id)) continue;
			deps.push(dep);
			edges.push({ from: dep, to: step.id });
		}
		nodes.push({ ...step, deps });
	}

	const incoming = new Map<string, number>();
	const outgoing = new Map<string, number>();
	for (const edge of edges) {
		incoming.set(edge.to, (incoming.get(edge.to) ?? 0) + 1);
		outgoing.set(edge.from, (outgoing.get(edge.from) ?? 0) + 1);
	}
	let isDag = false;
	if (nodes.length > 1) {
		const roots = nodes.filter((node) => (incoming.get(node.id) ?? 0) === 0).length;
		isDag =
			roots > 1 ||
			[...incoming.values()].some((count) => count > 1) ||
			[...outgoing.values()].some((count) => count > 1) ||
			nodes.some((node) => node.deps.length > 1);
	}
	return { steps: nodes, edges, isDag };
}

export function jobFlowChain(job: Pick<Job, 'mode' | 'definition'> | null | undefined): string {
	const steps = extractJobSteps(job);
	if (steps.length === 0) return '—';
	return steps.map((step) => step.id).join(' → ');
}

export function jobFlowSummary(job: Pick<Job, 'mode' | 'definition'> | null | undefined): string {
	const chain = jobFlowChain(job);
	const steps = extractJobSteps(job);
	if (steps.length <= 4) return chain;
	return `${steps
		.slice(0, 3)
		.map((step) => step.id)
		.join(' → ')} → … (${steps.length} steps)`;
}

export function jobStepCount(job: Pick<Job, 'definition'> | null | undefined): number {
	return extractJobSteps(job).length;
}

export function jobMappingHint(job: Pick<Job, 'managed_by' | 'schedule'> | Pick<Job, 'managed_by'>): string {
	const managedBy = (job.managed_by ?? '').trim();
	return managedBy || 'ui';
}

export function jobModeLabelKey(job: Pick<Job, 'mode' | 'definition'> | null | undefined): MessageKey {
	return buildJobGraph(job).isDag ? 'jobs.list.modeDag' : 'jobs.list.modeLinear';
}

export function jobModeShortKey(job: Pick<Job, 'mode' | 'definition'> | null | undefined): MessageKey {
	return buildJobGraph(job).isDag ? 'jobs.list.modeDagShort' : 'jobs.list.modeLinearShort';
}

export interface JobGraphNodeLayout {
	id: string;
	x: number;
	y: number;
	width: number;
	height: number;
}

export interface JobGraphEdgeLayout {
	from: string;
	to: string;
	points: { x: number; y: number }[];
	path: string;
}

export interface JobGraphLayout {
	width: number;
	height: number;
	nodes: JobGraphNodeLayout[];
	edges: JobGraphEdgeLayout[];
	steps: JobGraphNode[];
	graph: JobGraph;
}

function pointsToPath(points: readonly { x: number; y: number }[]): string {
	if (points.length === 0) return '';
	const [first, ...rest] = points;
	let path = `M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`;
	if (rest.length === 1) {
		return `${path} L ${rest[0].x.toFixed(1)} ${rest[0].y.toFixed(1)}`;
	}
	for (const point of rest) {
		path += ` L ${point.x.toFixed(1)} ${point.y.toFixed(1)}`;
	}
	return path;
}

/** Lays out a job graph left-to-right (LR) with the local dagre dependency. */
export function layoutJobGraph(
	job: Pick<Job, 'mode' | 'definition'> | null | undefined,
	options: { nodeWidth?: number; nodeHeight?: number } = {}
): JobGraphLayout {
	const graph = buildJobGraph(job);
	const nodeWidth = options.nodeWidth ?? JOB_GRAPH_NODE_WIDTH;
	const nodeHeight = options.nodeHeight ?? JOB_GRAPH_NODE_HEIGHT;
	const nodes: JobGraphNodeLayout[] = [];
	const edges: JobGraphEdgeLayout[] = [];
	if (graph.steps.length === 0) {
		return { width: nodeWidth, height: nodeHeight, nodes, edges, steps: [], graph };
	}
	try {
		const g = new dagre.graphlib.Graph();
		g.setGraph({
			rankdir: 'LR',
			nodesep: JOB_GRAPH_NODE_GAP,
			ranksep: JOB_GRAPH_RANK_GAP,
			marginx: 8,
			marginy: 8,
			acyclicer: 'greedy'
		});
		g.setDefaultEdgeLabel(() => ({}));
		for (const step of graph.steps) g.setNode(step.id, { width: nodeWidth, height: nodeHeight });
		for (const edge of graph.edges) g.setEdge(edge.from, edge.to);
		dagre.layout(g);
		const info = g.graph();
		const width = Math.ceil(Number(info.width) || nodeWidth);
		const height = Math.ceil(Number(info.height) || nodeHeight);
		for (const step of graph.steps) {
			const node = g.node(step.id);
			if (!node) continue;
			nodes.push({
				id: step.id,
				x: Number(node.x) - nodeWidth / 2,
				y: Number(node.y) - nodeHeight / 2,
				width: nodeWidth,
				height: nodeHeight
			});
		}
		for (const edge of graph.edges) {
			const data = g.edge(edge.from, edge.to);
			const points = (data?.points ?? []).map((point: { x: number; y: number }) => ({
				x: Number(point.x),
				y: Number(point.y)
			}));
			edges.push({
				from: edge.from,
				to: edge.to,
				points,
				path: pointsToPath(points)
			});
		}
		return { width, height, nodes, edges, steps: graph.steps, graph };
	} catch {
		// Defensive fallback: simple left-to-right columns, never throw in render.
		const columns = new Map<number, JobGraphNode[]>();
		const depth = new Map<string, number>();
		const byId = new Map(graph.steps.map((step) => [step.id, step]));
		const computeDepth = (id: string, seen = new Set<string>()): number => {
			if (depth.has(id)) return depth.get(id) as number;
			if (seen.has(id)) return 0;
			seen.add(id);
			const node = byId.get(id);
			const parentDepths = (node?.deps ?? [])
				.filter((dep) => byId.has(dep))
				.map((dep) => computeDepth(dep, seen));
			const value = parentDepths.length > 0 ? Math.max(...parentDepths) + 1 : 0;
			depth.set(id, value);
			return value;
		};
		for (const step of graph.steps) {
			const value = computeDepth(step.id);
			const bucket = columns.get(value) ?? [];
			bucket.push(step);
			columns.set(value, bucket);
		}
		const columnKeys = [...columns.keys()].sort((left, right) => left - right);
		const maxRows = Math.max(1, ...columnKeys.map((key) => columns.get(key)?.length ?? 0));
		const width = columnKeys.length * (nodeWidth + JOB_GRAPH_RANK_GAP) + 16;
		const height = maxRows * (nodeHeight + JOB_GRAPH_NODE_GAP) + 16;
		for (const column of columnKeys) {
			const bucket = columns.get(column) ?? [];
			bucket.forEach((step, row) => {
				nodes.push({
					id: step.id,
					x: 8 + column * (nodeWidth + JOB_GRAPH_RANK_GAP),
					y: 8 + row * (nodeHeight + JOB_GRAPH_NODE_GAP),
					width: nodeWidth,
					height: nodeHeight
				});
			});
		}
		const positionById = new Map(nodes.map((node) => [node.id, node]));
		for (const edge of graph.edges) {
			const from = positionById.get(edge.from);
			const to = positionById.get(edge.to);
			if (!from || !to) continue;
			const points = [
				{ x: from.x + from.width, y: from.y + from.height / 2 },
				{ x: to.x, y: to.y + to.height / 2 }
			];
			edges.push({ ...edge, points, path: pointsToPath(points) });
		}
		return { width, height, nodes, edges, steps: graph.steps, graph };
	}
}

// ---------------------------------------------------------------------------
// Inline/named hook presentation and hook strip status
// ---------------------------------------------------------------------------

export interface JobHookCatalogEntry {
	id: string;
	name: string;
}

export const UNRESOLVED_HOOK_LABEL = 'Unresolved hook';

export interface JobHookDisplay {
	trigger: HookTrigger;
	label: string;
	kind: 'named' | 'inline';
	enabled: boolean;
	method?: string;
	host?: string;
	/** Stored hook id for named references (never rendered directly). */
	hookId?: string;
	unresolved?: boolean;
}

export type HookStripStatus = 'pending' | 'success' | 'warning' | 'not_applicable';

export interface JobHookStripItem extends JobHookDisplay {
	status: HookStripStatus;
	warning?: JobRunWarning;
	tooltip: string;
}

function safeHost(raw: unknown): string {
	if (typeof raw !== 'string') return '';
	const trimmed = raw.trim();
	if (!trimmed) return '';
	try {
		const parsed = new URL(trimmed);
		return parsed.host || '';
	} catch {
		// Defensive fallback: strip credentials/path/query manually.
		const withoutScheme = trimmed.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '');
		const authority = withoutScheme.split(/[/?#]/)[0] ?? '';
		return authority.includes('@') ? authority.slice(authority.lastIndexOf('@') + 1) : authority;
	}
}

function safeMethod(raw: unknown): string {
	if (typeof raw === 'string' && raw.trim()) return raw.trim().toUpperCase();
	return 'POST';
}

/** Displays an inline hook as `METHOD host`; paths, queries, tokens never leak. */
export function inlineHookLabel(http: Record<string, unknown> | null | undefined): string {
	const method = safeMethod(http?.method);
	const host = safeHost(http?.url);
	return host ? `${method} ${host}` : method;
}

/** Parses the stored `job.hooks` map into named and inline display labels. */
export function jobHookDisplays(
	job: Pick<Job, 'hooks'> | null | undefined,
	hookCatalog: ReadonlyArray<JobHookCatalogEntry> | null | undefined = null
): Record<HookTrigger, JobHookDisplay[]> {
	const result: Record<HookTrigger, JobHookDisplay[]> = {
		on_start: [],
		on_success: [],
		on_failure: []
	};
	const hooks = asRecord(job?.hooks);
	if (!hooks) return result;
	const catalog = new Map<string, string>();
	for (const entry of hookCatalog ?? []) {
		const id = (entry?.id ?? '').trim();
		const name = (entry?.name ?? '').trim();
		if (id && name) catalog.set(id, name);
	}
	for (const trigger of HOOK_TRIGGERS) {
		const value = hooks[trigger];
		const items = Array.isArray(value) ? value : value === undefined || value === null ? [] : [value];
		for (const item of items) {
			if (typeof item === 'string') {
				const hookId = item.trim();
				if (!hookId) continue;
				const resolvedName = catalog.get(hookId) ?? '';
				const label = resolvedName || UNRESOLVED_HOOK_LABEL;
				result[trigger].push({
					trigger,
					label,
					kind: 'named',
					enabled: true,
					hookId,
					...(resolvedName ? {} : { unresolved: true })
				});
				continue;
			}
			const record = asRecord(item);
			if (!record) continue;
			const http = asRecord(record.http);
			const name = typeof record.name === 'string' ? record.name.trim() : '';
			const enabled = record.enabled === false ? false : true;
			const method = safeMethod(http?.method);
			const host = safeHost(http?.url);
			const label = name || inlineHookLabel(http);
			result[trigger].push({
				trigger,
				label,
				kind: 'inline',
				enabled,
				method,
				host
			});
		}
	}
	return result;
}

export function sanitizeWarningMessage(message: string | null | undefined): string {
	const text = (message ?? '').trim();
	if (!text) return '';
	// Backend already redacts secrets; defensively reduce inline URL paths and
	// queries to scheme://host so warnings can never echo tokens into the DOM.
	return text.replace(/https?:\/\/[^\s"'<>]+/gi, (raw) => {
		try {
			const parsed = new URL(raw);
			return `${parsed.protocol}//${parsed.host}`;
		} catch {
			return raw.split(/[/?#]/)[0] ?? '';
		}
	});
}

export function jobRunWarnings(run: JobRun | null | undefined): JobRunWarning[] {
	return Array.isArray(run?.warnings) ? run?.warnings ?? [] : [];
}

function warningMatchesHook(warning: JobRunWarning, item: JobHookDisplay): boolean {
	const trigger = (warning.trigger ?? '').trim();
	if (trigger && trigger !== item.trigger) return false;
	const warningId = (warning.hook_id ?? '').trim();
	const itemId = (item.hookId ?? '').trim();
	if (warningId && itemId) return warningId === itemId;
	const name = (warning.hook_name ?? '').trim();
	if (!name) return true;
	if (item.unresolved) return false;
	return name.toLowerCase() === item.label.toLowerCase();
}

function formatWarningTooltip(warning: JobRunWarning): string {
	const parts: string[] = [];
	const message = sanitizeWarningMessage(warning.message);
	if (message) parts.push(message);
	if (typeof warning.status_code === 'number' && warning.status_code > 0) {
		parts.push(`HTTP ${warning.status_code}`);
	}
	if (warning.at) {
		parts.push(preferences.formatTimestamp(warning.at));
	}
	return parts.join(' · ');
}

function hookStatusFor(
	trigger: HookTrigger,
	run: JobRun | null | undefined,
	item: JobHookDisplay
): HookStripStatus {
	if (!item.enabled) return 'not_applicable';
	if (!run) return 'pending';
	const status = (run.status ?? '').trim();
	switch (trigger) {
		case 'on_start':
			return run.started_at ? 'success' : 'pending';
		case 'on_success':
			if (status === 'completed' || status === 'completed_with_warnings') return 'success';
			if (status === 'failed' || status === 'canceled' || status === 'interrupted') {
				return 'not_applicable';
			}
			return 'pending';
		case 'on_failure':
			if (status === 'failed' || status === 'interrupted') return 'success';
			if (status === 'completed' || status === 'completed_with_warnings' || status === 'canceled') {
				return 'not_applicable';
			}
			return 'pending';
		default:
			return 'pending';
	}
}

export function jobHookStripItems(
	job: Pick<Job, 'hooks'> | null | undefined,
	run: JobRun | null | undefined,
	hookCatalog: ReadonlyArray<JobHookCatalogEntry> | null | undefined = null
): JobHookStripItem[] {
	const displays = jobHookDisplays(job, hookCatalog);
	const warnings = jobRunWarnings(run);
	const items: JobHookStripItem[] = [];
	for (const trigger of HOOK_TRIGGERS) {
		for (const display of displays[trigger]) {
			const warning = warnings.find((candidate) => warningMatchesHook(candidate, display));
			const status: HookStripStatus = warning ? 'warning' : hookStatusFor(trigger, run, display);
			items.push({
				...display,
				status,
				...(warning ? { warning } : {}),
				tooltip: warning ? formatWarningTooltip(warning) : ''
			});
		}
	}
	return items;
}

// ---------------------------------------------------------------------------
// Step logs and sanitized output helpers
// ---------------------------------------------------------------------------

export interface StepLogInput {
	persistedLog?: JobRunLog | null;
	output?: Record<string, unknown> | null;
	errorMsg?: string | null;
}

export function assembleStepLogLines(input: StepLogInput): string[] {
	const lines: string[] = [];
	const content = input.persistedLog?.available ? input.persistedLog.content ?? '' : '';
	if (content.trim()) {
		for (const line of content.replace(/\r\n/g, '\n').split('\n')) {
			if (line.trim() !== '') lines.push(line);
		}
	}
	const output = sanitizeStepOutput(input.output);
	const outputText = output ? JSON.stringify(output, null, 2) : '';
	if (outputText) {
		for (const line of outputText.split('\n')) lines.push(line);
	}
	const errorMsg = sanitizeWarningMessage(input.errorMsg);
	if (errorMsg) lines.push(errorMsg);
	return lines;
}

export interface FilteredLogLine {
	index: number;
	line: string;
}

export function filterLogLines(lines: readonly string[], query: string): FilteredLogLine[] {
	const needle = query.trim().toLowerCase();
	return lines
		.map((line, index) => ({ index: index + 1, line }))
		.filter((entry) => !needle || entry.line.toLowerCase().includes(needle));
}

export interface HighlightSegment {
	text: string;
	match: boolean;
}

/** Splits a log line into plain/highlight segments without injecting HTML. */
export function highlightLogParts(line: string, query: string): HighlightSegment[] {
	const needle = query.trim();
	if (!needle) return line ? [{ text: line, match: false }] : [];
	const lowerLine = line.toLowerCase();
	const lowerNeedle = needle.toLowerCase();
	const parts: HighlightSegment[] = [];
	let cursor = 0;
	while (cursor <= line.length) {
		const found = lowerLine.indexOf(lowerNeedle, cursor);
		if (found < 0) {
			if (cursor < line.length) parts.push({ text: line.slice(cursor), match: false });
			break;
		}
		if (found > cursor) parts.push({ text: line.slice(cursor, found), match: false });
		parts.push({ text: line.slice(found, found + needle.length), match: true });
		cursor = found + needle.length;
	}
	return parts.length > 0 ? parts : [{ text: line, match: false }];
}

const SENSITIVE_KEY = /(password|passwd|secret|token|authorization|api[_-]?key|credential)/i;

export function sanitizeStepOutput(value: unknown, depth = 0): unknown {
	if (depth > 8) return '***';
	if (Array.isArray(value)) return value.map((entry) => sanitizeStepOutput(entry, depth + 1));
	if (value && typeof value === 'object') {
		const out: Record<string, unknown> = {};
		for (const [key, entry] of Object.entries(value as Record<string, unknown>)) {
			if (SENSITIVE_KEY.test(key)) {
				out[key] = '***';
			} else {
				out[key] = sanitizeStepOutput(entry, depth + 1);
			}
		}
		return out;
	}
	if (typeof value === 'string') return sanitizeWarningMessage(value);
	return value;
}

export function formatStepTimeout(def: Pick<JobStepDef, 'timeout' | 'timeoutSec'>): string {
	return def.timeout ?? '—';
}

export function formatStepRetry(def: Pick<JobStepDef, 'retry'>): string {
	if (!def.retry) return '—';
	const limit = def.retry.limit;
	const interval = def.retry.interval;
	const parts: string[] = [];
	if (typeof limit === 'number') parts.push(`${limit}×`);
	if (typeof interval === 'string') parts.push(interval);
	return parts.length > 0 ? parts.join(' ') : '—';
}

export function stepParamsEntries(def: Pick<JobStepDef, 'params'>): [string, unknown][] {
	return Object.entries(def.params ?? {});
}

export interface JobRunDetailPollInput {
	api: JobApi;
	jobId: string;
	selectedRunId?: string | null;
	limit?: number;
}

export interface JobRunDetailPollResult {
	runs: JobRun[];
	run: JobRun | null;
	active: boolean;
}

/**
 * One guarded refresh step for a job detail view: updates the per-job runs
 * list, reloads the explicitly selected run (never switches away from a
 * history selection) and reports whether polling should continue.
 */
export async function pollJobRunDetail(
	input: JobRunDetailPollInput
): Promise<JobRunDetailPollResult> {
	const limit = input.limit ?? JOB_RUN_LIST_LIMIT;
	const runs = sortJobRunsNewestFirst(await input.api.listRuns({ jobId: input.jobId, limit }));
	let run: JobRun | null = null;
	const selectedId = (input.selectedRunId ?? '').trim();
	if (selectedId) {
		run = await input.api.getRun(selectedId);
	} else if (runs[0]) {
		run = await input.api.getRun(runs[0].id);
	}
	const runActive = Boolean(run && !isTerminalJobRunStatus(run.status));
	const stepActive =
		runActive &&
		Boolean(
			run?.steps?.some((step) => !isTerminalJobRunStatus(step.status) && step.status !== 'skipped')
		);
	const active = runActive || stepActive || hasActiveJobRuns(runs);
	return { runs, run, active };
}

export async function fetchJobRunLog(
	api: JobApi,
	runId: string | null | undefined
): Promise<JobRunLog | null> {
	const id = (runId ?? '').trim();
	if (!id) return null;
	return api.getRunLog(id);
}

// Additional exported projection used by the detail header.
export function currentRunForJob(runs: readonly JobRun[]): JobRun | null {
	return sortJobRunsNewestFirst(runs)[0] ?? null;
}

export function isHistoryRun(
	selected: JobRun | null | undefined,
	current: JobRun | null | undefined
): boolean {
	if (!selected || !current) return false;
	return selected.id !== current.id;
}
/** True only when the run belongs to the requested job id. */
export function runBelongsToJob(
	run: Pick<JobRun, 'job_id'> | null | undefined,
	jobId: string | null | undefined
): boolean {
	const target = (jobId ?? '').trim();
	const runJob = (run?.job_id ?? '').trim();
	return Boolean(target && runJob && runJob === target);
}

export interface VisibleStepLogInput {
	selectedStepRunId: string | null | undefined;
	requestedRunId: string | null | undefined;
	loadedRunId: string | null | undefined;
	log: JobRunLog | null | undefined;
}

/**
 * Exposes a fetched step log only when both the requested and loaded run ids
 * match the currently selected step's run id. Prevents flashing a previous
 * step's log while loading or after a failed request.
 */
export function visibleStepLog(input: VisibleStepLogInput): JobRunLog | null {
	const selected = (input.selectedStepRunId ?? '').trim();
	const requested = (input.requestedRunId ?? '').trim();
	const loaded = (input.loadedRunId ?? '').trim();
	if (!selected || !requested || !loaded || !input.log) return null;
	if (requested !== selected || loaded !== selected) return null;
	return input.log;
}
