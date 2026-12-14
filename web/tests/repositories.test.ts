import { describe, expect, it, vi } from 'vitest';
import repositoryFormSource from '../src/routes/repositories/RepositoryFormDialog.svelte?raw';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import {
	createRepositoriesState,
	createRepository,
	createToken,
	defaultInitLocation,
	deleteRepository,
	generateStrongPassword,
	loadRepositories,
	revokeToken,
	selectedRepository,
	selectRepository,
	suggestRepositoryNameFromPath,
	toCreateRepositoryRequest,
	updateRepository,
	type RepoToken,
	type Repository,
	type RepositoryApi,
	type RepositoryFormValues
} from '../src/lib/repositories/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function repository(overrides: Partial<Repository> = {}): Repository {
	return {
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
	};
}

function token(overrides: Partial<RepoToken> = {}): RepoToken {
	return {
		id: 'token-1',
		repo_id: 'repo-1',
		name: 'nightly-agent',
		prefix: 'drey_abc',
		fingerprint: 'abc123',
		masked: 'drey_abc…***',
		append_only: false,
		created_at: CREATED_AT,
		...overrides
	};
}

function form(overrides: Partial<RepositoryFormValues> = {}): RepositoryFormValues {
	return {
		name: 'prod',
		type: 'local',
		location: '/srv/restic/prod',
		origin: 'init',
		password: 'repository-secret',
		managedBy: '',
		...overrides
	};
}

function createFakeApi(
	repositories: Repository[] = [],
	tokens: RepoToken[] = []
): RepositoryApi {
	let counter = repositories.length;
	const api: RepositoryApi = {
		listRepositories: vi.fn(async () => repositories.map((item) => ({ ...item }))),
		createRepository: vi.fn(async (input) =>
			repository({
				id: `created-${++counter}`,
				name: input.name,
				type: input.type,
				location: input.location,
				origin: input.origin,
				managed_by: input.managed_by ?? 'ui'
			})
		),
		updateRepository: vi.fn(async (id, input) =>
			repository({
				id,
				name: input.name ?? 'prod',
				location: input.location ?? '/srv/restic/prod',
				managed_by: input.managed_by ?? 'ui'
			})
		),
		deleteRepository: vi.fn(async () => undefined),
		listTokens: vi.fn(async () => tokens.map((item) => ({ ...item }))),
		createToken: vi.fn(async (repoId, input) => {
			const created = token({
				id: `token-created-${++counter}`,
				repo_id: repoId,
				name: input.name,
				append_only: Boolean(input.append_only),
				token: `plaintext-token-${counter}`
			});
			return { token: created, plaintext: created.token ?? '' };
		}),
		revokeToken: vi.fn(async () => undefined),
		validatePath: vi.fn(async (input) => ({
			path: input.path ?? input.location ?? '',
			type: 'local',
			origin: input.origin,
			state: 'restic_repository',
			exists: true,
			is_directory: true,
			is_empty: false,
			is_restic_repository: true,
			valid: input.origin !== 'init',
			valid_for_init: false,
			valid_for_attach: true,
			suggested_name: 'existing',
			message: 'existing restic repository'
		}))
	};
	return api;
}

class MemoryStorage {
	private values = new Map<string, string>();
	get length(): number {
		return this.values.size;
	}
	getItem(key: string): string | null {
		return this.values.get(key) ?? null;
	}
	setItem(key: string, value: string): void {
		this.values.set(key, value);
	}
	removeItem(key: string): void {
		this.values.delete(key);
	}
	clear(): void {
		this.values.clear();
	}
	keys(): string[] {
		return [...this.values.keys()];
	}
}

function installStorage(name: 'localStorage' | 'sessionStorage'): MemoryStorage {
	const storage = new MemoryStorage();
	Object.defineProperty(globalThis, name, { value: storage, configurable: true });
	return storage;
}

describe('repository UX source contracts', () => {
	it('widens the modal and locks init path styling behind the custom-path toggle', () => {
		expect(repositoryFormSource).toContain('maxWidth="max-w-2xl"');
		expect(repositoryFormSource).toContain('defaultInitLocation');
		expect(repositoryFormSource).toContain('Custom path');
		expect(repositoryFormSource).toContain(
			'bg-slate-100 dark:bg-slate-800/60 text-slate-500 cursor-not-allowed select-none'
		);
		expect(repositoryFormSource).toContain('disabled={lockedInitPath}');
		expect(repositoryFormSource).toContain('onValidatePath');
	});

	it('auto-validates attach paths with debounce, blur, cleanup and sequence guard', () => {
		expect(repositoryFormSource).not.toContain('Validate path');
		expect(repositoryFormSource).toContain('VALIDATION_DEBOUNCE_MS = 400');
		expect(repositoryFormSource).toContain('setTimeout');
		expect(repositoryFormSource).toContain('clearTimeout');
		expect(repositoryFormSource).toContain('onDestroy');
		expect(repositoryFormSource).toContain('oninput={handleLocationInput}');
		expect(repositoryFormSource).toContain('onblur={handleLocationBlur}');
		expect(repositoryFormSource).toContain('validationRequestSeq');
		expect(repositoryFormSource).toContain('suggested_name');
		expect(repositoryFormSource).toContain('!name.trim()');
	});

	it('resets pending path validation when Type or Origin changes', () => {
		expect(repositoryFormSource).toContain('function resetPathValidation');
		expect(repositoryFormSource).toContain('onchange={handleTypeChange}');
		expect(repositoryFormSource).toContain('onchange={handleOriginChange}');
		expect(repositoryFormSource).toContain('clearValidationTimer();\n\t\tinvalidatePendingValidation();');
		expect(repositoryFormSource).toContain('validation = null');
		expect(repositoryFormSource).toContain('validationError = null');
		expect(repositoryFormSource).toContain('validating = false');
	});

	it('marks required fields with a red asterisk', () => {
		expect(repositoryFormSource).toContain('text-rose-500');
		expect(repositoryFormSource).toContain('aria-hidden="true">*</span>');
	});

	it('offers password visibility and strong generation without type=number', () => {
		expect(repositoryFormSource).toContain('Generate strong password');
		expect(repositoryFormSource).toContain('showPassword');
		expect(repositoryFormSource).toContain("showPassword ? 'text' : 'password'");
		expect(repositoryFormSource).not.toContain('type="number"');
	});

	it('removes standalone schedules from navigation', () => {
		expect(appShellSource).not.toContain('/schedules');
	});
});

describe('repository init path and password helpers', () => {
	it('builds the locked default init path and suggested attach name', () => {
		expect(defaultInitLocation('/var/lib/drey/restic-repos/', ' prod ')).toBe(
			'/var/lib/drey/restic-repos/prod'
		);
		expect(defaultInitLocation('', 'prod')).toBe('');
		expect(suggestRepositoryNameFromPath('/mnt/backup/existing/')).toBe('existing');
		expect(suggestRepositoryNameFromPath('C:\\backups\\prod')).toBe('prod');
	});

	it('generates a strong password without persisting it', () => {
		const first = generateStrongPassword();
		const second = generateStrongPassword();
		expect(first.length).toBeGreaterThanOrEqual(16);
		expect(first).not.toBe(second);
		expect(first).toMatch(/[A-Za-z0-9]/);
	});
});

describe('repository request mapping', () => {
	it('trims fields and keeps init/attach distinct', () => {
		expect(toCreateRepositoryRequest(form({ name: '  prod  ', location: ' /srv/prod ', origin: 'init' }))).toEqual({
			name: 'prod',
			type: 'local',
			location: '/srv/prod',
			origin: 'init',
			password: 'repository-secret'
		});

		expect(
			toCreateRepositoryRequest(
				form({
					name: 'adopted',
					location: ' /mnt/backup ',
					origin: 'attach',
					managedBy: ' gitops '
				})
			)
		).toEqual({
			name: 'adopted',
			type: 'local',
			location: '/mnt/backup',
			origin: 'attach',
			password: 'repository-secret',
			managed_by: 'gitops'
		});
	});
});

describe('repository list and details', () => {
	it('masks passwords and loads the first repository and its tokens', async () => {
		const api = createFakeApi([repository({ password: 'super-secret' })], [token()]);
		const state = createRepositoriesState();

		await loadRepositories(state, api);

		expect(state.loading).toBe(false);
		expect(state.repositories).toHaveLength(1);
		expect(state.repositories[0].password).toBe('***');
		expect(state.selectedId).toBe('repo-1');
		expect(selectedRepository(state)?.name).toBe('prod');
		expect(state.tokens).toHaveLength(1);
		expect(api.listTokens).toHaveBeenCalledWith('repo-1');
		expect(JSON.stringify(state)).not.toContain('super-secret');
	});

	it('switches the selected repository and refreshes tokens', async () => {
		const api = createFakeApi(
			[repository(), repository({ id: 'repo-2', name: 'archive', origin: 'attach' })],
			[token()]
		);
		const state = createRepositoriesState();
		await loadRepositories(state, api);

		await selectRepository(state, api, 'repo-2');

		expect(state.selectedId).toBe('repo-2');
		expect(selectedRepository(state)?.origin).toBe('attach');
		expect(api.listTokens).toHaveBeenLastCalledWith('repo-2');
	});
});

describe('repository create, edit and delete', () => {
	it('creates a repository with origin=init and never keeps the password', async () => {
		const api = createFakeApi();
		const state = createRepositoriesState();

		const created = await createRepository(
			state,
			api,
			form({ name: ' prod ', location: ' /srv/restic/prod ', origin: 'init', password: 'init-secret' })
		);

		expect(api.createRepository).toHaveBeenCalledWith({
			name: 'prod',
			type: 'local',
			location: '/srv/restic/prod',
			origin: 'init',
			password: 'init-secret'
		});
		expect(created?.id).toBe('created-1');
		expect(state.repositories[0].password).toBe('***');
		expect(state.selectedId).toBe('created-1');
		expect(JSON.stringify(state)).not.toContain('init-secret');
	});

	it('creates a repository with origin=attach', async () => {
		const api = createFakeApi();
		const state = createRepositoriesState();

		await createRepository(
			state,
			api,
			form({
				name: 'adopted',
				location: '/mnt/backup/existing',
				origin: 'attach',
				password: 'existing-secret',
				managedBy: 'gitops'
			})
		);

		expect(api.createRepository).toHaveBeenCalledWith({
			name: 'adopted',
			type: 'local',
			location: '/mnt/backup/existing',
			origin: 'attach',
			password: 'existing-secret',
			managed_by: 'gitops'
		});
	});

	it('edits metadata without sending a blank password', async () => {
		const api = createFakeApi([repository()]);
		const state = createRepositoriesState();
		await loadRepositories(state, api);

		await updateRepository(
			state,
			api,
			form({ name: 'prod-renamed', location: '/srv/restic/new', managedBy: 'ui', password: '' })
		);

		expect(api.updateRepository).toHaveBeenCalledWith('repo-1', {
			name: 'prod-renamed',
			location: '/srv/restic/new',
			managed_by: 'ui'
		});
		expect(state.repositories[0].name).toBe('prod-renamed');
		expect(state.repositories[0].password).toBe('***');
	});

	it('deletes a repository and selects the next one', async () => {
		const api = createFakeApi([
			repository(),
			repository({ id: 'repo-2', name: 'archive', origin: 'attach' })
		]);
		const state = createRepositoriesState();
		await loadRepositories(state, api);

		await deleteRepository(state, api, 'repo-1');

		expect(api.deleteRepository).toHaveBeenCalledWith('repo-1');
		expect(state.repositories.map((item) => item.id)).toEqual(['repo-2']);
		expect(state.selectedId).toBe('repo-2');
		expect(api.listTokens).toHaveBeenLastCalledWith('repo-2');
	});
});

describe('Agent token lifecycle', () => {
	it('creates a token, returns plaintext once and keeps it out of state', async () => {
		const api = createFakeApi([repository()], [token()]);
		const state = createRepositoriesState();
		await loadRepositories(state, api);

		const created = await createToken(state, api, { name: '  agent-two  ', appendOnly: true });

		expect(api.createToken).toHaveBeenCalledWith('repo-1', {
			name: 'agent-two',
			append_only: true
		});
		expect(created?.plaintext).toMatch(/^plaintext-token-/);
		expect(state.tokens[0].name).toBe('agent-two');
		expect(state.tokens[0].append_only).toBe(true);
		expect('token' in state.tokens[0]).toBe(false);
		expect(state.tokens[0].masked).toBe('drey_abc…***');
		expect(JSON.stringify(state)).not.toContain(created?.plaintext ?? 'never');
	});

	it('revokes a token and marks it revoked without exposing a secret', async () => {
		const api = createFakeApi([repository()], [token()]);
		const state = createRepositoriesState();
		await loadRepositories(state, api);

		await revokeToken(state, api, 'token-1');

		expect(api.revokeToken).toHaveBeenCalledWith('repo-1', 'token-1');
		expect(state.tokens[0].revoked_at).toBeTruthy();
		expect('token' in state.tokens[0]).toBe(false);
	});

	it('never persists repository passwords or plaintext tokens in browser storage', async () => {
		const localStorage = installStorage('localStorage');
		const sessionStorage = installStorage('sessionStorage');
		const api = createFakeApi([repository({ password: 'storage-secret' })], [token()]);
		const state = createRepositoriesState();
		await loadRepositories(state, api);
		const created = await createToken(state, api, { name: 'agent', appendOnly: false });
		await revokeToken(state, api, 'token-1');

		expect(created?.plaintext).toBeTruthy();
		expect(localStorage.length).toBe(0);
		expect(sessionStorage.length).toBe(0);
		expect(localStorage.keys()).toEqual([]);
		expect(sessionStorage.keys()).toEqual([]);
	});
});
