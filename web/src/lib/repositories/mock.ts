/**
 * Wave 1B module-local Mock Repositories client.
 *
 * Mirrors the frozen §2.2 contract (REST Basic Auth fields, passive status
 * cache, `last_used_at`, check/unlock, 409 conflicts) and the Repositories
 * Polish V4 prototype content. No plaintext secrets are stored in fixtures.
 */
import {
	DEFAULT_REPO_DIR,
	RepositoryApiError,
	normalizeRepository,
	sanitizeRepository,
	sanitizeToken,
	type AgentGrantRef,
	type CreateRepositoryRequest,
	type RepoBackupRef,
	type RepoToken,
	type Repository,
	type RepositoryApi,
	type RepositoryRunLog,
	type RepositoryRunSummary,
	type RepositoryUnlockResult,
	type TokenCreation,
	type UpdateRepositoryRequest,
	type ValidateRepositoryPathRequest,
	type ValidateRepositoryPathResponse
} from './flow';

const NOW = '2026-12-22T09:30:00Z';

function token(overrides: Partial<RepoToken> & Pick<RepoToken, 'id' | 'repo_id' | 'name'>): RepoToken {
	return {
		prefix: 'drey_rp_',
		fingerprint: `fp-${overrides.id}`,
		masked: 'drey_rp_••••0000',
		append_only: true,
		created_at: NOW,
		last_used_at: null,
		...overrides
	};
}

function repository(
	overrides: Partial<Repository> & Pick<Repository, 'id' | 'name' | 'location'>
): Repository {
	return normalizeRepository({
		type: 'local',
		origin: 'init',
		managed_by: 'ui',
		password: '***',
		created_at: NOW,
		updated_at: NOW,
		rest_auth_enabled: false,
		rest_username: '',
		used_bytes: 0,
		snapshot_count: 0,
		last_status: 'never_checked',
		last_error: '',
		last_checked_at: null,
		...overrides
	});
}

const INITIAL_REPOSITORIES: Repository[] = [
	repository({
		id: 'repo-local-vault',
		name: 'local-vault',
		type: 'local',
		location: `${DEFAULT_REPO_DIR}/local-vault`,
		used_bytes: 45_965_928_448,
		snapshot_count: 42,
		last_status: 'healthy',
		last_checked_at: '2026-12-22T07:30:00Z'
	}),
	repository({
		id: 'repo-rest-prod',
		name: 'rest-server-prod',
		type: 'rest',
		location: 'rest:https://backup.internal:8000/rest/prod-archive/',
		rest_auth_enabled: true,
		rest_username: 'drey-sync',
		used_bytes: 197_912_821_760,
		snapshot_count: 96,
		last_status: 'healthy',
		last_checked_at: '2026-12-22T11:10:00Z'
	}),
	repository({
		id: 'repo-local-usb',
		name: 'local-usb-vault',
		type: 'local',
		origin: 'attach',
		location: '/mnt/usb-backup/drey-offline-archive',
		used_bytes: 1_363_679_789_056,
		snapshot_count: 18,
		last_status: 'unreachable',
		last_error: 'Mount point unavailable',
		last_checked_at: '2026-12-22T02:00:00Z'
	}),
	repository({
		id: 'repo-cli-demo',
		name: 'cli-demo-repo',
		type: 'local',
		location: '/tmp/cli-demo-repo',
		managed_by: 'git:infra',
		used_bytes: 13_529_513_820,
		snapshot_count: 9,
		last_status: 'healthy',
		last_checked_at: '2026-12-21T18:22:00Z'
	}),
	repository({
		id: 'repo-scratch',
		name: 'scratch-local-repo',
		type: 'local',
		location: `${DEFAULT_REPO_DIR}/scratch-local-repo`,
		used_bytes: 0,
		snapshot_count: 0,
		last_status: 'never_checked',
		last_checked_at: null
	})
];

const INITIAL_TOKENS: Record<string, RepoToken[]> = {
	'repo-local-vault': [
		token({
			id: 'tok-1',
			repo_id: 'repo-local-vault',
			name: 'macbook-air-home',
			masked: 'drey_rp_••••8f3a',
			created_at: '2026-11-04T09:12:00Z',
			last_used_at: '2026-12-22T07:12:00Z'
		}),
		token({
			id: 'tok-2',
			repo_id: 'repo-local-vault',
			name: 'qnap-nas-cron',
			masked: 'drey_rp_••••41c9',
			created_at: '2026-12-01T21:40:00Z',
			last_used_at: '2026-12-21T22:40:00Z'
		})
	],
	'repo-rest-prod': [],
	'repo-local-usb': [],
	'repo-cli-demo': [
		token({
			id: 'tok-3',
			repo_id: 'repo-cli-demo',
			name: 'edge-laptop',
			masked: 'drey_rp_••••c02e',
			created_at: '2026-12-10T14:05:00Z',
			last_used_at: '2026-12-17T14:05:00Z'
		})
	],
	'repo-scratch': []
};

const INITIAL_GRANTS: AgentGrantRef[] = [
	{
		id: 'grant-1',
		agent_id: 'agent-edge',
		agent_name: 'edge-agent',
		repo_id: 'repo-local-vault',
		permission: 'append_only'
	},
	{
		id: 'grant-2',
		agent_id: 'agent-qnap',
		agent_name: 'qnap-agent',
		repo_id: 'repo-cli-demo',
		permission: 'full'
	}
];

const INITIAL_BACKUPS: RepoBackupRef[] = [
	{ id: 'bk-home-documents', name: 'home-documents', status: 'success', repo_id: 'repo-local-vault' },
	{ id: 'bk-notes-sync', name: 'notes-sync', status: 'success', repo_id: 'repo-local-vault' },
	{ id: 'bk-system-configs', name: 'system-configs', status: 'success', repo_id: 'repo-rest-prod' },
	{ id: 'bk-media-library', name: 'media-library', status: 'failed', repo_id: 'repo-local-usb' },
	{ id: 'bk-m5-backup', name: 'm5-backup', status: 'warning', repo_id: 'repo-cli-demo' }
];

const INITIAL_LOGS: Record<string, string[]> = {
	'repo-local-vault': [
		'04:50:11 [INFO] Running restic unlock on "local-vault"',
		'04:50:12 [DONE] Repository clean (0 stale locks removed)'
	],
	'repo-rest-prod': [
		'04:27:08 [INFO] Running restic unlock on "rest-server-prod"',
		'04:27:09 [DONE] Repository clean (0 stale locks removed)'
	],
	'repo-local-usb': [
		'02:00:13 [INFO] Accessing repository "local-usb-vault" (/mnt/usb-backup/drey-offline-archive)',
		'02:00:14 [ERR ] Mount point unavailable'
	],
	'repo-cli-demo': [
		'18:22:00 [INFO] Running restic unlock on "cli-demo-repo"',
		'18:22:01 [DONE] Removed 1 stale lock'
	],
	'repo-scratch': []
};

function timestampNow(): string {
	const now = new Date();
	return [now.getHours(), now.getMinutes(), now.getSeconds()]
		.map((part) => String(part).padStart(2, '0'))
		.join(':');
}

function randomBytesString(length: number): string {
	const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789';
	const buffer = new Uint32Array(length);
	if (typeof globalThis.crypto?.getRandomValues === 'function') {
		globalThis.crypto.getRandomValues(buffer);
	} else {
		for (let index = 0; index < length; index += 1) buffer[index] = Math.floor(Math.random() * 0xffffffff);
	}
	return Array.from(buffer, (value) => alphabet[value % alphabet.length]).join('');
}

function cloneRepository(repo: Repository): Repository {
	return sanitizeRepository(normalizeRepository(repo));
}

export function createMockRepositoriesApi(): RepositoryApi {
	let repositories = INITIAL_REPOSITORIES.map((repo) => ({ ...repo }));
	const tokensByRepo = new Map<string, RepoToken[]>(
		Object.entries(INITIAL_TOKENS).map(([repoId, list]) => [repoId, list.map((item) => ({ ...item }))])
	);
	const grants = INITIAL_GRANTS.map((grant) => ({ ...grant }));
	const backups = INITIAL_BACKUPS.map((backup) => ({ ...backup }));
	const logsByRepo = new Map<string, string[]>(
		Object.entries(INITIAL_LOGS).map(([repoId, list]) => [repoId, [...list]])
	);
	let counter = repositories.length;
	let runCounter = 0;
	let tokenCounter = tokensByRepo.get('repo-local-vault')?.length ?? 0;

	function findRepo(id: string): Repository {
		const repo = repositories.find((item) => item.id === id);
		if (!repo) throw new RepositoryApiError('Repository not found.', 404);
		return repo;
	}

	function tokenList(repoId: string): RepoToken[] {
		return tokensByRepo.get(repoId) ?? [];
	}

	function cloneToken(item: RepoToken): RepoToken {
		return sanitizeToken({ ...item });
	}

	return {
		async listRepositories(): Promise<Repository[]> {
			return repositories.map((repo) => cloneRepository(repo));
		},

		async getRepository(id: string): Promise<Repository> {
			return cloneRepository(findRepo(id));
		},

		async getDefaultRepoDir(): Promise<string> {
			return DEFAULT_REPO_DIR;
		},

		async createRepository(input: CreateRepositoryRequest): Promise<Repository> {
			counter += 1;
			const created = repository({
				id: `repo-created-${counter}`,
				name: input.name,
				type: input.type === 'rest' ? 'rest' : 'local',
				location: input.location,
				origin: input.origin === 'attach' ? 'attach' : 'init',
				managed_by: input.managed_by ?? 'ui',
				rest_auth_enabled: input.type === 'rest' ? Boolean(input.rest_auth_enabled) : false,
				rest_username: input.type === 'rest' && input.rest_auth_enabled ? (input.rest_username ?? '') : '',
				created_at: new Date().toISOString(),
				updated_at: new Date().toISOString()
			});
			repositories = [...repositories, created];
			tokensByRepo.set(created.id, []);
			logsByRepo.set(created.id, []);
			return cloneRepository(created);
		},

		async updateRepository(id: string, input: UpdateRepositoryRequest): Promise<Repository> {
			const existing = findRepo(id);
			if (
				existing.type === 'local' &&
				typeof input.location === 'string' &&
				input.location.trim() !== existing.location
			) {
				throw new RepositoryApiError(
					'Local repository location cannot be changed after creation.',
					400
				);
			}
			const updated: Repository = {
				...existing,
				name: input.name ?? existing.name,
				location: existing.type === 'local' ? existing.location : (input.location ?? existing.location),
				managed_by: input.managed_by ?? existing.managed_by,
				rest_auth_enabled:
					existing.type === 'rest' && input.rest_auth_enabled !== undefined
						? input.rest_auth_enabled
						: existing.rest_auth_enabled,
				rest_username:
					existing.type === 'rest' && input.rest_auth_enabled !== undefined
						? input.rest_auth_enabled
							? (input.rest_username ?? existing.rest_username ?? '')
							: ''
						: existing.rest_username,
				updated_at: new Date().toISOString()
			};
			repositories = repositories.map((repo) => (repo.id === id ? updated : repo));
			return cloneRepository(updated);
		},

		async deleteRepository(id: string): Promise<void> {
			findRepo(id);
			const referencing = backups.filter((backup) => backup.repo_id === id);
			if (referencing.length > 0) {
				throw new RepositoryApiError(
					`Repository is still referenced by backups: ${referencing
						.map((backup) => backup.name)
						.join(', ')}`,
					409
				);
			}
			repositories = repositories.filter((repo) => repo.id !== id);
			tokensByRepo.delete(id);
			logsByRepo.delete(id);
		},

		async listTokens(repoId: string): Promise<RepoToken[]> {
			findRepo(repoId);
			return tokenList(repoId).map(cloneToken);
		},

		async createToken(repoId: string, input: { name: string }): Promise<TokenCreation> {
			findRepo(repoId);
			const name = input.name.trim();
			if (!name) throw new RepositoryApiError('Label / device note is required.', 400);
			tokenCounter += 1;
			const body = randomBytesString(28);
			const suffix = body.slice(-4);
			const plaintext = `drey_rp_${body}`;
			const created: RepoToken = token({
				id: `tok-created-${tokenCounter}`,
				repo_id: repoId,
				name,
				masked: `drey_rp_••••${suffix}`,
				fingerprint: `fp-${suffix}`,
				append_only: true,
				created_at: new Date().toISOString(),
				last_used_at: null
			});
			tokensByRepo.set(repoId, [created, ...tokenList(repoId)]);
			return { token: cloneToken(created), plaintext };
		},

		async revokeToken(repoId: string, tokenId: string): Promise<void> {
			findRepo(repoId);
			const list = tokenList(repoId);
			const target = list.find((item) => item.id === tokenId);
			if (!target) throw new RepositoryApiError('Token not found.', 404);
			const revokedAt = new Date().toISOString();
			tokensByRepo.set(
				repoId,
				list.map((item) => (item.id === tokenId ? { ...item, revoked_at: revokedAt } : item))
			);
		},

		async validatePath(input: ValidateRepositoryPathRequest): Promise<ValidateRepositoryPathResponse> {
			const path = (input.path ?? input.location ?? '').trim();
			const origin = input.origin === 'attach' ? 'attach' : 'init';
			const type = input.type ?? 'local';
			if (/error|fail/i.test(path)) {
				throw new RepositoryApiError('Could not validate this path. Check permissions and try again.', 400);
			}
			const base = {
				path,
				type,
				origin,
				exists: false,
				is_directory: false,
				is_empty: false,
				is_restic_repository: false,
				valid: false,
				valid_for_init: false,
				valid_for_attach: false,
				suggested_name: '',
				message: 'path does not exist and is safe for init',
				warning: ''
			};
			const suggested = {
				name: path.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || ''
			};
			const low = path.toLowerCase();
			if (!path) {
				return { ...base, state: 'missing', valid: true, valid_for_init: true, message: 'path is empty' };
			}
			if (/\.(txt|log|iso|conf)$/i.test(path) || low === '/etc/hosts') {
				return {
					...base,
					state: 'not_directory',
					exists: true,
					is_directory: false,
					suggested_name: suggested.name,
					message: 'path exists but is not a directory'
				};
			}
			if (
				(low.includes('restic') && !low.startsWith('/var/lib/drey/restic-repos')) ||
				low.includes('existing') ||
				low.includes('/tmp/cli-demo-repo')
			) {
				return {
					...base,
					state: 'restic_repository',
					exists: true,
					is_directory: true,
					is_restic_repository: true,
					valid: true,
					valid_for_attach: true,
					suggested_name: suggested.name,
					message: 'path is an existing restic repository; use origin=attach to adopt it'
				};
			}
			if (low.includes('nonempty') || low.includes('non-empty')) {
				return {
					...base,
					state: 'non_empty_directory',
					exists: true,
					is_directory: true,
					suggested_name: suggested.name,
					warning: 'directory already contains other files; continuing may affect existing data',
					message: 'Choose an empty directory for init or select an existing restic repository to attach.'
				};
			}
			if (low.includes('empty')) {
				return {
					...base,
					state: 'empty_directory',
					exists: true,
					is_directory: true,
					is_empty: true,
					valid: true,
					valid_for_init: true,
					suggested_name: suggested.name,
					message: 'directory is empty and safe for init'
				};
			}
			return {
				...base,
				state: 'missing',
				valid_for_init: true,
				suggested_name: suggested.name,
				message: origin === 'attach' ? 'path does not exist' : 'path does not exist and is safe for init'
			};
		},

		async checkRepository(repoId: string, subset = '10%'): Promise<RepositoryRunSummary> {
			const repo = findRepo(repoId);
			runCounter += 1;
			const stamp = timestampNow();
			const lines = logsByRepo.get(repoId) ?? [];
			lines.push(
				`${stamp} [INFO] Running restic check --read-data-subset=${subset} on "${repo.name}"`,
				`${stamp} [DONE] No errors were found (subset verified, exit status 0)`
			);
			logsByRepo.set(repoId, lines);
			const now = new Date().toISOString();
			const updated: Repository = {
				...repo,
				last_status: 'healthy',
				last_error: '',
				last_checked_at: now,
				updated_at: now
			};
			repositories = repositories.map((item) => (item.id === repoId ? updated : item));
			return {
				id: `run-check-${runCounter}`,
				status: 'completed',
				exit_code: 0,
				operation: 'check',
				started_at: now,
				finished_at: now,
				cancelable: false
			};
		},

		async unlockRepository(repoId: string, removeAll = false): Promise<RepositoryUnlockResult> {
			const repo = findRepo(repoId);
			const stamp = timestampNow();
			const lines = logsByRepo.get(repoId) ?? [];
			lines.push(
				`${stamp} [INFO] Running restic unlock on "${repo.name}"`,
				`${stamp} [DONE] Stale locks removed (${removeAll ? 'all' : 'stale'} locks, exit status 0)`
			);
			logsByRepo.set(repoId, lines);
			return {
				status: 'ok',
				exit_code: 0,
				output: '0 stale locks removed'
			};
		},

		async getMaintenanceLog(repoId: string): Promise<RepositoryRunLog> {
			findRepo(repoId);
			const content = (logsByRepo.get(repoId) ?? []).join('\n');
			return {
				run_id: '',
				available: content.trim() !== '',
				content,
				size_bytes: content.length
			};
		},

		async listBackups(repoId?: string): Promise<RepoBackupRef[]> {
			return backups
				.filter((backup) => !repoId || backup.repo_id === repoId)
				.map((backup) => ({ ...backup }));
		},

		async listGrants(repoId: string): Promise<AgentGrantRef[]> {
			findRepo(repoId);
			return grants.filter((grant) => grant.repo_id === repoId).map((grant) => ({ ...grant }));
		}
	};
}
