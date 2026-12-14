import { describe, expect, it, vi } from 'vitest';
import planFormSource from '../src/routes/plans/PlanFormDialog.svelte?raw';
import {
	buildPlanPayload,
	createPlan,
	createPlansState,
	deletePlan,
	emptyPlanForm,
	loadPlans,
	planToForm,
	repositoryName,
	retentionSummary,
	runPlanBackup,
	updatePlan,
	type Plan,
	type PlanApi,
	type PlanFormValues,
	type Repository,
	type Run
} from '../src/lib/plans/flow';
import { emptyScheduleForm, scheduleToForm } from '../src/lib/schedule';

const CREATED_AT = '2026-01-02T03:04:05Z';

function repository(overrides: Partial<Repository> = {}): Repository {
	return {
		id: 'repo-1',
		name: 'prod',
		type: 'local',
		location: '/srv/restic/prod',
		managed_by: 'ui',
		origin: 'init',
		password: '***',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function plan(overrides: Partial<Plan> = {}): Plan {
	return {
		id: 'plan-1',
		name: 'nightly',
		repo_id: 'repo-1',
		sources: ['/home/drey'],
		excludes: ['*.tmp'],
		tags: ['nightly'],
		retention: { keep_last: 7 },
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function run(overrides: Partial<Run> = {}): Run {
	return {
		id: 'run-1',
		plan_id: 'plan-1',
		repo_id: 'repo-1',
		operation: 'backup',
		status: 'running',
		summary: {},
		started_at: CREATED_AT,
		cancelable: true,
		...overrides
	};
}

function form(overrides: Partial<PlanFormValues> = {}): PlanFormValues {
	return {
		name: 'nightly',
		repoId: 'repo-1',
		sources: '/home/drey/documents\n/srv/data',
		excludes: '*.tmp\n/home/drey/.cache',
		tags: 'nightly, home',
		retention: {
			keepLast: '7',
			keepDaily: '14',
			keepWeekly: '',
			keepMonthly: '6',
			keepYearly: ''
		},
		schedule: emptyScheduleForm(),
		...overrides
	};
}

function createFakeApi(repositories: Repository[] = [repository()], plans: Plan[] = [plan()]): PlanApi {
	let counter = plans.length;
	return {
		listRepositories: vi.fn(async () => repositories.map((item) => ({ ...item }))),
		listPlans: vi.fn(async () => plans.map((item) => ({ ...item }))),
		createPlan: vi.fn(async (input) =>
			plan({
				id: `created-${++counter}`,
				name: input.name,
				repo_id: input.repo_id ?? '',
				sources: input.sources ?? [],
				excludes: input.excludes ?? [],
				tags: input.tags ?? [],
				retention: input.retention ?? {}
			})
		),
		updatePlan: vi.fn(async (id, input) =>
			plan({
				id,
				name: input.name ?? 'nightly',
				repo_id: input.repo_id ?? 'repo-1',
				sources: input.sources ?? [],
				excludes: input.excludes ?? [],
				tags: input.tags ?? [],
				retention: input.retention ?? {}
			})
		),
		deletePlan: vi.fn(async () => undefined),
		startPlanBackup: vi.fn(async () => run())
	};
}

describe('plan validation and payload mapping', () => {
	it('parses sources, excludes, tags and retention into the API payload', () => {
		const result = buildPlanPayload(
			form({
				name: '  nightly-home  ',
				repoId: ' repo-1 ',
				sources: ' /home/drey/documents \n /srv/data, /etc/config ',
				excludes: '*.tmp\n/home/drey/.cache',
				tags: 'nightly, home\nprod'
			})
		);

		expect(result).toEqual({
			ok: true,
			payload: {
				name: 'nightly-home',
				repo_id: 'repo-1',
				sources: ['/home/drey/documents', '/srv/data', '/etc/config'],
				excludes: ['*.tmp', '/home/drey/.cache'],
				tags: ['nightly', 'home', 'prod'],
				retention: { keep_last: 7, keep_daily: 14, keep_monthly: 6 },
				schedule: { enabled: false, timezone: 'UTC', overlap_policy: 'skip' }
			}
		});
	});

	it('rejects missing required fields before calling the API', async () => {
		expect(buildPlanPayload(form({ name: '  ' }))).toEqual({
			ok: false,
			error: 'Plan name is required.'
		});
		expect(buildPlanPayload(form({ repoId: '' }))).toEqual({
			ok: false,
			error: 'Choose a repository for this plan.'
		});
		expect(buildPlanPayload(form({ sources: ' , \n' }))).toEqual({
			ok: false,
			error: 'Add at least one source path.'
		});

		const api = createFakeApi();
		const state = createPlansState();
		const created = await createPlan(state, api, form({ name: '' }));
		expect(created).toBeNull();
		expect(state.error).toBe('Plan name is required.');
		expect(api.createPlan).not.toHaveBeenCalled();
	});

	it('rejects unsafe sources, excludes and invalid retention values', () => {
		expect(buildPlanPayload(form({ sources: 'relative/path' }))).toEqual({
			ok: false,
			error: 'Source path must be absolute: relative/path'
		});
		expect(buildPlanPayload(form({ sources: '/home/../etc' }))).toEqual({
			ok: false,
			error: 'Source path must not contain "..": /home/../etc'
		});
		expect(buildPlanPayload(form({ sources: '/home/\u0000secret' }))).toEqual({
			ok: false,
			error: 'Source paths must not contain control characters.'
		});
		expect(buildPlanPayload(form({ excludes: '/home/../cache' }))).toEqual({
			ok: false,
			error: 'Exclude pattern must not contain "..": /home/../cache'
		});
		expect(
			buildPlanPayload(
				form({ retention: { ...emptyPlanForm().retention, keepLast: '-2' } })
			)
		).toEqual({ ok: false, error: 'Keep last must be a positive whole number.' });
	});

	it('accepts numeric and null retention values from number inputs', () => {
		const values = {
			keepLast: 7,
			keepDaily: null,
			keepWeekly: undefined,
			keepMonthly: '6',
			keepYearly: ''
		};

		expect(() => buildPlanPayload(form({ retention: values }))).not.toThrow();
		const result = buildPlanPayload(form({ retention: values }));
		expect(result.ok).toBe(true);
		if (!result.ok) return;
		expect(result.payload.retention).toEqual({ keep_last: 7, keep_monthly: 6 });
	});

	it('prefills forms and renders retention summaries', () => {
		const values = planToForm(
			plan({
				sources: ['/home/drey', '/srv/data'],
				excludes: null,
				tags: null,
				retention: { keep_last: 7, keep_daily: 14, keep_monthly: 6 }
			})
		);
		expect(values.sources).toBe('/home/drey\n/srv/data');
		expect(values.tags).toBe('');
		expect(values.retention.keepLast).toBe('7');
		expect(retentionSummary({ keep_last: 7, keep_daily: 14, keep_monthly: 6 })).toBe(
			'last 7 · daily 14 · monthly 6'
		);
		expect(retentionSummary({})).toBe('No retention policy');
	});
});

describe('plan form UX source contracts', () => {
	it('embeds cron fields and shows repository names only', () => {
		expect(planFormSource).toContain('ScheduleFields');
		expect(planFormSource).toContain('{repository.name}</option>');
		expect(planFormSource).not.toContain('{repository.name} · {repository.type}');
	});
});

describe('embedded plan schedule', () => {
	it('maps and builds active cron schedules', () => {
		const values = form({
			schedule: {
				enabled: true,
				cronExpr: '0 2 * * *',
				timezone: 'Europe/Berlin',
				overlapPolicy: 'queue'
			}
		});
		const result = buildPlanPayload(values);
		expect(result.ok).toBe(true);
		if (!result.ok) return;
		expect(result.payload.schedule).toEqual({
			enabled: true,
			cron_expr: '0 2 * * *',
			timezone: 'Europe/Berlin',
			overlap_policy: 'queue'
		});

		const source = plan({
			schedule: {
				enabled: true,
				cron_expr: '30 1 * * *',
				timezone: 'UTC',
				overlap_policy: 'skip'
			}
		});
		expect(scheduleToForm(source.schedule)).toEqual({
			enabled: true,
			cronExpr: '30 1 * * *',
			timezone: 'UTC',
			overlapPolicy: 'skip'
		});
	});

	it('rejects invalid cron and timezone values', () => {
		expect(
			buildPlanPayload(
				form({
					schedule: {
						enabled: true,
						cronExpr: '@daily',
						timezone: 'UTC',
						overlapPolicy: 'skip'
					}
				})
			)
		).toEqual({ ok: false, error: expect.stringContaining('@daily') });
		expect(
			buildPlanPayload(
				form({
					schedule: {
						enabled: true,
						cronExpr: '* * * * *',
						timezone: 'Nowhere/City',
						overlapPolicy: 'skip'
					}
				})
			)
		).toEqual({ ok: false, error: expect.stringContaining('Unknown timezone') });
	});
});

describe('plan management flow', () => {
	it('loads plans and repositories sorted by name', async () => {
		const api = createFakeApi(
			[repository({ id: 'repo-2', name: 'archive' }), repository()],
			[plan({ id: 'plan-2', name: 'weekly' }), plan()]
		);
		const state = createPlansState();

		await loadPlans(state, api);

		expect(state.loading).toBe(false);
		expect(state.repositories.map((item) => item.name)).toEqual(['archive', 'prod']);
		expect(state.plans.map((item) => item.name)).toEqual(['nightly', 'weekly']);
		expect(repositoryName(state.repositories, 'repo-2')).toBe('archive');
	});

	it('creates, edits and deletes a plan', async () => {
		const api = createFakeApi();
		const state = createPlansState();
		await loadPlans(state, api);

		const created = await createPlan(state, api, form({ name: 'weekly' }));
		expect(api.createPlan).toHaveBeenCalledWith(
			expect.objectContaining({ name: 'weekly', repo_id: 'repo-1' })
		);
		expect(created?.name).toBe('weekly');
		expect(state.plans.map((item) => item.name)).toEqual(['nightly', 'weekly']);

		const updated = await updatePlan(state, api, 'plan-1', form({ name: 'nightly-v2' }));
		expect(api.updatePlan).toHaveBeenCalledWith(
			'plan-1',
			expect.objectContaining({ name: 'nightly-v2' })
		);
		expect(updated?.name).toBe('nightly-v2');
		expect(state.plans.find((item) => item.id === 'plan-1')?.name).toBe('nightly-v2');

		const deleted = await deletePlan(state, api, 'plan-1');
		expect(deleted).toBe(true);
		expect(api.deletePlan).toHaveBeenCalledWith('plan-1');
		expect(state.plans.some((item) => item.id === 'plan-1')).toBe(false);
	});

	it('triggers a backup and returns the queued run', async () => {
		const api = createFakeApi();
		const state = createPlansState();

		const queued = await runPlanBackup(state, api, 'plan-1');

		expect(api.startPlanBackup).toHaveBeenCalledWith('plan-1');
		expect(queued?.id).toBe('run-1');
		expect(state.runningPlanId).toBeNull();
		expect(state.error).toBeNull();
	});

	it('surfaces backup errors without leaving the plan stuck running', async () => {
		const api = createFakeApi();
		vi.mocked(api.startPlanBackup).mockRejectedValueOnce(new Error('plan has no sources'));
		const state = createPlansState();

		const queued = await runPlanBackup(state, api, 'plan-1');

		expect(queued).toBeNull();
		expect(state.runningPlanId).toBeNull();
		expect(state.error).toBe('plan has no sources');
	});
});
