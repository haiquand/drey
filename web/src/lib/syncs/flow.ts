import type { components } from '$lib/api/schema';
import type { MessageKey } from '$lib/i18n/en';
import { preferences } from '$lib/preferences.svelte';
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
export type GitProviderSummary = components['schemas']['GitProviderResponse'];
export type SopsKeyStatus = components['schemas']['SopsKeyResponse'];

export type SyncAuthType = 'none' | 'token';
export type BadgeTone = 'default' | 'success' | 'warning' | 'muted' | 'danger';
export type AuditScope = 'sync' | 'all';

export interface ManagedEntity {
	id: string;
	name: string;
	managed_by: string;
}

export interface SyncDeleteOutcome {
	ok: boolean;
	error?: string;
	status?: number;
	conflict: boolean;
}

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
	providerId: string;
	pollIntervalSec: string;
	autoApply: boolean;
	autoApplyDeletes: boolean;
	enabled: boolean;
	sopsEnabled: boolean;
	webhookEnabled: boolean;
}

export interface NormalizedSyncForm {
	name: string;
	repoUrl: string;
	branch: string;
	scanPaths: string[];
	authType: SyncAuthType;
	authSecret: string;
	providerId: string;
	pollIntervalSec: number;
	autoApply: boolean;
	autoApplyDeletes: boolean;
	enabled: boolean;
	sopsEnabled: boolean;
	webhookEnabled: boolean;
}

export type SyncFormErrorCode =
	| 'nameRequired'
	| 'nameDuplicate'
	| 'nameControl'
	| 'repoUrlRequired'
	| 'repoUrlInvalid'
	| 'repoUrlControl'
	| 'branchInvalid'
	| 'scanPathControl'
	| 'tokenRequired'
	| 'pollInvalid';

export interface SyncFormValidationOptions {
	existingSyncs?: Array<Pick<GitSync, 'id' | 'name'>>;
	selfId?: string | null;
	hasExistingSecret?: boolean;
}

export type SyncFormValidation =
	| { ok: true; values: NormalizedSyncForm }
	| { ok: false; error: string; code: SyncFormErrorCode };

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

export type ApplyReasonCode =
	| 'runPlan'
	| 'conflicts'
	| 'confirmDeletes'
	| 'missingRepoNames'
	| 'unresolvedRepoWarnings';

export interface ApplyReason {
	code: ApplyReasonCode;
	names?: string[];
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
	reasonCodes: ApplyReason[];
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
	listGitProviders(): Promise<GitProviderSummary[]>;
	getSopsKeyStatus(): Promise<SopsKeyStatus>;
	listRepositories(): Promise<ManagedEntity[]>;
	listSources(): Promise<ManagedEntity[]>;
	listBackups(): Promise<ManagedEntity[]>;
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

export function errorStatus(error: unknown): number | null {
	if (!error || typeof error !== 'object') return null;
	const candidate = error as { status?: unknown; response?: { status?: unknown } };
	if (typeof candidate.status === 'number' && Number.isFinite(candidate.status)) {
		return candidate.status;
	}
	if (
		candidate.response &&
		typeof candidate.response.status === 'number' &&
		Number.isFinite(candidate.response.status)
	) {
		return candidate.response.status;
	}
	return null;
}

export function isNotFoundError(error: unknown): boolean {
	return errorStatus(error) === 404 || /\bnot found\b/i.test(describeError(error));
}

export function isConflictError(error: unknown): boolean {
	return errorStatus(error) === 409;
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

export function syncStatusKey(status: string | null | undefined): MessageKey {
	const normalized = (status ?? '').trim().toLowerCase();
	switch (normalized) {
		case 'idle':
			return 'gitops.status.idle';
		case 'pending_approval':
			return 'gitops.status.pendingApproval';
		case 'succeeded':
			return 'gitops.status.succeeded';
		case 'failed':
			return 'gitops.status.failed';
		case 'noop':
			return 'gitops.status.noop';
		default:
			return 'gitops.status.idle';
	}
}

export function auditStatusKey(status: string | null | undefined): MessageKey {
	const normalized = (status ?? '').trim().toLowerCase();
	switch (normalized) {
		case 'succeeded':
			return 'gitops.status.succeeded';
		case 'pending_approval':
			return 'gitops.status.pendingApproval';
		case 'failed':
			return 'gitops.status.failed';
		case 'noop':
			return 'gitops.status.noop';
		case 'skipped':
			return 'gitops.status.skipped';
		default:
			return 'gitops.status.idle';
	}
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

const PLAN_SORT_ORDER: Record<PlanGroup, number> = {
	conflict: 0,
	warning: 1,
	delete: 2,
	update: 3,
	create: 4
};

export function sortedPlanItems(items: PlanItem[] | null | undefined): PlanItem[] {
	const grouped = groupPlanItems(items);
	const result: PlanItem[] = [];
	for (const group of ['conflict', 'warning', 'delete', 'update', 'create'] as const) {
		const entries = [...grouped[group]].sort((left, right) => {
			const entityOrder = (left.entity_type ?? '').localeCompare(right.entity_type ?? '');
			if (entityOrder !== 0) return entityOrder;
			const nameOrder = (left.name ?? '').localeCompare(right.name ?? '');
			if (nameOrder !== 0) return nameOrder;
			return (left.file ?? '').localeCompare(right.file ?? '');
		});
		result.push(...entries);
	}
	return result;
}

export function planActionItems(plan: SyncPlan | null | undefined): PlanItem[] {
	return sortedPlanItems(plan?.items?.filter((item) => PLAN_GROUPS.includes((item.action ?? '').trim().toLowerCase() as PlanGroup)) ?? []);
}

export function planHasActionableDiff(plan: SyncPlan | null | undefined): boolean {
	return planActionItems(plan).length > 0;
}

export function planDeleteItems(plan: SyncPlan | null | undefined): PlanItem[] {
	return groupPlanItems(plan?.items).delete;
}

export function planItemKey(item: PlanItem): string {
	return `${item.entity_type}:${item.name}:${item.resource_id}`;
}

/** Prefer explicit file:line, falling back to location or file. */
export function planItemLocation(item: PlanItem | null | undefined): string {
	if (!item) return '';
	const file = (item.file ?? '').trim();
	const location = (item.location ?? '').trim();
	const line = Number.isFinite(item.line) ? Number(item.line) : 0;
	if (file && line > 0) return `${file}:${line}`;
	if (location) return location;
	if (file) return file;
	return '';
}

export function planItemConflictOwner(item: PlanItem | null | undefined): string {
	if (!item || (item.action ?? '').trim().toLowerCase() !== 'conflict') return '';
	const managedField = (item.fields ?? []).find(
		(field) => (field.field ?? '').trim().toLowerCase() === 'managed_by'
	);
	if (managedField && typeof managedField.old === 'string' && managedField.old.trim()) {
		return managedField.old.trim();
	}
	const match = /managed_by is\s+"([^"]+)"/i.exec(item.reason ?? '');
	return match?.[1]?.trim() ?? '';
}

export function isSopsError(message: string | null | undefined): boolean {
	const text = (message ?? '').trim();
	if (!text) return false;
	return /sops|age[- ]?key|age secret|decrypt|private key|SOPS_AGE/i.test(text);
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

export type CommitPillKind = 'applying' | 'outside_head' | 'planned' | 'applied';

export interface CommitPillState {
	kind: CommitPillKind;
	appliedSha: string;
	plannedSha?: string;
	applyingSha?: string;
	remoteHeadSha?: string;
}

export function commitPillState(
	sync: Pick<
		GitSync,
		| 'applying'
		| 'applying_commit_sha'
		| 'last_commit_sha'
		| 'remote_head_sha'
		| 'last_status'
	> | null | undefined,
	plan?: SyncPlan | null
): CommitPillState {
	if (!sync) return { kind: 'applied', appliedSha: '' };
	const commitSha = (sync.last_commit_sha ?? '').trim();
	if (sync.applying) {
		return {
			kind: 'applying',
			appliedSha: commitSha,
			applyingSha: (sync.applying_commit_sha ?? '').trim() || commitSha
		};
	}
	const status = (sync.last_status ?? '').trim().toLowerCase();
	const plannedSha = (plan?.commit_sha ?? '').trim();

	// Plan and apply persist LastCommitSHA == RemoteHeadSHA == plan commit.
	// Pending approval and failed plans are not applied yet: surface the
	// planned commit explicitly and never label it as applied.
	if (status === 'pending_approval' || status === 'failed') {
		const pendingSha = plannedSha || commitSha;
		if (!pendingSha) return { kind: 'applied', appliedSha: '' };
		const priorApplied =
			plannedSha && commitSha && plannedSha !== commitSha ? commitSha : '';
		return {
			kind: 'planned',
			appliedSha: priorApplied,
			plannedSha: pendingSha
		};
	}

	if (status === 'succeeded' || status === 'noop') {
		const remoteHead = (sync.remote_head_sha ?? '').trim();
		if (commitSha && remoteHead && remoteHead !== commitSha) {
			return { kind: 'outside_head', appliedSha: commitSha, remoteHeadSha: remoteHead };
		}
		return { kind: 'applied', appliedSha: commitSha };
	}

	// idle / unknown: no pending plan is implied; only surface an applied SHA
	// when the backend actually recorded one.
	return { kind: 'applied', appliedSha: commitSha };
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
	const reasonCodes: ApplyReason[] = [];
	const reasons: string[] = [];
	if (!plan) {
		reasonCodes.push({ code: 'runPlan' });
		reasons.push('Run a plan before applying.');
	}
	if (blockedByConflicts) {
		reasonCodes.push({ code: 'conflicts' });
		reasons.push('Resolve conflict items before applying.');
	}
	if (deleteConfirmationRequired && !deleteConfirmed) {
		reasonCodes.push({ code: 'confirmDeletes' });
		reasons.push('Confirm delete items before applying.');
	}
	if (missingRepoNames.length > 0) {
		reasonCodes.push({ code: 'missingRepoNames', names: [...missingRepoNames] });
		reasons.push(`Confirm repository name(s): ${missingRepoNames.join(', ')}.`);
	}
	if (unresolvedRepoWarnings) {
		reasonCodes.push({ code: 'unresolvedRepoWarnings' });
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
		reasonCodes,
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
		providerId: '',
		pollIntervalSec: '0',
		autoApply: false,
		autoApplyDeletes: false,
		enabled: true,
		sopsEnabled: false,
		webhookEnabled: true
	};
}

export function cloneSyncForm(form: SyncFormValues): SyncFormValues {
	return { ...form };
}

export function syncToForm(sync: GitSync): SyncFormValues {
	return {
		name: sync.name,
		repoUrl: sync.repo_url,
		branch: sync.branch || 'main',
		scanPaths: (sync.scan_paths ?? ['.']).join('\n') || '.',
		authType: sync.auth_type === 'token' ? 'token' : 'none',
		authSecret: '',
		providerId: sync.provider_id ?? '',
		pollIntervalSec: String(sync.poll_interval_sec ?? 0),
		autoApply: sync.auto_apply,
		autoApplyDeletes: sync.auto_apply_deletes,
		enabled: sync.enabled,
		sopsEnabled: sync.sops_enabled,
		webhookEnabled: sync.webhook_enabled
	};
}

export function parseScanPaths(raw: string): string[] {
	const paths = raw
		.split(/[\s,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
	return paths.length > 0 ? paths : ['.'];
}

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

function hostStartsWithDash(value: string): boolean {
	let host = value.trim();
	if (host.startsWith('[')) host = host.slice(1);
	const closing = host.indexOf(']');
	if (closing >= 0) host = host.slice(0, closing);
	return host.startsWith('-');
}

function isWindowsAbsolutePath(value: string): boolean {
	if (value.length < 3) return false;
	const first = value[0];
	return /[A-Za-z]/.test(first) && value[1] === ':' && (value[2] === '\\' || value[2] === '/');
}

/** Mirrors the backend Git repo URL validation (https/ssh/git/file/local path). */
export function validateSyncRepoUrl(raw: string): string | null {
	const value = raw.trim();
	if (!value) return 'Repository URL is required.';
	if (value.startsWith('-')) return 'Repository URL must not start with "-".';
	if (CONTROL_CHARS.test(value)) return 'Repository URL contains control characters.';
	if (value.includes('://')) {
		let parsed: URL;
		try {
			parsed = new URL(value);
		} catch {
			return 'Repository URL is not a valid URL.';
		}
		if (!parsed.protocol) return 'Repository URL must include a scheme.';
		if (hostStartsWithDash(parsed.host) || hostStartsWithDash(parsed.hostname)) {
			return 'Repository URL host must not start with "-".';
		}
		const scheme = parsed.protocol.replace(/:$/, '').toLowerCase();
		switch (scheme) {
			case 'https':
			case 'git':
				if (parsed.username || parsed.password) {
					return 'Repository URL must not embed credentials.';
				}
				break;
			case 'ssh': {
				const username = parsed.username.trim();
				if (parsed.password || username.startsWith('-')) {
					return 'Repository URL must not embed credentials.';
				}
				if ((parsed.username || parsed.password) && !username) {
					return 'Repository URL must not embed credentials.';
				}
				break;
			}
			case 'file': {
				if (parsed.username || parsed.password) {
					return 'Repository URL must not embed credentials.';
				}
				if (parsed.host && parsed.host.toLowerCase() !== 'localhost') {
					return 'File repository URL must not name a remote host.';
				}
				if (!parsed.pathname.startsWith('/') || !parsed.pathname.trim()) {
					return 'File repository URL must use an absolute path.';
				}
				return null;
			}
			default:
				return 'Repository URL scheme is not allowed (use https, ssh, git or a local path).';
		}
		if (!parsed.hostname) return 'Repository URL must include a host.';
		return null;
	}
	if (value.includes('::')) {
		return 'Repository URL must not use git remote-helper syntax.';
	}
	if (isWindowsAbsolutePath(value)) return null;
	if (value.includes(':')) {
		return 'Repository URL must use https, ssh, git or a local filesystem path.';
	}
	return null;
}

export function validateSyncBranch(raw: string): string | null {
	const branch = raw.trim() || 'main';
	if (branch.length > 255) return 'Branch is too long.';
	if (branch.startsWith('-')) return 'Branch must not start with "-".';
	for (let index = 0; index < branch.length; index += 1) {
		const code = branch.charCodeAt(index);
		const char = branch[index];
		if (code < 0x21 || code === 0x7f) {
			return 'Branch must not contain whitespace or control characters.';
		}
		if ('~^:?*[\\'.includes(char)) {
			return 'Branch contains characters that are not refspec-safe.';
		}
		if (!/[A-Za-z0-9._/-]/.test(char)) {
			return 'Branch contains characters that are not refspec-safe.';
		}
	}
	if (
		branch === '@' ||
		branch.includes('..') ||
		branch.includes('//') ||
		branch.startsWith('/') ||
		branch.endsWith('/') ||
		branch.endsWith('.') ||
		branch.endsWith('.lock')
	) {
		return 'Branch is not a valid ref name.';
	}
	for (const segment of branch.split('/')) {
		if (
			!segment ||
			segment === '.' ||
			segment === '..' ||
			segment.startsWith('.') ||
			segment.endsWith('.lock') ||
			segment.endsWith('.')
		) {
			return 'Branch is not a valid ref name.';
		}
	}
	return null;
}

export function syncNameConflict(
	name: string,
	existingSyncs: Array<Pick<GitSync, 'id' | 'name'>> | null | undefined,
	selfId?: string | null
): boolean {
	const needle = name.trim().toLowerCase();
	if (!needle) return false;
	return (existingSyncs ?? []).some(
		(sync) =>
			(!selfId || sync.id !== selfId) && (sync.name ?? '').trim().toLowerCase() === needle
	);
}

export function validateSyncForm(
	form: SyncFormValues,
	mode: 'create' | 'edit',
	options: SyncFormValidationOptions = {}
): SyncFormValidation {
	const name = form.name.trim();
	if (!name) return { ok: false, code: 'nameRequired', error: 'Sync name is required.' };
	if (CONTROL_CHARS.test(name)) {
		return { ok: false, code: 'nameControl', error: 'Sync name contains control characters.' };
	}
	if (syncNameConflict(name, options.existingSyncs, options.selfId)) {
		return {
			ok: false,
			code: 'nameDuplicate',
			error: `A sync named "${name}" already exists.`
		};
	}

	const repoUrl = form.repoUrl.trim();
	if (!repoUrl) {
		return { ok: false, code: 'repoUrlRequired', error: 'Repository URL is required.' };
	}
	if (CONTROL_CHARS.test(repoUrl)) {
		return {
			ok: false,
			code: 'repoUrlControl',
			error: 'Repository URL contains control characters.'
		};
	}
	const repoUrlError = validateSyncRepoUrl(repoUrl);
	if (repoUrlError) {
		return { ok: false, code: 'repoUrlInvalid', error: repoUrlError };
	}

	const branch = form.branch.trim() || 'main';
	const branchError = validateSyncBranch(branch);
	if (branchError) {
		return { ok: false, code: 'branchInvalid', error: branchError };
	}

	const scanPaths = parseScanPaths(form.scanPaths);
	for (const path of scanPaths) {
		if (CONTROL_CHARS.test(path)) {
			return {
				ok: false,
				code: 'scanPathControl',
				error: 'Scan paths contain control characters.'
			};
		}
	}

	const authType: SyncAuthType = form.authType === 'token' ? 'token' : 'none';
	const providerId = authType === 'token' ? form.providerId.trim() : '';
	const authSecret = authType === 'token' ? form.authSecret.trim() : '';
	if (
		authType === 'token' &&
		!providerId &&
		!authSecret &&
		(mode === 'create' || options.hasExistingSecret === false)
	) {
		return {
			ok: false,
			code: 'tokenRequired',
			error: 'Personal access token is required when auth type is token.'
		};
	}

	const poll = validatePollIntervalSec(form.pollIntervalSec);
	if (!poll.ok) {
		return { ok: false, code: 'pollInvalid', error: poll.error };
	}

	return {
		ok: true,
		values: {
			name,
			repoUrl,
			branch,
			scanPaths,
			authType,
			authSecret,
			providerId,
			pollIntervalSec: poll.value,
			autoApply: form.autoApply,
			autoApplyDeletes: form.autoApplyDeletes,
			enabled: form.enabled,
			sopsEnabled: form.sopsEnabled,
			webhookEnabled: form.webhookEnabled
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
		...(values.authType === 'token' && values.authSecret !== ''
			? { auth_secret: values.authSecret }
			: {}),
		...(values.providerId !== '' ? { provider_id: values.providerId } : {}),
		poll_interval_sec: values.pollIntervalSec,
		auto_apply: values.autoApply,
		auto_apply_deletes: values.autoApplyDeletes,
		enabled: values.enabled,
		sops_enabled: values.sopsEnabled,
		webhook_enabled: values.webhookEnabled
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
		provider_id: values.providerId,
		...(values.authType === 'token' && values.authSecret !== ''
			? { auth_secret: values.authSecret }
			: {}),
		poll_interval_sec: values.pollIntervalSec,
		auto_apply: values.autoApply,
		auto_apply_deletes: values.autoApplyDeletes,
		enabled: values.enabled,
		sops_enabled: values.sopsEnabled,
		webhook_enabled: values.webhookEnabled
	};
}

export function syncFormValuesEqual(left: SyncFormValues, right: SyncFormValues): boolean {
	return (
		left.name === right.name &&
		left.repoUrl === right.repoUrl &&
		left.branch === right.branch &&
		left.scanPaths === right.scanPaths &&
		left.authType === right.authType &&
		left.authSecret === right.authSecret &&
		left.providerId === right.providerId &&
		left.pollIntervalSec === right.pollIntervalSec &&
		left.autoApply === right.autoApply &&
		left.autoApplyDeletes === right.autoApplyDeletes &&
		left.enabled === right.enabled &&
		left.sopsEnabled === right.sopsEnabled &&
		left.webhookEnabled === right.webhookEnabled
	);
}

export function isSyncFormDirty(form: SyncFormValues, initial: SyncFormValues): boolean {
	return !syncFormValuesEqual(form, initial);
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
	return trimmed.length > 7 ? trimmed.slice(0, 7) : trimmed;
}

export function formatSyncTimestamp(value: string | null | undefined, now?: Date): string {
	if (!value) return '—';
	return preferences.formatTimestamp(value, { now });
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

export function auditCommitSha(audit: AuditLog | null | undefined): string {
	const detail = audit?.detail;
	if (!detail || typeof detail !== 'object') return '';
	for (const key of ['commit_sha', 'sha', 'commit']) {
		const value = (detail as Record<string, unknown>)[key];
		if (typeof value === 'string' && value.trim()) return value.trim();
	}
	return '';
}

export function auditCounts(audit: AuditLog | null | undefined): Partial<PlanCounts> {
	const detail = audit?.detail;
	if (!detail || typeof detail !== 'object') return {};
	const raw = (detail as Record<string, unknown>).counts;
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {};
	const source = raw as Record<string, unknown>;
	const result: Partial<PlanCounts> = {};
	for (const key of ['create', 'update', 'delete', 'conflict', 'warning', 'unchanged'] as const) {
		const value = source[key];
		if (typeof value === 'number' && Number.isFinite(value)) result[key] = value;
	}
	return result;
}

export function auditCountsSummary(audit: AuditLog | null | undefined): string {
	const counts = auditCounts(audit);
	const entries = [
		['create', counts.create],
		['update', counts.update],
		['delete', counts.delete],
		['conflict', counts.conflict],
		['warning', counts.warning]
	] as const;
	const parts = entries
		.filter(([, value]) => typeof value === 'number' && value > 0)
		.map(([key, value]) => `${key[0].toUpperCase()}${key.slice(1)} ${value}`);
	return parts.length > 0 ? parts.join(' · ') : '';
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

export async function patchSync(
	state: SyncsState,
	api: SyncsApi,
	id: string,
	input: UpdateGitSyncRequest
): Promise<GitSync | null> {
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const sync = sanitizeSync(await api.updateSync(id, input));
		state.syncs = sortSyncs(state.syncs.map((item) => (item.id === id ? sync : item)));
		return sync;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteSyncOutcome(
	state: SyncsState,
	api: SyncsApi,
	id: string
): Promise<SyncDeleteOutcome> {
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
		return { ok: true, conflict: false };
	} catch (error) {
		const message = describeError(error);
		const status = errorStatus(error);
		state.error = message;
		return {
			ok: false,
			error: message,
			status: status ?? undefined,
			conflict: status === 409
		};
	} finally {
		state.mutating = false;
	}
}

export async function deleteSync(
	state: SyncsState,
	api: SyncsApi,
	id: string
): Promise<boolean> {
	const outcome = await deleteSyncOutcome(state, api, id);
	return outcome.ok;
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
