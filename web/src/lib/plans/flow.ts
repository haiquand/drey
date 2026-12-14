import type { components } from '$lib/api/schema';
import {
	buildScheduleRequest,
	emptyScheduleForm,
	scheduleToForm,
	type ScheduleFormValues,
	type ScheduleRequest
} from '$lib/schedule';

export type Plan = components['schemas']['PlanResponse'];
export type Repository = components['schemas']['RepositoryResponse'];
export type Run = components['schemas']['RunResponse'];
export type CreatePlanRequest = components['schemas']['CreatePlanRequest'];
export type UpdatePlanRequest = components['schemas']['UpdatePlanRequest'];

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

/**
 * Runtime values can arrive as numbers or null when a component binds to an
 * <input type="number">. Keep the type wide so validation never throws on them.
 */
export type RetentionFieldValue = string | number | null | undefined;

export interface RetentionFields {
	keepLast: RetentionFieldValue;
	keepDaily: RetentionFieldValue;
	keepWeekly: RetentionFieldValue;
	keepMonthly: RetentionFieldValue;
	keepYearly: RetentionFieldValue;
}

export interface PlanFormValues {
	name: string;
	repoId: string;
	sources: string;
	excludes: string;
	tags: string;
	retention: RetentionFields;
	schedule: ScheduleFormValues;
}

export interface PlanPayload {
	name: string;
	repo_id: string;
	sources: string[];
	excludes: string[];
	tags: string[];
	retention: Record<string, number>;
	schedule: ScheduleRequest;
}

export type PlanValidation =
	| { ok: true; payload: PlanPayload }
	| { ok: false; error: string };

export interface PlanApi {
	listRepositories(): Promise<Repository[]>;
	listPlans(): Promise<Plan[]>;
	createPlan(input: CreatePlanRequest): Promise<Plan>;
	updatePlan(id: string, input: UpdatePlanRequest): Promise<Plan>;
	deletePlan(id: string): Promise<void>;
	startPlanBackup(id: string): Promise<Run>;
}

export interface PlansState {
	loading: boolean;
	error: string | null;
	plans: Plan[];
	repositories: Repository[];
	mutating: boolean;
	runningPlanId: string | null;
}

export function createPlansState(): PlansState {
	return {
		loading: false,
		error: null,
		plans: [],
		repositories: [],
		mutating: false,
		runningPlanId: null
	};
}

export function emptyPlanForm(repoId = ''): PlanFormValues {
	return {
		name: '',
		repoId,
		sources: '',
		excludes: '',
		tags: '',
		retention: {
			keepLast: '',
			keepDaily: '',
			keepWeekly: '',
			keepMonthly: '',
			keepYearly: ''
		},
		schedule: emptyScheduleForm()
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

/** Splits newline/comma separated textarea input into trimmed entries. */
export function parsePlanList(raw: string): string[] {
	return raw
		.split(/[\n,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
}

function hasParentSegment(value: string): boolean {
	return value.split(/[\\/]/).includes('..');
}

function retentionNumber(
	label: string,
	raw: RetentionFieldValue
): { value?: number; error?: string } {
	const trimmed =
		typeof raw === 'number'
			? Number.isFinite(raw)
				? String(raw)
				: ''
			: typeof raw === 'string'
				? raw.trim()
				: '';
	if (!trimmed) return {};
	if (!/^\d+$/.test(trimmed) || Number(trimmed) <= 0) {
		return { error: `${label} must be a positive whole number.` };
	}
	return { value: Number(trimmed) };
}

const RETENTION_FIELDS: { field: keyof RetentionFields; key: string; label: string }[] = [
	{ field: 'keepLast', key: 'keep_last', label: 'Keep last' },
	{ field: 'keepDaily', key: 'keep_daily', label: 'Keep daily' },
	{ field: 'keepWeekly', key: 'keep_weekly', label: 'Keep weekly' },
	{ field: 'keepMonthly', key: 'keep_monthly', label: 'Keep monthly' },
	{ field: 'keepYearly', key: 'keep_yearly', label: 'Keep yearly' }
];

export function buildPlanPayload(form: PlanFormValues): PlanValidation {
	const name = form.name.trim();
	if (!name) return { ok: false, error: 'Plan name is required.' };
	const repoId = form.repoId.trim();
	if (!repoId) return { ok: false, error: 'Choose a repository for this plan.' };

	const sources = parsePlanList(form.sources);
	if (sources.length === 0) return { ok: false, error: 'Add at least one source path.' };
	for (const source of sources) {
		if (CONTROL_CHARS.test(source)) {
			return { ok: false, error: 'Source paths must not contain control characters.' };
		}
		if (!source.startsWith('/')) {
			return { ok: false, error: `Source path must be absolute: ${source}` };
		}
		if (hasParentSegment(source)) {
			return { ok: false, error: `Source path must not contain "..": ${source}` };
		}
	}

	const excludes = parsePlanList(form.excludes);
	for (const exclude of excludes) {
		if (CONTROL_CHARS.test(exclude)) {
			return { ok: false, error: 'Exclude patterns must not contain control characters.' };
		}
		if (hasParentSegment(exclude)) {
			return { ok: false, error: `Exclude pattern must not contain "..": ${exclude}` };
		}
	}

	const tags = parsePlanList(form.tags);
	for (const tag of tags) {
		if (CONTROL_CHARS.test(tag)) {
			return { ok: false, error: 'Tags must not contain control characters.' };
		}
	}

	const retention: Record<string, number> = {};
	for (const field of RETENTION_FIELDS) {
		const parsed = retentionNumber(field.label, form.retention[field.field]);
		if (parsed.error) return { ok: false, error: parsed.error };
		if (parsed.value !== undefined) retention[field.key] = parsed.value;
	}

	const schedule = buildScheduleRequest(form.schedule);
	if (!schedule.ok) return { ok: false, error: schedule.error };

	return {
		ok: true,
		payload: {
			name,
			repo_id: repoId,
			sources,
			excludes,
			tags,
			retention,
			schedule: schedule.payload
		}
	};
}

function retentionFieldValue(value: unknown): string {
	if (typeof value === 'number' && Number.isFinite(value)) return String(value);
	if (typeof value === 'string') return value;
	return '';
}

export function planToForm(plan: Plan): PlanFormValues {
	const retention = (plan.retention ?? {}) as Record<string, unknown>;
	const fields: RetentionFields = {
		keepLast: '',
		keepDaily: '',
		keepWeekly: '',
		keepMonthly: '',
		keepYearly: ''
	};
	for (const field of RETENTION_FIELDS) {
		fields[field.field] = retentionFieldValue(retention[field.key]);
	}
	return {
		name: plan.name,
		repoId: plan.repo_id ?? '',
		sources: (plan.sources ?? []).join('\n'),
		excludes: (plan.excludes ?? []).join('\n'),
		tags: (plan.tags ?? []).join('\n'),
		retention: fields,
		schedule: scheduleToForm(plan.schedule)
	};
}

export function retentionSummary(retention: Record<string, unknown> | undefined): string {
	const source = retention ?? {};
	const parts = RETENTION_FIELDS.flatMap((field) => {
		const value = source[field.key];
		if (typeof value !== 'number' && typeof value !== 'string') return [];
		if (String(value).trim() === '' || String(value) === '0') return [];
		const label = field.label.toLowerCase().replace('keep ', '');
		return [`${label} ${value}`];
	});
	return parts.length > 0 ? parts.join(' · ') : 'No retention policy';
}

function sortPlans(plans: Plan[]): Plan[] {
	return [...plans].sort((left, right) => left.name.localeCompare(right.name));
}

export function repositoryName(repositories: Repository[], repoId: string | undefined): string {
	if (!repoId) return 'No repository';
	return repositories.find((repository) => repository.id === repoId)?.name ?? repoId;
}

export async function loadPlans(state: PlansState, api: PlanApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [plans, repositories] = await Promise.all([api.listPlans(), api.listRepositories()]);
		state.plans = sortPlans(plans);
		state.repositories = [...repositories].sort((left, right) =>
			left.name.localeCompare(right.name)
		);
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createPlan(
	state: PlansState,
	api: PlanApi,
	form: PlanFormValues
): Promise<Plan | null> {
	const validation = buildPlanPayload(form);
	if (!validation.ok) {
		state.error = validation.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	try {
		const created = await api.createPlan(validation.payload);
		state.plans = sortPlans([...state.plans.filter((plan) => plan.id !== created.id), created]);
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updatePlan(
	state: PlansState,
	api: PlanApi,
	planId: string,
	form: PlanFormValues
): Promise<Plan | null> {
	const validation = buildPlanPayload(form);
	if (!validation.ok) {
		state.error = validation.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	try {
		const updated = await api.updatePlan(planId, validation.payload);
		state.plans = sortPlans(
			state.plans.map((plan) => (plan.id === planId ? updated : plan))
		);
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deletePlan(
	state: PlansState,
	api: PlanApi,
	planId: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	try {
		await api.deletePlan(planId);
		state.plans = state.plans.filter((plan) => plan.id !== planId);
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function runPlanBackup(
	state: PlansState,
	api: PlanApi,
	planId: string
): Promise<Run | null> {
	state.runningPlanId = planId;
	state.error = null;
	try {
		return await api.startPlanBackup(planId);
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.runningPlanId = null;
	}
}
