import type { components } from '$lib/api/schema';

export type Schedule = components['schemas']['ScheduleResponse'];
export type Procedure = components['schemas']['ProcedureResponse'];
export type CreateScheduleRequest = components['schemas']['CreateScheduleRequest'];
export type UpdateScheduleRequest = components['schemas']['UpdateScheduleRequest'];

export type OverlapPolicy = 'skip' | 'queue';

export const OVERLAP_POLICIES: { value: OverlapPolicy; label: string; hint: string }[] = [
	{
		value: 'skip',
		label: 'skip (default)',
		hint: 'Drop the tick when the previous run is still running or waiting for approval.'
	},
	{
		value: 'queue',
		label: 'queue',
		hint: 'Keep at most one pending activation and run it once the previous run finishes.'
	}
];

/** Common IANA zones offered in the picker; any valid zone can be typed in. */
export const TIMEZONE_OPTIONS = [
	'UTC',
	'Asia/Shanghai',
	'Asia/Tokyo',
	'Asia/Singapore',
	'Europe/Berlin',
	'Europe/London',
	'Europe/Paris',
	'America/New_York',
	'America/Chicago',
	'America/Denver',
	'America/Los_Angeles',
	'Australia/Sydney'
];

export interface ScheduleFormValues {
	name: string;
	procedureId: string;
	cronExpr: string;
	timezone: string;
	overlapPolicy: OverlapPolicy;
	enabled: boolean;
}

export type ScheduleApi = {
	listSchedules(): Promise<Schedule[]>;
	listProcedures(): Promise<Procedure[]>;
	createSchedule(input: CreateScheduleRequest): Promise<Schedule>;
	updateSchedule(id: string, input: UpdateScheduleRequest): Promise<Schedule>;
	deleteSchedule(id: string): Promise<void>;
};

export interface SchedulesState {
	loading: boolean;
	error: string | null;
	schedules: Schedule[];
	procedures: Procedure[];
	mutating: boolean;
	togglingId: string | null;
	notice: string | null;
}

export function createSchedulesState(): SchedulesState {
	return {
		loading: false,
		error: null,
		schedules: [],
		procedures: [],
		mutating: false,
		togglingId: null,
		notice: null
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

export function emptyScheduleForm(procedureId = ''): ScheduleFormValues {
	return {
		name: '',
		procedureId,
		cronExpr: '0 2 * * *',
		timezone: 'UTC',
		overlapPolicy: 'skip',
		enabled: true
	};
}

export function scheduleToForm(schedule: Schedule): ScheduleFormValues {
	const overlap: OverlapPolicy = schedule.overlap_policy === 'queue' ? 'queue' : 'skip';
	return {
		name: schedule.name,
		procedureId: schedule.procedure_id,
		cronExpr: schedule.cron_expr,
		timezone: schedule.timezone || 'UTC',
		overlapPolicy: overlap,
		enabled: schedule.enabled
	};
}

/** Mirrors the backend: exactly five cron fields, no descriptors or CRON_TZ. */
export function validateCronExpression(raw: string): string | null {
	const expression = raw.trim();
	if (!expression) return 'Cron expression is required.';
	if (/^CRON_TZ=/i.test(expression)) return 'Use the timezone field instead of CRON_TZ.';
	if (expression.startsWith('@')) return 'Natural-language descriptors such as @daily are not supported.';
	const fields = expression.split(/\s+/);
	if (fields.length !== 5) {
		return 'Cron expression must have exactly five fields (minute hour day-of-month month day-of-week).';
	}
	for (const field of fields) {
		if (!/^[A-Za-z0-9*/,\-?LW#]+$/.test(field)) {
			return `Cron field "${field}" contains unsupported characters.`;
		}
	}
	return null;
}

export function validateTimezone(raw: string): string | null {
	const timezone = raw.trim();
	if (!timezone) return null; // empty means UTC
	try {
		new Intl.DateTimeFormat('en-US', { timeZone: timezone });
		return null;
	} catch {
		return `Unknown timezone "${timezone}". Use an IANA name such as UTC or Asia/Shanghai.`;
	}
}

export type SchedulePayloadResult =
	| { ok: true; payload: CreateScheduleRequest }
	| { ok: false; error: string };

export function buildSchedulePayload(form: ScheduleFormValues): SchedulePayloadResult {
	const name = form.name.trim();
	if (!name) return { ok: false, error: 'Schedule name is required.' };
	const procedureId = form.procedureId.trim();
	if (!procedureId) return { ok: false, error: 'Choose the procedure this schedule runs.' };
	const cronError = validateCronExpression(form.cronExpr);
	if (cronError) return { ok: false, error: cronError };
	const timezoneError = validateTimezone(form.timezone);
	if (timezoneError) return { ok: false, error: timezoneError };
	if (form.overlapPolicy !== 'skip' && form.overlapPolicy !== 'queue') {
		return { ok: false, error: 'Overlap policy must be skip or queue.' };
	}
	return {
		ok: true,
		payload: {
			name,
			procedure_id: procedureId,
			cron_expr: form.cronExpr.trim(),
			timezone: form.timezone.trim() || 'UTC',
			overlap_policy: form.overlapPolicy,
			enabled: form.enabled
		}
	};
}

export function toUpdateScheduleRequest(payload: CreateScheduleRequest): UpdateScheduleRequest {
	return {
		name: payload.name,
		procedure_id: payload.procedure_id,
		cron_expr: payload.cron_expr,
		timezone: payload.timezone,
		overlap_policy: payload.overlap_policy,
		enabled: payload.enabled
	};
}

export function procedureName(procedures: Procedure[], procedureId: string): string {
	return procedures.find((procedure) => procedure.id === procedureId)?.name ?? procedureId;
}

export function overlapPolicyLabel(policy: string): string {
	return policy === 'queue' ? 'queue' : 'skip';
}

export function shortScheduleID(id: string | null | undefined): string {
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

function sortSchedules(schedules: Schedule[]): Schedule[] {
	return [...schedules].sort((left, right) => left.name.localeCompare(right.name));
}

function sortProcedures(procedures: Procedure[]): Procedure[] {
	return [...procedures].sort((left, right) => left.name.localeCompare(right.name));
}

export async function loadSchedules(state: SchedulesState, api: ScheduleApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [schedules, procedures] = await Promise.all([api.listSchedules(), api.listProcedures()]);
		state.schedules = sortSchedules(schedules);
		state.procedures = sortProcedures(procedures);
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createSchedule(
	state: SchedulesState,
	api: ScheduleApi,
	form: ScheduleFormValues
): Promise<Schedule | null> {
	const built = buildSchedulePayload(form);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const created = await api.createSchedule(built.payload);
		state.schedules = sortSchedules([...state.schedules, created]);
		state.notice = `Schedule ${created.name} created.`;
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateSchedule(
	state: SchedulesState,
	api: ScheduleApi,
	id: string,
	form: ScheduleFormValues
): Promise<Schedule | null> {
	const built = buildSchedulePayload(form);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const updated = await api.updateSchedule(id, toUpdateScheduleRequest(built.payload));
		state.schedules = sortSchedules(
			state.schedules.map((schedule) => (schedule.id === id ? updated : schedule))
		);
		state.notice = `Schedule ${updated.name} updated.`;
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteSchedule(
	state: SchedulesState,
	api: ScheduleApi,
	id: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		await api.deleteSchedule(id);
		state.schedules = state.schedules.filter((schedule) => schedule.id !== id);
		state.notice = 'Schedule deleted.';
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

/** Enables or disables a schedule without opening the edit dialog. */
export async function toggleSchedule(
	state: SchedulesState,
	api: ScheduleApi,
	schedule: Schedule
): Promise<Schedule | null> {
	state.togglingId = schedule.id;
	state.error = null;
	state.notice = null;
	try {
		const updated = await api.updateSchedule(schedule.id, { enabled: !schedule.enabled });
		state.schedules = sortSchedules(
			state.schedules.map((candidate) => (candidate.id === schedule.id ? updated : candidate))
		);
		state.notice = `Schedule ${updated.name} ${updated.enabled ? 'enabled' : 'disabled'}.`;
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.togglingId = null;
	}
}
