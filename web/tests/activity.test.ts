import { beforeEach, describe, expect, it, vi } from 'vitest';
import runsTabSource from '../src/routes/activity/RunsTab.svelte?raw';
import auditLogsSource from '../src/routes/activity/AuditLogsView.svelte?raw';
import activityPageSource from '../src/routes/activity/+page.svelte?raw';
import {
	activityElapsedMs,
	activityLogLineClass,
	activityLogLines,
	activityOperationKind,
	activityOperationLabelKey,
	activityRunDestination,
	activityRunKind,
	activityRunKindLabelKey,
	activityRunStatusMeta,
	activityStepOperations,
	activityStepSummaryParts,
	auditDetailLines,
	auditResourceGroup,
	auditResourceLabelKey,
	auditResourceTypesForGroup,
	auditStatusMeta,
	auditTriggerKind,
	formatActivityElapsed,
	isActivityLiveStatus,
	normalizeActivityKind,
	normalizeActivityStatus,
	type ActivityRunItem,
	type AuditLog
} from '../src/lib/runs/activity';

const STARTED = '2026-01-02T03:04:05Z';

function item(overrides: Partial<ActivityRunItem> = {}): ActivityRunItem {
	return {
		id: 'run-1',
		kind: 'backup',
		status: 'completed',
		operation: 'backup',
		target_type: 'backup',
		target_id: 'backup-1',
		target_name: 'nightly',
		backup_id: 'backup-1',
		job_id: null,
		run_number: null,
		has_log: true,
		cancelable: false,
		started_at: STARTED,
		finished_at: STARTED,
		error: '',
		steps_count: 0,
		step_operations: [],
		...overrides
	};
}

function audit(overrides: Partial<AuditLog> = {}): AuditLog {
	return {
		id: 'audit-1',
		actor: 'admin',
		action: 'repo.create',
		resource_type: 'repository',
		resource_id: 'repo-1',
		resource_name: 'prod',
		trigger: 'manual',
		status: 'succeeded',
		detail: { name: 'prod' },
		error_msg: '',
		duration_ms: 12,
		created_at: STARTED,
		...overrides
	};
}

describe('activity run helpers', () => {
	it('normalizes filter values and maps top-level destinations', () => {
		expect(normalizeActivityKind('jobs')).toBe('jobs');
		expect(normalizeActivityKind('bogus')).toBe('all');
		expect(normalizeActivityStatus('warnings')).toBe('warnings');
		expect(normalizeActivityStatus('nope')).toBe('all');

		expect(
			activityRunDestination(
				item({ kind: 'job', job_id: 'job-1', target_id: 'job-1', run_number: 4 })
			)
		).toBe('/jobs/job-1?run=run-1');
		expect(
			activityRunDestination(item({ kind: 'job', job_id: null, target_id: '' }))
		).toBe('/jobs');
		expect(activityRunDestination(item({ kind: 'backup', backup_id: 'backup-1' }))).toBe(
			'/backups/backup-1?run=run-1'
		);
		expect(
			activityRunDestination(item({ kind: 'forget', backup_id: 'backup-2', target_type: 'backup' }))
		).toBe('/backups/backup-2?run=run-1');
		expect(
			activityRunDestination(item({ kind: 'check', target_type: 'repository', target_id: 'repo-1' }))
		).toBe('/repositories/repo-1');
		expect(activityRunDestination(item({ kind: 'restore', target_type: 'repository' }))).toBe(
			'/snapshots'
		);
		expect(activityRunKind(item({ kind: 'check' }))).toBe('check');
		expect(activityRunKind(item({ kind: 'forget' }))).toBe('forget');
		expect(activityRunKind(item({ kind: 'restore' }))).toBe('restore');
		expect(activityOperationKind('BACKUP')).toBe('backup');
		expect(activityOperationLabelKey('check')).toBe('activity.runs.kind.check');
		expect(activityOperationLabelKey('forget')).toBe('activity.runs.kind.forget');
		expect(activityOperationLabelKey('restore')).toBe('activity.runs.kind.restore');
		expect(activityRunKindLabelKey('job')).toBe('activity.runs.kind.job');
	});

	it('keeps waiting_approval distinct from blue running', () => {
		expect(activityRunStatusMeta('running')).toEqual({
			tone: 'running',
			pulse: true,
			labelKey: 'activity.runs.status.running'
		});
		expect(activityRunStatusMeta('waiting_approval')).toEqual({
			tone: 'waiting',
			pulse: true,
			labelKey: 'activity.runs.status.waiting'
		});
		expect(activityRunStatusMeta('completed').tone).toBe('success');
		expect(activityRunStatusMeta('completed_with_warnings').tone).toBe('warning');
		expect(activityRunStatusMeta('failed').tone).toBe('danger');
		expect(isActivityLiveStatus('running')).toBe(true);
		expect(isActivityLiveStatus('waiting_approval')).toBe(true);
		expect(isActivityLiveStatus('completed')).toBe(false);
	});

	it('builds job step summaries and live elapsed durations', () => {
		const job = item({
			kind: 'job',
			status: 'running',
			started_at: '2026-01-02T03:00:00Z',
			finished_at: null,
			steps_count: 3,
			step_operations: ['backup', 'check', 'forget']
		});
		expect(activityStepOperations(job)).toEqual(['backup', 'check', 'forget']);
		expect(activityStepSummaryParts(job)).toEqual({
			count: 3,
			operations: ['backup', 'check', 'forget']
		});
		const now = Date.parse('2026-01-02T03:01:18Z');
		expect(activityElapsedMs(job, now)).toBe(78_000);
		expect(formatActivityElapsed(job, now, 'en')).toBe('1m18s');
		expect(formatActivityElapsed(item({ status: 'completed', finished_at: STARTED }), now, 'en')).toBe(
			'0s'
		);
	});

	it('highlights process logs without treating empty content as available', () => {
		expect(activityLogLines('a\r\n\n b \n')).toEqual(['a', ' b']);
		expect(activityLogLineClass('[ERR ] boom')).toContain('rose');
		expect(activityLogLineClass('[DONE] ok')).toContain('sky');
		expect(activityLogLineClass('plain')).toContain('zinc');
	});
});

describe('audit helpers', () => {
	it('maps multi-type resource groups, filters and labels for the audit dropdown', () => {
		expect(auditResourceGroup('git_sync')).toBe('gitops');
		expect(auditResourceGroup('git_provider')).toBe('gitops');
		expect(auditResourceGroup('repo_token')).toBe('repositories');
		expect(auditResourceGroup('owner_api_token')).toBe('auth');
		expect(auditResourceGroup('app_setting')).toBe('auth');
		expect(auditResourceGroup('agent_grant')).toBe('agents');
		expect(auditResourceGroup('job_run')).toBe('jobs');
		expect(auditResourceGroup('unknown_type')).toBe('other');
		expect(auditResourceTypesForGroup('gitops')).toEqual(['git_sync', 'git_provider']);
		expect(auditResourceTypesForGroup('backups')).toEqual(['backup']);
		expect(auditResourceTypesForGroup('repositories')).toEqual(['repository', 'repo_token']);
		expect(auditResourceTypesForGroup('agents')).toEqual(['agent', 'agent_grant']);
		expect(auditResourceTypesForGroup('auth')).toEqual([
			'owner_account',
			'owner_api_token',
			'app_setting',
			'settings',
			'notification'
		]);
		expect(auditResourceTypesForGroup('all')).toEqual([]);
		expect(auditResourceLabelKey('git_sync')).toBe('activity.audit.resource.gitops');
		expect(auditResourceLabelKey('job_run')).toBe('activity.audit.resource.jobs');
	});

	it('maps real audit trigger and status enums', () => {
		expect(auditTriggerKind('manual')).toBe('manual');
		expect(auditTriggerKind('webhook')).toBe('webhook');
		expect(auditTriggerKind('poll')).toBe('poll');
		expect(auditTriggerKind('system')).toBe('system');
		expect(auditTriggerKind('schedule')).toBe('other');
		expect(auditTriggerKind('api')).toBe('other');
		expect(auditStatusMeta('succeeded')).toMatchObject({ tone: 'success' });
		expect(auditStatusMeta('failed')).toMatchObject({ tone: 'danger' });
	});

	it('formats read-only detail JSON and highlights failed error_msg lines', () => {
		const failed = audit({
			status: 'failed',
			error_msg: 'disk full',
			detail: { name: 'prod', count: 2 }
		});
		const lines = auditDetailLines(failed);
		const highlighted = lines.filter((line) => line.highlight);
		expect(highlighted).toHaveLength(1);
		expect(highlighted[0].text).toContain('"error_msg": "disk full"');
		expect(lines.map((line) => line.text).join('\n')).toContain('"name": "prod"');
	});
});

describe('activity UI source contracts', () => {
	it('uses server filters, log Dialog (never Sheet) and both cancel endpoints', () => {
		expect(runsTabSource).toContain('api.listRuns');
		expect(runsTabSource).toContain('api.cancelRun');
		expect(runsTabSource).toContain('api.cancelJobRun');
		expect(runsTabSource).toContain('api.getRunLog');
		expect(runsTabSource).toContain('Dialog.Root');
		expect(runsTabSource).not.toContain('Sheet');
		expect(runsTabSource).toContain('AlertDialog.Root');
		expect(runsTabSource).toContain('activity.runs.logRecycledTitle');
		expect(runsTabSource).toContain('clearTimeout(searchTimer)');
		expect(runsTabSource).toContain('clearInterval(clock)');
		expect(runsTabSource).toContain('item.has_log');
		expect(runsTabSource).not.toContain('prune');
		expect(auditLogsSource).toContain('api.listAudits');
		expect(auditLogsSource).toContain('resource_types: resourceTypes');
		expect(auditLogsSource).toContain('q: query.trim() || undefined');
		expect(auditLogsSource).toContain('offset: (pageNumber - 1) * pageSize');
		expect(auditLogsSource).toContain('limit: pageSize');
		expect(auditLogsSource).not.toContain('limit: 500');
		expect(auditLogsSource).not.toContain('auditMatchesQuery');
		expect(auditLogsSource).not.toContain('filtered.slice');
		expect(runsTabSource).toContain('activityOperationLabelKey');
		expect(runsTabSource).toContain('operationLabel(item)');
		expect(runsTabSource).not.toContain('{item.operation}');
		expect(runsTabSource).not.toContain('logTarget.operation');
		expect(auditLogsSource).toContain('aria-expanded');
		expect(auditLogsSource).toContain('auditDetailLines');
		expect(auditLogsSource).toContain('Pagination');
		expect(activityPageSource).toContain('RunsTab');
		expect(activityPageSource).toContain('AuditLogsView');
	});
});

describe('activity HTTP client', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://drey.test');
	});

	it('sends filters, cancel APIs, log fetch and audit offset/total queries', async () => {
		const calls: string[] = [];
		const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const request =
				input instanceof Request ? input : new Request(new URL(String(input), 'http://drey.test'), init);
			const url = new URL(request.url, 'http://drey.test');
			const key = `${request.method} ${url.pathname}${url.search}`;
			calls.push(key);
			const json = (body: unknown) =>
				new Response(JSON.stringify(body), {
					status: 200,
					headers: { 'content-type': 'application/json' }
				});
			if (url.pathname === '/api/v1/activity/runs') {
				return json({
					items: [item()],
					total: 5,
					page: Number(url.searchParams.get('page')),
					page_size: Number(url.searchParams.get('page_size'))
				});
			}
			if (url.pathname === '/api/v1/runs/run-1/cancel') return json({ id: 'run-1', status: 'canceled' });
			if (url.pathname === '/api/v1/job-runs/job-run-1/cancel') return json({ id: 'job-run-1' });
			if (url.pathname === '/api/v1/runs/run-1/log') {
				return json({ run_id: 'run-1', available: true, content: 'line one', size_bytes: 8 });
			}
			if (url.pathname === '/api/v1/audits') return json({ audits: [audit()], total: 11 });
			return new Response(JSON.stringify({ title: 'Not Found' }), { status: 404 });
		});
		vi.stubGlobal('fetch', fetchMock);
		const { createActivityApi } = await import('../src/lib/runs/activity-client');
		const api = createActivityApi();

		const runs = await api.listRuns({
			kind: 'jobs',
			status: 'running',
			q: 'nightly',
			page: 2,
			pageSize: 10
		});
		expect(runs.total).toBe(5);
		expect(runs.items[0].id).toBe('run-1');
		const runCall = calls.find((call) => call.startsWith('GET /api/v1/activity/runs')) ?? '';
		const runUrl = new URL(runCall.slice('GET '.length), 'http://drey.test');
		expect(runUrl.pathname).toBe('/api/v1/activity/runs');
		expect(runUrl.searchParams.get('kind')).toBe('jobs');
		expect(runUrl.searchParams.get('status')).toBe('running');
		expect(runUrl.searchParams.get('q')).toBe('nightly');
		expect(runUrl.searchParams.get('page')).toBe('2');
		expect(runUrl.searchParams.get('page_size')).toBe('10');

		await api.cancelRun('run-1');
		await api.cancelJobRun('job-run-1');
		const log = await api.getRunLog('run-1');
		expect(log.available).toBe(true);
		const audits = await api.listAudits({
			resource_types: ['repository', 'repo_token'],
			q: ' TOKEN ',
			limit: 10,
			offset: 10
		});
		expect(audits.total).toBe(11);
		expect(calls).toContain('POST /api/v1/runs/run-1/cancel');
		expect(calls).toContain('POST /api/v1/job-runs/job-run-1/cancel');
		expect(calls).toContain('GET /api/v1/runs/run-1/log');
		const auditCall = calls.find((call) => call.startsWith('GET /api/v1/audits')) ?? '';
		const auditUrl = new URL(auditCall.slice('GET '.length), 'http://drey.test');
		expect(auditUrl.searchParams.get('limit')).toBe('10');
		expect(auditUrl.searchParams.get('offset')).toBe('10');
		expect(auditUrl.searchParams.get('resource_types')).toBe('repository,repo_token');
		expect(auditUrl.searchParams.get('q')).toBe('TOKEN');
		expect(auditUrl.searchParams.has('resource_type')).toBe(false);
	});
});
