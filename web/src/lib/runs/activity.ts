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
export type ActivityRunKind = 'backup' | 'job' | 'check' | 'forget' | 'restore' | 'other';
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

export function activityRunKind(item: Pick<ActivityRunItem, 'kind' | 'target_type'>): ActivityRunKind {
	const kind = (item.kind ?? '').trim().toLowerCase();
	if (kind === 'job') return 'job';
	if (kind === 'backup') return 'backup';
	if (kind === 'check') return 'check';
	if (kind === 'forget') return 'forget';
	if (kind === 'restore') return 'restore';
	if (item.target_type === 'backup') return 'backup';
	return 'other';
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
		return `/jobs/${encodeURIComponent(jobId)}?run=${encodedId}`;
	}
	if (kind === 'check') {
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

export function auditResourceGroup(resourceType: string | null | undefined): AuditResourceGroup {
	const value = (resourceType ?? '').trim().toLowerCase();
	if (value === 'git_sync' || value === 'git_provider') return 'gitops';
	if (value === 'backup') return 'backups';
	if (value === 'repository' || value === 'repo_token') return 'repositories';
	if (value === 'source') return 'sources';
	if (value === 'agent' || value === 'agent_grant') return 'agents';
	if (
		value === 'owner_account' ||
		value === 'owner_api_token' ||
		value === 'app_setting'
	) {
		return 'auth';
	}
	if (value === 'job_run' || value === 'job') return 'jobs';
	return 'other';
}

export function auditResourceTypeForGroup(group: AuditResourceGroup | 'all'): string | undefined {
	switch (group) {
		case 'gitops':
			return 'git_sync';
		case 'backups':
			return 'backup';
		case 'repositories':
			return 'repository';
		case 'sources':
			return 'source';
		case 'agents':
			return 'agent';
		case 'auth':
			return 'owner_account';
		default:
			return undefined;
	}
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

export function auditTriggerKind(trigger: string | null | undefined): 'manual' | 'webhook' | 'schedule' | 'other' {
	const value = (trigger ?? '').trim().toLowerCase();
	if (value === 'manual') return 'manual';
	if (value === 'webhook') return 'webhook';
	if (value === 'schedule') return 'schedule';
	return 'other';
}

export function auditStatusMeta(status: string | null | undefined): {
	tone: 'success' | 'danger' | 'warning' | 'muted';
	labelKey:
		| 'activity.audit.status.succeeded'
		| 'activity.audit.status.failed'
		| 'activity.audit.status.noop'
		| 'activity.audit.status.pending'
		| 'activity.audit.status.other';
} {
	switch ((status ?? '').trim().toLowerCase()) {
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

export function auditMatchesQuery(
	audit: AuditLog,
	query: string,
	group: AuditResourceGroup | 'all'
): boolean {
	if (group !== 'all' && auditResourceGroup(audit.resource_type) !== group) return false;
	const q = query.trim().toLowerCase();
	if (!q) return true;
	const haystack = [
		audit.action,
		audit.resource_name,
		audit.resource_type,
		audit.trigger,
		audit.status,
		audit.error_msg,
		audit.actor
	]
		.join(' ')
		.toLowerCase();
	return haystack.includes(q);
}
