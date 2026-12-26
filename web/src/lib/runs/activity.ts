import type { components } from '$lib/api/schema';
import { compactDuration } from '$lib/backups/v3/format';
import type { Locale } from '$lib/i18n/index.svelte';

export type ActivityRunItem = components['schemas']['ActivityRunItemResponse'];
export type ActivityRunList = components['schemas']['ActivityRunListResponse'];
export type ActivityRunLog = components['schemas']['RunLogResponse'];
export type AuditLog = components['schemas']['AuditResponse'];
export type AuditListResponse = components['schemas']['AuditListResponse'];

export type ActivityKindFilter = 'all' | 'backups' | 'jobs' | 'maintenance';
export type ActivityStatusFilter = 'all' | 'running' | 'failed' | 'warnings';
export type ActivityRunKind = 'backup' | 'job' | 'check' | 'copy' | 'forget' | 'unlock' | 'restore' | 'other';
export type ActivityStatusTone = 'success' | 'warning' | 'danger' | 'running' | 'waiting' | 'muted';

export type AuditResourceGroup =
	| 'gitops'
	| 'backups'
	| 'repositories'
	| 'sources'
	| 'agents'
	| 'auth'
	| 'jobs'
	| 'other';

export interface ActivityRunFilter {
	kind: ActivityKindFilter;
	status: ActivityStatusFilter;
	q: string;
	page: number;
	pageSize: number;
}

export interface ActivityRunPage {
	items: ActivityRunItem[];
	total: number;
	page: number;
	page_size: number;
}

export interface AuditQuery {
	resource_type?: string;
	resource_types?: string[];
	q?: string;
	limit: number;
	offset: number;
}

export interface AuditPage {
	audits: AuditLog[];
	total: number;
}

export interface ActivityApi {
	listRuns(filter: ActivityRunFilter): Promise<ActivityRunPage>;
	cancelRun(id: string): Promise<unknown>;
	cancelJobRun(id: string): Promise<unknown>;
	getRunLog(id: string): Promise<ActivityRunLog>;
	listAudits(query: AuditQuery): Promise<AuditPage>;
}

export const ACTIVITY_PAGE_SIZES = [10, 20, 50] as const;

export function emptyActivityFilter(overrides: Partial<ActivityRunFilter> = {}): ActivityRunFilter {
	return {
		kind: 'all',
		status: 'all',
		q: '',
		page: 1,
		pageSize: 20,
		...overrides
	};
}

export function normalizeActivityKind(value: string | null | undefined): ActivityKindFilter {
	return value === 'backups' || value === 'jobs' || value === 'maintenance' ? value : 'all';
}

export function normalizeActivityStatus(value: string | null | undefined): ActivityStatusFilter {
	return value === 'running' || value === 'failed' || value === 'warnings' ? value : 'all';
}

export function activityOperationKind(operation: string | null | undefined): ActivityRunKind {
	const value = (operation ?? '').trim().toLowerCase();
	if (value === 'job') return 'job';
	if (value === 'backup') return 'backup';
	if (value === 'check') return 'check';
	if (value === 'copy') return 'copy';
	if (value === 'forget') return 'forget';
	if (value === 'unlock') return 'unlock';
	if (value === 'restore') return 'restore';
	return 'other';
}

export function activityRunKind(item: Pick<ActivityRunItem, 'kind' | 'target_type'>): ActivityRunKind {
	const kind = activityOperationKind(item.kind);
	if (kind !== 'other') return kind;
	if (item.target_type === 'backup') return 'backup';
	return 'other';
}

export type ActivityKindLabelKey =
	| 'activity.runs.kind.backup'
	| 'activity.runs.kind.job'
	| 'activity.runs.kind.check'
	| 'activity.runs.kind.copy'
	| 'activity.runs.kind.forget'
	| 'activity.runs.kind.unlock'
	| 'activity.runs.kind.restore'
	| 'activity.runs.kind.other';

export function activityRunKindLabelKey(kind: ActivityRunKind): ActivityKindLabelKey {
	switch (kind) {
		case 'job':
			return 'activity.runs.kind.job';
		case 'backup':
			return 'activity.runs.kind.backup';
		case 'check':
			return 'activity.runs.kind.check';
		case 'copy':
			return 'activity.runs.kind.copy';
		case 'forget':
			return 'activity.runs.kind.forget';
		case 'unlock':
			return 'activity.runs.kind.unlock';
		case 'restore':
			return 'activity.runs.kind.restore';
		default:
			return 'activity.runs.kind.other';
	}
}

export function activityOperationLabelKey(operation: string | null | undefined): ActivityKindLabelKey {
	return activityRunKindLabelKey(activityOperationKind(operation));
}

export function activityRunStatusMeta(status: string): {
	tone: ActivityStatusTone;
	pulse: boolean;
	labelKey:
		| 'activity.runs.status.running'
		| 'activity.runs.status.waiting'
		| 'activity.runs.status.success'
		| 'activity.runs.status.warning'
		| 'activity.runs.status.failed'
		| 'activity.runs.status.canceled'
		| 'activity.runs.status.interrupted';
} {
	switch ((status ?? '').trim().toLowerCase()) {
		case 'running':
			return { tone: 'running', pulse: true, labelKey: 'activity.runs.status.running' };
		case 'waiting_approval':
			return { tone: 'waiting', pulse: true, labelKey: 'activity.runs.status.waiting' };
		case 'completed':
			return { tone: 'success', pulse: false, labelKey: 'activity.runs.status.success' };
		case 'completed_with_warnings':
			return { tone: 'warning', pulse: false, labelKey: 'activity.runs.status.warning' };
		case 'failed':
			return { tone: 'danger', pulse: false, labelKey: 'activity.runs.status.failed' };
		case 'canceled':
			return { tone: 'muted', pulse: false, labelKey: 'activity.runs.status.canceled' };
		case 'interrupted':
			return { tone: 'warning', pulse: false, labelKey: 'activity.runs.status.interrupted' };
		default:
			return { tone: 'muted', pulse: false, labelKey: 'activity.runs.status.canceled' };
	}
}

export function isActivityLiveStatus(status: string): boolean {
	const normalized = (status ?? '').trim().toLowerCase();
	return normalized === 'running' || normalized === 'waiting_approval';
}

export function activityRunDestination(item: ActivityRunItem): string {
	const encodedId = encodeURIComponent(item.id);
	const kind = activityRunKind(item);
	if (kind === 'job') {
		const jobId = item.job_id || item.target_id;
		if (!jobId) return '/jobs';
		return `/jobs/${encodeURIComponent(jobId)}?run=${encodedId}`;
	}
	if (kind === 'check' || kind === 'copy' || kind === 'unlock') {
		return `/repositories/${encodeURIComponent(item.target_id)}`;
	}
	if (kind === 'restore') {
		return '/snapshots';
	}
	if (kind === 'backup' || kind === 'forget') {
		const backupId = item.backup_id || item.target_id;
		return `/backups/${encodeURIComponent(backupId)}?run=${encodedId}`;
	}
	if (item.target_type === 'backup') {
		return `/backups/${encodeURIComponent(item.target_id)}?run=${encodedId}`;
	}
	if (item.target_type === 'repository') {
		return `/repositories/${encodeURIComponent(item.target_id)}`;
	}
	return '/activity';
}

export function activityRunDisplayName(item: ActivityRunItem): string {
	return (item.target_name || '').trim() || item.operation || item.id;
}

export function activityStepOperations(item: ActivityRunItem): string[] {
	return (item.step_operations ?? []).filter((entry) => entry.trim().length > 0);
}

export function activityStepSummaryParts(item: ActivityRunItem): {
	count: number;
	operations: string[];
} {
	const operations = activityStepOperations(item);
	const count = Math.max(0, item.steps_count || operations.length);
	return { count, operations };
}

export function activityElapsedMs(
	item: Pick<ActivityRunItem, 'started_at' | 'finished_at' | 'status'>,
	nowMs: number
): number | null {
	const start = Date.parse(item.started_at);
	if (Number.isNaN(start)) return null;
	if (isActivityLiveStatus(item.status)) return Math.max(0, nowMs - start);
	if (!item.finished_at) return null;
	const end = Date.parse(item.finished_at);
	if (Number.isNaN(end) || end < start) return null;
	return end - start;
}

export function formatActivityElapsed(
	item: Pick<ActivityRunItem, 'started_at' | 'finished_at' | 'status'>,
	nowMs: number,
	locale: Locale
): string {
	const elapsed = activityElapsedMs(item, nowMs);
	if (elapsed === null) return '—';
	return compactDuration(elapsed, locale);
}

export function activityLogLines(content: string): string[] {
	return content
		.replace(/\r\n/g, '\n')
		.split('\n')
		.map((line) => line.trimEnd())
		.filter((line) => line.length > 0);
}

export function activityLogLineClass(line: string): string {
	if (line.includes('[ERR ]') || line.includes('"message_type":"error"')) {
		return 'text-rose-400';
	}
	if (line.includes('[WARN]')) return 'text-amber-400';
	if (line.includes('[ADD ]')) return 'text-emerald-400';
	if (line.includes('[DONE]')) return 'text-sky-300';
	return 'text-zinc-400';
}

export const AUDIT_RESOURCE_GROUP_TYPES: Record<AuditResourceGroup, string[]> = {
	gitops: ['git_sync', 'git_provider'],
	backups: ['backup'],
	repositories: ['repository', 'repo_token'],
	sources: ['source'],
	agents: ['agent', 'agent_grant'],
	auth: ['owner_account', 'owner_api_token', 'app_setting', 'settings', 'notification'],
	jobs: ['job_run', 'job'],
	other: []
};

export function auditResourceGroup(resourceType: string | null | undefined): AuditResourceGroup {
	const value = (resourceType ?? '').trim().toLowerCase();
	for (const group of Object.keys(AUDIT_RESOURCE_GROUP_TYPES) as AuditResourceGroup[]) {
		if (AUDIT_RESOURCE_GROUP_TYPES[group].includes(value)) return group;
	}
	return 'other';
}

export function auditResourceTypesForGroup(group: AuditResourceGroup | 'all'): string[] {
	if (group === 'all') return [];
	return [...(AUDIT_RESOURCE_GROUP_TYPES[group] ?? [])];
}

export function auditResourceLabelKey(
	resourceType: string | null | undefined
):
	| 'activity.audit.resource.gitops'
	| 'activity.audit.resource.backups'
	| 'activity.audit.resource.repositories'
	| 'activity.audit.resource.sources'
	| 'activity.audit.resource.agents'
	| 'activity.audit.resource.auth'
	| 'activity.audit.resource.jobs'
	| 'activity.audit.resource.other' {
	const group = auditResourceGroup(resourceType);
	switch (group) {
		case 'gitops':
			return 'activity.audit.resource.gitops';
		case 'backups':
			return 'activity.audit.resource.backups';
		case 'repositories':
			return 'activity.audit.resource.repositories';
		case 'sources':
			return 'activity.audit.resource.sources';
		case 'agents':
			return 'activity.audit.resource.agents';
		case 'auth':
			return 'activity.audit.resource.auth';
		case 'jobs':
			return 'activity.audit.resource.jobs';
		default:
			return 'activity.audit.resource.other';
	}
}

export function auditTriggerKind(
	trigger: string | null | undefined
): 'manual' | 'webhook' | 'poll' | 'system' | 'other' {
	const value = (trigger ?? '').trim().toLowerCase();
	if (value === 'manual') return 'manual';
	if (value === 'webhook') return 'webhook';
	if (value === 'poll') return 'poll';
	if (value === 'system') return 'system';
	return 'other';
}

export function auditStatusMeta(
	status: string | null | undefined,
	audit?: Pick<AuditLog, 'action' | 'detail'>
): {
	tone: 'success' | 'danger' | 'warning' | 'muted';
	labelKey:
		| 'activity.audit.status.succeeded'
		| 'activity.audit.status.approved'
		| 'activity.audit.status.rejected'
		| 'activity.audit.status.failed'
		| 'activity.audit.status.noop'
		| 'activity.audit.status.pending'
		| 'activity.audit.status.other';
} {
	const normalizedStatus = (status ?? '').trim().toLowerCase();
	if (normalizedStatus === 'succeeded' && audit) {
		const action = (audit.action ?? '').trim().toLowerCase();
		const detail =
			audit.detail && typeof audit.detail === 'object' && !Array.isArray(audit.detail)
				? (audit.detail as Record<string, unknown>)
				: null;
		const decision = typeof detail?.decision === 'string' ? detail.decision.trim().toLowerCase() : '';
		if (action === 'job.reject' || (action === 'job.approve' && decision === 'rejected')) {
			return { tone: 'warning', labelKey: 'activity.audit.status.rejected' };
		}
		if (action === 'job.approve' || (action === 'job.reject' && decision === 'approved')) {
			return { tone: 'success', labelKey: 'activity.audit.status.approved' };
		}
	}
	switch (normalizedStatus) {
		case 'succeeded':
			return { tone: 'success', labelKey: 'activity.audit.status.succeeded' };
		case 'failed':
			return { tone: 'danger', labelKey: 'activity.audit.status.failed' };
		case 'noop':
			return { tone: 'muted', labelKey: 'activity.audit.status.noop' };
		case 'pending_approval':
			return { tone: 'warning', labelKey: 'activity.audit.status.pending' };
		default:
			return { tone: 'muted', labelKey: 'activity.audit.status.other' };
	}
}

export function auditDetailLines(audit: AuditLog): { text: string; highlight: boolean }[] {
	const base =
		audit.detail && typeof audit.detail === 'object' && !Array.isArray(audit.detail)
			? { ...(audit.detail as Record<string, unknown>) }
			: {};
	if (audit.error_msg && !('error_msg' in base)) base.error_msg = audit.error_msg;
	let text = '{}';
	try {
		text = JSON.stringify(base, null, 2);
	} catch {
		text = JSON.stringify({ error_msg: 'detail could not be serialized' }, null, 2);
	}
	const shouldHighlight = String(audit.status).toLowerCase() === 'failed' || Boolean(audit.error_msg);
	return text.split('\n').map((line) => ({
		text: line,
		highlight: shouldHighlight && line.includes('"error_msg"')
	}));
}
