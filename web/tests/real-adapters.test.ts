import { beforeEach, describe, expect, it, vi } from 'vitest';

type RouteHandler = (request: Request, url: URL) => Response;

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'content-type': 'application/json' }
	});
}

function problem(detail: string | undefined, title: string | undefined, status: number): Response {
	return json(
		{
			...(title ? { title } : {}),
			...(detail ? { detail } : {}),
			status
		},
		status
	);
}

function installFetch(routes: Record<string, RouteHandler | Response | unknown>) {
	const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
		const request =
			input instanceof Request ? input : new Request(new URL(String(input), 'http://drey.test'), init);
		const url = new URL(request.url, 'http://drey.test');
		const exact = `${request.method} ${url.pathname}${url.search}`;
		const route = routes[exact] ?? routes[`${request.method} ${url.pathname}`];
		if (route instanceof Response) return route;
		if (typeof route === 'function') return route(request, url);
		if (route !== undefined) return json(route);
		return problem(`no route ${exact}`, 'Not Found', 404);
	});
	vi.stubGlobal('fetch', fetchMock);
	return fetchMock;
}

describe('OpenAPI real adapters (#175)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://drey.test');
	});

	it('repositories adapter maps problem detail/title/status errors and 409 conflicts', async () => {
		installFetch({
			'GET /api/v1/repos/r-conflict': () =>
				problem(
					'store: repository "prod" is referenced by backups: nightly, weekly',
					'Conflict',
					409
				),
			'GET /api/v1/repos/r-title': () => problem(undefined, 'Upstream gateway failed', 502),
			'GET /api/v1/repos/r-status': () => new Response(null, { status: 401 }),
			'DELETE /api/v1/repos/r-conflict': () =>
				problem('repository "prod" is referenced by backups: nightly', 'Conflict', 409)
		});
		const { createOpenApiRepositoriesApi } = await import('../src/lib/repositories/real');
		const { RepositoryApiError } = await import('../src/lib/repositories/flow');
		const api = createOpenApiRepositoriesApi();

		await expect(api.getRepository('r-conflict')).rejects.toMatchObject({
			name: 'RepositoryApiError',
			status: 409,
			message: 'store: repository "prod" is referenced by backups: nightly, weekly'
		});
		const conflict = await api.deleteRepository('r-conflict').catch((error: unknown) => error);
		expect(conflict).toBeInstanceOf(RepositoryApiError);
		expect((conflict as InstanceType<typeof RepositoryApiError>).status).toBe(409);
		expect((conflict as InstanceType<typeof RepositoryApiError>).message).toContain('nightly');

		await expect(api.getRepository('r-title')).rejects.toMatchObject({
			status: 502,
			message: 'Upstream gateway failed'
		});
		await expect(api.getRepository('r-status')).rejects.toMatchObject({
			status: 401,
			message: 'Your session is no longer valid. Sign in again.'
		});
	});

	it('repositories adapter returns maintenance logs from the latest check run', async () => {
		installFetch({
			'GET /api/v1/runs': (_request: Request, url: URL) => {
				expect(url.searchParams.get('repo_id')).toBe('r1');
				expect(url.searchParams.get('limit')).toBe('50');
				return json({
					runs: [
						{ id: 'run-backup', operation: 'backup', status: 'completed' },
						{ id: 'run-check', operation: 'check', status: 'completed' }
					]
				});
			},
			'GET /api/v1/runs/run-check/log': {
				run_id: 'run-check',
				available: true,
				content: 'restic check: repository OK\n',
				size_bytes: 29
			}
		});
		const { createOpenApiRepositoriesApi } = await import('../src/lib/repositories/real');
		const api = createOpenApiRepositoriesApi();
		await expect(api.getMaintenanceLog('r1')).resolves.toEqual({
			run_id: 'run-check',
			available: true,
			content: 'restic check: repository OK\n',
			size_bytes: 29
		});

		installFetch({ 'GET /api/v1/runs': { runs: [] } });
		vi.resetModules();
		const second = await import('../src/lib/repositories/real');
		await expect(second.createOpenApiRepositoriesApi().getMaintenanceLog('r1')).resolves.toEqual({
			run_id: '',
			available: false,
			content: '',
			size_bytes: 0
		});
	});

	it('repositories adapter lists only grants for the requested repository', async () => {
		installFetch({
			'GET /api/v1/agents': {
				agents: [
					{ id: 'a1', name: 'alpha' },
					{ id: 'a2', name: 'beta' }
				]
			},
			'GET /api/v1/agents/a1/grants': {
				grants: [
					{ id: 'g1', agent_id: 'a1', repo_id: 'r1', permission: 'read_only' },
					{ id: 'g2', agent_id: 'a1', repo_id: 'r2', permission: 'append_only' }
				]
			},
			'GET /api/v1/agents/a2/grants': {
				grants: [{ id: 'g3', agent_id: 'a2', repo_id: 'r1', permission: 'append_only' }]
			}
		});
		const { createOpenApiRepositoriesApi } = await import('../src/lib/repositories/real');
		const api = createOpenApiRepositoriesApi();
		await expect(api.listGrants('r1')).resolves.toEqual([
			{
				id: 'g1',
				agent_id: 'a1',
				agent_name: 'alpha',
				repo_id: 'r1',
				permission: 'read_only'
			},
			{
				id: 'g3',
				agent_id: 'a2',
				agent_name: 'beta',
				repo_id: 'r1',
				permission: 'append_only'
			}
		]);
	});

	it('snapshots adapter parses offline repos and paginates across pages', async () => {
		installFetch({
			'GET /api/v1/snapshots': (_request: Request, url: URL) => {
				const page = Number(url.searchParams.get('page') ?? '1');
				if (page === 1) {
					return json({
						items: [
							{ id: 'snap-1', repo_id: 'r1', repo_name: 'prod', time: '2026-01-02T00:00:00Z' },
							{ id: 'snap-2', repo_id: 'r1', repo_name: 'prod', time: '2026-01-03T00:00:00Z' }
						],
						total: 5,
						page: 1,
						limit: 2,
						offline_repos: [
							{ repo_id: 'r-off', repo_name: 'offline-repo', error: 'connection refused' }
						]
					});
				}
				return json({
					items: [
						{ id: 'snap-3', repo_id: 'r1', repo_name: 'prod', time: '2026-01-04T00:00:00Z' }
					],
					total: 5,
					page: 2,
					limit: 2,
					offline_repos: []
				});
			}
		});
		const { createOpenApiSnapshotsApi } = await import('../src/lib/snapshots/real');
		const api = createOpenApiSnapshotsApi();
		const page = await api.listSnapshots({ repo_id: 'r1', page: 1, limit: 2 });
		expect(page.total).toBe(5);
		expect(page.items.map((item) => item.id)).toEqual(['snap-1', 'snap-2']);
		expect(page.offline_repos).toEqual([
			{ repo_id: 'r-off', repo_name: 'offline-repo', error: 'connection refused' }
		]);

		const resolved = await api.resolveSnapshot('r1', 'snap-3');
		expect(resolved?.snapshot.id).toBe('snap-3');
		expect(resolved?.offlineError).toBeNull();
	});

	it('snapshots adapter builds an offline placeholder when the repository is unreachable', async () => {
		installFetch({
			'GET /api/v1/snapshots': {
				items: [],
				total: 0,
				page: 1,
				limit: 100,
				offline_repos: [
					{ repo_id: 'r-off', repo_name: 'offline-repo', error: 'backend offline' }
				]
			}
		});
		const { createOpenApiSnapshotsApi } = await import('../src/lib/snapshots/real');
		const api = createOpenApiSnapshotsApi();
		const resolved = await api.resolveSnapshot('r-off', 'snap-missing');
		expect(resolved?.offlineError).toBe('backend offline');
		expect(resolved?.snapshot).toMatchObject({
			id: 'snap-missing',
			repo_id: 'r-off',
			repo_name: 'offline-repo',
			origin: 'drey'
		});
	});

	it('sources adapter preserves 409 conflict details and maps problem errors', async () => {
		installFetch({
			'DELETE /api/v1/sources/s-core': () =>
				problem(
					'store: source "Core" is referenced by backups: home-documents, media-library',
					'Conflict',
					409
				),
			'GET /api/v1/sources/s-broken': () => problem(undefined, 'Source lookup failed', 503)
		});
		const { createOpenApiSourcesApi } = await import('../src/lib/sources/real');
		const { SourceApiError, parseConflictBackupNames } = await import('../src/lib/sources/flow');
		const api = createOpenApiSourcesApi();

		const conflict = await api.deleteSource('s-core').catch((error: unknown) => error);
		expect(conflict).toBeInstanceOf(SourceApiError);
		expect((conflict as InstanceType<typeof SourceApiError>).status).toBe(409);
		expect(parseConflictBackupNames((conflict as Error).message)).toEqual([
			'home-documents',
			'media-library'
		]);
		await expect(api.getSource('s-broken')).rejects.toMatchObject({
			status: 503,
			message: 'Source lookup failed'
		});
	});

	it('calls remote agent fs/tree, preserves error codes, reads default_source_dir and sends agent_id', async () => {
		const calls: Array<{ method: string; url: string; body?: unknown }> = [];
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = input instanceof Request ? input : new Request(input, init);
				const url = new URL(request.url);
				const key = `${request.method.toUpperCase()} ${url.pathname}`;
				const text =
					request.method.toUpperCase() === 'GET' || request.method.toUpperCase() === 'HEAD'
						? ''
						: await request.text();
				calls.push({
					method: request.method.toUpperCase(),
					url: `${url.pathname}${url.search}`,
					...(text ? { body: JSON.parse(text) } : {})
				});
				if (key === 'GET /api/v1/state') {
					return json({ default_source_dir: '/sources' });
				}
				if (key === 'GET /api/v1/agents/ag-online/fs/tree') {
					return json({
						path: '/data',
						entries: [{ name: 'app', path: '/data/app', is_dir: true, has_children: true }],
						truncated: false
					});
				}
				if (key === 'GET /api/v1/agents/ag-offline/fs/tree') {
					return problem('agent is offline', 'agent_offline', 503);
				}
				if (key === 'GET /api/v1/agents/ag-revoked/fs/tree') {
					return problem('agent is revoked', 'agent_revoked', 409);
				}
				if (key === 'GET /api/v1/agents/ag-timeout/fs/tree') {
					return problem('directory listing timed out', 'agent_timeout', 504);
				}
				if (key === 'POST /api/v1/sources') {
					return json(
						{
							id: 's-remote',
							name: 'remote-src',
							paths: ['/data'],
							excludes: [],
							agent_id: 'ag-online',
							managed_by: 'ui',
							created_at: '2026-12-25T00:00:00Z',
							updated_at: '2026-12-25T00:00:00Z'
						},
						201
					);
				}
				if (key === 'PUT /api/v1/sources/s-remote') {
					return json({
						id: 's-remote',
						name: 'remote-src',
						paths: ['/data'],
						excludes: [],
						agent_id: '',
						managed_by: 'ui',
						created_at: '2026-12-25T00:00:00Z',
						updated_at: '2026-12-25T00:00:00Z'
					});
				}
				return problem(`Unexpected request: ${key}`, 'Not Found', 404);
			})
		);
		const { createOpenApiSourcesApi } = await import('../src/lib/sources/real');
		const api = createOpenApiSourcesApi();

		expect(await api.getDefaultSourceDir()).toBe('/sources');
		const tree = await api.browseAgentTree('ag-online', '/data', true);
		expect(tree).toEqual({
			path: '/data',
			entries: [{ name: 'app', path: '/data/app', is_dir: true, has_children: true }],
			truncated: false
		});
		expect(calls.some((call) => call.url === '/api/v1/agents/ag-online/fs/tree?path=%2Fdata&include_files=true')).toBe(
			true
		);

		await expect(api.browseAgentTree('ag-offline', '/', true)).rejects.toMatchObject({
			status: 503,
			code: 'agent_offline'
		});
		await expect(api.browseAgentTree('ag-revoked', '/', true)).rejects.toMatchObject({
			status: 409,
			code: 'agent_revoked'
		});
		await expect(api.browseAgentTree('ag-timeout', '/', true)).rejects.toMatchObject({
			status: 504,
			code: 'agent_timeout'
		});

		const created = await api.createSource({
			name: 'remote-src',
			paths: ['/data'],
			excludes: [],
			agent_id: 'ag-online'
		});
		expect(created.agent_id).toBe('ag-online');
		expect(calls.find((call) => call.method === 'POST')?.body).toMatchObject({
			agent_id: 'ag-online'
		});

		const updated = await api.updateSource('s-remote', {
			name: 'remote-src',
			paths: ['/data'],
			excludes: [],
			agent_id: ''
		});
		expect(updated.agent_id).toBeUndefined();
		expect(calls.find((call) => call.method === 'PUT')?.body).toMatchObject({ agent_id: '' });
	});
});
