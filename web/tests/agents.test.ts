import { describe, expect, it, vi } from 'vitest';
import agentsPageSource from '../src/routes/agents/+page.svelte?raw';
import createAgentDialogSource from '../src/routes/agents/CreateAgentDialog.svelte?raw';
import agentGrantsDialogSource from '../src/routes/agents/AgentGrantsDialog.svelte?raw';
import agentsFlowSource from '../src/lib/agents/flow.ts?raw';
import {
	agentHostSummary,
	agentName,
	agentStartupCommand,
	agentStatusMeta,
	createAgent,
	createAgentsState,
	deleteAgent,
	deleteGrant,
	grantPermissionLabel,
	loadAgents,
	loadGrants,
	revokeAgent,
	sanitizeAgent,
	saveGrant,
	selectedGrant,
	type Agent,
	type AgentApi,
	type AgentGrant
} from '../src/lib/agents/flow';
import { runNodeName } from '../src/lib/runs/flow';
import {
	buildBackupPayload,
	backupToForm,
	emptyBackupForm,
	updateBackup,
	createBackupsState,
	type Backup,
	type BackupApi,
	type Repository
} from '../src/lib/backups/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function agent(overrides: Partial<Agent> = {}): Agent {
	return {
		id: 'agent-1',
		name: 'nas-backup',
		token_prefix: 'drey_ag_abc1',
		token_fingerprint: 'abcdef0123456789',
		masked: 'drey_ag_abc1…',
		hostname: 'nas.local',
		os: 'linux',
		arch: 'amd64',
		version: '0.1.0',
		online: false,
		granted_repo_count: 0,
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function repository(overrides: Partial<Repository> = {}): Repository {
	return {
		id: 'repo-1',
		name: 'prod',
		type: 'local',
		location: '/srv/restic/prod',
		managed_by: 'ui',
		origin: 'init',
		password: '***',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function grant(overrides: Partial<AgentGrant> = {}): AgentGrant {
	return {
		id: 'grant-1',
		agent_id: 'agent-1',
		repo_id: 'repo-1',
		permission: 'append_only',
		created_at: CREATED_AT,
		...overrides
	};
}

function createFakeApi(): AgentApi {
	let agents = [agent()];
	let grants = [grant()];
	return {
		listAgents: vi.fn(async () => agents.map((item) => ({ ...item }))),
		listRepositories: vi.fn(async () => [repository()]),
		createAgent: vi.fn(async (input) => {
			const created = agent({
				id: 'agent-2',
				name: input.name,
				online: false,
				token: 'drey_ag_plaintext_once'
			});
			agents = [...agents, created];
			return { agent: created, token: 'drey_ag_plaintext_once' };
		}),
		revokeAgent: vi.fn(async (id) => {
			const revoked = agent({ id, name: 'nas-backup', online: false, revoked_at: CREATED_AT });
			agents = agents.map((item) => (item.id === id ? revoked : item));
			return revoked;
		}),
		deleteAgent: vi.fn(async (id) => {
			agents = agents.filter((item) => item.id !== id);
		}),
		listGrants: vi.fn(async () => grants.map((item) => ({ ...item }))),
		upsertGrant: vi.fn(async (agentId, repoId, permission) => {
			const saved = grant({
				id: `grant-${repoId}`,
				agent_id: agentId,
				repo_id: repoId,
				permission
			});
			grants = [...grants.filter((item) => !(item.agent_id === agentId && item.repo_id === repoId)), saved];
			return saved;
		}),
		deleteGrant: vi.fn(async (agentId, repoId) => {
			grants = grants.filter((item) => !(item.agent_id === agentId && item.repo_id === repoId));
		})
	};
}

describe('agent presentation helpers', () => {
	it('maps revoked, online and offline states to badges', () => {
		expect(agentStatusMeta({ online: true })).toEqual({ label: 'Online', variant: 'success' });
		expect(agentStatusMeta({ online: false })).toEqual({ label: 'Offline', variant: 'muted' });
		expect(agentStatusMeta({ online: false, revoked_at: CREATED_AT })).toEqual({
			label: 'Revoked',
			variant: 'danger'
		});
	});

	it('builds host summaries and startup commands', () => {
		expect(agentHostSummary(agent())).toBe('nas.local · linux/amd64 · 0.1.0');
		expect(agentHostSummary(agent({ hostname: '', os: '', arch: '', version: '' }))).toBe(
			'No host information yet'
		);
		expect(agentStartupCommand('http://127.0.0.1:8080/', 'drey_ag_token')).toBe(
			'drey-agent --server http://127.0.0.1:8080 --token drey_ag_token'
		);
		expect(agentStartupCommand('', 'drey_ag_token')).toContain('<drey-server-url>');
	});

	it('never stores or exposes the plaintext token in sanitized state', () => {
		const raw = agent({ token: 'drey_ag_plaintext_once' });
		const safe = sanitizeAgent(raw);
		expect(safe.token).toBeUndefined();
		expect(JSON.stringify(safe)).not.toContain('drey_ag_plaintext_once');
	});

	it('resolves agent names and grant labels', () => {
		expect(agentName([agent()], 'agent-1')).toBe('nas-backup');
		expect(agentName([agent()], undefined)).toBe('Local (Server)');
		expect(agentName([], 'missing')).toBe('missing');
		expect(grantPermissionLabel('full')).toBe('Full');
		expect(grantPermissionLabel('append_only')).toBe('Append only');
		expect(selectedGrant([grant()], 'repo-1', 'agent-1')?.id).toBe('grant-1');
	});
});

describe('run node labels', () => {
	it('resolves remote agent names and falls back to Local (Server)', () => {
		expect(runNodeName([agent()], 'agent-1')).toBe('nas-backup');
		expect(runNodeName([agent()], undefined)).toBe('Local (Server)');
		expect(runNodeName([], 'deleted-agent')).toBe('deleted-agent');
	});
});


function deferred<T>(): {
	promise: Promise<T>;
	resolve: (value: T) => void;
	reject: (reason?: unknown) => void;
} {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

describe('agents state flow', () => {
	it('loads agents and repositories sorted by name', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);
		expect(state.loading).toBe(false);
		expect(state.error).toBeNull();
		expect(state.agents.map((item) => item.name)).toEqual(['nas-backup']);
		expect(state.repositories.map((item) => item.name)).toEqual(['prod']);
	});

	it('creates an agent and returns the one-time token separately from state', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		const created = await createAgent(state, api, '  edge-node  ');
		expect(created?.token).toBe('drey_ag_plaintext_once');
		expect(created?.agent.name).toBe('edge-node');
		expect(JSON.stringify(state.agents)).not.toContain('drey_ag_plaintext_once');
		expect(state.agents.map((item) => item.name)).toEqual(['edge-node', 'nas-backup']);
	});

	it('rejects an empty agent name before calling the API', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		const result = await createAgent(state, api, '  ');
		expect(result).toBeNull();
		expect(state.error).toBe('Agent name is required.');
		expect(api.createAgent).not.toHaveBeenCalled();
	});

	it('loads, saves and deletes grants while keeping the granted count in sync', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		await loadGrants(state, api, 'agent-1');
		expect(state.grants).toHaveLength(1);
		expect(state.agents[0].granted_repo_count).toBe(0);

		await saveGrant(state, api, 'agent-1', 'repo-1', 'full');
		expect(api.upsertGrant).toHaveBeenCalledWith('agent-1', 'repo-1', 'full');
		expect(state.grants[0].permission).toBe('full');
		expect(state.agents[0].granted_repo_count).toBe(1);

		const deleted = await deleteGrant(state, api, 'agent-1', 'repo-1');
		expect(deleted).toBe(true);
		expect(state.grants).toHaveLength(0);
		expect(state.agents[0].granted_repo_count).toBe(0);
	});

	it('clears stale grants when switching agents and when the new load fails', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);
		await loadGrants(state, api, 'agent-1');
		expect(state.grants.map((item) => item.agent_id)).toEqual(['agent-1']);

		const pending = deferred<AgentGrant[]>();
		vi.mocked(api.listGrants).mockImplementationOnce(() => pending.promise);
		const switching = loadGrants(state, api, 'agent-2');

		expect(state.grantsAgentId).toBe('agent-2');
		expect(state.grants).toEqual([]);
		expect(state.grantsLoading).toBe(true);

		pending.reject(new Error('grants unavailable'));
		await switching;

		expect(state.grantsAgentId).toBe('agent-2');
		expect(state.grants).toEqual([]);
		expect(state.grantsError).toBe('grants unavailable');
		expect(state.grantsLoading).toBe(false);
	});

	it('does not let a slow previous grants response overwrite the latest agent', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		const slowA = deferred<AgentGrant[]>();
		const fastB = deferred<AgentGrant[]>();
		vi.mocked(api.listGrants)
			.mockImplementationOnce(() => slowA.promise)
			.mockImplementationOnce(() => fastB.promise);

		const loadA = loadGrants(state, api, 'agent-a');
		const loadB = loadGrants(state, api, 'agent-b');

		fastB.resolve([grant({ id: 'grant-b', agent_id: 'agent-b', repo_id: 'repo-2' })]);
		await loadB;
		expect(state.grantsAgentId).toBe('agent-b');
		expect(state.grants.map((item) => item.id)).toEqual(['grant-b']);
		expect(state.grantsLoading).toBe(false);

		slowA.resolve([grant({ id: 'grant-a', agent_id: 'agent-a', repo_id: 'repo-1' })]);
		await loadA;

		expect(state.grantsAgentId).toBe('agent-b');
		expect(state.grants.map((item) => item.id)).toEqual(['grant-b']);
		expect(state.grantsLoading).toBe(false);
	});

	it('ignores a stale failed grants request after a newer agent succeeds', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		const slowA = deferred<AgentGrant[]>();
		const fastB = deferred<AgentGrant[]>();
		vi.mocked(api.listGrants)
			.mockImplementationOnce(() => slowA.promise)
			.mockImplementationOnce(() => fastB.promise);

		const loadA = loadGrants(state, api, 'agent-a');
		const loadB = loadGrants(state, api, 'agent-b');
		fastB.resolve([grant({ id: 'grant-b', agent_id: 'agent-b', repo_id: 'repo-2' })]);
		await loadB;

		slowA.reject(new Error('stale failure'));
		await loadA;

		expect(state.grants.map((item) => item.id)).toEqual(['grant-b']);
		expect(state.grantsError).toBeNull();
		expect(state.grantsLoading).toBe(false);
	});

	it('prevents a slow grants load from overwriting a completed saveGrant', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		const slow = deferred<AgentGrant[]>();
		vi.mocked(api.listGrants).mockImplementationOnce(() => slow.promise);
		const loading = loadGrants(state, api, 'agent-1');
		expect(state.grantsLoading).toBe(true);

		const saved = await saveGrant(state, api, 'agent-1', 'repo-2', 'full');
		expect(saved?.repo_id).toBe('repo-2');
		expect(state.grants.map((item) => item.repo_id)).toEqual(['repo-2']);
		expect(state.agents[0].granted_repo_count).toBe(1);
		expect(state.grantsLoading).toBe(false);

		// The older load resolves with stale data and must be ignored entirely.
		slow.resolve([
			grant({ id: 'stale-grant', agent_id: 'agent-1', repo_id: 'repo-1', permission: 'append_only' })
		]);
		await loading;

		expect(state.grants.map((item) => item.repo_id)).toEqual(['repo-2']);
		expect(state.grants[0].permission).toBe('full');
		expect(state.agents[0].granted_repo_count).toBe(1);
		expect(state.grantsLoading).toBe(false);
	});

	it('prevents a slow grants load from resurrecting a deleted grant', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);
		await loadGrants(state, api, 'agent-1');
		state.agents[0].granted_repo_count = 1;

		const slow = deferred<AgentGrant[]>();
		vi.mocked(api.listGrants).mockImplementationOnce(() => slow.promise);
		const loading = loadGrants(state, api, 'agent-1');
		expect(state.grantsLoading).toBe(true);

		expect(await deleteGrant(state, api, 'agent-1', 'repo-1')).toBe(true);
		expect(state.grants).toEqual([]);
		expect(state.agents[0].granted_repo_count).toBe(0);
		expect(state.grantsLoading).toBe(false);

		slow.resolve([
			grant({ id: 'stale-grant', agent_id: 'agent-1', repo_id: 'repo-1', permission: 'full' })
		]);
		await loading;

		expect(state.grants).toEqual([]);
		expect(state.agents[0].granted_repo_count).toBe(0);
		expect(state.grantsLoading).toBe(false);
	});

	it('recomputes granted_repo_count only from grants of the active agent', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		state.agents = [
			agent({ id: 'agent-1', name: 'one' }),
			agent({ id: 'agent-2', name: 'two', granted_repo_count: 5 })
		];
		state.grantsAgentId = 'agent-1';
		state.grants = [
			grant({ id: 'grant-1', agent_id: 'agent-1', repo_id: 'repo-1' }),
			grant({ id: 'grant-2', agent_id: 'agent-2', repo_id: 'repo-2' })
		];
		vi.mocked(api.upsertGrant).mockResolvedValueOnce(
			grant({ id: 'grant-3', agent_id: 'agent-2', repo_id: 'repo-3', permission: 'full' })
		);

		await saveGrant(state, api, 'agent-2', 'repo-3', 'full');

		expect(state.agents.find((item) => item.id === 'agent-2')?.granted_repo_count).toBe(5);
		expect(state.grants.map((item) => item.id)).toEqual(['grant-1', 'grant-2']);
	});

	it('revokes and deletes agents and surfaces delete conflicts', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		expect(await revokeAgent(state, api, 'agent-1')).toBe(true);
		expect(state.agents[0].revoked_at).toBe(CREATED_AT);

		vi.mocked(api.deleteAgent).mockRejectedValueOnce(
			new Error('store: conflict: agent "agent-1" is bound to 1 backup(s)')
		);
		expect(await deleteAgent(state, api, 'agent-1')).toBe(false);
		expect(state.error).toContain('bound to 1 backup(s)');
		expect(state.agents).toHaveLength(1);
	});
});

describe('remote backup payload mapping', () => {
	it('builds a remote payload with manual absolute paths and no local source', () => {
		const result = buildBackupPayload({
			...emptyBackupForm('repo-1', 'UTC', 'source-1'),
			name: 'remote-home',
			agentId: 'agent-1',
			remotePaths: '/home/user/documents\n/data/photos',
			tags: 'remote, nightly',
			schedule: { enabled: true, cronExpr: '0 2 * * *', timezone: 'UTC', overlapPolicy: 'skip' }
		});
		expect(result).toEqual({
			ok: true,
			payload: {
				name: 'remote-home',
				repo_id: 'repo-1',
				source_id: '',
				agent_id: 'agent-1',
				sources: ['/home/user/documents', '/data/photos'],
				tags: ['remote', 'nightly'],
				retention: {},
				schedule: {
					enabled: true,
					cron_expr: '0 2 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			}
		});
	});

	it('validates remote paths without touching local sources', () => {
		expect(
			buildBackupPayload({
				...emptyBackupForm('repo-1'),
				name: 'remote',
				agentId: 'agent-1',
				remotePaths: '  '
			})
		).toEqual({ ok: false, error: 'Enter at least one remote source path.' });
		expect(
			buildBackupPayload({
				...emptyBackupForm('repo-1'),
				name: 'remote',
				agentId: 'agent-1',
				remotePaths: 'relative/path'
			})
		).toEqual({ ok: false, error: 'Remote source paths must be absolute paths.' });
		expect(
			buildBackupPayload({
				...emptyBackupForm('repo-1'),
				name: 'remote',
				agentId: 'agent-1',
				remotePaths: '/data/../etc'
			})
		).toEqual({ ok: false, error: 'Remote source paths must not contain ".." segments.' });
	});

	it('prefills remote paths when editing and clears agent_id when switching to local', async () => {
		const remoteBackup = {
			id: 'backup-remote',
			name: 'remote',
			repo_id: 'repo-1',
			agent_id: 'agent-1',
			managed_by: 'ui',
			sources: ['/remote/a', '/remote/b'],
			excludes: [],
			tags: [],
			retention: {},
			last_run_status: 'never_run',
			last_snapshot_id: '',
			last_snapshot_size: 0,
			created_at: CREATED_AT,
			updated_at: CREATED_AT
		} satisfies Backup;
		const mapped = backupToForm(remoteBackup);
		expect(mapped.agentId).toBe('agent-1');
		expect(mapped.remotePaths).toBe('/remote/a\n/remote/b');

		const calls: unknown[] = [];
		const api: BackupApi = {
			listRepositories: vi.fn(async () => [repository()]),
			listSources: vi.fn(async () => []),
			listAgents: vi.fn(async () => []),
			listBackups: vi.fn(async () => []),
			createBackup: vi.fn(async () => remoteBackup),
			updateBackup: vi.fn(async (id, input) => {
				calls.push({ id, input });
				return remoteBackup;
			}),
			deleteBackup: vi.fn(async () => undefined),
			startBackup: vi.fn(async () => {
				throw new Error('not used');
			})
		};
		const state = createBackupsState();
		await updateBackup(state, api, 'backup-remote', {
			...emptyBackupForm('repo-1', 'UTC', 'source-1'),
			name: 'local-again',
			schedule: { enabled: true, cronExpr: '0 2 * * *', timezone: 'UTC', overlapPolicy: 'skip' }
		});
		expect(calls).toEqual([
			{
				id: 'backup-remote',
				input: expect.objectContaining({
					name: 'local-again',
					source_id: 'source-1',
					agent_id: ''
				})
			}
		]);
	});
});

describe('agents UI source contracts', () => {
	it('never persists tokens in localStorage and safely handles clipboard probes', () => {
		expect(agentsPageSource).toContain('CreateAgentDialog');
		expect(agentsPageSource).toContain('AgentGrantsDialog');
		expect(createAgentDialogSource).toContain('CodeBlock');
		expect(createAgentDialogSource).toContain('agentStartupCommand');
		expect(createAgentDialogSource).toContain('shown once');
		expect(createAgentDialogSource).not.toContain('localStorage');
		expect(agentsFlowSource).not.toContain('localStorage');
		expect(agentsFlowSource).toContain('createLatestRequestGuard');
		expect(agentGrantsDialogSource).toContain('grant.agent_id === agent?.id');
		expect(agentGrantsDialogSource).toContain('normalizePermission(grant.permission)');
		const clipboardBody = createAgentDialogSource.slice(
			createAgentDialogSource.indexOf('async function copyToken')
		);
		expect(clipboardBody).toMatch(/try\s*\{[\s\S]*clipboard[\s\S]*\}\s*catch/);
	});
});
