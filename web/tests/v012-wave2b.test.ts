import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import backupsListSource from '../src/routes/backups/+page.svelte?raw';
import backupDetailSource from '../src/routes/backups/[id]/+page.svelte?raw';
import repositoriesListSource from '../src/routes/repositories/+page.svelte?raw';
import repositoryDetailSource from '../src/routes/repositories/[id]/+page.svelte?raw';
import repositoryEditorSource from '../src/routes/repositories/RepositoryEditor.svelte?raw';
import sourcesListSource from '../src/routes/sources/+page.svelte?raw';
import sourceDetailSource from '../src/routes/sources/[id]/+page.svelte?raw';
import sourceEditorSource from '../src/routes/sources/SourceEditor.svelte?raw';
import agentsListSource from '../src/routes/agents/+page.svelte?raw';
import agentDetailSource from '../src/routes/agents/[id]/+page.svelte?raw';
import overviewPageSource from '../src/routes/+page.svelte?raw';
import snapshotDetailSource from '../src/routes/snapshots/[repoId]/[snapId]/+page.svelte?raw';
import { isAgentUpdateAvailable, type Agent, type AgentGrant } from '../src/lib/agents/flow';
import { resolveBackupRemoteAgent, resolveGrantCheckState } from '../src/lib/backups/v3/remote';
import { en } from '../src/lib/i18n/en';
import { zhCN } from '../src/lib/i18n/zh-CN';

const NOW = '2026-12-26T00:00:00Z';

function makeAgent(overrides: Partial<Agent> = {}): Agent {
	return {
		id: 'agent-1',
		name: 'pve-vm1',
		token_prefix: 'drey_ag_abcd',
		token_fingerprint: '0123456789abcdef',
		masked: 'drey_ag_••••abcd',
		hostname: 'pve-vm1.local',
		os: 'linux',
		arch: 'amd64',
		version: '0.1.2',
		online: true,
		last_seen_at: NOW,
		granted_repo_count: 0,
		created_at: NOW,
		updated_at: NOW,
		...overrides
	};
}

function makeGrant(overrides: Partial<AgentGrant> = {}): AgentGrant {
	return {
		id: 'grant-1',
		agent_id: 'agent-1',
		repo_id: 'repo-1',
		permission: 'append_only',
		created_at: NOW,
		...overrides
	};
}

describe('v0.1.2 Wave 2B: backups remote inheritance & grant check', () => {
	it('returns none for local sources without agent_id', () => {
		const agents = [makeAgent()];
		expect(resolveBackupRemoteAgent(null, agents)).toEqual({
			agentId: '',
			agent: null,
			agentName: '',
			status: 'none'
		});
		expect(resolveBackupRemoteAgent({}, agents).status).toBe('none');
		expect(resolveBackupRemoteAgent({ agent_id: '   ' }, agents).status).toBe('none');
	});

	it('resolves online, offline, waiting, revoked and unknown remote agents', () => {
		const online = makeAgent({ id: 'a-online', name: 'vm-online', online: true, last_seen_at: NOW });
		const offline = makeAgent({
			id: 'a-offline',
			name: 'vm-offline',
			online: false,
			last_seen_at: NOW
		});
		const waiting = makeAgent({
			id: 'a-waiting',
			name: 'vm-waiting',
			online: false,
			last_seen_at: undefined
		});
		const revoked = makeAgent({
			id: 'a-revoked',
			name: 'vm-revoked',
			online: false,
			revoked_at: NOW,
			last_seen_at: NOW
		});
		const agents = [online, offline, waiting, revoked];

		expect(resolveBackupRemoteAgent({ agent_id: 'a-online' }, agents)).toMatchObject({
			agentId: 'a-online',
			agentName: 'vm-online',
			status: 'online'
		});
		expect(resolveBackupRemoteAgent({ agent_id: 'a-offline' }, agents)).toMatchObject({
			agentId: 'a-offline',
			agentName: 'vm-offline',
			status: 'offline'
		});
		expect(resolveBackupRemoteAgent({ agent_id: 'a-waiting' }, agents)).toMatchObject({
			agentId: 'a-waiting',
			agentName: 'vm-waiting',
			status: 'waiting'
		});
		expect(resolveBackupRemoteAgent({ agent_id: 'a-revoked' }, agents)).toMatchObject({
			agentId: 'a-revoked',
			agentName: 'vm-revoked',
			status: 'revoked'
		});
		expect(resolveBackupRemoteAgent({ agent_id: 'a-missing' }, agents)).toMatchObject({
			agentId: 'a-missing',
			agentName: 'a-missing',
			status: 'unknown',
			agent: null,
			origin: 'source'
		});

		// Legacy inline backup.agent_id fallback when source has no agent_id.
		expect(resolveBackupRemoteAgent(null, agents, 'a-online')).toMatchObject({
			agentId: 'a-online',
			agentName: 'vm-online',
			status: 'online',
			origin: 'backup'
		});
		expect(resolveBackupRemoteAgent({ agent_id: '   ' }, agents, 'a-missing')).toMatchObject({
			agentId: 'a-missing',
			agentName: 'a-missing',
			status: 'unknown',
			agent: null,
			origin: 'backup'
		});
		// Source binding takes precedence over legacy inline backup.agent_id.
		expect(resolveBackupRemoteAgent({ agent_id: 'a-online' }, agents, 'a-offline')).toMatchObject({
			agentId: 'a-online',
			agentName: 'vm-online',
			status: 'online',
			origin: 'source'
		});
	});

	it('evaluates repository grant check states accurately', () => {
		expect(
			resolveGrantCheckState({
				agentId: '',
				repoId: 'repo-1',
				status: 'none',
				grants: [],
				loading: false,
				error: false
			})
		).toBe('not_applicable');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-1',
				status: 'revoked',
				grants: [],
				loading: false,
				error: false
			})
		).toBe('not_applicable');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: '',
				status: 'online',
				grants: [],
				loading: false,
				error: false
			})
		).toBe('not_applicable');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-1',
				status: 'online',
				grants: undefined,
				loading: false,
				error: false,
				agentsUnavailable: true
			})
		).toBe('not_applicable');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-1',
				status: 'online',
				grants: undefined,
				loading: true,
				error: false
			})
		).toBe('loading');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-1',
				status: 'online',
				grants: undefined,
				loading: false,
				error: true
			})
		).toBe('error');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-1',
				status: 'online',
				grants: [makeGrant({ agent_id: 'agent-1', repo_id: 'repo-1' })],
				loading: false,
				error: false
			})
		).toBe('authorized');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-2',
				status: 'offline',
				grants: [makeGrant({ agent_id: 'agent-1', repo_id: 'repo-1' })],
				loading: false,
				error: false
			})
		).toBe('unauthorized');

		expect(
			resolveGrantCheckState({
				agentId: 'agent-1',
				repoId: 'repo-1',
				status: 'waiting',
				grants: [],
				loading: false,
				error: false
			})
		).toBe('unauthorized');
	});

	it('wires read-only execution host hint, unauthorized link, and non-blocking save in BackupEditor', () => {
		expect(backupEditorSource).toContain('backup-execution-host-hint');
		expect(backupEditorSource).toContain('backup-agent-unauthorized-warning');
		expect(backupEditorSource).toContain('backup-agent-offline-hint');
		expect(backupEditorSource).toContain('backup-agent-revoked-warning');
		expect(backupEditorSource).toContain('href={`/agents/${encodeURIComponent(remoteAgent.agentId)}`}');
		expect(backupEditorSource).toContain('loadedBackup.agent_id');
		expect(backupEditorSource).toContain('backups.config.remote.executedByInline');
		// Saving must not be gated by offline, revoked, or unauthorized grant state.
		expect(backupEditorSource).toContain(
			'const canSubmit = $derived(\n\t\teditable && validation.valid && !cronInvalid && !submitting\n\t);'
		);
	});
});

describe('v0.1.2 Wave 2B: agents version update pill', () => {
	it('shows update pill only when both versions are non-empty and differ', () => {
		expect(isAgentUpdateAvailable('0.1.1', '0.1.2')).toBe(true);
		expect(isAgentUpdateAvailable('0.1.2', '0.1.1')).toBe(true);
		expect(isAgentUpdateAvailable(' 0.1.1 ', '0.1.2')).toBe(true);
		expect(isAgentUpdateAvailable('0.1.2', '0.1.2')).toBe(false);
		expect(isAgentUpdateAvailable(' 0.1.2 ', '0.1.2 ')).toBe(false);
		expect(isAgentUpdateAvailable('', '0.1.2')).toBe(false);
		expect(isAgentUpdateAvailable('0.1.1', '')).toBe(false);
		expect(isAgentUpdateAvailable('   ', '0.1.2')).toBe(false);
		expect(isAgentUpdateAvailable(null, '0.1.2')).toBe(false);
		expect(isAgentUpdateAvailable('0.1.1', undefined)).toBe(false);
		expect(isAgentUpdateAvailable('', '')).toBe(false);
	});

	it('renders the update pill on both agents list and detail pages using shared runtimeState', () => {
		expect(agentsListSource).toContain('isAgentUpdateAvailable');
		expect(agentsListSource).toContain('runtimeState.serverVersion');
		expect(agentsListSource).toContain('data-testid="agent-update-pill"');
		expect(agentDetailSource).toContain('isAgentUpdateAvailable');
		expect(agentDetailSource).toContain('runtimeState.serverVersion');
		expect(agentDetailSource).toContain('data-testid="agent-update-pill"');
	});
});

describe('v0.1.2 Wave 2B: runtimeState store & backups v3 state mapping', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://drey.test');
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('loads state once, deduplicates concurrent requests, and resets cleanly', async () => {
		let resolveFetch!: (response: Response) => void;
		const fetchMock = vi.fn(
			() =>
				new Promise<Response>((resolve) => {
					resolveFetch = resolve;
				})
		);
		vi.stubGlobal('fetch', fetchMock);

		const { runtimeState } = await import('../src/lib/runtime-state.svelte');
		runtimeState.reset();
		expect(runtimeState.gitopsOnly).toBe(false);
		expect(runtimeState.serverVersion).toBe('');
		expect(runtimeState.loaded).toBe(false);

		const p1 = runtimeState.ensureLoaded();
		const p2 = runtimeState.ensureLoaded();
		expect(fetchMock).toHaveBeenCalledTimes(1);

		resolveFetch(
			new Response(
				JSON.stringify({
					gitops_only: true,
					version: { component: 'drey-server', version: '0.1.2', go_version: 'go1.27' }
				}),
				{ status: 200, headers: { 'content-type': 'application/json' } }
			)
		);
		await Promise.all([p1, p2]);

		expect(runtimeState.loaded).toBe(true);
		expect(runtimeState.gitopsOnly).toBe(true);
		expect(runtimeState.serverVersion).toBe('0.1.2');

		// Cached subsequent call does not refetch.
		await runtimeState.ensureLoaded();
		expect(fetchMock).toHaveBeenCalledTimes(1);

		// Reset clears state.
		runtimeState.reset();
		expect(runtimeState.loaded).toBe(false);
		expect(runtimeState.gitopsOnly).toBe(false);
		expect(runtimeState.serverVersion).toBe('');
	});

	it('ignores stale in-flight state response after reset and retries after failure', async () => {
		let resolveFirst!: (response: Response) => void;
		const fetchMock = vi
			.fn()
			.mockImplementationOnce(
				() =>
					new Promise<Response>((resolve) => {
						resolveFirst = resolve;
					})
			)
			.mockResolvedValueOnce(new Response('boom', { status: 500 }))
			.mockResolvedValueOnce(
				new Response(
					JSON.stringify({
						gitops_only: false,
						version: { component: 'drey-server', version: '0.2.0', go_version: 'go1.27' }
					}),
					{ status: 200, headers: { 'content-type': 'application/json' } }
				)
			);
		vi.stubGlobal('fetch', fetchMock);

		const { runtimeState } = await import('../src/lib/runtime-state.svelte');
		runtimeState.reset();
		const inflight = runtimeState.load();
		runtimeState.reset();
		resolveFirst(
			new Response(
				JSON.stringify({
					gitops_only: true,
					version: { component: 'drey-server', version: 'stale', go_version: 'go1.27' }
				}),
				{ status: 200, headers: { 'content-type': 'application/json' } }
			)
		);
		await inflight;
		expect(runtimeState.gitopsOnly).toBe(false);
		expect(runtimeState.serverVersion).toBe('');
		expect(runtimeState.loaded).toBe(false);

		// HTTP 500 leaves loaded=false so next call retries.
		await runtimeState.ensureLoaded();
		expect(runtimeState.loaded).toBe(false);
		await runtimeState.ensureLoaded();
		expect(runtimeState.loaded).toBe(true);
		expect(runtimeState.serverVersion).toBe('0.2.0');
	});

	it('rejects stale external syncFromState writes when session epoch changed after reset', async () => {
		const deferred = <T,>() => {
			let resolve!: (value: T) => void;
			const promise = new Promise<T>((res) => {
				resolve = res;
			});
			return { promise, resolve };
		};
		const { runtimeState } = await import('../src/lib/runtime-state.svelte');
		runtimeState.reset();

		// 1. In-flight external request before reset() must not write back after reset().
		const initialEpoch = runtimeState.epoch;
		const inFlight = deferred<{ gitops_only: boolean; version: { version: string } }>();
		const pendingApply = inFlight.promise.then((state) =>
			runtimeState.syncFromState(state, { epoch: initialEpoch })
		);
		runtimeState.reset();
		expect(runtimeState.epoch).toBe(initialEpoch + 1);
		inFlight.resolve({ gitops_only: true, version: { version: 'stale-9.9.9' } });
		await expect(pendingApply).resolves.toBe(false);
		expect(runtimeState.gitopsOnly).toBe(false);
		expect(runtimeState.serverVersion).toBe('');
		expect(runtimeState.loaded).toBe(false);

		// 2. Same-session sync succeeds, then subsequent reset() clears state and bumps epoch.
		const sessionEpoch = runtimeState.epoch;
		expect(
			runtimeState.syncFromState(
				{ gitops_only: true, version: { version: '0.1.3' } },
				{ epoch: sessionEpoch }
			)
		).toBe(true);
		expect(runtimeState.gitopsOnly).toBe(true);
		expect(runtimeState.serverVersion).toBe('0.1.3');
		expect(runtimeState.loaded).toBe(true);

		runtimeState.reset();
		expect(runtimeState.epoch).toBe(sessionEpoch + 1);
		expect(runtimeState.gitopsOnly).toBe(false);
		expect(runtimeState.serverVersion).toBe('');
		expect(runtimeState.loaded).toBe(false);

		// 3. After logout reset(), load() refreshes cleanly in the new session.
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(
						JSON.stringify({
							gitops_only: false,
							version: { component: 'drey-server', version: '0.1.4', go_version: 'go1.27' }
						}),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					)
			)
		);
		await runtimeState.load();
		expect(runtimeState.loaded).toBe(true);
		expect(runtimeState.gitopsOnly).toBe(false);
		expect(runtimeState.serverVersion).toBe('0.1.4');
	});

	it('maps source.agent_id and gitops_only in backups v3 client getState()', async () => {
		const routes: Record<string, unknown> = {
			'GET /api/v1/state': {
				version: { component: 'drey-server', version: '0.1.2', go_version: 'go1.27' },
				default_timezone: 'UTC',
				backups_paused: false,
				gitops_only: true,
				backups: [],
				repositories: [{ id: 'r1', name: 'vault' }],
				snapshot_summaries: []
			},
			'GET /api/v1/sources': {
				sources: [
					{ id: 's-local', name: 'local-src', paths: ['/a'], excludes: [] },
					{ id: 's-remote', name: 'remote-src', agent_id: 'ag-1', paths: ['/data'], excludes: [] }
				]
			},
			'GET /api/v1/agents': { agents: [] },
			'GET /api/v1/repos/r1/snapshots': { snapshots: [] }
		};
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL) => {
				const request = input instanceof Request ? input : new Request(String(input));
				const url = new URL(request.url, 'http://drey.test');
				const payload = routes[`${request.method} ${url.pathname}`];
				return new Response(JSON.stringify(payload ?? {}), {
					status: payload ? 200 : 404,
					headers: { 'content-type': 'application/json' }
				});
			})
		);

		const { createBackupsV3Api } = await import('../src/lib/backups/v3/client');
		const state = await createBackupsV3Api().getState();
		expect(state.gitops_only).toBe(true);
		expect(state.sources).toEqual([
			{ id: 's-local', name: 'local-src' },
			{ id: 's-remote', name: 'remote-src', agent_id: 'ag-1' }
		]);
	});
});

describe('v0.1.2 Wave 2B: gitops_only UI guards across declarative resources', () => {
	it('locks list, detail, and editor pages when gitops_only is true while preserving default mode', () => {
		for (const src of [backupsListSource, repositoriesListSource, sourcesListSource]) {
			expect(src).toContain('GitOpsOnlyBadge');
			expect(src).toContain('GitOpsOnlyBanner');
			expect(src).toContain('{#if !gitopsOnly}');
		}
		expect(backupsListSource).toContain('if (gitopsOnly || isGitOpsManaged(backup.managed_by)) return;');
		expect(backupsListSource).toContain('gitopsOnly.switchLockedTip');

		for (const src of [backupDetailSource, repositoryDetailSource, sourceDetailSource]) {
			expect(src).toContain('GitOpsOnlyBadge');
			expect(src).toContain('{#if !gitopsOnly}');
		}
		expect(backupDetailSource).toContain('!gitops && !gitopsOnly');
		expect(sourceDetailSource).toContain('!gitops && !gitopsOnly');

		for (const src of [backupEditorSource, repositoryEditorSource, sourceEditorSource]) {
			expect(src).toContain('{:else if gitopsOnly}');
			expect(src).toContain('variant="page"');
			expect(src).toContain('!gitops && !gitopsOnly');
		}
		expect(overviewPageSource).toContain('gitopsOnly.overviewEmptyHint');
		expect(overviewPageSource).toContain('if gitopsOnly');
		expect(overviewPageSource).toContain('GitOpsOnlyBadge');
		expect(overviewPageSource).toContain('const gitopsOnly = $derived(runtimeState.gitopsOnly);');
		expect(overviewPageSource).toContain('runtimeState.ensureLoaded()');
		expect(overviewPageSource).toContain('runtimeState.syncFromState(overview.stats.state, { epoch })');

		expect(backupsListSource).toContain('const gitopsOnly = $derived(runtimeState.gitopsOnly);');
		expect(backupsListSource).toContain('runtimeState.ensureLoaded()');
		expect(backupsListSource).toContain('runtimeState.syncFromState(state, { epoch })');

		expect(backupDetailSource).toContain('runtimeState.syncFromState(state, { epoch })');
		expect(backupEditorSource).toContain('runtimeState.syncFromState(state, { epoch })');

		expect(snapshotDetailSource).toContain('runtimeState.ensureLoaded()');
		expect(snapshotDetailSource).toContain('const gitopsOnly = $derived(runtimeState.gitopsOnly);');
		expect(snapshotDetailSource).toContain('if (!snapshot || gitopsOnly) return;');
		expect(snapshotDetailSource).toContain('snapshots.detail.retentionLockedTip');
	});

	it('defines matching zh-CN and en keys for all Wave 2B strings', () => {
		const wave2bKeys = [
			'backups.config.remote.executedBy',
			'backups.config.remote.executedByReadOnly',
			'backups.config.remote.executedByInline',
			'snapshots.detail.retentionLockedTip',
			'backups.config.remote.offlineHint',
			'backups.config.remote.waitingHint',
			'backups.config.remote.revokedTitle',
			'backups.config.remote.revokedHint',
			'backups.config.remote.agentsUnavailable',
			'backups.config.remote.grantAuthorized',
			'backups.config.remote.grantChecking',
			'backups.config.remote.grantError',
			'backups.config.remote.grantMissingTitle',
			'backups.config.remote.grantMissingHint',
			'backups.config.remote.grantAction',
			'backups.config.remote.retry',
			'agents.version.updateAvailable',
			'agents.version.mismatchTooltip',
			'gitopsOnly.badge',
			'gitopsOnly.bannerTitle',
			'gitopsOnly.bannerDescription',
			'gitopsOnly.emptyHint',
			'gitopsOnly.lockedPageTitle',
			'gitopsOnly.lockedPageDescription',
			'gitopsOnly.goToGitops',
			'gitopsOnly.backToList',
			'gitopsOnly.backToDetail',
			'gitopsOnly.switchLockedTip',
			'gitopsOnly.overviewEmptyHint'
		] as const;

		for (const key of wave2bKeys) {
			expect(en[key]?.trim().length, `en:${key}`).toBeGreaterThan(0);
			expect(zhCN[key]?.trim().length, `zh-CN:${key}`).toBeGreaterThan(0);
		}
	});
});
