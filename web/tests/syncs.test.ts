import { describe, expect, it, vi } from 'vitest';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import overviewPageSource from '../src/routes/+page.svelte?raw';
import syncRedirectSource from '../src/routes/syncs/+page.ts?raw';
import syncListSource from '../src/routes/gitops/+page.svelte?raw';
import syncDetailSource from '../src/routes/gitops/[id]/+page.svelte?raw';
import syncNewPageSource from '../src/routes/gitops/new/+page.svelte?raw';
import syncConfigPageSource from '../src/routes/gitops/[id]/config/+page.svelte?raw';
import syncFormSource from '../src/routes/gitops/SyncForm.svelte?raw';
import applyDialogSource from '../src/routes/gitops/ApplyConfirmDialog.svelte?raw';
import aggregatedYamlDialogSource from '../src/routes/gitops/AggregatedYamlDialog.svelte?raw';
import webhookSecretDialogSource from '../src/routes/gitops/WebhookSecretDialog.svelte?raw';
import webhooksCardSource from '../src/routes/gitops/WebhooksCard.svelte?raw';
import deleteDialogSource from '../src/routes/gitops/DeleteSyncDialog.svelte?raw';
import commitPillSource from '../src/routes/gitops/CommitShaPill.svelte?raw';
import planDiffItemSource from '../src/routes/gitops/PlanDiffItem.svelte?raw';
import managedResourcesSource from '../src/routes/gitops/ManagedResourcesCard.svelte?raw';
import auditHistorySource from '../src/routes/gitops/SyncAuditHistory.svelte?raw';
import clientSource from '../src/lib/syncs/client.ts?raw';
import sourcesPageSource from '../src/routes/sources/+page.svelte?raw';
import sourceDetailSource from '../src/routes/sources/[id]/+page.svelte?raw';
import repositoriesPageSource from '../src/routes/repositories/+page.svelte?raw';
import repositoryDetailSource from '../src/routes/repositories/[id]/+page.svelte?raw';
import hooksPageSource from '../src/routes/hooks/+page.svelte?raw';
import jobsPageSource from '../src/routes/jobs/+page.svelte?raw';
import jobDetailSource from '../src/routes/jobs/[id]/+page.svelte?raw';
import { translate } from '../src/lib/i18n/index.svelte';
import {
	applySync,
	auditCommitSha,
	auditCountsSummary,
	auditStatusKey,
	auditStatusMeta,
	buildApplyRequest,
	canApplyPlan,
	cloneSyncForm,
	commitPillState,
	createSync,
	createSyncsState,
	deleteSyncOutcome,
	emptySyncForm,
	errorStatus,
	evaluateApplyConfirmation,
	fieldDiffSummary,
	formatDiffValue,
	gitManagedTitle,
	gitSyncOwnerName,
	groupPlanItems,
	isGitManaged,
	isSopsError,
	isSyncFormDirty,
	loadPlatformAudits,
	loadSyncAudits,
	loadSyncs,
	parseScanPaths,
	patchSync,
	planActionItems,
	planDeleteItems,
	planHasActionableDiff,
	planItemConflictOwner,
	planItemKey,
	planItemLocation,
	planSync,
	requiredRepoConfirmNames,
	rotateWebhookSecret,
	sanitizeSync,
	shortCommitSha,
	sortedPlanItems,
	syncNameConflict,
	syncStatusBadge,
	syncStatusKey,
	syncStatusMeta,
	syncToForm,
	toCreateGitSyncRequest,
	toUpdateGitSyncRequest,
	validatePollIntervalSec,
	validateSyncBranch,
	validateSyncForm,
	validateSyncRepoUrl,
	type AuditLog,
	type FieldDiff,
	type GitProviderSummary,
	type GitSync,
	type ManagedEntity,
	type PlanItem,
	type SyncFormValues,
	type SyncPlan,
	type SyncsApi
} from '../src/lib/syncs/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

function sync(overrides: Partial<GitSync> = {}): GitSync {
	return {
		id: 'sync-1',
		name: 'prod-gitops',
		repo_url: 'https://github.com/org/infra.git',
		branch: 'main',
		scan_paths: ['.'],
		auth_type: 'none',
		has_auth_secret: false,
		has_webhook_secret: true,
		webhook_enabled: true,
		poll_interval_sec: 0,
		auto_apply: false,
		auto_apply_deletes: false,
		enabled: true,
		sops_enabled: false,
		last_commit_sha: 'abcdef1234567890',
		remote_head_sha: 'abcdef1234567890',
		last_status: 'idle',
		last_error: '',
		webhook_url: '/hooks/generic/sync/prod-gitops',
		applying: false,
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function field(overrides: Partial<FieldDiff> = {}): FieldDiff {
	return { field: 'branch', old: 'main', new: 'dev', ...overrides };
}

function item(overrides: Partial<PlanItem> = {}): PlanItem {
	return {
		entity_type: 'repositories',
		name: 'prod',
		resource_id: '',
		action: 'create',
		reason: 'new repository (init)',
		fields: [],
		requires_repo_confirm: false,
		...overrides
	};
}

function plan(overrides: Partial<SyncPlan> = {}): SyncPlan {
	return {
		sync_id: 'sync-1',
		sync_name: 'prod-gitops',
		managed_by: 'git:prod-gitops',
		commit_sha: 'abcdef1234567890',
		generated_at: CREATED_AT,
		items: [],
		counts: { create: 0, update: 0, delete: 0, conflict: 0, warning: 0, unchanged: 0 },
		has_conflicts: false,
		has_deletes: false,
		has_repo_warnings: false,
		...overrides
	};
}

function audit(overrides: Partial<AuditLog> = {}): AuditLog {
	return {
		id: 'audit-1',
		actor: 'admin',
		action: 'sync.plan',
		resource_type: 'git_sync',
		resource_id: 'sync-1',
		resource_name: 'prod-gitops',
		trigger: 'manual',
		status: 'pending_approval',
		detail: { commit_sha: 'abcdef1234567890', counts: { create: 1 } },
		error_msg: '',
		duration_ms: 42,
		created_at: CREATED_AT,
		...overrides
	};
}

function form(overrides: Partial<SyncFormValues> = {}): SyncFormValues {
	return {
		...emptySyncForm(),
		name: 'prod-gitops',
		repoUrl: 'https://github.com/org/infra.git',
		...overrides
	};
}

function createFakeApi(initial: GitSync[] = []): SyncsApi {
	const providers: GitProviderSummary[] = [
		{
			id: 'provider-1',
			name: 'github-home',
			provider_type: 'github',
			base_url: 'https://github.com',
			auth_type: 'token',
			has_auth_secret: true,
			used_by_count: 1,
			created_at: CREATED_AT,
			updated_at: CREATED_AT
		}
	];
	const managed: ManagedEntity[] = [
		{ id: 'repo-1', name: 'managed-repo', managed_by: 'git:prod-gitops' }
	];
	return {
		listSyncs: vi.fn(async () => initial.map((entry) => ({ ...entry }))),
		getSync: vi.fn(async (id) => sync({ id })),
		createSync: vi.fn(async (input) =>
			sync({
				id: 'created-1',
				name: input.name,
				repo_url: input.repo_url,
				branch: input.branch ?? 'main',
				webhook_secret: 'one-time-webhook-secret'
			})
		),
		updateSync: vi.fn(async (id, input) =>
			sync({
				id,
				repo_url: input.repo_url ?? 'https://github.com/org/infra.git',
				webhook_enabled: input.webhook_enabled ?? true,
				sops_enabled: input.sops_enabled ?? false
			})
		),
		deleteSync: vi.fn(async () => undefined),
		planSync: vi.fn(async () => plan()),
		applySync: vi.fn(async () => ({
			plan: plan(),
			status: 'succeeded',
			applied: 1,
			skipped: 0,
			errors: 0,
			created: 1,
			updated: 0,
			deleted: 0,
			commit_sha: 'abcdef1234567890',
			has_changes: true
		})),
		rotateWebhookSecret: vi.fn(async (id) =>
			sync({ id, webhook_secret: 'rotated-webhook-secret' })
		),
		listSyncAudits: vi.fn(async () => [audit()]),
		listAudits: vi.fn(async () => [audit({ id: 'audit-all', resource_type: 'repository' })]),
		listGitProviders: vi.fn(async () => providers),
		getSopsKeyStatus: vi.fn(async () => ({ configured: true, source: 'stored' })),
		listRepositories: vi.fn(async () => managed),
		listSources: vi.fn(async () => [{ id: 'source-1', name: 'managed-source', managed_by: 'git:prod-gitops' }]),
		listBackups: vi.fn(async () => [{ id: 'backup-1', name: 'managed-backup', managed_by: 'git:prod-gitops' }])
	};
}

describe('git managed_by helpers', () => {
	it('detects git:<sync> ownership and extracts the sync name', () => {
		expect(isGitManaged('git:prod-gitops')).toBe(true);
		expect(isGitManaged('  git:prod-gitops  ')).toBe(true);
		expect(isGitManaged('ui')).toBe(false);
		expect(isGitManaged('')).toBe(false);
		expect(isGitManaged(null)).toBe(false);
		expect(gitSyncOwnerName('git:prod-gitops')).toBe('prod-gitops');
		expect(gitSyncOwnerName('  git:prod  ')).toBe('prod');
		expect(gitSyncOwnerName('ui')).toBe('');
		expect(gitManagedTitle('git:prod-gitops')).toContain('Edit in Git or delete the sync');
		expect(gitManagedTitle('git:prod-gitops')).not.toMatch(/detach/i);
	});
});

describe('sync status badges', () => {
	it('maps idle, pending approval, succeeded and failed states', () => {
		expect(syncStatusMeta('idle')).toMatchObject({ label: 'Idle', tone: 'muted' });
		expect(syncStatusMeta('pending_approval')).toMatchObject({
			label: 'Pending approval',
			tone: 'warning'
		});
		expect(syncStatusMeta('succeeded')).toMatchObject({ label: 'Succeeded', tone: 'success' });
		expect(syncStatusMeta('failed')).toMatchObject({ label: 'Failed', tone: 'danger' });
		expect(syncStatusBadge(sync({ last_status: 'failed', enabled: false }))).toMatchObject({
			label: 'Disabled',
			tone: 'muted',
			disabled: true
		});
		expect(auditStatusMeta('noop')).toMatchObject({ label: 'No changes', tone: 'muted' });
		expect(syncStatusKey('pending_approval')).toBe('gitops.status.pendingApproval');
		expect(auditStatusKey('succeeded')).toBe('gitops.status.succeeded');
	});
});

describe('poll_interval_sec validation', () => {
	it('accepts 0 or >= 60 whole seconds only', () => {
		expect(validatePollIntervalSec('0')).toEqual({ ok: true, value: 0 });
		expect(validatePollIntervalSec(0)).toEqual({ ok: true, value: 0 });
		expect(validatePollIntervalSec('60')).toEqual({ ok: true, value: 60 });
		expect(validatePollIntervalSec(120)).toEqual({ ok: true, value: 120 });
		expect(validatePollIntervalSec('1').ok).toBe(false);
		expect(validatePollIntervalSec('59').ok).toBe(false);
		expect(validatePollIntervalSec('').ok).toBe(false);
		expect(validatePollIntervalSec('60.5').ok).toBe(false);
		expect(validatePollIntervalSec('-60').ok).toBe(false);
		expect(validatePollIntervalSec('abc').ok).toBe(false);
	});
});

describe('diff grouping, M5 #6 redaction and M5 #7/#8 helpers', () => {
	it('groups and sorts plan items conflict → warning → delete → update → create', () => {
		const items = [
			item({ name: 'a', action: 'create' }),
			item({ name: 'b', action: 'update' }),
			item({ name: 'c', action: 'delete' }),
			item({ name: 'd', action: 'conflict' }),
			item({ name: 'e', action: 'warning' }),
			item({ name: 'ignored', action: 'unchanged' })
		];
		const grouped = groupPlanItems(items);
		expect(grouped.create.map((entry) => entry.name)).toEqual(['a']);
		expect(grouped.update.map((entry) => entry.name)).toEqual(['b']);
		expect(grouped.delete.map((entry) => entry.name)).toEqual(['c']);
		expect(grouped.conflict.map((entry) => entry.name)).toEqual(['d']);
		expect(grouped.warning.map((entry) => entry.name)).toEqual(['e']);
		expect(sortedPlanItems(items).map((entry) => entry.name)).toEqual(['d', 'e', 'c', 'b', 'a']);
		expect(planActionItems(plan({ items }))).toHaveLength(5);
		expect(planHasActionableDiff(plan({ items }))).toBe(true);
		expect(planHasActionableDiff(plan({ items: [item({ action: 'unchanged' })] }))).toBe(false);
	});

	it('never renders plaintext secret field values', () => {
		expect(formatDiffValue('plaintext', true)).toBe('***');
		expect(
			fieldDiffSummary(field({ field: 'password', old: 'old-secret', new: 'new-secret', secret: true }))
		).toBe('password: *** → ***');
		expect(fieldDiffSummary(field({ field: 'auth_token', old: 'old', new: 'new' }))).toBe(
			'auth_token: *** → ***'
		);
		expect(fieldDiffSummary(field({ field: 'branch', old: 'main', new: 'dev' }))).toBe(
			'branch: main → dev'
		);
	});

	it('uses 7-char short SHAs and exposes file:line / conflict owner helpers', () => {
		expect(shortCommitSha('abcdef1234567890')).toBe('abcdef1');
		expect(shortCommitSha('abc')).toBe('abc');
		expect(shortCommitSha('')).toBe('—');
		const conflict = item({
			action: 'conflict',
			name: 'ui-repo',
			entity_type: 'repositories',
			reason: 'managed_by is "ui", expected "git:prod" at bundle.yaml:4',
			file: 'bundle.yaml',
			line: 4,
			location: 'bundle.yaml:4',
			fields: [
				{ field: 'managed_by', old: 'ui', new: 'git:prod' },
				{ field: 'location', old: '/old', new: '/new' }
			]
		});
		expect(planItemLocation(conflict)).toBe('bundle.yaml:4');
		expect(planItemLocation(item({ file: 'bundle.yaml' }))).toBe('bundle.yaml');
		expect(planItemLocation(item({ location: 'other.yaml:9' }))).toBe('other.yaml:9');
		expect(planItemConflictOwner(conflict)).toBe('ui');
		expect(planItemConflictOwner(item({ action: 'create' }))).toBe('');
		expect(planItemKey(conflict)).toBe('repositories:ui-repo:');
	});

	it('detects SOPS failure messages for the Credentials link', () => {
		expect(isSopsError('sops: failed to decrypt value: no age key')).toBe(true);
		expect(isSopsError('SOPS_AGE_KEY missing')).toBe(true);
		expect(isSopsError('git pull failed')).toBe(false);
		expect(isSopsError('')).toBe(false);
	});

	it('computes commit pill states against the real backend contract', () => {
		const sha = 'abcdef1234567890';
		// Backend persists last_commit_sha == plan.commit_sha on every plan,
		// including pending_approval. It must render as planned, never applied.
		const pending = sync({
			last_status: 'pending_approval',
			last_commit_sha: sha,
			remote_head_sha: sha
		});
		expect(commitPillState(pending, plan({ commit_sha: sha }))).toEqual({
			kind: 'planned',
			appliedSha: '',
			plannedSha: sha
		});
		expect(commitPillState(pending)).toEqual({
			kind: 'planned',
			appliedSha: '',
			plannedSha: sha
		});
		// Failed apply/refusal keeps the unapplied plan and must not claim applied.
		expect(
			commitPillState(
				sync({ last_status: 'failed', last_commit_sha: sha, remote_head_sha: sha }),
				plan({ commit_sha: sha })
			)
		).toEqual({ kind: 'planned', appliedSha: '', plannedSha: sha });
		// Applying wins over every other state.
		expect(
			commitPillState(
				sync({
					applying: true,
					applying_commit_sha: '11111112222',
					last_status: 'pending_approval',
					last_commit_sha: sha
				})
			)
		).toEqual({ kind: 'applying', appliedSha: sha, applyingSha: '11111112222' });
		// Succeeded/noop with matching commit is truly applied.
		expect(
			commitPillState(
				sync({ last_status: 'succeeded', last_commit_sha: sha, remote_head_sha: sha }),
				plan({ commit_sha: sha })
			)
		).toEqual({ kind: 'applied', appliedSha: sha });
		expect(
			commitPillState(
				sync({ last_status: 'noop', last_commit_sha: sha, remote_head_sha: sha }),
				plan({ commit_sha: sha, items: [] })
			)
		).toEqual({ kind: 'applied', appliedSha: sha });
		// Outside-head is only for synced states where remote head genuinely differs.
		expect(
			commitPillState(
				sync({
					last_status: 'succeeded',
					last_commit_sha: sha,
					remote_head_sha: 'fedcba9876543210'
				})
			)
		).toEqual({
			kind: 'outside_head',
			appliedSha: sha,
			remoteHeadSha: 'fedcba9876543210'
		});
		// Legacy/future backend shape with a distinct prior applied SHA.
		expect(
			commitPillState(
				sync({ last_status: 'pending_approval', last_commit_sha: '111111111111' }),
				plan({ commit_sha: '222222222222' })
			)
		).toMatchObject({ kind: 'planned', appliedSha: '111111111111', plannedSha: '222222222222' });
		// Idle without a commit renders no applied SHA.
		expect(commitPillState(sync({ last_status: 'idle', last_commit_sha: '' }))).toEqual({
			kind: 'applied',
			appliedSha: ''
		});
	});

	it('extracts audit commit and counts safely', () => {
		expect(auditCommitSha(audit())).toBe('abcdef1234567890');
		expect(shortCommitSha(auditCommitSha(audit()))).toBe('abcdef1');
		expect(auditCountsSummary(audit())).toBe('Create 1');
		expect(auditCommitSha(audit({ detail: { counts: { create: 1 } } }))).toBe('');
	});
});

describe('apply confirmation gating', () => {
	it('blocks apply on conflicts even when confirmations are supplied', () => {
		const conflicted = plan({
			has_conflicts: true,
			counts: { create: 0, update: 0, delete: 0, conflict: 1, warning: 0, unchanged: 0 },
			items: [item({ action: 'conflict', name: 'prod' })]
		});
		const state = evaluateApplyConfirmation(conflicted, { confirmDeletes: true });
		expect(state.blockedByConflicts).toBe(true);
		expect(state.ready).toBe(false);
		expect(state.reasonCodes).toEqual([{ code: 'conflicts' }]);
		expect(canApplyPlan(conflicted, { confirmDeletes: true })).toBe(false);
	});

	it('requires confirmDeletes when the plan has deletes and exposes delete items', () => {
		const deletePlan = plan({
			has_deletes: true,
			items: [item({ action: 'delete', name: 'old-repo' })]
		});
		expect(planDeleteItems(deletePlan).map((entry) => entry.name)).toEqual(['old-repo']);
		const blocked = evaluateApplyConfirmation(deletePlan);
		expect(blocked.reasonCodes).toEqual([{ code: 'confirmDeletes' }]);
		expect(canApplyPlan(deletePlan)).toBe(false);
		expect(canApplyPlan(deletePlan, { confirmDeletes: false })).toBe(false);
		expect(canApplyPlan(deletePlan, { confirmDeletes: true })).toBe(true);
	});

	it('requires exact repository name confirmation for every warning repo', () => {
		const warningPlan = plan({
			has_repo_warnings: true,
			counts: { create: 0, update: 0, delete: 0, conflict: 0, warning: 2, unchanged: 0 },
			items: [
				item({
					entity_type: 'repositories',
					name: 'warn-a',
					action: 'warning',
					requires_repo_confirm: true
				}),
				item({
					entity_type: 'repositories',
					name: 'warn-b',
					action: 'warning',
					requires_repo_confirm: true
				})
			]
		});
		expect(requiredRepoConfirmNames(warningPlan)).toEqual(['warn-a', 'warn-b']);
		expect(evaluateApplyConfirmation(warningPlan).reasonCodes).toEqual([
			{ code: 'missingRepoNames', names: ['warn-a', 'warn-b'] }
		]);
		expect(
			evaluateApplyConfirmation(warningPlan, {
				confirmRepoNames: { 'warn-a': 'warn-a' }
			}).reasonCodes
		).toEqual([{ code: 'missingRepoNames', names: ['warn-b'] }]);
		expect(canApplyPlan(warningPlan, { confirmRepoNames: { 'warn-a': 'warn-a' } })).toBe(false);
		expect(
			canApplyPlan(warningPlan, {
				confirmRepoNames: { 'warn-a': 'warn-a', 'warn-b': 'warn-a' }
			})
		).toBe(false);
		expect(
			canApplyPlan(warningPlan, {
				confirmRepoNames: { 'warn-a': 'warn-a', 'warn-b': 'warn-b' }
			})
		).toBe(true);
		const request = buildApplyRequest(warningPlan, {
			confirmDeletes: false,
			confirmRepoNames: { 'warn-a': 'warn-a', 'warn-b': 'warn-b' }
		});
		expect(request).toEqual({
			expected_commit_sha: 'abcdef1234567890',
			confirm_deletes: false,
			confirm_repo_names: ['warn-a', 'warn-b']
		});
	});

	it('fails closed when has_repo_warnings is set without matching confirmation items', () => {
		const warningPlan = plan({
			has_repo_warnings: true,
			counts: { create: 0, update: 0, delete: 0, conflict: 0, warning: 1, unchanged: 0 },
			items: []
		});
		const state = evaluateApplyConfirmation(warningPlan, {
			confirmDeletes: true,
			confirmRepoNames: { any: 'any' }
		});
		expect(requiredRepoConfirmNames(warningPlan)).toEqual([]);
		expect(state.unresolvedRepoWarnings).toBe(true);
		expect(state.ready).toBe(false);
		expect(state.reasonCodes).toEqual([{ code: 'unresolvedRepoWarnings' }]);
		expect(canApplyPlan(warningPlan, { confirmDeletes: true })).toBe(false);
		expect(state.reasons.join(' ')).toContain('repository warnings');
	});

	it('returns structured reason codes and localized zh-CN copy for apply blockers', () => {
		const noPlan = evaluateApplyConfirmation(null);
		expect(noPlan.reasonCodes).toEqual([{ code: 'runPlan' }]);
		expect(translate('en', 'gitops.apply.reasons.runPlan')).toBe('Run a plan before applying.');
		expect(translate('zh-CN', 'gitops.apply.reasons.runPlan')).not.toBe(
			translate('en', 'gitops.apply.reasons.runPlan')
		);
		expect(
			translate('zh-CN', 'gitops.apply.reasons.missingRepoNames', { names: 'repo-a, repo-b' })
		).toContain('repo-a, repo-b');
		expect(translate('zh-CN', 'gitops.apply.reasons.confirmDeletes')).toContain('删除项');
		expect(translate('zh-CN', 'gitops.apply.reasons.conflicts')).toContain('冲突');
		expect(translate('zh-CN', 'gitops.apply.reasons.unresolvedRepoWarnings')).toContain('仓库警告');
		expect(translate('zh-CN', 'gitops.commit.none')).toBe('暂无提交');
	});
});

describe('sync form mapping and validation', () => {
	it('defaults scan paths, validates token auth, providers and keeps blank PAT on edit', () => {
		const create = toCreateGitSyncRequest(
			form({
				name: '  prod  ',
				scanPaths: 'configs, bundles\n.',
				authType: 'token',
				authSecret: 'pat-secret',
				providerId: '',
				pollIntervalSec: '60',
				sopsEnabled: true,
				webhookEnabled: false
			})
		);
		expect(create).toMatchObject({
			name: 'prod',
			scan_paths: ['configs', 'bundles', '.'],
			auth_type: 'token',
			auth_secret: 'pat-secret',
			poll_interval_sec: 60,
			sops_enabled: true,
			webhook_enabled: false
		});
		expect(() => toCreateGitSyncRequest(form({ authType: 'token', authSecret: '' }))).toThrow();

		const bound = toCreateGitSyncRequest(
			form({ authType: 'token', authSecret: '', providerId: 'provider-1' })
		);
		expect(bound.provider_id).toBe('provider-1');
		expect(bound).not.toHaveProperty('auth_secret');

		const update = toUpdateGitSyncRequest(
			form({ name: 'prod-renamed', authType: 'token', authSecret: '', pollIntervalSec: '0' })
		);
		expect(update).not.toHaveProperty('name');
		expect(update).not.toHaveProperty('auth_secret');
		expect(update.provider_id).toBe('');
		expect(update.poll_interval_sec).toBe(0);
		expect(update.webhook_enabled).toBe(true);
		expect(() => toUpdateGitSyncRequest(form({ pollIntervalSec: '30' }))).toThrow();
	});

	it('validates repo URLs consistently with backend schemes and local paths', () => {
		expect(validateSyncRepoUrl('https://github.com/org/repo.git')).toBeNull();
		expect(validateSyncRepoUrl('ssh://git@github.com/org/repo.git')).toContain('SSH');
		expect(validateSyncRepoUrl('git://host/repo')).toBeNull();
		expect(validateSyncRepoUrl('/srv/git/infra')).toBeNull();
		expect(validateSyncRepoUrl('file:///srv/git/infra')).toBeNull();
		expect(validateSyncRepoUrl('')).toContain('required');
		expect(validateSyncRepoUrl('https://user:pass@github.com/org/repo')).toContain('credentials');
		expect(validateSyncRepoUrl('ftp://host/repo')).toContain('scheme');
		expect(validateSyncRepoUrl('ext::sh -c evil')).toContain('remote-helper');
		expect(validateSyncRepoUrl('-uhttps://host/repo')).toContain('start');
		expect(validateSyncBranch('feature/test-1')).toBeNull();
		expect(validateSyncBranch('bad branch')).toContain('whitespace');
		expect(validateSyncBranch('bad..branch')).toContain('ref name');
	});

	it('parses comma/newline/space scan paths and checks duplicate names', () => {
		expect(parseScanPaths('configs, bundles\n. shared/')).toEqual([
			'configs',
			'bundles',
			'.',
			'shared/'
		]);
		expect(parseScanPaths('   ')).toEqual(['.']);
		expect(syncNameConflict('Prod-Gitops', [sync()], null)).toBe(true);
		expect(syncNameConflict('Prod-Gitops', [sync()], 'sync-1')).toBe(false);
		expect(
			validateSyncForm(form({ name: 'Prod-Gitops' }), 'create', { existingSyncs: [sync()] })
		).toMatchObject({ ok: false, code: 'nameDuplicate' });
		expect(
			validateSyncForm(form({ authType: 'token', authSecret: '' }), 'edit', {
				existingSyncs: [sync()],
				selfId: 'sync-1',
				hasExistingSecret: false
			})
		).toMatchObject({ ok: false, code: 'tokenRequired' });
	});

	it('tracks dirty form values including new automation fields', () => {
		const initial = emptySyncForm();
		const next = cloneSyncForm(initial);
		expect(isSyncFormDirty(next, initial)).toBe(false);
		next.sopsEnabled = true;
		expect(isSyncFormDirty(next, initial)).toBe(true);
		expect(syncToForm(sync({ provider_id: 'p1', sops_enabled: true, webhook_enabled: false }))).toMatchObject({
			providerId: 'p1',
			sopsEnabled: true,
			webhookEnabled: false,
			authSecret: ''
		});
	});
});

describe('sync list and mutation flow', () => {
	it('loads syncs and strips any one-time webhook secret from state', async () => {
		const api = createFakeApi([sync({ webhook_secret: 'should-not-stay' })]);
		const state = createSyncsState();
		await loadSyncs(state, api);
		expect(state.syncs).toHaveLength(1);
		expect(state.syncs[0].has_webhook_secret).toBe(true);
		expect(JSON.stringify(state)).not.toContain('should-not-stay');
	});

	it('returns the one-time webhook secret only from create and rotate results', async () => {
		const api = createFakeApi();
		const state = createSyncsState();
		const created = await createSync(state, api, form());
		expect(created?.webhookSecret).toBe('one-time-webhook-secret');
		expect(JSON.stringify(state)).not.toContain('one-time-webhook-secret');
		expect(created?.sync.webhook_secret).toBeUndefined();
		expect(sanitizeSync(sync({ webhook_secret: 'x' })).webhook_secret).toBeUndefined();

		const rotated = await rotateWebhookSecret(state, api, 'sync-1');
		expect(rotated?.webhookSecret).toBe('rotated-webhook-secret');
		expect(JSON.stringify(state)).not.toContain('rotated-webhook-secret');
	});

	it('never lets a stale sync list response overwrite the newest load', async () => {
		const slow = deferred<GitSync[]>();
		const fast = deferred<GitSync[]>();
		const api = createFakeApi();
		api.listSyncs = vi
			.fn()
			.mockReturnValueOnce(slow.promise)
			.mockReturnValueOnce(fast.promise);
		const state = createSyncsState();

		const first = loadSyncs(state, api);
		const second = loadSyncs(state, api);
		fast.resolve([sync({ id: 'new', name: 'new-sync' })]);
		await second;
		expect(state.syncs.map((entry) => entry.id)).toEqual(['new']);

		slow.resolve([sync({ id: 'old', name: 'old-sync' })]);
		await first;
		expect(state.syncs.map((entry) => entry.id)).toEqual(['new']);
		expect(state.loading).toBe(false);
	});

	it('invalidates an in-flight sync list load when a mutation runs', async () => {
		const slow = deferred<GitSync[]>();
		const api = createFakeApi();
		api.listSyncs = vi.fn(() => slow.promise);
		const state = createSyncsState();

		const loading = loadSyncs(state, api);
		const created = await createSync(state, api, form({ name: 'created-sync' }));
		expect(created?.sync.id).toBe('created-1');
		expect(state.syncs.map((entry) => entry.id)).toEqual(['created-1']);

		slow.resolve([sync({ id: 'stale', name: 'stale' })]);
		await loading;
		expect(state.syncs.map((entry) => entry.id)).toEqual(['created-1']);
	});

	it('never lets stale plan or audit loads overwrite the newest state', async () => {
		const slowPlan = deferred<SyncPlan>();
		const fastPlan = deferred<SyncPlan>();
		const slowAudit = deferred<AuditLog[]>();
		const fastAudit = deferred<AuditLog[]>();
		const api = createFakeApi();
		api.planSync = vi
			.fn()
			.mockReturnValueOnce(slowPlan.promise)
			.mockReturnValueOnce(fastPlan.promise);
		api.listSyncAudits = vi
			.fn()
			.mockReturnValueOnce(slowAudit.promise)
			.mockReturnValueOnce(fastAudit.promise);
		api.listAudits = vi.fn(async () => [audit({ id: 'platform-audit' })]);
		const state = createSyncsState();

		const firstPlan = planSync(state, api, 'sync-1');
		const secondPlan = planSync(state, api, 'sync-1');
		fastPlan.resolve(plan({ commit_sha: 'newest' }));
		await secondPlan;
		expect(state.plan?.commit_sha).toBe('newest');
		slowPlan.resolve(plan({ commit_sha: 'stale' }));
		await firstPlan;
		expect(state.plan?.commit_sha).toBe('newest');
		expect(state.planLoading).toBe(false);

		const firstAudit = loadSyncAudits(state, api, 'sync-1');
		const secondAudit = loadSyncAudits(state, api, 'sync-1');
		fastAudit.resolve([audit({ id: 'newest-audit' })]);
		await secondAudit;
		expect(state.audits.map((entry) => entry.id)).toEqual(['newest-audit']);
		slowAudit.resolve([audit({ id: 'stale-audit' })]);
		await firstAudit;
		expect(state.audits.map((entry) => entry.id)).toEqual(['newest-audit']);
		expect(state.auditsLoading).toBe(false);

		await loadPlatformAudits(state, api);
		expect(state.auditsScope).toBe('all');
		expect(state.audits.map((entry) => entry.id)).toEqual(['platform-audit']);
	});

	it('invalidates in-flight audit and plan loads on apply and delete mutations', async () => {
		const slowAudit = deferred<AuditLog[]>();
		const slowPlan = deferred<SyncPlan>();
		const api = createFakeApi([sync()]);
		api.listSyncAudits = vi.fn(() => slowAudit.promise);
		api.planSync = vi.fn(() => slowPlan.promise);
		const state = createSyncsState();
		await loadSyncs(state, api);

		const auditLoad = loadSyncAudits(state, api, 'sync-1');
		const planLoad = planSync(state, api, 'sync-1');
		expect(await applySync(state, api, 'sync-1', buildApplyRequest(plan(), {}))).not.toBeNull();
		slowAudit.resolve([audit({ id: 'stale-audit' })]);
		slowPlan.resolve(plan({ commit_sha: 'stale-plan' }));
		await Promise.all([auditLoad, planLoad]);
		expect(state.audits).toEqual([]);
		expect(state.plan?.commit_sha).toBe('abcdef1234567890');

		const deleteAudit = deferred<AuditLog[]>();
		api.listSyncAudits = vi.fn(() => deleteAudit.promise);
		const staleAfterDelete = loadSyncAudits(state, api, 'sync-1');
		expect(await deleteSyncOutcome(state, api, 'sync-1')).toMatchObject({ ok: true, conflict: false });
		deleteAudit.resolve([audit({ id: 'stale-after-delete' })]);
		await staleAfterDelete;
		expect(state.audits).toEqual([]);
	});

	it('patches webhook settings and surfaces 409 delete conflicts safely', async () => {
		const api = createFakeApi([sync()]);
		const state = createSyncsState();
		await loadSyncs(state, api);

		const patched = await patchSync(state, api, 'sync-1', { webhook_enabled: false });
		expect(patched?.webhook_enabled).toBe(false);
		expect(api.updateSync).toHaveBeenCalledWith('sync-1', { webhook_enabled: false });

		const conflictError = Object.assign(new Error('sync is referenced by an external backup'), {
			status: 409
		});
		api.deleteSync = vi.fn(async () => {
			throw conflictError;
		});
		const outcome = await deleteSyncOutcome(state, api, 'sync-1');
		expect(errorStatus(conflictError)).toBe(409);
		expect(outcome).toMatchObject({
			ok: false,
			conflict: true,
			status: 409,
			error: 'sync is referenced by an external backup'
		});
		expect(state.syncs).toHaveLength(1);
	});
});

describe('GitOps UI source contracts', () => {
	it('routes GitOps at /gitops with a /syncs redirect while the shell nav uses four groups', () => {
		expect(appShellSource).not.toContain("href: '/syncs'");
		expect(appShellSource).toContain("href: '/gitops'");
		expect(appShellSource).not.toContain("href: '/hooks'");
		expect(syncRedirectSource).toContain('redirect(307');
		expect(syncRedirectSource).toContain('/gitops${url.search}${url.hash}');
		expect(overviewPageSource).toContain('pendingSyncCount');
		expect(overviewPageSource).toContain('href="/gitops"');
		expect(syncNewPageSource).toContain('<SyncForm mode="new"');
		expect(syncConfigPageSource).toContain('<SyncForm mode="config"');
	});

	it('removes Detach UI and retired sync client methods everywhere', () => {
		expect(clientSource).not.toMatch(/detach/i);
		for (const source of [
			syncListSource,
			syncDetailSource,
			syncFormSource,
			applyDialogSource,
			webhookSecretDialogSource,
			webhooksCardSource,
			deleteDialogSource,
			sourcesPageSource,
			sourceDetailSource,
			repositoriesPageSource,
			repositoryDetailSource,
			hooksPageSource,
			jobsPageSource,
			jobDetailSource
		]) {
			expect(source).not.toMatch(/DetachConfirmDialog|detachRepository|detachSource|detachBackup|detachHook|detachJob|detachOpen/);
		}
		expect(sourceDetailSource).not.toContain('sources.detail.detach');
		expect(repositoryDetailSource).not.toContain('repositories.detail.detach');
		expect(sourcesPageSource).not.toContain('Detach to UI');
		expect(repositoriesPageSource).not.toContain('Detach to UI');
		expect(hooksPageSource).not.toContain('Detach to UI');
		expect(jobsPageSource).not.toContain('Detach to UI');
		expect(jobDetailSource).not.toContain('Detach to UI');
	});

	it('renders a flat GitOps list with header row, commit/status pills and no platform audit tab', () => {
		expect(syncListSource).toContain("i18n.t('gitops.list.title')");
		expect(syncListSource).toContain("i18n.t('gitops.list.newSync')");
		expect(syncListSource).toContain('href="/gitops/new"');
		expect(syncListSource).toContain('SyncStatusPill');
		expect(syncListSource).toContain('CommitShaPill');
		expect(syncListSource).toContain('planSync');
		expect(syncListSource).toContain('gitops.list.columns.appliedCommit');
		expect(syncListSource).toContain('gitops.list.columns.autoApply');
		expect(syncListSource).toContain('gitops.list.columns.lastUpdated');
		expect(syncListSource).toContain('#e11d48');
		expect(syncListSource).toContain('#d97706');
		expect(syncListSource).not.toContain('Audit Log');
		expect(syncListSource).not.toContain('loadPlatformAudits');
		expect(syncListSource).not.toContain('{sync.id}');
		expect(commitPillSource).toContain('applying');
		expect(commitPillSource).toContain('outside_head');
		expect(commitPillSource).toContain('planned');
		expect(commitPillSource).toContain('shortCommitSha');
		expect(commitPillSource).toContain('Loader2Icon');
		expect(commitPillSource).toContain('gitops.commit.planned');
		expect(commitPillSource).toContain('gitops.commit.none');
	});

	it('renders Mode A detail with applying lock polling, managed resources, plan diff and audit history', () => {
		expect(syncDetailSource).toContain('Breadcrumb');
		expect(syncDetailSource).toContain("i18n.t('gitops.detail.applyingTitle'");
		expect(syncDetailSource).toContain('setInterval');
		expect(syncDetailSource).toContain('queued_webhooks');
		expect(syncDetailSource).toContain('ManagedResourcesCard');
		expect(syncDetailSource).toContain('PlanDiffItem');
		expect(syncDetailSource).toContain('ApplyConfirmDialog');
		expect(syncDetailSource).toContain('WebhooksCard');
		expect(syncDetailSource).toContain('SyncAuditHistory');
		expect(syncDetailSource).toContain('AggregatedYamlDialog');
		expect(syncDetailSource).toContain('DeleteSyncDialog');
		expect(syncDetailSource).toContain('isSopsError');
		expect(syncDetailSource).toContain('settings?tab=credentials');
		expect(managedResourcesSource).toContain('gitops.detail.managedTitle');
		expect(syncDetailSource).toContain('gitops.detail.planTitle');
		expect(syncDetailSource).not.toContain('{sync.id}');
		expect(syncDetailSource).toContain('{#key sync.id}');
		expect(syncDetailSource).toContain('applyOpen = false');
		expect(syncDetailSource).toContain('deleteOpen = false');
		expect(syncDetailSource).toContain('yamlOpen = false');
		expect(syncDetailSource).toContain('untrack');
		expect(planDiffItemSource).toContain('planItemLocation');
		expect(planDiffItemSource).toContain('planItemConflictOwner');
		expect(planDiffItemSource).toContain('sanitizeFieldDiff');
		expect(planDiffItemSource).toContain('formatDiffValue');
		expect(planDiffItemSource).toContain('data-location-pill');
		expect(planDiffItemSource).toContain('gitops.detail.fields.db');
		expect(planDiffItemSource).toContain('gitops.detail.fields.git');
		expect(managedResourcesSource).toContain('gitops.detail.groupRepositories');
		expect(managedResourcesSource).toContain('gitops.detail.groupSources');
		expect(managedResourcesSource).toContain('gitops.detail.groupBackups');
		expect(auditHistorySource).toContain('/activity?tab=audits');
		expect(auditHistorySource).toContain('auditCountsSummary');
		expect(auditHistorySource).toContain('shortCommitSha');
	});

	it('requires delete checkboxes, exact repo confirmation and expected commit in apply dialog', () => {
		expect(applyDialogSource).toContain('planDeleteItems');
		expect(applyDialogSource).toContain('Checkbox');
		expect(applyDialogSource).toContain('requiredRepoConfirmNames');
		expect(applyDialogSource).toContain('buildApplyRequest');
		expect(applyDialogSource).toContain('evaluateApplyConfirmation');
		expect(applyDialogSource).toContain('untrack');
		expect(applyDialogSource).toContain('gitops.apply.deleteRequired');
		expect(applyDialogSource).toContain('gitops.apply.repoMismatch');
		expect(applyDialogSource).toContain('plan?.commit_sha');
		expect(applyDialogSource).toContain('shortCommitSha');
		expect(applyDialogSource).toContain('readiness.reasonCodes');
		expect(applyDialogSource).toContain('reasonText');
		expect(applyDialogSource).toContain('gitops.apply.reasons.missingRepoNames');
		expect(applyDialogSource).not.toContain('readiness.reasons');
		expect(aggregatedYamlDialogSource).toContain('CodeBlock');
		expect(aggregatedYamlDialogSource).toContain('yaml');
	});

	it('implements the one-time webhook secret and collapsible webhooks card', () => {
		expect(webhookSecretDialogSource).toContain('CodeBlock');
		expect(webhookSecretDialogSource).toContain('gitops.secret.oneTime');
		expect(webhookSecretDialogSource).toContain('info.webhookSecret');
		expect(webhooksCardSource).toContain('Switch');
		expect(webhooksCardSource).toContain('onToggle');
		expect(webhooksCardSource).toContain('onRotate');
		expect(webhooksCardSource).toContain('rotateConfirmTitle');
		expect(webhooksCardSource).toContain('secretInfo = null');
		expect(webhooksCardSource).toContain('hideSecret');
		expect(webhooksCardSource).toContain('copyTextToClipboard');
		expect(webhooksCardSource).toContain('sync.id');
		expect(webhooksCardSource).toContain('lastSyncId');
		expect(webhooksCardSource).toContain('untrack');
		expect(webhooksCardSource).toContain('rotateError = null');
		expect(webhooksCardSource).toContain('rotateOpen = false');
	});

	it('requires exact sync name deletion and displays persistent 409 conflict details', () => {
		expect(deleteDialogSource).toContain('confirmText === syncName');
		expect(deleteDialogSource).toContain('conflict');
		expect(deleteDialogSource).toContain('gitops.delete.conflictTitle');
		expect(deleteDialogSource).toContain('gitops.delete.diskWarning');
		expect(deleteDialogSource).toContain('untrack');
		expect(deleteDialogSource).toContain('managed.repositories');
		expect(syncDetailSource).toContain('deleteCurrent');
		expect(syncDetailSource).toContain('errorStatus');
	});

	it('implements a 4K-safe sync form with immutable edit name, provider binding, SOPS hint and unsaved guard', () => {
		expect(syncFormSource).toContain('beforeNavigate');
		expect(syncFormSource).toContain('inputmode="numeric"');
		expect(syncFormSource).not.toContain('type="number"');
		expect(syncFormSource).toContain('disabled={mode === \'config\'}');
		expect(syncFormSource).toContain('gitops.form.fields.nameImmutable');
		expect(syncFormSource).toContain('listGitProviders');
		expect(syncFormSource).toContain('providerId');
		expect(syncFormSource).toContain('getSopsKeyStatus');
		expect(syncFormSource).toContain('settings?tab=credentials');
		expect(syncFormSource).toContain('backdrop-blur');
		expect(syncFormSource).toContain('WebhookSecretDialog');
		expect(syncFormSource).toContain('sanitizeSync(await api.getSync(syncId))');
		expect(syncFormSource).toContain('type={showPat ? \'text\' : \'password\'}');
		expect(syncFormSource).not.toContain('localStorage');
		expect(syncFormSource).not.toContain('console.log');
	});
});
