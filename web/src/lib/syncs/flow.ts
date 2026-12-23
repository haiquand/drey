import type { components } from '$lib/api/schema';
import {
	createLatestRequestGuard,
	type LatestRequestGuard
} from '$lib/async/latest-request';

export type GitSync = components['schemas']['GitSyncResponse'];
export type GitSyncResponse = GitSync;
export type GitSyncListResponse = components['schemas']['GitSyncListResponse'];
export type CreateGitSyncRequest = components['schemas']['CreateGitSyncRequest'];
export type UpdateGitSyncRequest = components['schemas']['UpdateGitSyncRequest'];
export type SyncPlan = components['schemas']['SyncPlan'];
export type PlanItem = components['schemas']['PlanItem'];
export type PlanCounts = components['schemas']['PlanCounts'];
export type FieldDiff = components['schemas']['FieldDiff'];
export type ApplyGitSyncRequest = components['schemas']['ApplyGitSyncRequest'];
export type ApplyResult = components['schemas']['ApplyResult'];
export type AuditLog = components['schemas']['AuditResponse'];
export type AuditResponse = AuditLog;
export type AuditListResponse = components['schemas']['AuditListResponse'];

export type SyncAuthType = 'none' | 'token';
export type BadgeTone = 'default' | 'success' | 'warning' | 'muted' | 'danger';
export type AuditScope = 'sync' | 'all';
export type DetachEntityKind = 'repos' | 'sources' | 'backups' | 'hooks' | 'jobs';

export interface AuditFilter {
	resource_type?: string;
	resource_id?: string;
	action?: string;
	limit?: number;
}

export interface WebhookSecretInfo {
	syncName: string;
	webhookUrl: string;
	webhookSecret: string;
}

export interface SyncSecretCreation {
	/** Safe sync metadata. The one-time webhook secret is never stored here. */
	sync: GitSync;
	/** Plaintext secret exists only in this return value. */
	webhookSecret: string;
}

export interface SyncFormSubmitResult {
	ok: boolean;
	secret?: WebhookSecretInfo | null;
}

export interface SyncFormValues {
	name: string;
	repoUrl: string;
	branch: string;
	scanPaths: string;
	authType: SyncAuthType;
	authSecret: string;
	pollIntervalSec: string;
	autoApply: boolean;
	autoApplyDeletes: boolean;
	enabled: boolean;
}

export interface NormalizedSyncForm {
	name: string;
	repoUrl: string;
	branch: string;
	scanPaths: string[];
	authType: SyncAuthType;
	authSecret: string;
	pollIntervalSec: number;
	autoApply: boolean;
	autoApplyDeletes: boolean;
	enabled: boolean;
}

export type SyncFormValidation =
	| { ok: true; values: NormalizedSyncForm }
	| { ok: false; error: string };

export type PollIntervalValidation =
	| { ok: true; value: number }
	| { ok: false; error: string };

export const PLAN_GROUPS = ['create', 'update', 'delete', 'conflict', 'warning'] as const;
export type PlanGroup = (typeof PLAN_GROUPS)[number];
export type GroupedPlanItems = Record<PlanGroup, PlanItem[]>;

export interface ApplyConfirmationInput {
	confirmDeletes?: boolean;
	confirmRepoNames?: Record<string, string> | string[] | null;
}

export interface ApplyConfirmationState {
	ready: boolean;
	blockedByConflicts: boolean;
	hasDeletes: boolean;
	deleteConfirmationRequired: boolean;
	deleteConfirmed: boolean;
	requiredRepoNames: string[];
	confirmedRepoNames: string[];
	missingRepoNames: string[];
	unresolvedRepoWarnings: boolean;
	reasons: string[];
}

export interface SyncsApi {
	listSyncs(): Promise<GitSync[]>;
	getSync(id: string): Promise<GitSync>;
	createSync(input: CreateGitSyncRequest): Promise<GitSync>;
	updateSync(id: string, input: UpdateGitSyncRequest): Promise<GitSync>;
	deleteSync(id: string): Promise<void>;
	planSync(id: string): Promise<SyncPlan>;
	applySync(id: string, input: ApplyGitSyncRequest): Promise<ApplyResult>;
	rotateWebhookSecret(id: string): Promise<GitSync>;
	listSyncAudits(id: string, limit?: number): Promise<AuditLog[]>;
	listAudits(filter?: AuditFilter): Promise<AuditLog[]>;
	detachRepository(id: string): Promise<void>;
	detachSource(id: string): Promise<void>;
	detachBackup(id: string): Promise<void>;
	detachHook(id: string): Promise<void>;
	detachJob(id: string): Promise<void>;
	detachEntity(kind: DetachEntityKind, id: string): Promise<void>;
}

export type SyncApi = SyncsApi;

export interface SyncsState {
	loading: boolean;
	error: string | null;
	notice: string | null;
	syncs: GitSync[];
	mutating: boolean;
	planningId: string | null;
	applyingId: string | null;
	rotatingId: string | null;
	plan: SyncPlan | null;
	planSyncId: string | null;
	planLoading: boolean;
	planError: string | null;
	audits: AuditLog[];
	auditsLoading: boolean;
	auditsError: string | null;
	auditsScope: AuditScope;
	auditsSyncId: string | null;
}

export function createSyncsState(): SyncsState {
	return {
		loading: false,
		error: null,
		notice: null,
		syncs: [],
		mutating: false,
		planningId: null,
		applyingId: null,
		rotatingId: null,
		plan: null,
		planSyncId: null,
		planLoading: false,
		planError: null,
		audits: [],
		auditsLoading: false,
		auditsError: null,
		auditsScope: 'sync',
		auditsSyncId: null
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	if (error && typeof error === 'object') {
		const problem = error as { detail?: unknown; title?: unknown };
		if (typeof problem.detail === 'string' && problem.detail.trim() !== '') {
			return problem.detail;
		}
		if (typeof problem.title === 'string' && problem.title.trim() !== '') {
			return problem.title;
		}
	}
	return 'The request failed. Check the connection and try again.';
}

export function isGitManaged(managedBy: string | null | undefined): boolean {
	return typeof managedBy === 'string' && managedBy.trim().startsWith('git:');
}

export function gitSyncOwnerName(managedBy: string | null | undefined): string {
	if (!isGitManaged(managedBy)) return '';
	return (managedBy ?? '').trim().slice('git:'.length).trim();
}

export function gitManagedTitle(managedBy: string | null | undefined): string {
	const owner = gitSyncOwnerName(managedBy) || 'unknown';
	return `Managed by Git sync ${owner} (read-only). Edit in Git or delete the sync to change it.`;
}

export interface StatusMeta {
	label: string;
	tone: BadgeTone;
}

export function syncStatusMeta(status: string | null | undefined): StatusMeta {
	const normalized = (status ?? '').trim().toLowerCase();
	switch (normalized) {
		case 'idle':
			return { label: 'Idle', tone: 'muted' };
		case 'pending_approval':
			return { label: 'Pending approval', tone: 'warning' };
		case 'succeeded':
			return { label: 'Succeeded', tone: 'success' };
		case 'failed':
			return { label: 'Failed', tone: 'danger' };
		case 'noop':
			return { label: 'No changes', tone: 'muted' };
		default: {
			const trimmed = (status ?? '').trim();
			return {
				label: trimmed ? trimmed.replaceAll('_', ' ') : 'Idle',
				tone: 'muted'
			};
		}
	}
}

export function syncStatusBadge(
	sync: Pick<GitSync, 'last_status' | 'enabled'> | null | undefined
): StatusMeta & { disabled: boolean } {
	if (sync && !sync.enabled) {
		return { label: 'Disabled', tone: 'muted', disabled: true };
	}
	return { ...syncStatusMeta(sync?.last_status), disabled: false };
}

export function auditStatusMeta(status: string | null | undefined): StatusMeta {
	const normalized = (status ?? '').trim().toLowerCase();
	switch (normalized) {
		case 'succeeded':
			return { label: 'Succeeded', tone: 'success' };
		case 'pending_approval':
			return { label: 'Pending approval', tone: 'warning' };
		case 'failed':
			return { label: 'Failed', tone: 'danger' };
		case 'noop':
			return { label: 'No changes', tone: 'muted' };
		default: {
			const trimmed = (status ?? '').trim();
			return { label: trimmed ? trimmed.replaceAll('_', ' ') : 'Unknown', tone: 'muted' };
		}
	}
}

export function validatePollIntervalSec(
	raw: string | number | null | undefined
): PollIntervalValidation {
	let text: string;
	if (typeof raw === 'number') {
		if (!Number.isFinite(raw)) {
			return { ok: false, error: 'Poll interval must be 0 (disabled) or at least 60 seconds.' };
		}
		text = String(raw);
	} else {
		text = (raw ?? '').trim();
	}
	if (!/^\d+$/.test(text)) {
		return {
			ok: false,
			error: 'Poll interval must be a whole number: 0 disables polling, otherwise at least 60 seconds.'
		};
	}
	const value = Number(text);
	if (!Number.isSafeInteger(value)) {
		return { ok: false, error: 'Poll interval is too large.' };
	}
	if (value === 0) return { ok: true, value };
	if (value < 60) {
		return { ok: false, error: 'Poll interval must be 0 (disabled) or at least 60 seconds.' };
	}
	return { ok: true, value };
}

export function pollIntervalError(raw: string | number | null | undefined): string | null {
	const result = validatePollIntervalSec(raw);
	return result.ok ? null : result.error;
}

export function groupPlanItems(items: PlanItem[] | null | undefined): GroupedPlanItems {
	const groups: GroupedPlanItems = {
		create: [],
		update: [],
		delete: [],
		conflict: [],
		warning: []
	};
	for (const item of items ?? []) {
		const action = (item.action ?? '').trim().toLowerCase();
		if ((PLAN_GROUPS as readonly string[]).includes(action)) {
			groups[action as PlanGroup].push(item);
		}
	}
	return groups;
}

export function isSensitiveFieldName(name: string | null | undefined): boolean {
	return /password|secret|token/i.test(name ?? '');
}

export function sanitizeFieldDiff(field: FieldDiff): FieldDiff {
	if (field.secret || isSensitiveFieldName(field.field)) {
		return { ...field, old: '***', new: '***', secret: true };
	}
	return field;
}

export function sanitizePlan(plan: SyncPlan): SyncPlan {
	return {
		...plan,
		items: (plan.items ?? []).map((item) => ({
			...item,
			fields: (item.fields ?? []).map(sanitizeFieldDiff)
		}))
	};
}

export function formatDiffValue(value: unknown, secret = false): string {
	if (secret) return '***';
	if (value === null || value === undefined) return '—';
	if (typeof value === 'string') return value === '' ? '""' : value;
	if (typeof value === 'number' || typeof value === 'boolean') return String(value);
	try {
		return JSON.stringify(value);
	} catch {
		return String(value);
	}
}

export function fieldDiffSummary(field: FieldDiff): string {
	const safe = sanitizeFieldDiff(field);
	const before = formatDiffValue(safe.old, safe.secret);
	const after = formatDiffValue(safe.new, safe.secret);
	return `${safe.field}: ${before} → ${after}`;
}

export function requiredRepoConfirmNames(plan: SyncPlan | null | undefined): string[] {
	const names: string[] = [];
	for (const item of plan?.items ?? []) {
		const entityType = (item.entity_type ?? '').trim().toLowerCase();
		const action = (item.action ?? '').trim().toLowerCase();
		if (entityType !== 'repositories' || action !== 'warning' || !item.requires_repo_confirm) {
			continue;
		}
		const name = (item.name ?? '').trim();
		if (name && !names.includes(name)) names.push(name);
	}
	return names;
}

function providedRepoName(
	input: ApplyConfirmationInput['confirmRepoNames'],
	requiredName: string
): boolean {
	if (!input) return false;
	if (Array.isArray(input)) {
		return input.some(
			(candidate) => typeof candidate === 'string' && candidate.trim() === requiredName
		);
	}
	const value = input[requiredName];
	return typeof value === 'string' && value.trim() === requiredName;
}

export function evaluateApplyConfirmation(
	plan: SyncPlan | null | undefined,
	input: ApplyConfirmationInput = {}
): ApplyConfirmationState {
	const requiredRepoNames = requiredRepoConfirmNames(plan);
	const blockedByConflicts = Boolean(plan?.has_conflicts || (plan?.counts?.conflict ?? 0) > 0);
	const unresolvedRepoWarnings = Boolean(
		plan?.has_repo_warnings && requiredRepoNames.length === 0
	);
	const hasDeletes = Boolean(plan?.has_deletes);
	const deleteConfirmationRequired = hasDeletes;
	const deleteConfirmed = !hasDeletes || Boolean(input.confirmDeletes);
	const confirmedRepoNames = requiredRepoNames.filter((name) =>
		providedRepoName(input.confirmRepoNames, name)
	);
	const missingRepoNames = requiredRepoNames.filter(
		(name) => !confirmedRepoNames.includes(name)
	);
	const reasons: string[] = [];
	if (!plan) reasons.push('Run a plan before applying.');
	if (blockedByConflicts) reasons.push('Resolve conflict items before applying.');
	if (deleteConfirmationRequired && !deleteConfirmed) {
		reasons.push('Confirm delete items before applying.');
	}
	if (missingRepoNames.length > 0) {
		reasons.push(`Confirm repository name(s): ${missingRepoNames.join(', ')}.`);
	}
	if (unresolvedRepoWarnings) {
		reasons.push(
			'Plan reports repository warnings without matching confirmation items; re-run the plan or resolve the warnings before applying.'
		);
	}
	return {
		ready:
			Boolean(plan) &&
			!blockedByConflicts &&
			deleteConfirmed &&
			missingRepoNames.length === 0 &&
			!unresolvedRepoWarnings,
		blockedByConflicts,
		hasDeletes,
		deleteConfirmationRequired,
		deleteConfirmed,
		requiredRepoNames,
		confirmedRepoNames,
		missingRepoNames,
		unresolvedRepoWarnings,
		reasons
	};
}

export function canApplyPlan(
	plan: SyncPlan | null | undefined,
	input: ApplyConfirmationInput = {}
): boolean {
	return evaluateApplyConfirmation(plan, input).ready;
}

export function buildApplyRequest(
	plan: SyncPlan | null | undefined,
	input: ApplyConfirmationInput = {}
): ApplyGitSyncRequest {
	const state = evaluateApplyConfirmation(plan, input);
	return {
		expected_commit_sha: plan?.commit_sha ?? '',
		confirm_deletes: Boolean(input.confirmDeletes),
		confirm_repo_names: state.confirmedRepoNames
	};
}

export function emptySyncForm(): SyncFormValues {
	return {
		name: '',
		repoUrl: '',
		branch: 'main',
		scanPaths: '.',
		authType: 'none',
		authSecret: '',
		pollIntervalSec: '0',
		autoApply: false,
		autoApplyDeletes: false,
		enabled: true
	};
}

export function syncToForm(sync: GitSync): SyncFormValues {
	return {
		name: sync.name,
		repoUrl: sync.repo_url,
		branch: sync.branch || 'main',
		scanPaths: (sync.scan_paths ?? ['.']).join('\n') || '.',
		authType: sync.auth_type === 'token' ? 'token' : 'none',
		authSecret: '',
		pollIntervalSec: String(sync.poll_interval_sec ?? 0),
		autoApply: sync.auto_apply,
		autoApplyDeletes: sync.auto_apply_deletes,
		enabled: sync.enabled
	};
}

export function parseScanPaths(raw: string): string[] {
	const paths = raw
		.split(/[\n,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
	return paths.length > 0 ? paths : ['.'];
}

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

export function validateSyncForm(
	form: SyncFormValues,
	mode: 'create' | 'edit'
): SyncFormValidation {
	const name = form.name.trim();
	if (mode === 'create' && !name) return { ok: false, error: 'Sync name is required.' };
	if (CONTROL_CHARS.test(name)) return { ok: false, error: 'Sync name contains control characters.' };

	const repoUrl = form.repoUrl.trim();
	if (!repoUrl) return { ok: false, error: 'Repository URL is required.' };
	if (CONTROL_CHARS.test(repoUrl)) {
		return { ok: false, error: 'Repository URL contains control characters.' };
	}

	const branch = form.branch.trim() || 'main';
	if (CONTROL_CHARS.test(branch)) {
		return { ok: false, error: 'Branch contains control characters.' };
	}

	const scanPaths = parseScanPaths(form.scanPaths);
	for (const path of scanPaths) {
		if (CONTROL_CHARS.test(path)) {
			return { ok: false, error: 'Scan paths contain control characters.' };
		}
	}

	const authType: SyncAuthType = form.authType === 'token' ? 'token' : 'none';
	const authSecret = form.authSecret.trim();
	if (authType === 'token' && mode === 'create' && !authSecret) {
		return { ok: false, error: 'Personal access token is required when auth type is token.' };
	}

	const poll = validatePollIntervalSec(form.pollIntervalSec);
	if (!poll.ok) return { ok: false, error: poll.error };

	return {
		ok: true,
		values: {
			name,
			repoUrl,
			branch,
			scanPaths,
			authType,
			authSecret,
			pollIntervalSec: poll.value,
			autoApply: form.autoApply,
			autoApplyDeletes: form.autoApplyDeletes,
			enabled: form.enabled
		}
	};
}

export function toCreateGitSyncRequest(form: SyncFormValues): CreateGitSyncRequest {
	const validation = validateSyncForm(form, 'create');
	if (!validation.ok) throw new Error(validation.error);
	const values = validation.values;
	return {
		name: values.name,
		repo_url: values.repoUrl,
		branch: values.branch,
		scan_paths: values.scanPaths,
		auth_type: values.authType,
		...(values.authType === 'token' ? { auth_secret: values.authSecret } : {}),
		poll_interval_sec: values.pollIntervalSec,
		auto_apply: values.autoApply,
		auto_apply_deletes: values.autoApplyDeletes,
		enabled: values.enabled
	};
}

export function toUpdateGitSyncRequest(form: SyncFormValues): UpdateGitSyncRequest {
	const validation = validateSyncForm(form, 'edit');
	if (!validation.ok) throw new Error(validation.error);
	const values = validation.values;
	return {
		repo_url: values.repoUrl,
		branch: values.branch,
		scan_paths: values.scanPaths,
		auth_type: values.authType,
		...(values.authType === 'token' && values.authSecret !== ''
			? { auth_secret: values.authSecret }
			: {}),
		poll_interval_sec: values.pollIntervalSec,
		auto_apply: values.autoApply,
		auto_apply_deletes: values.autoApplyDeletes,
		enabled: values.enabled
	};
}

/** Defensive sanitization: one-time webhook secrets must never stay in state. */
export function sanitizeSync(sync: GitSync): GitSync {
	const { webhook_secret: secret, ...rest } = sync;
	return {
		...rest,
		has_webhook_secret: Boolean(sync.has_webhook_secret || secret)
	};
}

export function lastPlanFromSync(sync: GitSync | null | undefined): SyncPlan | null {
	const raw = sync?.last_plan;
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
	const candidate = raw as Partial<SyncPlan>;
	if (typeof candidate.commit_sha !== 'string' || !Array.isArray(candidate.items)) return null;
	return sanitizePlan(candidate as SyncPlan);
}

export function shortCommitSha(sha: string | null | undefined): string {
	const trimmed = (sha ?? '').trim();
	if (!trimmed) return '—';
	return trimmed.length > 8 ? trimmed.slice(0, 8) : trimmed;
}

const dateFormatter = new Intl.DateTimeFormat(undefined, {
	dateStyle: 'medium',
	timeStyle: 'short'
});

export function formatSyncTimestamp(value: string | null | undefined): string {
	if (!value) return '—';
	const date = new Date(value);
	return Number.isNaN(date.getTime()) ? value : dateFormatter.format(date);
}

export function formatAuditDuration(durationMs: number | null | undefined): string {
	const value = Number(durationMs ?? 0);
	if (!Number.isFinite(value) || value <= 0) return '—';
	if (value < 1000) return `${Math.round(value)} ms`;
	return `${(value / 1000).toFixed(1)} s`;
}

export function formatAuditDetail(detail: Record<string, unknown> | null | undefined): string {
	if (!detail || Object.keys(detail).length === 0) return '—';
	const parts: string[] = [];
	for (const [key, value] of Object.entries(detail)) {
		if (value === null || value === undefined) continue;
		if (typeof value === 'object') {
			try {
				parts.push(`${key}=${JSON.stringify(value)}`);
			} catch {
				parts.push(`${key}=[unserializable]`);
			}
		} else {
			parts.push(`${key}=${String(value)}`);
		}
	}
	return parts.length > 0 ? parts.join(' · ') : '—';
}

function sortSyncs(syncs: GitSync[]): GitSync[] {
	return [...syncs].sort((left, right) => left.name.localeCompare(right.name));
}

const listGuards = new WeakMap<SyncsState, LatestRequestGuard>();
const planGuards = new WeakMap<SyncsState, LatestRequestGuard>();
const auditGuards = new WeakMap<SyncsState, LatestRequestGuard>();

function guardFor(
	map: WeakMap<SyncsState, LatestRequestGuard>,
	state: SyncsState
): LatestRequestGuard {
	let guard = map.get(state);
	if (!guard) {
		guard = createLatestRequestGuard();
		map.set(state, guard);
	}
	return guard;
}

function invalidateListLoad(state: SyncsState): void {
	guardFor(listGuards, state).reset();
	state.loading = false;
}

function invalidatePlanLoad(state: SyncsState): void {
	guardFor(planGuards, state).reset();
	state.planLoading = false;
}

function invalidateAuditLoad(state: SyncsState): void {
	guardFor(auditGuards, state).reset();
	state.auditsLoading = false;
}

function invalidateAllLoads(state: SyncsState): void {
	invalidateListLoad(state);
	invalidatePlanLoad(state);
	invalidateAuditLoad(state);
}

export async function loadSyncs(state: SyncsState, api: SyncsApi): Promise<void> {
	const guard = guardFor(listGuards, state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token);
	state.loading = true;
	state.error = null;
	try {
		const syncs = await api.listSyncs();
		if (!isCurrent()) return;
		state.syncs = sortSyncs(syncs.map(sanitizeSync));
	} catch (error) {
		if (!isCurrent()) return;
		state.error = describeError(error);
	} finally {
		if (isCurrent()) state.loading = false;
	}
}

export async function createSync(
	state: SyncsState,
	api: SyncsApi,
	form: SyncFormValues
): Promise<SyncSecretCreation | null> {
	let payload: CreateGitSyncRequest;
	try {
		payload = toCreateGitSyncRequest(form);
	} catch (error) {
		state.error = describeError(error);
		return null;
	}
	invalidateAllLoads(state);
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const raw = await api.createSync(payload);
		const webhookSecret = raw.webhook_secret ?? '';
		const sync = sanitizeSync(raw);
		state.syncs = sortSyncs([
			...state.syncs.filter((item) => item.id !== sync.id && item.name !== sync.name),
			sync
		]);
		state.notice = `Sync ${sync.name} created.`;
		return { sync, webhookSecret };
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateSync(
	state: SyncsState,
	api: SyncsApi,
	id: string,
	form: SyncFormValues
): Promise<GitSync | null> {
	let payload: UpdateGitSyncRequest;
	try {
		payload = toUpdateGitSyncRequest(form);
	} catch (error) {
		state.error = describeError(error);
		return null;
	}
	invalidateAllLoads(state);
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const sync = sanitizeSync(await api.updateSync(id, payload));
		state.syncs = sortSyncs(
			state.syncs.map((item) => (item.id === id ? sync : item))
		);
		state.notice = `Sync ${sync.name} updated.`;
		return sync;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteSync(
	state: SyncsState,
	api: SyncsApi,
	id: string
): Promise<boolean> {
	invalidateAllLoads(state);
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		await api.deleteSync(id);
		const removed = state.syncs.find((item) => item.id === id);
		state.syncs = state.syncs.filter((item) => item.id !== id);
		if (state.planSyncId === id) {
			state.plan = null;
			state.planSyncId = null;
			state.planError = null;
		}
		if (state.auditsSyncId === id) {
			state.audits = [];
			state.auditsError = null;
			state.auditsSyncId = null;
		}
		state.notice = `Sync ${removed?.name ?? id} deleted.`;
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function planSync(
	state: SyncsState,
	api: SyncsApi,
	syncId: string
): Promise<SyncPlan | null> {
	invalidateListLoad(state);
	invalidateAuditLoad(state);
	const guard = guardFor(planGuards, state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token) && state.planSyncId === syncId;
	state.planningId = syncId;
	state.planSyncId = syncId;
	state.plan = null;
	state.planLoading = true;
	state.planError = null;
	state.error = null;
	try {
		const plan = sanitizePlan(await api.planSync(syncId));
		if (!isCurrent()) return null;
		state.plan = plan;
		await loadSyncs(state, api);
		return plan;
	} catch (error) {
		if (!isCurrent()) return null;
		const message = describeError(error);
		state.planError = message;
		state.error = message;
		return null;
	} finally {
		if (guard.isLatest(token)) state.planLoading = false;
		if (state.planningId === syncId) state.planningId = null;
	}
}

export async function applySync(
	state: SyncsState,
	api: SyncsApi,
	syncId: string,
	request: ApplyGitSyncRequest
): Promise<ApplyResult | null> {
	invalidateListLoad(state);
	invalidatePlanLoad(state);
	invalidateAuditLoad(state);
	state.applyingId = syncId;
	state.planError = null;
	state.error = null;
	state.notice = null;
	try {
		const result = await api.applySync(syncId, request);
		if (result.plan) state.plan = sanitizePlan(result.plan);
		state.notice = result.has_changes
			? `Applied ${result.applied} change${result.applied === 1 ? '' : 's'} (${result.status}).`
			: `Apply completed (${result.status}).`;
		await loadSyncs(state, api);
		return result;
	} catch (error) {
		const message = describeError(error);
		state.planError = message;
		state.error = message;
		return null;
	} finally {
		state.applyingId = null;
	}
}

export async function rotateWebhookSecret(
	state: SyncsState,
	api: SyncsApi,
	id: string
): Promise<SyncSecretCreation | null> {
	invalidateAllLoads(state);
	state.rotatingId = id;
	state.error = null;
	state.notice = null;
	try {
		const raw = await api.rotateWebhookSecret(id);
		const webhookSecret = raw.webhook_secret ?? '';
		const sync = sanitizeSync(raw);
		state.syncs = sortSyncs(
			state.syncs.map((item) => (item.id === id ? sync : item))
		);
		state.notice = `Webhook secret rotated for ${sync.name}.`;
		return { sync, webhookSecret };
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.rotatingId = null;
	}
}

export async function loadSyncAudits(
	state: SyncsState,
	api: SyncsApi,
	syncId: string,
	limit?: number
): Promise<void> {
	const guard = guardFor(auditGuards, state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token);
	state.auditsScope = 'sync';
	state.auditsSyncId = syncId;
	state.audits = [];
	state.auditsLoading = true;
	state.auditsError = null;
	try {
		const audits = await api.listSyncAudits(syncId, limit);
		if (!isCurrent()) return;
		state.audits = audits;
	} catch (error) {
		if (!isCurrent()) return;
		state.auditsError = describeError(error);
	} finally {
		if (isCurrent()) state.auditsLoading = false;
	}
}

export async function loadPlatformAudits(
	state: SyncsState,
	api: SyncsApi,
	filter?: AuditFilter
): Promise<void> {
	const guard = guardFor(auditGuards, state);
	const { token } = guard.next();
	const isCurrent = () => guard.isLatest(token);
	state.auditsScope = 'all';
	state.auditsSyncId = null;
	state.audits = [];
	state.auditsLoading = true;
	state.auditsError = null;
	try {
		const audits = await api.listAudits(filter);
		if (!isCurrent()) return;
		state.audits = audits;
	} catch (error) {
		if (!isCurrent()) return;
		state.auditsError = describeError(error);
	} finally {
		if (isCurrent()) state.auditsLoading = false;
	}
}

export function resetSyncAudits(state: SyncsState): void {
	invalidateAuditLoad(state);
	state.audits = [];
	state.auditsError = null;
	state.auditsScope = 'sync';
	state.auditsSyncId = null;
}

// Compatibility aliases for callers that use shorter helper names.
export const isValidPollIntervalSec = (raw: string | number | null | undefined): boolean =>
	validatePollIntervalSec(raw).ok;
export const applyConfirmationReadiness = evaluateApplyConfirmation;
export const applyReadiness = evaluateApplyConfirmation;
