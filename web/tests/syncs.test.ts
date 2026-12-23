import { describe, expect, it, vi } from 'vitest';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import overviewPageSource from '../src/routes/+page.svelte?raw';
import syncFormSource from '../src/routes/gitops/SyncFormDialog.svelte?raw';
import syncPlanSource from '../src/routes/gitops/SyncPlanDialog.svelte?raw';
import syncWebhookSecretSource from '../src/routes/gitops/SyncWebhookSecretDialog.svelte?raw';
import syncPageSource from '../src/routes/gitops/+page.svelte?raw';
import syncRedirectSource from '../src/routes/syncs/+page.ts?raw';
import {
	applySync,
	auditStatusMeta,
	buildApplyRequest,
	canApplyPlan,
	createSync,
	createSyncsState,
	deleteSync,
	evaluateApplyConfirmation,
	fieldDiffSummary,
	formatDiffValue,
	gitSyncOwnerName,
	groupPlanItems,
	isGitManaged,
	loadPlatformAudits,
	loadSyncAudits,
	loadSyncs,
	planSync,
	requiredRepoConfirmNames,
	rotateWebhookSecret,
	sanitizeSync,
	shortCommitSha,
	syncStatusBadge,
	syncStatusMeta,
	toCreateGitSyncRequest,
	toUpdateGitSyncRequest,
	validatePollIntervalSec,
	type AuditLog,
	type FieldDiff,
	type GitSync,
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
		remote_head_sha: '',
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
		detail: { commit_sha: 'abcdef1', counts: { create: 1 } },
		error_msg: '',
		duration_ms: 42,
		created_at: CREATED_AT,
		...overrides
	};
}

function form(overrides: Partial<SyncFormValues> = {}): SyncFormValues {
	return {
		name: 'prod-gitops',
		repoUrl: 'https://github.com/org/infra.git',
		branch: 'main',
		scanPaths: '.',
		authType: 'none',
		authSecret: '',
		pollIntervalSec: '0',
		autoApply: false,
		autoApplyDeletes: false,
		enabled: true,
		...overrides
	};
}

function createFakeApi(initial: GitSync[] = []): SyncsApi {
	const api: SyncsApi = {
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
			sync({ id, repo_url: input.repo_url ?? 'https://github.com/org/infra.git' })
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
		detachRepository: vi.fn(async () => undefined),
		detachSource: vi.fn(async () => undefined),
		detachBackup: vi.fn(async () => undefined),
		detachHook: vi.fn(async () => undefined),
		detachJob: vi.fn(async () => undefined),
		detachEntity: vi.fn(async () => undefined)
	};
	return api;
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

describe('diff grouping and field masking', () => {
	it('groups plan items into create/update/delete/conflict/warning', () => {
		const grouped = groupPlanItems([
			item({ name: 'a', action: 'create' }),
			item({ name: 'b', action: 'update' }),
			item({ name: 'c', action: 'delete' }),
			item({ name: 'd', action: 'conflict' }),
			item({ name: 'e', action: 'warning' }),
			item({ name: 'ignored', action: 'unchanged' })
		]);
		expect(grouped.create.map((entry) => entry.name)).toEqual(['a']);
		expect(grouped.update.map((entry) => entry.name)).toEqual(['b']);
		expect(grouped.delete.map((entry) => entry.name)).toEqual(['c']);
		expect(grouped.conflict.map((entry) => entry.name)).toEqual(['d']);
		expect(grouped.warning.map((entry) => entry.name)).toEqual(['e']);
	});

	it('never renders plaintext secret field values', () => {
		expect(formatDiffValue('plaintext', true)).toBe('***');
		expect(fieldDiffSummary(field({ field: 'password', old: 'old-secret', new: 'new-secret', secret: true }))).toBe(
			'password: *** → ***'
		);
		expect(fieldDiffSummary(field({ field: 'auth_token', old: 'old', new: 'new' }))).toBe(
			'auth_token: *** → ***'
		);
		expect(fieldDiffSummary(field({ field: 'branch', old: 'main', new: 'dev' }))).toBe(
			'branch: main → dev'
		);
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
		expect(canApplyPlan(conflicted, { confirmDeletes: true })).toBe(false);
	});

	it('requires confirmDeletes when the plan has deletes', () => {
		const deletePlan = plan({ has_deletes: true });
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
		expect(canApplyPlan(warningPlan, { confirmDeletes: true })).toBe(false);
		expect(state.reasons.join(' ')).toContain('repository warnings');
	});
});

describe('sync form mapping', () => {
	it('defaults scan paths, validates token auth and keeps blank PAT on edit', () => {
		const create = toCreateGitSyncRequest(
			form({
				name: '  prod  ',
				scanPaths: 'configs, bundles\n.',
				authType: 'token',
				authSecret: 'pat-secret',
				pollIntervalSec: '60'
			})
		);
		expect(create).toMatchObject({
			name: 'prod',
			scan_paths: ['configs', 'bundles', '.'],
			auth_type: 'token',
			auth_secret: 'pat-secret',
			poll_interval_sec: 60
		});
		expect(() => toCreateGitSyncRequest(form({ authType: 'token', authSecret: '' }))).toThrow();
		const update = toUpdateGitSyncRequest(
			form({ name: 'prod-renamed', authType: 'token', authSecret: '', pollIntervalSec: '0' })
		);
		expect(update).not.toHaveProperty('name');
		expect(update).not.toHaveProperty('auth_secret');
		expect(update.poll_interval_sec).toBe(0);
		expect(() => toUpdateGitSyncRequest(form({ pollIntervalSec: '30' }))).toThrow();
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
		expect(await deleteSync(state, api, 'sync-1')).toBe(true);
		deleteAudit.resolve([audit({ id: 'stale-after-delete' })]);
		await staleAfterDelete;
		expect(state.audits).toEqual([]);
	});
});

describe('syncs UI source contracts', () => {
	it('routes GitOps at /gitops with a /syncs redirect while the shell nav uses four groups', () => {
		expect(appShellSource).not.toContain("href: '/syncs'");
		expect(appShellSource).toContain("href: '/gitops'");
		expect(appShellSource).not.toContain("href: '/hooks'");
		expect(syncPageSource.length).toBeGreaterThan(0);
		expect(syncRedirectSource).toContain('redirect(307');
		expect(syncRedirectSource).toContain('/gitops${url.search}${url.hash}');
		expect(overviewPageSource).toContain('pendingSyncCount');
		expect(overviewPageSource).toContain("href: '/gitops'");
	});

	it('keeps the sync form safe for numeric input and routes secrets through one dialog', () => {
		expect(syncFormSource).toContain('inputmode="numeric"');
		expect(syncFormSource).not.toContain('type="number"');
		expect(syncFormSource).toContain('disabled={mode === \'edit\'}');
		expect(syncFormSource).not.toContain('createdSecret');
		expect(syncFormSource).not.toContain('CodeBlock');
		expect(syncFormSource).toContain('untrack');
		expect(syncWebhookSecretSource).toContain('CodeBlock');
		expect(syncWebhookSecretSource).toContain('shown once');
		expect(syncWebhookSecretSource).toContain("mode = 'rotated'");
		expect(syncWebhookSecretSource).toContain("mode === 'created'");
		expect(syncWebhookSecretSource).toContain('shown = null');
		expect(syncWebhookSecretSource).toContain('untrack');
		expect(syncPageSource).toContain("openWebhookSecretDialog('created'");
		expect(syncPageSource).toContain("openWebhookSecretDialog('rotated'");
		expect(syncPageSource).toContain('<SyncWebhookSecretDialog');
	});

	it('requires delete and repository confirmations in the plan dialog', () => {
		expect(syncPlanSource).toContain(
			'I understand delete items will be removed; repositories are detached without deleting'
		);
		expect(syncPlanSource).toContain('Conflicts block apply');
		expect(syncPlanSource).toContain('requiredNames');
		expect(syncPlanSource).toContain('buildApplyRequest');
		expect(syncPlanSource).toContain('untrack');
	});

	it('formats short commit SHAs for monospace table cells', () => {
		expect(shortCommitSha('abcdef1234567890')).toBe('abcdef12');
		expect(shortCommitSha('')).toBe('—');
	});
});
