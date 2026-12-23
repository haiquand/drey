import { describe, expect, it, vi } from 'vitest';
import repositoriesPageSource from '../src/routes/repositories/+page.svelte?raw';
import repositoryDetailSource from '../src/routes/repositories/[id]/+page.svelte?raw';
import repositoryEditorSource from '../src/routes/repositories/RepositoryEditor.svelte?raw';
import repositoryTokensSource from '../src/routes/repositories/RepositoryTokensCard.svelte?raw';
import deleteRepositoryDialogSource from '../src/routes/repositories/DeleteRepositoryDialog.svelte?raw';
import revokeTokenDialogSource from '../src/routes/repositories/RevokeTokenDialog.svelte?raw';
import {
	MASKED_PASSWORD,
	activeTokens,
	canDeleteRepository,
	cascadeGrantNames,
	cascadeTokenNames,
	createRepositoriesState,
	createRepository,
	createToken,
	defaultInitLocation,
	deleteRepository,
	deriveDeleteCascade,
	generateStrongPassword,
	isDeleteConfirmBlocked,
	isPathValidForOrigin,
	isRepositoryDraftDirty,
	loadRepositories,
	locationHasEmbeddedCredentials,
	normalizeRepository,
	repositoryLastStatusLabelKey,
	repositoryToCanonicalYaml,
	repositoryToDraft,
	resticCliSnippet,
	revokeToken,
	sanitizeRepository,
	sanitizeToken,
	selectRepository,
	selectedRepository,
	suggestRepositoryNameFromPath,
	toCreateRepositoryRequest,
	toUpdateRepositoryRequest,
	tokenMasked,
	updateRepository,
	validateRepositoryDraft,
	validateRepositoryName,
	type AgentGrantRef,
	type RepoToken,
	type Repository,
	type RepositoryDraft,
	type ValidateRepositoryPathResponse
} from '../src/lib/repositories/flow';
import { createRepositoriesApi } from '../src/lib/repositories/client';
import { createMockRepositoriesApi } from '../src/lib/repositories/mock';
import { copyTextToClipboard } from '../src/lib/components/clipboard';

const CREATED_AT = '2026-01-02T03:04:05Z';

function repository(overrides: Partial<Repository> = {}): Repository {
	return normalizeRepository({
		id: 'repo-1',
		name: 'prod',
		type: 'local',
		location: '/srv/restic/prod',
		managed_by: 'ui',
		origin: 'init',
		password: 'never-expose-this',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	});
}

function token(overrides: Partial<RepoToken> = {}): RepoToken {
	return {
		id: 'token-1',
		repo_id: 'repo-1',
		name: 'nightly-agent',
		prefix: 'drey_rp_',
		fingerprint: 'fp-1',
		masked: 'drey_rp_••••abcd',
		append_only: true,
		created_at: CREATED_AT,
		...overrides
	};
}

function draft(overrides: Partial<RepositoryDraft> = {}): RepositoryDraft {
	return {
		name: 'prod',
		type: 'local',
		origin: 'init',
		location: '/srv/restic/prod',
		customPath: false,
		password: 'repo-secret-value',
		confirmPassword: 'repo-secret-value',
		restAuthEnabled: false,
		restUsername: '',
		restPassword: '',
		managedBy: 'ui',
		...overrides
	};
}

function pathResult(
	overrides: Partial<ValidateRepositoryPathResponse> = {}
): ValidateRepositoryPathResponse {
	return {
		path: '/srv/restic/new',
		type: 'local',
		origin: 'init',
		state: 'missing',
		exists: false,
		is_directory: false,
		is_empty: false,
		is_restic_repository: false,
		valid: true,
		valid_for_init: true,
		valid_for_attach: false,
		suggested_name: 'new',
		message: 'path does not exist and is safe for init',
		warning: '',
		...overrides
	};
}

describe('repository contract normalization and presentation', () => {
	it('fills missing optional fields with defaults and always masks password', () => {
		const normalized = normalizeRepository(repository({ password: 'super-secret' }));
		expect(normalized).toMatchObject({
			rest_auth_enabled: false,
			rest_username: '',
			used_bytes: 0,
			snapshot_count: 0,
			last_status: 'never_checked',
			last_error: '',
			last_checked_at: null
		});
		expect(sanitizeRepository(normalized).password).toBe(MASKED_PASSWORD);
		expect(JSON.stringify(sanitizeRepository(repository({ password: 'leaked' })))).not.toContain(
			'leaked'
		);
	});

	it('normalizes tokens with append_only true, optional last_used_at and no plaintext', () => {
		const raw = { ...token(), token: 'plaintext-should-strip' } as RepoToken;
		const safe = sanitizeToken(raw);
		expect(safe.append_only).toBe(true);
		expect('last_used_at' in safe).toBe(false);
		expect(safe.last_used_at).toBeUndefined();
		expect('token' in safe).toBe(false);
		expect(tokenMasked(safe)).toBe('drey_rp_••••abcd');
		const used = sanitizeToken(token({ last_used_at: '2026-12-22T07:12:00Z' }));
		expect(used.last_used_at).toBe('2026-12-22T07:12:00Z');
		expect(activeTokens([token(), token({ id: 'revoked', revoked_at: CREATED_AT })]).map((t) => t.id)).toEqual([
			'token-1'
		]);
		expect(canDeleteRepository(0)).toBe(true);
		expect(canDeleteRepository(1)).toBe(false);
		expect(
			isDeleteConfirmBlocked({ matches: true, busy: false, loadingCascade: false, linkedBackupCount: 0 })
		).toBe(false);
		expect(
			isDeleteConfirmBlocked({ matches: true, busy: false, loadingCascade: false, linkedBackupCount: 2 })
		).toBe(true);
		expect(
			isDeleteConfirmBlocked({ matches: false, busy: false, loadingCascade: false, linkedBackupCount: 0 })
		).toBe(true);
	});

	it('builds init paths, suggestions and embedded credential detection', () => {
		expect(defaultInitLocation('/var/lib/drey/restic-repos/', 'prod')).toBe(
			'/var/lib/drey/restic-repos/prod'
		);
		expect(defaultInitLocation('', 'prod')).toBe('');
		expect(suggestRepositoryNameFromPath('/mnt/backup/existing/')).toBe('existing');
		expect(locationHasEmbeddedCredentials('rest:https://user:pass@host/repo')).toBe(true);
		expect(locationHasEmbeddedCredentials('rest:https://host/repo')).toBe(false);
	});

	it('generates 20-character strong passwords with mixed character classes', () => {
		const first = generateStrongPassword();
		const second = generateStrongPassword();
		expect(first).toHaveLength(20);
		expect(second).toHaveLength(20);
		expect(first).not.toBe(second);
		expect(first).toMatch(/[A-Z]/);
		expect(first).toMatch(/[a-z]/);
		expect(first).toMatch(/[0-9]/);
		expect(first).toMatch(/[!@#$%^&*\-_+=]/);
		expect(generateStrongPassword(12)).toHaveLength(12);
	});

	it('maps request payloads for Local and REST repositories', () => {
		const local = toCreateRepositoryRequest(draft({ name: '  local  ', managedBy: 'ui' }));
		expect(local).toEqual({
			name: 'local',
			type: 'local',
			location: '/srv/restic/prod',
			origin: 'init',
			password: 'repo-secret-value',
			managed_by: 'ui'
		});
		expect('rest_auth_enabled' in local).toBe(false);

		const rest = toCreateRepositoryRequest(
			draft({
				type: 'rest',
				location: 'rest:https://backup.example/rest/prod/',
				restAuthEnabled: true,
				restUsername: ' drey-sync ',
				restPassword: 'auth-secret'
			})
		);
		expect(rest).toMatchObject({
			type: 'rest',
			rest_auth_enabled: true,
			rest_username: 'drey-sync',
			rest_password: 'auth-secret'
		});
	});

	it('omits local location on PATCH and omits blank passwords to keep existing secrets', () => {
		const localUpdate = toUpdateRepositoryRequest(
			draft({
				name: 'prod-renamed',
				location: '/srv/restic/changed',
				password: '',
				confirmPassword: '',
				restAuthEnabled: true,
				restPassword: 'should-not-send'
			})
		);
		expect(localUpdate).toEqual({ name: 'prod-renamed', managed_by: 'ui' });
		expect('location' in localUpdate).toBe(false);
		expect('password' in localUpdate).toBe(false);

		const restUpdate = toUpdateRepositoryRequest(
			draft({
				type: 'rest',
				name: 'rest-prod',
				location: 'rest:https://backup.example/rest/prod/',
				password: '',
				confirmPassword: '',
				restAuthEnabled: true,
				restUsername: 'drey-sync',
				restPassword: ''
			})
		);
		expect(restUpdate).toMatchObject({
			name: 'rest-prod',
			location: 'rest:https://backup.example/rest/prod/',
			rest_auth_enabled: true,
			rest_username: 'drey-sync'
		});
		expect('rest_password' in restUpdate).toBe(false);
		expect('password' in restUpdate).toBe(false);
	});

	it('generates read-only canonical YAML with flat REST auth and masked password placeholders', () => {
		const yaml = repositoryToCanonicalYaml(
			draft({
				name: 'rest-prod',
				type: 'rest',
				location: 'rest:https://backup.example/rest/prod/',
				restAuthEnabled: true,
				restUsername: 'drey-sync',
				restPassword: 'secret-auth',
				password: 'secret-repo',
				confirmPassword: 'secret-repo'
			})
		);
		expect(yaml).toBe(
			[
				'version: 1',
				'repositories:',
				'  - name: rest-prod',
				'    type: rest',
				'    location: rest:https://backup.example/rest/prod/',
				'    password: "REPLACE_WITH_PASSWORD"',
				'    rest_auth_enabled: true',
				'    rest_username: drey-sync',
				'    rest_password: "REPLACE_WITH_PASSWORD"',
				''
			].join('\n')
		);
		expect(yaml).not.toMatch(/^\s+auth:/m);
		expect(yaml).not.toContain('secret-auth');
		expect(yaml).not.toContain('secret-repo');

		const local = repositoryToCanonicalYaml(
			draft({
				name: 'local-vault',
				type: 'local',
				location: '/srv/restic/local-vault',
				restAuthEnabled: true,
				restUsername: 'ignored-user'
			})
		);
		expect(local).toBe(
			[
				'version: 1',
				'repositories:',
				'  - name: local-vault',
				'    type: local',
				'    location: /srv/restic/local-vault',
				'    password: "REPLACE_WITH_PASSWORD"',
				''
			].join('\n')
		);
		expect(local).not.toContain('rest_');
		expect(local).not.toMatch(/^\s+auth:/m);

		const restDisabled = repositoryToCanonicalYaml(
			draft({
				name: 'rest-open',
				type: 'rest',
				location: 'rest:https://backup.example/rest/open/',
				restAuthEnabled: false,
				restUsername: 'ignored-user'
			})
		);
		expect(restDisabled).toBe(
			[
				'version: 1',
				'repositories:',
				'  - name: rest-open',
				'    type: rest',
				'    location: rest:https://backup.example/rest/open/',
				'    password: "REPLACE_WITH_PASSWORD"',
				''
			].join('\n')
		);
		expect(restDisabled).not.toContain('rest_');
		expect(restDisabled).not.toMatch(/^\s+auth:/m);
	});

	it('builds the restic CLI snippet with all required environment variables', () => {
		const snippet = resticCliSnippet('local-vault', 'drey_rp_fulltoken', 'https://drey.example');
		expect(snippet).toContain('RESTIC_REPOSITORY="rest:https://drey.example/rest/local-vault/"');
		expect(snippet).toContain('RESTIC_REST_USERNAME="drey"');
		expect(snippet).toContain('RESTIC_REST_PASSWORD="drey_rp_fulltoken"');
		expect(snippet).toContain('RESTIC_PASSWORD="<your-repo-password>"');
	});

	it('derives delete cascade from active tokens and repository grants only', () => {
		const cascade = deriveDeleteCascade(
			[
				token({ id: 't1', repo_id: 'repo-1', name: 'laptop' }),
				token({ id: 't2', repo_id: 'repo-1', name: 'old', revoked_at: CREATED_AT }),
				token({ id: 't3', repo_id: 'repo-2', name: 'other-repo' })
			],
			[
				{ id: 'g1', agent_id: 'a1', agent_name: 'edge-agent', repo_id: 'repo-1', permission: 'append_only' },
				{ id: 'g2', agent_id: 'a2', agent_name: 'other-agent', repo_id: 'repo-2', permission: 'full' }
			],
			'repo-1'
		);
		expect(cascade.tokens.map((t) => t.id)).toEqual(['t1']);
		expect(cascade.grants.map((g) => g.id)).toEqual(['g1']);
		expect(cascadeTokenNames(cascade)).toEqual(['laptop']);
		expect(cascadeGrantNames(cascade)).toEqual(['edge-agent']);
		expect(deriveDeleteCascade([], []).tokens).toEqual([]);
	});

	it('detects draft dirtiness and status labels', () => {
		const initial = draft();
		expect(isRepositoryDraftDirty(initial, draft())).toBe(false);
		expect(isRepositoryDraftDirty({ ...initial, name: 'changed' }, initial)).toBe(true);
		expect(isRepositoryDraftDirty({ ...initial, restPassword: 'x' }, initial)).toBe(true);
		expect(repositoryLastStatusLabelKey('healthy')).toBe('repositories.status.healthy');
		expect(repositoryLastStatusLabelKey('unreachable')).toBe('repositories.status.unreachable');
		expect(repositoryLastStatusLabelKey('never_checked')).toBe('repositories.status.neverChecked');
	});
});

describe('repository draft validation', () => {
	const repos = [{ id: 'other', name: 'local-vault' }];

	it('validates names, locations and embedded credentials', () => {
		expect(validateRepositoryName('', repos)).toBe('required');
		expect(validateRepositoryName('LOCAL-VAULT', repos)).toBe('duplicate');
		expect(validateRepositoryName('local-vault', repos, 'other')).toBeNull();
		expect(
			validateRepositoryDraft(draft({ name: '', location: '' }), { mode: 'new', repositories: repos }).hint
		).toBe('nameRequired');
		expect(
			validateRepositoryDraft(draft({ name: 'local-vault' }), { mode: 'new', repositories: repos }).hint
		).toBe('nameDuplicate');
		expect(
			validateRepositoryDraft(draft({ location: '' }), { mode: 'new', repositories: repos }).hint
		).toBe('locationRequired');
		expect(
			validateRepositoryDraft(
				draft({ type: 'rest', location: 'rest:https://user:pass@host/repo' }),
				{ mode: 'new', repositories: repos }
			).hint
		).toBe('locationCredentials');
	});

	it('validates REST auth, password confirmation and path preflight gates', () => {
		expect(
			validateRepositoryDraft(
				draft({ type: 'rest', location: 'rest:https://host/repo', restAuthEnabled: true }),
				{ mode: 'new', repositories: repos }
			).hint
		).toBe('authIncomplete');
		expect(
			validateRepositoryDraft(
				draft({ password: '', confirmPassword: '' }),
				{ mode: 'new', repositories: repos }
			).hint
		).toBe('passwordRequired');
		expect(
			validateRepositoryDraft(
				draft({ confirmPassword: 'different' }),
				{ mode: 'new', repositories: repos }
			).hint
		).toBe('passwordMismatch');
		expect(
			validateRepositoryDraft(draft(), {
				mode: 'new',
				repositories: repos,
				path: { loading: true, error: false, result: null }
			}).hint
		).toBe('validating');
		expect(
			validateRepositoryDraft(draft(), {
				mode: 'new',
				repositories: repos,
				path: { loading: false, error: true, result: null }
			}).hint
		).toBe('pathInvalid');
		expect(
			validateRepositoryDraft(draft({ origin: 'attach' }), {
				mode: 'new',
				repositories: repos,
				path: { loading: false, error: false, result: pathResult({ valid_for_attach: false }) }
			}).hint
		).toBe('pathInvalid');
		expect(
			validateRepositoryDraft(draft(), {
				mode: 'new',
				repositories: repos,
				path: { loading: false, error: false, result: pathResult() }
			})
		).toMatchObject({ valid: true, hint: 'ready' });
		expect(isPathValidForOrigin(pathResult(), 'init')).toBe(true);
		expect(isPathValidForOrigin(pathResult(), 'attach')).toBe(false);
		expect(isPathValidForOrigin(null, 'attach')).toBe(true);
		expect(
			validateRepositoryDraft(
				draft({
					name: 'local-vault',
					type: 'rest',
					location: 'rest:https://host/repo',
					restAuthEnabled: true,
					restUsername: 'drey-sync',
					restPassword: 'auth',
					password: '',
					confirmPassword: ''
				}),
				{ mode: 'config', repositories: repos, selfId: 'other' }
			).valid
		).toBe(true);
	});

	it('converts records to editable drafts', () => {
		const record = repository({ rest_auth_enabled: true, rest_username: 'sync' });
		const form = repositoryToDraft(record);
		expect(form).toMatchObject({
			name: 'prod',
			type: 'local',
			location: '/srv/restic/prod',
			customPath: true,
			password: '',
			confirmPassword: '',
			restAuthEnabled: true,
			restUsername: 'sync',
			restPassword: ''
		});
	});
});

describe('Mock Repositories client', () => {
	it('lists repositories instantly with defaults and never plaintext passwords', async () => {
		const api = createMockRepositoriesApi();
		const list = await api.listRepositories();
		expect(list.map((repo) => repo.name)).toContain('local-vault');
		expect(list.every((repo) => repo.password === '***')).toBe(true);
		const rest = list.find((repo) => repo.name === 'rest-server-prod');
		expect(rest?.type).toBe('rest');
		expect(rest?.rest_auth_enabled).toBe(true);
		expect(rest?.rest_username).toBe('drey-sync');
		expect(await api.getDefaultRepoDir()).toBe('/var/lib/drey/restic-repos');
	});

	it('creates, validates, updates and enforces local location lock and 409 delete conflicts', async () => {
		const api = createMockRepositoriesApi();
		const missing = await api.validatePath({ path: '/srv/empty-restic', origin: 'init', type: 'local' });
		expect(missing.state).toBe('restic_repository');
		expect(missing.valid_for_attach).toBe(true);
		const created = await api.createRepository({
			name: 'new-rest',
			type: 'rest',
			location: 'rest:https://backup.example/rest/new/',
			origin: 'init',
			password: 'secret',
			rest_auth_enabled: true,
			rest_username: 'sync',
			rest_password: 'auth-secret'
		});
		expect(created.name).toBe('new-rest');
		expect(created.password).toBe('***');
		expect(created.last_status).toBe('never_checked');
		expect(created.rest_auth_enabled).toBe(true);

		const updated = await api.updateRepository(created.id, { name: 'new-rest-2' });
		expect(updated.name).toBe('new-rest-2');

		const local = (await api.listRepositories()).find((repo) => repo.name === 'local-vault')!;
		await expect(
			api.updateRepository(local.id, { location: '/srv/other-path' })
		).rejects.toMatchObject({ status: 400 });

		await expect(api.deleteRepository(local.id)).rejects.toMatchObject({ status: 409 });
		const scratch = (await api.listRepositories()).find((repo) => repo.name === 'scratch-local-repo')!;
		await expect(api.deleteRepository(scratch.id)).resolves.toBeUndefined();
	});

	it('manages append-only tokens with drey_rp_••••xxxx masks and one-time plaintext', async () => {
		const api = createMockRepositoriesApi();
		const before = await api.listTokens('repo-local-vault');
		expect(before.every((item) => item.append_only)).toBe(true);
		expect(before[0].masked).toMatch(/^drey_rp_••••[A-Za-z0-9]{4}$/);
		expect(before.every((item) => !('token' in item))).toBe(true);

		const created = await api.createToken('repo-local-vault', { name: '  laptop  ' });
		expect(created.token.name).toBe('laptop');
		expect(created.token.append_only).toBe(true);
		expect(created.token.masked).toMatch(/^drey_rp_••••[A-Za-z0-9]{4}$/);
		expect(created.plaintext).toMatch(/^drey_rp_/);
		expect('token' in created.token).toBe(false);
		expect('last_used_at' in created.token).toBe(false);
		expect(created.token.last_used_at).toBeUndefined();

		await api.revokeToken('repo-local-vault', created.token.id);
		const after = await api.listTokens('repo-local-vault');
		const revoked = after.find((item) => item.id === created.token.id);
		expect(revoked?.revoked_at).toBeTruthy();
		expect(activeTokens(after).some((item) => item.id === created.token.id)).toBe(false);
	});

	it('checks integrity, unlocks and appends maintenance logs', async () => {
		const api = createMockRepositoriesApi();
		const before = await api.getMaintenanceLog('repo-local-vault');
		expect(before.available).toBe(true);
		expect(before.content).toContain('restic unlock');

		const run = await api.checkRepository('repo-local-vault');
		expect(run.status).toBe('completed');
		expect(run.exit_code).toBe(0);
		const repo = await api.getRepository('repo-local-vault');
		expect(repo.last_status).toBe('healthy');
		expect(repo.last_checked_at).toBeTruthy();
		const afterCheck = await api.getMaintenanceLog('repo-local-vault');
		expect(afterCheck.content).toContain('restic check --read-data-subset=10%');

		const unlock = await api.unlockRepository('repo-local-vault');
		expect(unlock.exit_code).toBe(0);
		const afterUnlock = await api.getMaintenanceLog('repo-local-vault');
		expect(afterUnlock.content).toContain('Stale locks removed');
		const grants = await api.listGrants('repo-local-vault');
		expect(grants.some((grant) => grant.agent_name === 'edge-agent')).toBe(true);
	});

	it('updates repository reactive state without storing secrets', async () => {
		const api = createMockRepositoriesApi();
		const state = createRepositoriesState();
		await loadRepositories(state, api);
		expect(state.loading).toBe(false);
		expect(state.repositories[0].password).toBe('***');
		expect(selectedRepository(state)).toBeTruthy();

		const created = await createRepository(
			state,
			api,
			draft({ name: 'state-created', location: '/srv/new-repo' })
		);
		expect(created?.name).toBe('state-created');
		expect(state.selectedId).toBe(created?.id);
		expect(JSON.stringify(state)).not.toContain('repo-secret-value');

		const updated = await updateRepository(state, api, draft({ name: 'state-renamed' }), created!.id);
		expect(updated?.name).toBe('state-renamed');

		const before = state.tokens.length;
		const tokenCreated = await createToken(state, api, { name: 'state-token' });
		expect(tokenCreated?.plaintext).toMatch(/^drey_rp_/);
		expect(state.tokens).toHaveLength(before + 1);
		expect(JSON.stringify(state)).not.toContain(tokenCreated?.plaintext ?? 'never');
		const revoked = await revokeToken(state, api, tokenCreated!.token.id);
		expect(revoked).toBe(true);
		expect(state.tokens.find((item) => item.id === tokenCreated!.token.id)?.revoked_at).toBeTruthy();

		await selectRepository(state, api, 'repo-rest-prod');
		expect(state.selectedId).toBe('repo-rest-prod');
		await deleteRepository(state, api, created!.id);
		expect(state.repositories.some((item) => item.id === created!.id)).toBe(false);
	});
});

describe('Repositories UI source contracts', () => {
	it('renders a zero-probe 4-column list with unreachable accent and YAML affordances', () => {
		expect(repositoriesPageSource).toContain('createRepositoriesApi');
		expect(repositoriesPageSource).toContain('repositories.list.colRepository');
		expect(repositoriesPageSource).toContain('repositories.list.colBackend');
		expect(repositoriesPageSource).toContain('repositories.list.colUsed');
		expect(repositoriesPageSource).toContain('repositories.list.colLastStatus');
		expect(repositoriesPageSource).toContain('inset 3px 0 0 #e11d48');
		expect(repositoriesPageSource).toContain('repositories.list.cachedTooltip');
		expect(repositoriesPageSource).toContain('EntityYamlDialog');
		expect(repositoriesPageSource).toContain('kind="repos"');
		expect(repositoriesPageSource).toContain('Import YAML');
		expect(repositoriesPageSource).toContain('View YAML');
		expect(repositoriesPageSource).toContain('Edit YAML');
		expect(repositoriesPageSource).not.toContain('aria-label="Import YAML"');
		expect(repositoriesPageSource).not.toContain('title="View YAML"');
		expect(repositoriesPageSource).not.toContain('aria-label={`View YAML');
		expect(repositoriesPageSource).not.toContain('DetachConfirmDialog');
		expect(repositoriesPageSource).not.toContain('repositories.list.detach');
		expect(repositoriesPageSource).toContain('gitManagedTitle');
		expect(repositoriesPageSource).not.toContain('checkRepository');
		expect(repositoriesPageSource).not.toContain('listTokens');
		expect(repositoriesPageSource).not.toContain('listGrants');
		expect(repositoriesPageSource).not.toContain('{repo.id}');
	});

	it('implements the detail header layout A, unreachable banner, logs and inline tokens', () => {
		expect(repositoryDetailSource).toContain('repositories.detail.check');
		expect(repositoryDetailSource).toContain('checkRepository(repository.id');
		expect(repositoryDetailSource).toContain('repositories.detail.checkTooltip');
		expect(repositoryDetailSource).toContain('unlockOpen');
		expect(repositoryDetailSource).toContain('unlockRepository');
		expect(repositoryDetailSource).toContain('repositories.detail.unreachableBannerTitle');
		expect(repositoryDetailSource).toContain('sanitizeMessage');
		expect(repositoryDetailSource).toContain('repositories.detail.maintenanceTitle');
		expect(repositoryDetailSource).toContain('getMaintenanceLog');
		expect(repositoryDetailSource).toContain('copyLog');
		expect(repositoryDetailSource).toContain('RepositoryTokensCard');
		expect(repositoryDetailSource).toContain('isLocal');
		expect(repositoryDetailSource).toContain('repositories.detail.check');
		expect(repositoryDetailSource).toContain('repositories.detail.unlock');
		expect(repositoryDetailSource).toContain('repositories.detail.config');
		expect(repositoryDetailSource).not.toContain('DeleteRepositoryDialog');
		expect(repositoryDetailSource).not.toContain('repositories.detail.delete');
		expect(repositoryDetailSource).not.toContain('openDeleteDialog');
		expect(repositoryDetailSource).toContain('loadSeq');
		expect(repositoryDetailSource).toContain('logSeq');
		expect(repositoryDetailSource).toContain('copyTextToClipboard');
		expect(repositoryDetailSource).toContain('{#snippet child({ props })}');
		expect(repositoryDetailSource).toContain('repositories.detail.passwordConfigured');
		expect(repositoryDetailSource).not.toContain('{repository.id}');
	});

	it('implements inline local Access Tokens with fixed append-only, reveal snippet and last-token warning', () => {
		expect(repositoryTokensSource).toContain('activeTokens');
		expect(repositoryTokensSource).toContain('append-only');
		expect(repositoryTokensSource).toContain('repositories.tokens.restActive');
		expect(repositoryTokensSource).toContain('repositories.tokens.restClosed');
		expect(repositoryTokensSource).toContain('last_used_at');
		expect(repositoryTokensSource).toContain('repositories.tokens.never');
		expect(repositoryTokensSource).toContain('resticCliSnippet');
		expect(repositoryTokensSource).toContain('repositories.tokens.reveal.warning');
		expect(repositoryTokensSource).toContain('repositories.tokens.reveal.snippetTitle');
		expect(repositoryTokensSource).toContain('createToken(repository.id, { name })');
		expect(repositoryTokensSource).not.toContain('appendOnly');
		expect(repositoryTokensSource).not.toContain('append_only: false');
		expect(repositoryTokensSource).toContain('RevokeTokenDialog');
		expect(repositoryTokensSource).toContain('lastActiveRevoke');
		expect(repositoryTokensSource).toContain('repositories.tokens.gitopsNote');
	});

	it('blocks repository deletion when backups still reference it', () => {
		expect(canDeleteRepository(0)).toBe(true);
		expect(canDeleteRepository(1)).toBe(false);
		expect(repositoryEditorSource).toContain('disabled={deleteBusy || usedBy.length > 0}');
		expect(repositoryEditorSource).toContain('repositories.config.danger.usedTip');
		expect(repositoryEditorSource).toContain('canDeleteRepository(usedBy.length)');
		expect(repositoryDetailSource).not.toContain('repositories.detail.delete');
		expect(deleteRepositoryDialogSource).toContain('linkedBackups.length > 0');
		expect(deleteRepositoryDialogSource).toContain('if (confirmDisabled) return;');
	});

	it('implements the GitHub-style delete dialog with dynamic amber cascade warning', () => {
		expect(deleteRepositoryDialogSource).toContain('tokens');
		expect(deleteRepositoryDialogSource).toContain('grants');
		expect(deleteRepositoryDialogSource).toContain('cascadeTokenNames');
		expect(deleteRepositoryDialogSource).toContain('cascadeGrantNames');
		expect(deleteRepositoryDialogSource).toContain('repositories.delete.cascadeTitle');
		expect(deleteRepositoryDialogSource).toContain('repositories.delete.cascadeTokens');
		expect(deleteRepositoryDialogSource).toContain('repositories.delete.cascadeGrants');
		expect(deleteRepositoryDialogSource).toContain('typed === repositoryName');
		expect(deleteRepositoryDialogSource).toContain('border-amber-300');
		expect(deleteRepositoryDialogSource).toContain('repositories.delete.linkedBackups');
		expect(deleteRepositoryDialogSource).toContain('linkedBackups.length > 0');
		expect(deleteRepositoryDialogSource).toContain('confirmDisabled');
		expect(deleteRepositoryDialogSource).toContain('if (confirmDisabled) return;');
	});

	it('warns before revoking the last active token', () => {
		expect(revokeTokenDialogSource).toContain('isLastActive');
		expect(revokeTokenDialogSource).toContain('repositories.revoke.lastWarning');
		expect(revokeTokenDialogSource).toContain('AlertDialog.Root');
	});

	it('implements New/Config split layout, locked Local location and REST Basic Auth', () => {
		expect(repositoryEditorSource).toContain('createRepositoriesApi');
		expect(repositoryEditorSource).toContain('xl:grid-cols-[minmax(0,1fr)_390px]');
		expect(repositoryEditorSource).toContain('Select.Item value="local"');
		expect(repositoryEditorSource).toContain('Select.Item value="rest"');
		expect(repositoryEditorSource).not.toContain('rclone');
		expect(repositoryEditorSource).toContain('defaultInitLocation');
		expect(repositoryEditorSource).toContain('customPath');
		expect(repositoryEditorSource).toContain('api.validatePath');
		expect(repositoryEditorSource).toContain('suggested_name');
		expect(repositoryEditorSource).toContain('nameTouched');
		expect(repositoryEditorSource).toContain('generateStrongPassword(20)');
		expect(repositoryEditorSource).toContain('repositories.config.generatePassword');
		expect(repositoryEditorSource).toContain('copyPassword');
		expect(repositoryEditorSource).toContain('showRepoPwd');
		expect(repositoryEditorSource).toContain('restAuthEnabled');
		expect(repositoryEditorSource).toContain('restUsername');
		expect(repositoryEditorSource).toContain('restPassword');
		expect(repositoryEditorSource).toContain('repositories.config.hintLocalLocked');
		expect(repositoryEditorSource).toContain('locationDisabled');
		expect(repositoryEditorSource).toContain('repositoryToCanonicalYaml');
		expect(repositoryEditorSource).toContain('repositories.config.yaml.maskNotice');
		expect(repositoryEditorSource).toContain('beforeNavigate');
		expect(repositoryEditorSource).toContain('leaveDialogOpen');
		expect(repositoryEditorSource).toContain('repositories.config.unsaved.title');
		expect(repositoryEditorSource).toContain('repositories.config.gitopsBanner');
		expect(repositoryEditorSource).toContain('DeleteRepositoryDialog');
		expect(repositoryEditorSource).toContain('disabled={deleteBusy || usedBy.length > 0}');
		expect(repositoryEditorSource).toContain('repositories.config.danger.usedTip');
		expect(repositoryEditorSource).toContain('canDeleteRepository(usedBy.length)');
		expect(repositoryEditorSource).toContain('for="repo-name-inp"');
		expect(repositoryEditorSource).toContain('id="repo-name-inp"');
		expect(repositoryEditorSource).toContain('copyTextToClipboard');
		expect(repositoryEditorSource).toContain('linkedBackups');
		expect(repositoryEditorSource).not.toContain('type="number"');
		expect(repositoryEditorSource).not.toContain('Sheet');
	});

	it('provides a centralized clipboard helper with execCommand fallback', async () => {
		const writeText = vi.fn(async () => undefined);
		vi.stubGlobal('navigator', { clipboard: { writeText } });
		await expect(copyTextToClipboard('hello')).resolves.toBe(true);
		expect(writeText).toHaveBeenCalledWith('hello');
		expect(await copyTextToClipboard('')).toBe(false);

		const execCommand = vi.fn(() => true);
		const remove = vi.fn();
		const appendChild = vi.fn();
		vi.stubGlobal('navigator', {});
		vi.stubGlobal('document', {
			createElement: () => ({
				value: '',
				style: {},
				setAttribute: vi.fn(),
				select: vi.fn(),
				setSelectionRange: vi.fn(),
				remove
			}),
			body: { appendChild },
			execCommand
		});
		await expect(copyTextToClipboard('fallback')).resolves.toBe(true);
		expect(execCommand).toHaveBeenCalledWith('copy');
		expect(remove).toHaveBeenCalled();

		execCommand.mockReturnValueOnce(false);
		await expect(copyTextToClipboard('fallback-fail')).resolves.toBe(false);

		vi.stubGlobal('navigator', {});
		vi.stubGlobal('document', undefined);
		await expect(copyTextToClipboard('no-dom')).resolves.toBe(false);
		vi.unstubAllGlobals();
	});
});
