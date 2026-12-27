import { describe, expect, it, vi } from 'vitest';
import agentsPageSource from '../src/routes/agents/+page.svelte?raw';
import agentDetailPageSource from '../src/routes/agents/[id]/+page.svelte?raw';
import createAgentDialogSource from '../src/routes/agents/CreateAgentDialog.svelte?raw';
import deleteAgentDialogSource from '../src/routes/agents/DeleteAgentDialog.svelte?raw';
import revokeAgentDialogSource from '../src/routes/agents/RevokeAgentDialog.svelte?raw';
import agentStatusPillSource from '../src/routes/agents/AgentStatusPill.svelte?raw';
import agentsFlowSource from '../src/lib/agents/flow.ts?raw';
import {
	AGENT_NAME_ERROR_KEYS,
	APPEND_ONLY_PERMISSION,
	agentCliCommand,
	agentDeleteBlockInfo,
	agentDockerCommand,
	agentHostSummary,
	agentName,
	agentNameErrorMessage,
	agentStartupCommand,
	agentStatusKind,
	agentStatusMeta,
	agentTokenMask,
	boundBackupDisplayStatus,
	createAgent,
	createAgentsState,
	deleteAgent,
	deleteGrant,
	grantPermissionLabel,
	grantableRepositories,
	hasMissingSourcePaths,
	isAgentDeleteBlocked,
	loadAgentDetail,
	loadAgents,
	loadGrants,
	normalizePermission,
	normalizeServerOrigin,
	revokeAgent,
	sanitizeAgent,
	sanitizeAgentDetail,
	saveGrant,
	selectedGrant,
	sourceMissingPaths,
	validateAgentName,
	type Agent,
	type AgentApi,
	type AgentDetail,
	type AgentGrant
} from '../src/lib/agents/flow';
import { i18n } from '../src/lib/i18n/index.svelte';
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
const SEEN_AT = '2026-01-02T04:00:00Z';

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
		last_seen_at: SEEN_AT,
		granted_repo_count: 0,
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function agentDetail(overrides: Partial<AgentDetail> = {}): AgentDetail {
	const base = agent();
	return {
		...base,
		bound_sources: [],
		bound_backups: [],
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
		getAgent: vi.fn(async (id: string) => agentDetail({ ...agent(), id })),
		listRepositories: vi.fn(async () => [repository()]),
		createAgent: vi.fn(async (input) => {
			const created = agent({
				id: 'agent-2',
				name: input.name,
				online: false,
				last_seen_at: undefined,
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
	it('maps revoked, online, waiting and offline states', () => {
		expect(agentStatusKind({ online: true, last_seen_at: SEEN_AT })).toBe('online');
		expect(agentStatusMeta({ online: true, last_seen_at: SEEN_AT })).toMatchObject({
			kind: 'online',
			labelKey: 'agents.status.online'
		});
		expect(agentStatusKind({ online: false, last_seen_at: SEEN_AT })).toBe('offline');
		expect(agentStatusMeta({ online: false, last_seen_at: SEEN_AT })).toMatchObject({
			kind: 'offline',
			labelKey: 'agents.status.offline'
		});
		expect(agentStatusKind({ online: false })).toBe('waiting');
		expect(agentStatusMeta({ online: false })).toMatchObject({
			kind: 'waiting',
			labelKey: 'agents.status.waiting'
		});
		expect(agentStatusKind({ online: false, revoked_at: CREATED_AT, last_seen_at: SEEN_AT })).toBe(
			'revoked'
		);
		expect(
			agentStatusMeta({ online: false, revoked_at: CREATED_AT, last_seen_at: SEEN_AT })
		).toMatchObject({ kind: 'revoked', labelKey: 'agents.status.revoked', tone: 'revoked' });
	});

	it('masks tokens in the unified drey_ag_••••xxxx form', () => {
		expect(agentTokenMask(agent())).toBe('drey_ag_••••abc1');
		expect(agentTokenMask({ masked: '', token_prefix: 'drey_ag_9f2a' })).toBe(
			'drey_ag_••••9f2a'
		);
		expect(agentTokenMask({ masked: '…', token_prefix: '' })).toBe('drey_ag_••••');
	});

	it('validates unique lowercase agent names', () => {
		const existing = [agent({ id: 'a1', name: 'pve-01' })];
		expect(validateAgentName('', existing)).toBe('required');
		expect(validateAgentName('   ', existing)).toBe('required');
		expect(validateAgentName('PVE-01', existing)).toBe('invalid');
		expect(validateAgentName('-bad', existing)).toBe('invalid');
		expect(validateAgentName('bad name', existing)).toBe('invalid');
		expect(validateAgentName('PVE-01', existing.map((a) => ({ ...a, name: 'other' })))).toBe(
			'invalid'
		);
		expect(validateAgentName('pve-01', existing)).toBe('duplicate');
		expect(validateAgentName('PVE-01', existing.map((a) => ({ ...a, name: 'pve-01' })))).toBe(
			'invalid'
		);
		expect(validateAgentName('pve-01', existing, 'a1')).toBe('ok');
		expect(validateAgentName('edge_02', existing)).toBe('ok');
		expect(validateAgentName('edge-02', existing)).toBe('ok');
	});

	it('builds host summaries', () => {
		expect(agentHostSummary(agent())).toBe('nas.local · linux/amd64 · 0.1.0');
		expect(agentHostSummary(agent({ hostname: '', os: '', arch: '', version: '' }))).toBe(
			'No host information yet'
		);
	});

	it('generates CLI and Docker commands with env-only secrets and root server URL', () => {
		const token = 'drey_ag_plaintext_once';
		const cli = agentCliCommand('https://drey.example.com/', token);
		expect(cli).toContain(`export DREY_AGENT_TOKEN='${token}'`);
		expect(cli).toContain("export DREY_SERVER_URL='https://drey.example.com'");
		expect(cli).toContain('\ndrey-agent');
		expect(cli).not.toContain('--token');
		expect(cli).not.toContain('--server');
		expect(cli).not.toContain('/api/v1/agents/ws');

		const docker = agentDockerCommand('https://drey.example.com/', token);
		expect(docker).toContain(`-e DREY_AGENT_TOKEN='${token}'`);
		expect(docker).toContain("-e DREY_SERVER_URL='https://drey.example.com'");
		expect(docker).toContain('-v /path/to/backup:/data:ro');
		expect(docker).toContain('ghcr.io/haiquand/drey-agent:latest');
		expect(docker).not.toContain('--token');
		expect(docker).not.toContain('--server');
		expect(docker).not.toContain('/api/v1/agents/ws');

		expect(agentStartupCommand('http://127.0.0.1:8080/', token)).toBe(cli.replace(
			'https://drey.example.com',
			'http://127.0.0.1:8080'
		));
		expect(agentStartupCommand('http://127.0.0.1:8080/', token, 'docker')).toContain(
			"ghcr.io/haiquand/drey-agent:latest"
		);
		expect(agentCliCommand('', token)).toContain('<drey-server-url>');
	});

	it('normalizes the site root and strips an accidentally appended WS path', () => {
		expect(normalizeServerOrigin(' https://drey.example.com/ ')).toBe('https://drey.example.com');
		expect(normalizeServerOrigin('https://drey.example.com/base/api/v1/agents/ws/')).toBe(
			'https://drey.example.com/base'
		);
	});

	it('locks all grant helpers to append_only', () => {
		expect(APPEND_ONLY_PERMISSION).toBe('append_only');
		expect(normalizePermission('full')).toBe('append_only');
		expect(normalizePermission('append_only')).toBe('append_only');
		expect(grantPermissionLabel('full')).toBe('append_only');
		expect(grantPermissionLabel('append_only')).toBe('append_only');
		expect(selectedGrant([grant()], 'repo-1', 'agent-1')?.id).toBe('grant-1');
	});

	it('only lists real Local and REST Server repositories for grants', () => {
		const repos = [
			repository({ id: 'r-local', name: 'local', type: 'local' }),
			repository({ id: 'r-rest', name: 'rest', type: 'rest' }),
			repository({ id: 'r-s3', name: 's3', type: 's3' }),
			repository({ id: 'r-upper', name: 'LOCAL', type: 'LOCAL' })
		];
		const names = grantableRepositories(repos).map((repo) => repo.name);
		expect(names).toEqual(['local', 'LOCAL', 'rest']);
		expect(names.some((name) => name.toLowerCase().includes('s3'))).toBe(false);
	});

	it('maps bound backup statuses to shared display statuses', () => {
		expect(boundBackupDisplayStatus('running')).toBe('running');
		expect(boundBackupDisplayStatus('completed')).toBe('success');
		expect(boundBackupDisplayStatus('completed_with_warnings')).toBe('warning');
		expect(boundBackupDisplayStatus('warning')).toBe('warning');
		expect(boundBackupDisplayStatus('failed')).toBe('failed');
		expect(boundBackupDisplayStatus('interrupted')).toBe('interrupted');
		expect(boundBackupDisplayStatus('canceled')).toBe('canceled');
		expect(boundBackupDisplayStatus('paused')).toBe('paused');
		expect(boundBackupDisplayStatus('never_run')).toBe('idle');
		expect(boundBackupDisplayStatus(undefined)).toBe('idle');
	});

	it('exposes advisory missing_paths from bound sources', () => {
		expect(sourceMissingPaths(null)).toEqual([]);
		expect(sourceMissingPaths({})).toEqual([]);
		expect(sourceMissingPaths({ missing_paths: null })).toEqual([]);
		expect(sourceMissingPaths({ missing_paths: ['/a', '', ' /b '] })).toEqual(['/a', ' /b ']);
		expect(hasMissingSourcePaths({ missing_paths: ['/missing'] })).toBe(true);
		expect(hasMissingSourcePaths({ missing_paths: [] })).toBe(false);
	});

	it('extracts delete-block reference counts and names', () => {
		expect(isAgentDeleteBlocked(null)).toBe(false);
		expect(agentDeleteBlockInfo(null)).toEqual({
			sourceCount: 0,
			backupCount: 0,
			total: 0,
			sourceNames: [],
			backupNames: []
		});
		const detail = agentDetail({
			bound_sources: [{ id: 's1', name: 'daily', path_count: 3 }],
			bound_backups: [
				{ id: 'b1', name: 'nightly', last_status: 'completed' },
				{ id: 'b2', name: 'weekly', last_status: 'failed' }
			]
		});
		expect(isAgentDeleteBlocked(detail)).toBe(true);
		expect(agentDeleteBlockInfo(detail)).toEqual({
			sourceCount: 1,
			backupCount: 2,
			total: 3,
			sourceNames: ['daily'],
			backupNames: ['nightly', 'weekly']
		});
	});
});

describe('run node labels', () => {
	it('resolves remote agent names and falls back to Local (Server)', () => {
		expect(runNodeName([agent()], 'agent-1')).toBe('nas-backup');
		expect(runNodeName([agent()], undefined)).toBe('Local (Server)');
		expect(runNodeName([], 'deleted-agent')).toBe('deleted-agent');
	});
});

describe('agent privacy helpers', () => {
	it('never stores or exposes the plaintext token in sanitized state', () => {
		const raw = agent({ token: 'drey_ag_plaintext_once' });
		const safe = sanitizeAgent(raw);
		expect(safe.token).toBeUndefined();
		expect(JSON.stringify(safe)).not.toContain('drey_ag_plaintext_once');

		const detail = sanitizeAgentDetail(
			agentDetail({
				bound_sources: null as unknown as AgentDetail['bound_sources'],
				bound_backups: undefined as unknown as AgentDetail['bound_backups']
			})
		);
		expect(detail.bound_sources).toEqual([]);
		expect(detail.bound_backups).toEqual([]);
	});

	it('resolves agent names', () => {
		expect(agentName([agent()], 'agent-1')).toBe('nas-backup');
		expect(agentName([agent()], undefined)).toBe('Local (Server)');
		expect(agentName([], 'missing')).toBe('missing');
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

	it('loads bound details for revoked agents so list quick-delete can be blocked', async () => {
		const api = createFakeApi();
		const revoked = agent({
			id: 'agent-rev',
			name: 'revoked-agent',
			online: false,
			revoked_at: CREATED_AT
		});
		vi.mocked(api.listAgents).mockResolvedValueOnce([agent(), revoked]);
		vi.mocked(api.getAgent).mockResolvedValueOnce(
			agentDetail({
				...revoked,
				bound_sources: [{ id: 's1', name: 'src-a', path_count: 2 }],
				bound_backups: [{ id: 'b1', name: 'bk-a', last_status: 'completed' }]
			})
		);
		const state = createAgentsState();
		await loadAgents(state, api);
		expect(api.getAgent).toHaveBeenCalledWith('agent-rev');
		expect(isAgentDeleteBlocked(state.details['agent-rev'])).toBe(true);
		expect(agentDeleteBlockInfo(state.details['agent-rev']).sourceNames).toEqual(['src-a']);
		expect(agentDeleteBlockInfo(state.details['agent-rev']).backupNames).toEqual(['bk-a']);
	});

	it('keeps revoked prefetch uncommitted until bound details settle', async () => {
		const api = createFakeApi();
		const revoked = agent({
			id: 'agent-rev',
			name: 'revoked-agent',
			online: false,
			revoked_at: CREATED_AT
		});
		vi.mocked(api.listAgents).mockResolvedValueOnce([revoked]);
		const detail = deferred<AgentDetail>();
		vi.mocked(api.getAgent).mockReturnValueOnce(detail.promise);
		const state = createAgentsState();
		const loading = loadAgents(state, api);
		await Promise.resolve();
		await Promise.resolve();
		// No list committed while detail prefetch is pending, so the quick
		// Delete button can never flash actionable before bound details arrive.
		expect(state.loading).toBe(true);
		expect(state.agents).toEqual([]);
		expect(state.details).toEqual({});
		detail.resolve(
			agentDetail({
				...revoked,
				bound_sources: [{ id: 's1', name: 'src-a', path_count: 2 }]
			})
		);
		await loading;
		expect(state.loading).toBe(false);
		expect(state.agents.map((item) => item.id)).toEqual(['agent-rev']);
		expect(isAgentDeleteBlocked(state.details['agent-rev'])).toBe(true);
	});

	it('loads one agent detail with repositories and grants', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		const detail = await loadAgentDetail(state, api, 'agent-1');
		expect(detail?.id).toBe('agent-1');
		expect(state.details['agent-1']?.id).toBe('agent-1');
		expect(state.repositories.map((item) => item.name)).toEqual(['prod']);
		expect(state.grantsAgentId).toBe('agent-1');
		expect(state.grants).toHaveLength(1);
		expect(state.detailLoading).toBe(false);
		expect(state.detailError).toBeNull();
	});

	it('marks detail as not found on 404', async () => {
		const api = createFakeApi();
		vi.mocked(api.getAgent).mockRejectedValueOnce(
			Object.assign(new Error('resource not found'), { status: 404 })
		);
		const state = createAgentsState();
		expect(await loadAgentDetail(state, api, 'missing')).toBeNull();
		expect(state.detailNotFound).toBe(true);
		expect(state.detailError).toBeNull();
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

	it('resolves empty, invalid and duplicate validation codes through i18n', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);
		const previousLocale = i18n.locale;

		try {
			i18n.locale = 'en';
			expect(AGENT_NAME_ERROR_KEYS).toEqual({
				required: 'agents.validation.nameRequired',
				invalid: 'agents.validation.nameInvalid',
				duplicate: 'agents.validation.nameDuplicate'
			});
			expect(await createAgent(state, api, '  ')).toBeNull();
			expect(state.error).toBe('Agent name is required.');
			expect(await createAgent(state, api, 'Bad Name')).toBeNull();
			expect(state.error).toBe(
				'Agent name may only contain lowercase letters, digits, hyphens and underscores.'
			);
			expect(await createAgent(state, api, 'nas-backup')).toBeNull();
			expect(state.error).toBe('Agent name "nas-backup" is already in use.');
			expect(api.createAgent).not.toHaveBeenCalled();

			i18n.locale = 'zh-CN';
			expect(await createAgent(state, api, '  ')).toBeNull();
			expect(state.error).toBe('请填写 Agent 名称。');
			expect(await createAgent(state, api, 'Bad Name')).toBeNull();
			expect(state.error).toBe('Agent 名称仅允许小写字母、数字、连字符与下划线。');
			expect(await createAgent(state, api, 'nas-backup')).toBeNull();
			expect(state.error).toBe('Agent 名称「nas-backup」已被使用。');
			expect(state.error).not.toMatch(/Agent name/);
			expect(agentNameErrorMessage('required', '', 'en')).toBe('Agent name is required.');
		} finally {
			i18n.locale = previousLocale;
		}
	});

	it('loads, saves and deletes grants while keeping the granted count in sync', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		await loadGrants(state, api, 'agent-1');
		expect(state.grants).toHaveLength(1);
		expect(state.agents[0].granted_repo_count).toBe(0);

		// Even legacy callers passing full are forced to append_only.
		await saveGrant(state, api, 'agent-1', 'repo-1', 'full');
		expect(api.upsertGrant).toHaveBeenCalledWith('agent-1', 'repo-1', 'append_only');
		expect(state.grants[0].permission).toBe('append_only');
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

		const saved = await saveGrant(state, api, 'agent-1', 'repo-2');
		expect(saved?.repo_id).toBe('repo-2');
		expect(saved?.permission).toBe('append_only');
		expect(state.grants.map((item) => item.repo_id)).toEqual(['repo-2']);
		expect(state.agents[0].granted_repo_count).toBe(1);
		expect(state.grantsLoading).toBe(false);

		// The older load resolves with stale data and must be ignored entirely.
		slow.resolve([
			grant({ id: 'stale-grant', agent_id: 'agent-1', repo_id: 'repo-1', permission: 'append_only' })
		]);
		await loading;

		expect(state.grants.map((item) => item.repo_id)).toEqual(['repo-2']);
		expect(state.grants[0].permission).toBe('append_only');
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
			grant({ id: 'stale-grant', agent_id: 'agent-1', repo_id: 'repo-1', permission: 'append_only' })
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
			grant({ id: 'grant-3', agent_id: 'agent-2', repo_id: 'repo-3' })
		);

		await saveGrant(state, api, 'agent-2', 'repo-3');

		expect(state.agents.find((item) => item.id === 'agent-2')?.granted_repo_count).toBe(5);
		expect(state.grants.map((item) => item.id)).toEqual(['grant-1', 'grant-2']);
	});

	it('revokes and deletes agents and surfaces 409 binding conflicts with names', async () => {
		const api = createFakeApi();
		const state = createAgentsState();
		await loadAgents(state, api);

		expect(await revokeAgent(state, api, 'agent-1')).toBe(true);
		expect(state.agents[0].revoked_at).toBe(CREATED_AT);

		vi.mocked(api.deleteAgent).mockRejectedValueOnce(
			Object.assign(
				new Error(
					'store: conflict: agent "nas-backup" is still bound to sources: src-a; backups: bk-a'
				),
				{ status: 409 }
			)
		);
		const failed = await deleteAgent(state, api, 'agent-1');
		expect(failed.ok).toBe(false);
		expect(failed.conflict).toBe(true);
		expect(failed.error).toContain('src-a');
		expect(failed.error).toContain('bk-a');
		expect(state.agents).toHaveLength(1);

		vi.mocked(api.deleteAgent).mockResolvedValueOnce(undefined);
		const deleted = await deleteAgent(state, api, 'agent-1');
		expect(deleted).toEqual({ ok: true, conflict: false, error: null });
		expect(state.agents).toHaveLength(0);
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
			iexcludes: [],
			exclude_files: [],
			exclude_caches: false,
			exclude_if_present: [],
			exclude_larger_than: '',
			one_file_system: false,
			host: '',
			compression: 'auto',
			skip_if_unchanged: false,
			limit_upload: 0,
			limit_download: 0,
			read_concurrency: 0,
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
	it('uses only shared ui primitives and never persists tokens in browser storage', () => {
		for (const source of [
			agentsPageSource,
			agentDetailPageSource,
			createAgentDialogSource,
			deleteAgentDialogSource,
			revokeAgentDialogSource,
			agentStatusPillSource
		]) {
			expect(source).not.toMatch(/\$lib\/components\/(Alert|Badge|Button|Card|Dialog|Input)\.svelte/);
			expect(source).not.toContain('localStorage');
			expect(source).not.toContain('Sheet');
		}
		expect(agentsPageSource).toContain('CreateAgentDialog');
		expect(agentsPageSource).toContain('DeleteAgentDialog');
		expect(agentsPageSource).toContain('$lib/components/ui/');
		expect(agentsPageSource).toContain('preferences.');
		expect(agentsPageSource).toContain('setInterval');
		expect(agentsPageSource).toContain('clearInterval');
		expect(agentsPageSource).toContain('30_000');
		expect(agentsPageSource).toContain('new Date(now)');
		expect(agentDetailPageSource).toContain('hasMissingSourcePaths');
		expect(agentDetailPageSource).toContain('agents.bound.missingPathsHint');
		expect(agentDetailPageSource).toContain('RevokeAgentDialog');
		expect(agentDetailPageSource).toContain('DeleteAgentDialog');
		expect(agentDetailPageSource).toContain('$lib/components/ui/');
		expect(agentDetailPageSource).toContain('append_only');
		expect(agentDetailPageSource).toContain('detail.bound_sources');
		expect(agentDetailPageSource).toContain('detail.bound_backups');
		expect(agentDetailPageSource).toContain('BackupStatusBadge');
		expect(agentDetailPageSource).not.toContain('new Intl.DateTimeFormat');
		expect(agentDetailPageSource).not.toContain('toLocaleString');
		expect(agentsFlowSource).not.toContain('localStorage');
		expect(agentsFlowSource).toContain('createLatestRequestGuard');
		expect(agentsFlowSource).toContain('APPEND_ONLY_PERMISSION');
		expect(agentsFlowSource).not.toContain("'full'");
		expect(agentsFlowSource).not.toContain('Agent name is required.');
		expect(agentsFlowSource).not.toContain('is already in use.');
		expect(agentsFlowSource).toContain('agentNameErrorMessage');
	});

	it('renders a two-step reveal dialog with CLI/Docker commands and close guard', () => {
		expect(createAgentDialogSource).toContain('validateAgentName');
		expect(createAgentDialogSource).toContain('agentCliCommand');
		expect(createAgentDialogSource).toContain('agentDockerCommand');
		expect(createAgentDialogSource).toContain('copyTextToClipboard');
		expect(createAgentDialogSource).toContain('guardOpen');
		expect(createAgentDialogSource).toContain('agentTokenMask');
		expect(createAgentDialogSource).not.toContain('--token');
		expect(createAgentDialogSource).not.toContain('--server');
		expect(deleteAgentDialogSource).toContain('confirmText === agentName');
		expect(deleteAgentDialogSource).toContain('untrack');
		expect(revokeAgentDialogSource).toContain('agents.revoke.title');
	});
});
