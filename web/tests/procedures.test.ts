import { describe, expect, it, vi } from 'vitest';
import procedureFormSource from '../src/routes/procedures/ProcedureFormDialog.svelte?raw';
import procedureRunSource from '../src/routes/procedures/runs/[id]/+page.svelte?raw';
import {
	approveProcedureStep,
	buildHooksMap,
	buildProcedurePayload,
	cancelProcedureRun,
	canCancelRun,
	createProcedure,
	createProcedureRunState,
	createProceduresState,
	deleteProcedure,
	emptyHookSelection,
	emptyProcedureForm,
	hooksFromProcedure,
	loadProcedureRuns,
	loadProcedures,
	needsApproval,
	outputJSON,
	parseProcedureDefinition,
	procedureHookCount,
	procedureSteps,
	procedureSummary,
	procedureTemplate,
	procedureToForm,
	rejectProcedureStep,
	runProcedure,
	runStatusMeta,
	selectProcedureRun,
	stepStatusMeta,
	updateProcedure,
	type Procedure,
	type ProcedureApi,
	type ProcedureRun,
	type ProcedureStepRun
} from '../src/lib/procedures/flow';
import { emptyScheduleForm } from '../src/lib/schedule';

const CREATED_AT = '2026-01-02T03:04:05Z';

function procedure(overrides: Partial<Procedure> = {}): Procedure {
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

function step(overrides: Partial<ProcedureStepRun> = {}): ProcedureStepRun {
	return {
		id: 'step-run-1',
		procedure_run_id: 'run-1',
		step_id: 'backup',
		action: 'backup',
		status: 'waiting_approval',
		attempt: 1,
		output: { bytes: 1024 },
		...overrides
	};
}

function run(overrides: Partial<ProcedureRun> = {}): ProcedureRun {
	return {
		id: 'run-1',
		procedure_id: 'proc-1',
		trigger: 'manual',
		status: 'waiting_approval',
		started_at: CREATED_AT,
		steps: [step()],
		warnings: [],
		...overrides
	};
}

function createFakeApi(initial: Procedure[] = [procedure()]): ProcedureApi {
	let counter = initial.length;
	const procedures = initial.map((item) => ({ ...item }));
	const runs: ProcedureRun[] = [run()];
	return {
		listProcedures: vi.fn(async () => procedures.map((item) => ({ ...item }))),
		createProcedure: vi.fn(async (input) => {
			const created = procedure({
				id: `created-${++counter}`,
				name: input.name,
				mode: input.mode,
				definition: input.definition,
				hooks: input.hooks ?? {}
			});
			procedures.push(created);
			return created;
		}),
		updateProcedure: vi.fn(async (id, input) => {
			const updated = procedure({
				id,
				name: input.name ?? 'nightly',
				mode: input.mode ?? 'graph',
				definition: input.definition ?? { steps: [] },
				hooks: input.hooks ?? {}
			});
			const index = procedures.findIndex((item) => item.id === id);
			if (index >= 0) procedures[index] = updated;
			return updated;
		}),
		deleteProcedure: vi.fn(async (id) => {
			const index = procedures.findIndex((item) => item.id === id);
			if (index >= 0) procedures.splice(index, 1);
		}),
		runProcedure: vi.fn(async () => ({ procedure_run_id: 'run-2' })),
		listRuns: vi.fn(async () => runs.map((item) => ({ ...item }))),
		getRun: vi.fn(async (id) => ({ ...(runs.find((item) => item.id === id) ?? run()), id })),
		cancelRun: vi.fn(async (id) => ({ ...(runs.find((item) => item.id === id) ?? run()), id, status: 'canceled' })),
		approveStep: vi.fn(async (runId, stepId, approvedBy) =>
			step({ procedure_run_id: runId, step_id: stepId, status: 'completed', approved_by: approvedBy })
		),
		rejectStep: vi.fn(async (runId, stepId, rejectedBy) =>
			step({
				procedure_run_id: runId,
				step_id: stepId,
				status: 'failed',
				approved_by: rejectedBy,
				error_msg: 'rejected'
			})
		)
	};
}

describe('procedure UX source contracts', () => {
	it('embeds cron fields in the procedure form', () => {
		expect(procedureFormSource).toContain('ScheduleFields');
	});

	it('renders hook warnings prominently on the run detail page', () => {
		expect(procedureRunSource).toContain('Hook warnings');
		expect(procedureRunSource).toContain('runState.selected.warnings');
		expect(procedureRunSource).toContain('warning.message');
	});
});

describe('procedure definition validation', () => {
	it('accepts a graph definition and returns the parsed object', () => {
		const parsed = parseProcedureDefinition(procedureTemplate('graph'), 'graph');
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
		expect(parseProcedureDefinition(objectStages, 'stages').ok).toBe(true);
		const arrayStages = JSON.stringify({
			stages: [[{ id: 'backup', action: 'backup' }], [{ id: 'check', action: 'check' }]]
		});
		expect(parseProcedureDefinition(arrayStages, 'stages').ok).toBe(true);
	});

	it('rejects malformed JSON, wrong mode shapes and bad steps', () => {
		expect(parseProcedureDefinition('{', 'graph')).toEqual({
			ok: false,
			error: expect.stringContaining('not valid JSON')
		});
		expect(parseProcedureDefinition('[]', 'graph').ok).toBe(false);
		expect(parseProcedureDefinition('{}', 'graph').ok).toBe(false);
		expect(parseProcedureDefinition('{}', 'stages').ok).toBe(false);
		expect(
			parseProcedureDefinition('{"steps":[{"id":"a","action":"explode"}]}', 'graph').ok
		).toBe(false);
		expect(
			parseProcedureDefinition('{"steps":[{"id":"a","action":"backup"},{"id":"a","action":"check"}]}', 'graph').ok
		).toBe(false);
		expect(
			parseProcedureDefinition('{"steps":[{"id":"a","action":"backup","depends":["missing"]}]}', 'graph').ok
		).toBe(false);
		expect(
			parseProcedureDefinition('{"steps":[{"id":"bad id","action":"backup"}]}', 'graph').ok
		).toBe(false);
		expect(
			parseProcedureDefinition('{"stages":[{"steps":[]}]}', 'stages').ok
		).toBe(false);
	});
});

describe('procedure payloads and form mapping', () => {
	it('builds a create payload with trimmed name and lifecycle hook ids', () => {
		const values = {
			name: '  nightly  ',
			mode: 'graph' as const,
			definition: procedureTemplate('graph'),
			hooks: {
				on_start: [' hook-1 ', 'hook-1'],
				on_success: ['hook-2'],
				on_failure: []
			},
			schedule: emptyScheduleForm()
		};
		const built = buildProcedurePayload(values);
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
		const built = buildProcedurePayload({
			...emptyProcedureForm(),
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
		const mapped = procedureToForm(
			procedure({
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
		expect(buildProcedurePayload({ ...emptyProcedureForm(), name: '   ' }).ok).toBe(false);
		expect(
			buildProcedurePayload({ ...emptyProcedureForm(), name: 'x', definition: 'not json' }).ok
		).toBe(false);
		expect(
			buildProcedurePayload({ ...emptyProcedureForm('stages'), name: 'x', definition: '{}' }).ok
		).toBe(false);
	});

	it('maps stored procedures back into the form and counts steps/hooks', () => {
		const source = procedure();
		const form = procedureToForm(source);
		expect(form.name).toBe('nightly');
		expect(form.mode).toBe('graph');
		expect(JSON.parse(form.definition)).toEqual(source.definition);
		expect(form.hooks.on_success).toEqual(['hook-1']);
		expect(procedureSteps(source)).toBe(2);
		expect(procedureHookCount(source)).toBe(1);
		expect(procedureSummary(source)).toBe('2 steps · 1 hook');
	});

	it('counts steps across stages and normalizes sparse hook maps', () => {
		const staged = procedure({
			mode: 'stages',
			definition: {
				stages: [
					{ name: 'a', steps: [{ id: 'backup', action: 'backup' }] },
					{ name: 'b', steps: [{ id: 'check', action: 'check' }, { id: 'forget', action: 'forget' }] }
				]
			},
			hooks: { on_failure: 'hook-1' }
		});
		expect(procedureSteps(staged)).toBe(3);
		expect(hooksFromProcedure(staged.hooks).on_failure).toEqual(['hook-1']);
		expect(buildHooksMap(emptyHookSelection())).toEqual({
			on_start: [],
			on_success: [],
			on_failure: []
		});
	});
});

describe('procedure list actions', () => {
	it('loads and sorts procedures', async () => {
		const state = createProceduresState();
		const api = createFakeApi([
			procedure({ id: 'b', name: 'zeta' }),
			procedure({ id: 'a', name: 'alpha' })
		]);
		await loadProcedures(state, api);
		expect(state.loading).toBe(false);
		expect(state.procedures.map((item) => item.name)).toEqual(['alpha', 'zeta']);
	});

	it('creates, updates and deletes procedures while unwinding flags', async () => {
		const state = createProceduresState();
		const api = createFakeApi([]);
		const created = await createProcedure(state, api, {
			name: 'new',
			mode: 'graph',
			definition: procedureTemplate('graph'),
			hooks: emptyHookSelection(),
			schedule: emptyScheduleForm()
		});
		expect(created).not.toBeNull();
		expect(state.mutating).toBe(false);
		expect(state.notice).toContain('created');

		const updated = await updateProcedure(state, api, created?.id ?? '', {
			name: 'renamed',
			mode: 'graph',
			definition: procedureTemplate('graph'),
			hooks: emptyHookSelection(),
			schedule: emptyScheduleForm()
		});
		expect(updated?.name).toBe('renamed');
		expect(state.mutating).toBe(false);

		expect(await deleteProcedure(state, api, updated?.id ?? '')).toBe(true);
		expect(state.procedures).toHaveLength(0);
	});

	it('keeps mutating false and reports validation/API errors', async () => {
		const state = createProceduresState();
		const api = createFakeApi([]);
		expect(await createProcedure(state, api, { ...emptyProcedureForm(), name: '' })).toBeNull();
		expect(state.mutating).toBe(false);
		expect(state.error).toContain('name');

		api.createProcedure = vi.fn(async () => {
			throw new Error('API down');
		});
		expect(
			await createProcedure(state, api, {
				name: 'x',
				mode: 'graph',
				definition: procedureTemplate('graph'),
				hooks: emptyHookSelection(),
				schedule: emptyScheduleForm()
			})
		).toBeNull();
		expect(state.error).toBe('API down');
		expect(state.mutating).toBe(false);
	});

	it('triggers a manual run and clears runningId in finally', async () => {
		const state = createProceduresState();
		const api = createFakeApi();
		const result = await runProcedure(state, api, 'proc-1');
		expect(result?.procedure_run_id).toBe('run-2');
		expect(state.runningId).toBeNull();
		expect(state.notice).toContain('run-2');

		api.runProcedure = vi.fn(async () => {
			throw new Error('engine unavailable');
		});
		expect(await runProcedure(state, api, 'proc-1')).toBeNull();
		expect(state.runningId).toBeNull();
		expect(state.error).toBe('engine unavailable');
	});
});

describe('procedure run detail and approvals', () => {
	it('loads runs, selects one and reports status helpers', async () => {
		const state = createProcedureRunState();
		const api = createFakeApi();
		await loadProcedureRuns(state, api);
		expect(state.loading).toBe(false);
		expect(state.runs).toHaveLength(1);

		const selected = await selectProcedureRun(state, api, 'run-1');
		expect(selected?.status).toBe('waiting_approval');
		expect(state.selectedLoading).toBe(false);
		expect(canCancelRun(state.selected)).toBe(true);
		expect(needsApproval(state.selected?.steps?.[0])).toBe(true);
		expect(runStatusMeta('completed').tone).toBe('success');
		expect(stepStatusMeta('timed_out').tone).toBe('danger');
	});

	it('cancels a run and always clears the canceling flag', async () => {
		const state = createProcedureRunState();
		const api = createFakeApi();
		await loadProcedureRuns(state, api);
		await selectProcedureRun(state, api, 'run-1');

		expect(await cancelProcedureRun(state, api, 'run-1')).toBe(true);
		expect(state.canceling).toBe(false);
		expect(state.selected?.status).toBe('canceled');

		api.cancelRun = vi.fn(async () => {
			throw new Error('already finished');
		});
		expect(await cancelProcedureRun(state, api, 'run-1')).toBe(false);
		expect(state.canceling).toBe(false);
		expect(state.actionError).toBe('already finished');
	});

	it('validates approval inputs and patches the decided step', async () => {
		const state = createProcedureRunState();
		const api = createFakeApi();
		await loadProcedureRuns(state, api);
		await selectProcedureRun(state, api, 'run-1');

		expect(await approveProcedureStep(state, api, 'run-1', 'backup', '   ')).toBe(false);
		expect(state.actionError).toContain('approving');
		expect(await rejectProcedureStep(state, api, 'run-1', 'backup', 'alice', '  ')).toBe(false);
		expect(state.actionError).toContain('reason');

		expect(await approveProcedureStep(state, api, 'run-1', 'backup', ' alice ')).toBe(true);
		expect(api.approveStep).toHaveBeenCalledWith('run-1', 'backup', 'alice');
		expect(state.selected?.steps?.[0].status).toBe('completed');
		expect(state.selected?.steps?.[0].approved_by).toBe('alice');
		expect(state.decidingStepId).toBeNull();
		expect(state.notice).toContain('approved');

		const rejected = await rejectProcedureStep(state, api, 'run-1', 'backup', 'bob', 'too risky');
		expect(rejected).toBe(true);
		expect(api.rejectStep).toHaveBeenCalledWith('run-1', 'backup', 'bob', 'too risky');
		expect(state.selected?.steps?.[0].status).toBe('failed');
	});

	it('keeps decidingStepId cleared when the approval API fails', async () => {
		const state = createProcedureRunState();
		const api = createFakeApi();
		await loadProcedureRuns(state, api);
		await selectProcedureRun(state, api, 'run-1');
		api.approveStep = vi.fn(async () => {
			throw new Error('approval expired');
		});
		expect(await approveProcedureStep(state, api, 'run-1', 'backup', 'alice')).toBe(false);
		expect(state.decidingStepId).toBeNull();
		expect(state.actionError).toBe('approval expired');
	});

	it('renders step output defensively', () => {
		expect(outputJSON({ bytes: 1 })).toContain('"bytes"');
		expect(outputJSON({})).toBe('');
		expect(outputJSON(null)).toBe('');
	});
});
