import { describe, expect, it, vi } from 'vitest';
import {
	buildSchedulePayload,
	createSchedule,
	createSchedulesState,
	deleteSchedule,
	emptyScheduleForm,
	formatTimestamp,
	loadSchedules,
	overlapPolicyLabel,
	procedureName,
	scheduleToForm,
	toUpdateScheduleRequest,
	toggleSchedule,
	updateSchedule,
	validateCronExpression,
	validateTimezone,
	type Procedure,
	type Schedule,
	type ScheduleApi
} from '../src/lib/schedules/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function procedure(overrides: Partial<Procedure> = {}): Procedure {
	return {
		id: 'proc-1',
		name: 'nightly',
		mode: 'graph',
		definition: { steps: [{ id: 'backup', action: 'backup' }] },
		hooks: {},
		managed_by: 'ui',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function schedule(overrides: Partial<Schedule> = {}): Schedule {
	return {
		id: 'sched-1',
		name: 'nightly-2am',
		procedure_id: 'proc-1',
		cron_expr: '0 2 * * *',
		timezone: 'UTC',
		overlap_policy: 'skip',
		enabled: true,
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function createFakeApi(
	schedules: Schedule[] = [schedule()],
	procedures: Procedure[] = [procedure()]
): ScheduleApi {
	let counter = schedules.length;
	return {
		listSchedules: vi.fn(async () => schedules.map((item) => ({ ...item }))),
		listProcedures: vi.fn(async () => procedures.map((item) => ({ ...item }))),
		createSchedule: vi.fn(async (input) => {
			const created = schedule({
				id: `created-${++counter}`,
				name: input.name,
				procedure_id: input.procedure_id,
				cron_expr: input.cron_expr,
				timezone: input.timezone ?? 'UTC',
				overlap_policy: input.overlap_policy ?? 'skip',
				enabled: input.enabled ?? true
			});
			schedules.push(created);
			return created;
		}),
		updateSchedule: vi.fn(async (id, input) => {
			const updated = schedule({
				id,
				name: input.name ?? 'nightly-2am',
				procedure_id: input.procedure_id ?? 'proc-1',
				cron_expr: input.cron_expr ?? '0 2 * * *',
				timezone: input.timezone ?? 'UTC',
				overlap_policy: input.overlap_policy ?? 'skip',
				enabled: input.enabled ?? true
			});
			const index = schedules.findIndex((item) => item.id === id);
			if (index >= 0) schedules[index] = updated;
			return updated;
		}),
		deleteSchedule: vi.fn(async (id) => {
			const index = schedules.findIndex((item) => item.id === id);
			if (index >= 0) schedules.splice(index, 1);
		})
	};
}

describe('schedule validation', () => {
	it('accepts standard five-field cron expressions', () => {
		expect(validateCronExpression('0 2 * * *')).toBeNull();
		expect(validateCronExpression('*/5 * * * *')).toBeNull();
		expect(validateCronExpression('30 6 * * MON-FRI')).toBeNull();
		expect(validateCronExpression('0 0 1 JAN *')).toBeNull();
	});

	it('rejects empty, descriptor, CRON_TZ and wrong-field expressions', () => {
		expect(validateCronExpression('')).toContain('required');
		expect(validateCronExpression('@daily')).toContain('descriptors');
		expect(validateCronExpression('CRON_TZ=UTC 0 2 * * *')).toContain('timezone field');
		expect(validateCronExpression('0 0 2 * * *')).toContain('five fields');
		expect(validateCronExpression('0 2 * *')).toContain('five fields');
		expect(validateCronExpression('0 2 * * $')).toContain('unsupported');
	});

	it('validates IANA timezones through Intl and treats blank as UTC', () => {
		expect(validateTimezone('')).toBeNull();
		expect(validateTimezone('UTC')).toBeNull();
		expect(validateTimezone(' Asia/Shanghai ')).toBeNull();
		expect(validateTimezone('Europe/Berlin')).toBeNull();
		expect(validateTimezone('Mars/Olympus')).toContain('Unknown timezone');
	});

	it('builds a create payload with defaults and trimmed values', () => {
		const built = buildSchedulePayload({
			name: '  nightly  ',
			procedureId: ' proc-1 ',
			cronExpr: ' 0 2 * * * ',
			timezone: '',
			overlapPolicy: 'queue',
			enabled: false
		});
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.payload).toEqual({
			name: 'nightly',
			procedure_id: 'proc-1',
			cron_expr: '0 2 * * *',
			timezone: 'UTC',
			overlap_policy: 'queue',
			enabled: false
		});
	});

	it('rejects missing names/procedures and invalid cron/timezone/policy', () => {
		const base = emptyScheduleForm('proc-1');
		expect(buildSchedulePayload({ ...base, name: '' }).ok).toBe(false);
		expect(buildSchedulePayload({ ...base, procedureId: '' }).ok).toBe(false);
		expect(buildSchedulePayload({ ...base, cronExpr: '@hourly' }).ok).toBe(false);
		expect(buildSchedulePayload({ ...base, timezone: 'Nowhere/City' }).ok).toBe(false);
		expect(
			buildSchedulePayload({ ...base, overlapPolicy: 'parallel' as 'skip' }).ok
		).toBe(false);
	});

	it('maps stored schedules into form values and labels', () => {
		const form = scheduleToForm(schedule({ overlap_policy: 'queue', enabled: false }));
		expect(form).toEqual({
			name: 'nightly-2am',
			procedureId: 'proc-1',
			cronExpr: '0 2 * * *',
			timezone: 'UTC',
			overlapPolicy: 'queue',
			enabled: false
		});
		expect(scheduleToForm(schedule({ overlap_policy: 'weird' })).overlapPolicy).toBe('skip');
		expect(overlapPolicyLabel('queue')).toBe('queue');
		expect(overlapPolicyLabel('anything')).toBe('skip');
		expect(procedureName([procedure()], 'proc-1')).toBe('nightly');
		expect(procedureName([], 'missing')).toBe('missing');
		expect(formatTimestamp(null)).toBe('—');
		expect(formatTimestamp(CREATED_AT)).not.toBe('—');
	});

	it('builds the update payload from a create payload', () => {
		expect(
			toUpdateScheduleRequest({
				name: 'n',
				procedure_id: 'p',
				cron_expr: '0 2 * * *',
				timezone: 'UTC',
				overlap_policy: 'skip',
				enabled: true
			})
		).toEqual({
			name: 'n',
			procedure_id: 'p',
			cron_expr: '0 2 * * *',
			timezone: 'UTC',
			overlap_policy: 'skip',
			enabled: true
		});
	});
});

describe('schedule state actions', () => {
	it('loads schedules and procedures together', async () => {
		const state = createSchedulesState();
		const api = createFakeApi();
		await loadSchedules(state, api);
		expect(state.loading).toBe(false);
		expect(state.schedules).toHaveLength(1);
		expect(state.procedures).toHaveLength(1);
	});

	it('creates, updates and deletes schedules', async () => {
		const state = createSchedulesState();
		const api = createFakeApi([]);
		const created = await createSchedule(state, api, {
			...emptyScheduleForm('proc-1'),
			name: 'new'
		});
		expect(created?.name).toBe('new');
		expect(state.mutating).toBe(false);

		const updated = await updateSchedule(state, api, created?.id ?? '', {
			...emptyScheduleForm('proc-1'),
			name: 'renamed',
			overlapPolicy: 'queue',
			enabled: false
		});
		expect(updated?.overlap_policy).toBe('queue');
		expect(updated?.enabled).toBe(false);

		expect(await deleteSchedule(state, api, updated?.id ?? '')).toBe(true);
		expect(state.schedules).toHaveLength(0);
	});

	it('toggles enabled and clears togglingId in finally', async () => {
		const state = createSchedulesState();
		const api = createFakeApi();
		await loadSchedules(state, api);
		const toggled = await toggleSchedule(state, api, state.schedules[0]);
		expect(toggled?.enabled).toBe(false);
		expect(state.togglingId).toBeNull();
		expect(state.notice).toContain('disabled');

		api.updateSchedule = vi.fn(async () => {
			throw new Error('schedule busy');
		});
		expect(await toggleSchedule(state, api, state.schedules[0])).toBeNull();
		expect(state.togglingId).toBeNull();
		expect(state.error).toBe('schedule busy');
	});

	it('keeps flags unwound when loading or mutating fails', async () => {
		const state = createSchedulesState();
		const api = createFakeApi();
		api.listSchedules = vi.fn(async () => {
			throw new Error('offline');
		});
		await loadSchedules(state, api);
		expect(state.loading).toBe(false);
		expect(state.error).toBe('offline');

		api.createSchedule = vi.fn(async () => {
			throw new Error('invalid');
		});
		expect(
			await createSchedule(state, api, { ...emptyScheduleForm('proc-1'), name: 'x' })
		).toBeNull();
		expect(state.mutating).toBe(false);
		expect(state.error).toBe('invalid');
	});
});
