import type { components } from '$lib/api/schema';
import {
	buildScheduleRequest,
	emptyScheduleForm,
	scheduleToForm,
	type ScheduleFormValues,
	type ScheduleRequest
} from '$lib/schedule';

export type Procedure = components['schemas']['ProcedureResponse'];
export type ProcedureRun = components['schemas']['ProcedureRunResponse'];
export type ProcedureStepRun = components['schemas']['ProcedureStepRunResponse'];
export type ProcedureTriggerResult = components['schemas']['ProcedureRunTriggerResponse'];
export type CreateProcedureRequest = components['schemas']['CreateProcedureRequest'];
export type UpdateProcedureRequest = components['schemas']['UpdateProcedureRequest'];

export type ProcedureMode = 'graph' | 'stages';
export type StepAction = 'plan' | 'backup' | 'check' | 'forget' | 'approval';

export const PROCEDURE_MODES: { value: ProcedureMode; label: string; hint: string }[] = [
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

export interface ProcedureFormValues {
	name: string;
	mode: ProcedureMode;
	/** Pretty-printed JSON definition (steps for graph, stages for stages). */
	definition: string;
	hooks: HookSelection;
	schedule: ScheduleFormValues;
}

export type ProcedureApi = {
	listProcedures(): Promise<Procedure[]>;
	createProcedure(input: CreateProcedureRequest): Promise<Procedure>;
	updateProcedure(id: string, input: UpdateProcedureRequest): Promise<Procedure>;
	deleteProcedure(id: string): Promise<void>;
	runProcedure(id: string): Promise<ProcedureTriggerResult>;
	listRuns(): Promise<ProcedureRun[]>;
	getRun(id: string): Promise<ProcedureRun>;
	cancelRun(id: string): Promise<ProcedureRun>;
	approveStep(runId: string, stepId: string, approvedBy: string): Promise<ProcedureStepRun>;
	rejectStep(
		runId: string,
		stepId: string,
		rejectedBy: string,
		reason: string
	): Promise<ProcedureStepRun>;
};

export interface ProceduresState {
	loading: boolean;
	error: string | null;
	procedures: Procedure[];
	mutating: boolean;
	runningId: string | null;
	notice: string | null;
}

export interface ProcedureRunState {
	loading: boolean;
	error: string | null;
	runs: ProcedureRun[];
	selected: ProcedureRun | null;
	selectedLoading: boolean;
	canceling: boolean;
	decidingStepId: string | null;
	actionError: string | null;
	notice: string | null;
}

export function createProceduresState(): ProceduresState {
	return {
		loading: false,
		error: null,
		procedures: [],
		mutating: false,
		runningId: null,
		notice: null
	};
}

export function createProcedureRunState(): ProcedureRunState {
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

export function procedureTemplate(mode: ProcedureMode): string {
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

export function emptyHookSelection(): HookSelection {
	return { on_start: [], on_success: [], on_failure: [] };
}

export function emptyProcedureForm(mode: ProcedureMode = 'graph'): ProcedureFormValues {
	return {
		name: '',
		mode,
		definition: procedureTemplate(mode),
		hooks: emptyHookSelection(),
		schedule: emptyScheduleForm()
	};
}

/** Normalizes the stored hooks map into the form's per-trigger id lists. */
export function hooksFromProcedure(hooks: Record<string, unknown> | null | undefined): HookSelection {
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

/** Produces the hooks map persisted on the procedure (always all triggers). */
export function buildHooksMap(selection: HookSelection): Record<string, string[]> {
	const hooks: Record<string, string[]> = {};
	for (const trigger of HOOK_TRIGGERS) {
		hooks[trigger] = [...new Set((selection[trigger] ?? []).map((id) => id.trim()).filter(Boolean))];
	}
	return hooks;
}

export function procedureToForm(procedure: Procedure): ProcedureFormValues {
	const mode: ProcedureMode = procedure.mode === 'stages' ? 'stages' : 'graph';
	return {
		name: procedure.name,
		mode,
		definition: JSON.stringify(procedure.definition ?? procedureTemplate(mode), null, 2),
		hooks: hooksFromProcedure(procedure.hooks),
		schedule: scheduleToForm(procedure.schedule)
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
 * Parses and validates a procedure definition document. The API compiles the
 * definition again, but the form must catch malformed JSON and obvious shape
 * mistakes before submitting.
 */
export function parseProcedureDefinition(raw: string, mode: ProcedureMode): DefinitionParse {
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

export type ProcedurePayloadResult =
	| { ok: true; payload: CreateProcedureRequest }
	| { ok: false; error: string };

export function buildProcedurePayload(values: ProcedureFormValues): ProcedurePayloadResult {
	const name = values.name.trim();
	if (!name) return { ok: false, error: 'Procedure name is required.' };
	if (CONTROL_CHARS.test(name)) return { ok: false, error: 'Procedure name contains control characters.' };
	if (values.mode !== 'graph' && values.mode !== 'stages') {
		return { ok: false, error: 'Choose the graph or stages mode.' };
	}
	const parsed = parseProcedureDefinition(values.definition, values.mode);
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
export function toUpdateProcedureRequest(payload: CreateProcedureRequest): UpdateProcedureRequest {
	return {
		name: payload.name,
		mode: payload.mode,
		definition: payload.definition,
		hooks: payload.hooks,
		schedule: payload.schedule
	};
}

export function procedureSteps(procedure: Procedure): number {
	const definition = procedure.definition ?? {};
	if (procedure.mode === 'stages' && Array.isArray(definition.stages)) {
		return definition.stages.reduce<number>((total, stage) => {
			return total + (normalizeStageSteps(stage)?.length ?? 0);
		}, 0);
	}
	return Array.isArray(definition.steps) ? definition.steps.length : 0;
}

export function procedureHookCount(procedure: Procedure): number {
	const selection = hooksFromProcedure(procedure.hooks);
	return HOOK_TRIGGERS.reduce((total, trigger) => total + selection[trigger].length, 0);
}

export function procedureSummary(procedure: Procedure): string {
	const steps = procedureSteps(procedure);
	const hooks = procedureHookCount(procedure);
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

export function canCancelRun(run: ProcedureRun | null | undefined): boolean {
	return run?.status === 'running' || run?.status === 'waiting_approval';
}

export function needsApproval(step: ProcedureStepRun | null | undefined): boolean {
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

function sortProcedures(procedures: Procedure[]): Procedure[] {
	return [...procedures].sort((left, right) => left.name.localeCompare(right.name));
}

export async function loadProcedures(state: ProceduresState, api: ProcedureApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		state.procedures = sortProcedures(await api.listProcedures());
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createProcedure(
	state: ProceduresState,
	api: ProcedureApi,
	values: ProcedureFormValues
): Promise<Procedure | null> {
	const built = buildProcedurePayload(values);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const created = await api.createProcedure(built.payload);
		state.procedures = sortProcedures([...state.procedures, created]);
		state.notice = `Procedure ${created.name} created.`;
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateProcedure(
	state: ProceduresState,
	api: ProcedureApi,
	id: string,
	values: ProcedureFormValues
): Promise<Procedure | null> {
	const built = buildProcedurePayload(values);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const updated = await api.updateProcedure(id, toUpdateProcedureRequest(built.payload));
		state.procedures = sortProcedures(
			state.procedures.map((procedure) => (procedure.id === id ? updated : procedure))
		);
		state.notice = `Procedure ${updated.name} updated.`;
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteProcedure(
	state: ProceduresState,
	api: ProcedureApi,
	id: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		await api.deleteProcedure(id);
		state.procedures = state.procedures.filter((procedure) => procedure.id !== id);
		state.notice = 'Procedure deleted.';
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function runProcedure(
	state: ProceduresState,
	api: ProcedureApi,
	id: string
): Promise<ProcedureTriggerResult | null> {
	state.runningId = id;
	state.error = null;
	state.notice = null;
	try {
		const result = await api.runProcedure(id);
		state.notice = `Procedure run ${result.procedure_run_id} queued.`;
		return result;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.runningId = null;
	}
}

export async function loadProcedureRuns(
	state: ProcedureRunState,
	api: ProcedureApi
): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		state.runs = await api.listRuns();
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function selectProcedureRun(
	state: ProcedureRunState,
	api: ProcedureApi,
	id: string
): Promise<ProcedureRun | null> {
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

export async function cancelProcedureRun(
	state: ProcedureRunState,
	api: ProcedureApi,
	id: string
): Promise<boolean> {
	state.canceling = true;
	state.actionError = null;
	state.notice = null;
	try {
		const run = await api.cancelRun(id);
		state.selected = state.selected?.id === run.id ? run : state.selected;
		state.runs = state.runs.map((candidate) => (candidate.id === run.id ? run : candidate));
		state.notice = 'Cancel requested. The procedure engine is stopping the run.';
		return true;
	} catch (error) {
		state.actionError = describeError(error);
		return false;
	} finally {
		state.canceling = false;
	}
}

function updateDecidedStep(state: ProcedureRunState, step: ProcedureStepRun): void {
	if (!state.selected) return;
	const steps = state.selected.steps ?? [];
	state.selected = {
		...state.selected,
		steps: steps.some((candidate) => candidate.id === step.id)
			? steps.map((candidate) => (candidate.id === step.id ? step : candidate))
			: [...steps, step]
	};
}

export async function approveProcedureStep(
	state: ProcedureRunState,
	api: ProcedureApi,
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

export async function rejectProcedureStep(
	state: ProcedureRunState,
	api: ProcedureApi,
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
