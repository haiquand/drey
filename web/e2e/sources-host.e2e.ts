import path from 'node:path';
import { apiRequest, expect, login, test } from './fixtures';

interface AgentPayload {
	id: string;
	name: string;
	online: boolean;
	revoked_at?: string;
}

interface SourcePayload {
	id: string;
	name: string;
	agent_id?: string;
	paths: string[];
}

test.describe('v0.1.2 Wave 2A: sources host selector, remote tree and default start dir', () => {
	test('uses default_source_dir, supports parent/root navigation and enforces browse-root boundary', async ({
		page,
		serverDefaultSourceDir
	}) => {
		const server = serverDefaultSourceDir;
		const defaultDir = path.join(server.tempDir, 'default-sources');
		await login(page, server);

		await page.goto(`${server.baseURL}/sources/new`);
		await expect(page.getByRole('heading', { name: 'New source', level: 1 })).toBeVisible();

		// Starts directly at DREY_DEFAULT_SOURCE_DIR rather than server.tempDir.
		const currentPath = page.getByTestId('source-tree-current-path');
		await expect(currentPath).toHaveText(defaultDir);
		await expect(page.locator(`[data-tree-row="${path.join(defaultDir, 'app-data')}"]`)).toBeVisible();

		// Parent navigation moves up to server.tempDir.
		const parentButton = page.getByRole('button', { name: 'Parent directory', exact: true });
		const rootButton = page.getByRole('button', { name: 'Root directory', exact: true });
		await parentButton.click();
		await expect(currentPath).toHaveText(server.tempDir);
		await expect(page.locator(`[data-tree-row="${defaultDir}"]`)).toBeVisible();

		// Going above DREY_BROWSE_ROOTS returns 403 -> shows boundary notice and keeps valid entries.
		const forbiddenParentPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'GET' &&
				new URL(response.url()).pathname === '/api/v1/fs/tree' &&
				response.status() === 403
		);
		await parentButton.click();
		await forbiddenParentPromise;
		await expect(
			page.getByText('Navigation stopped at the allowed browse root boundary (HTTP 403).')
		).toBeVisible();
		await expect(currentPath).toHaveText(server.tempDir);
		await expect(parentButton).toBeDisabled();

		// Jumping to "/" also stops safely at the browse-root boundary.
		const forbiddenRootPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'GET' &&
				new URL(response.url()).pathname === '/api/v1/fs/tree' &&
				new URL(response.url()).searchParams.get('path') === '/' &&
				response.status() === 403
		);
		await rootButton.click();
		await forbiddenRootPromise;
		await expect(currentPath).toHaveText(server.tempDir);
		await expect(rootButton).toBeDisabled();
		await expect(page.locator(`[data-tree-row="${defaultDir}"]`)).toBeVisible();
	});

	test('selects offline agent (manual fallback), hides revoked agent, saves and echoes agent_id', async ({
		page,
		serverDefaultSourceDir
	}) => {
		const server = serverDefaultSourceDir;
		await login(page, server);

		const { status: offlineStatus, data: offlineAgent } = await apiRequest<AgentPayload>(
			server,
			'POST',
			'/api/v1/agents',
			{ name: 'e2e-offline-host' }
		);
		expect(offlineStatus).toBe(201);

		const { status: revokedStatus, data: revokedAgent } = await apiRequest<AgentPayload>(
			server,
			'POST',
			'/api/v1/agents',
			{ name: 'e2e-revoked-host' }
		);
		expect(revokedStatus).toBe(201);
		const { status: revokeRes } = await apiRequest<AgentPayload>(
			server,
			'POST',
			`/api/v1/agents/${revokedAgent.id}/revoke`
		);
		expect(revokeRes).toBe(200);

		await page.goto(`${server.baseURL}/sources/new`);
		const hostTrigger = page.locator('#source-host');
		await expect(hostTrigger).toContainText('Local Server');

		// Open dropdown: offline agent appears, revoked agent is excluded.
		await hostTrigger.click();
		await expect(page.locator('[data-slot="select-item"]').filter({ hasText: 'e2e-offline-host' })).toBeVisible();
		await expect(page.locator('[data-slot="select-item"]').filter({ hasText: 'e2e-revoked-host' })).toHaveCount(0);

		// Select offline agent -> degrades to manual path input with mild banner.
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'e2e-offline-host' }).click();
		await expect(hostTrigger).toContainText('e2e-offline-host');
		await expect(
			page.getByText(/Agent "e2e-offline-host" is currently offline\./)
		).toBeVisible();

		await page.locator('#source-name').fill('e2e-remote-offline-src');
		await page.locator('#source-manual-path').fill('/data');
		await page.getByRole('button', { name: '+ Add', exact: true }).click();
		await expect(page.locator('pre[aria-readonly="true"]')).toContainText('agent_name: e2e-offline-host');
		await expect(page.locator('pre[aria-readonly="true"]')).toContainText('- /data');

		const createPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/sources'
		);
		await page.getByRole('button', { name: 'Create source', exact: true }).click();
		const createRes = await createPromise;
		expect(createRes.status()).toBe(201);
		const created = (await createRes.json()) as SourcePayload;
		expect(created.agent_id).toBe(offlineAgent.id);

		// Detail page echoes agent badge & agent_name in YAML.
		await expect(page).toHaveURL(new RegExp(`/sources/${created.id}$`));
		await expect(page.getByText('e2e-offline-host', { exact: true }).first()).toBeVisible();
		await expect(page.locator('pre[aria-readonly="true"]')).toContainText('agent_name: e2e-offline-host');

		// Config page echoes agent_id; switching back to Local Server keeps paths,
		// saves agent_id: "", and persists across reload/detail/config views.
		await page.getByRole('link', { name: 'Config', exact: true }).click();
		await expect(page.locator('#source-host')).toContainText('e2e-offline-host');
		await page.locator('#source-host').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Local Server' }).click();
		await expect(page.getByText(/Execution host changed\. Existing paths \(1\)/)).toBeVisible();
		await expect(page.getByRole('button', { name: 'Remove /data', exact: true })).toBeVisible();

		const updatePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === `/api/v1/sources/${created.id}`
		);
		await page.getByRole('button', { name: 'Save changes', exact: true }).click();
		const updateRes = await updatePromise;
		expect(updateRes.status()).toBe(200);
		expect(updateRes.request().postDataJSON()).toMatchObject({ agent_id: '' });
		const updated = (await updateRes.json()) as SourcePayload;
		expect(updated.agent_id || '').toBe('');

		// Detail page reflects Local Server and drops agent_name from YAML after save.
		await page.goto(`${server.baseURL}/sources/${created.id}`);
		await expect(page.getByText('Local Server', { exact: true }).first()).toBeVisible();
		await expect(page.locator('pre[aria-readonly="true"]')).not.toContainText('agent_name:');

		// Re-entering config confirms Local Server persisted.
		await page.goto(`${server.baseURL}/sources/${created.id}/config`);
		await expect(page.locator('#source-host')).toContainText('Local Server');

		// Clean up created source.
		const { status: deleteStatus } = await apiRequest<void>(
			server,
			'DELETE',
			`/api/v1/sources/${created.id}`
		);
		expect(deleteStatus).toBe(204);
	});

	test('browses online remote Agent tree and surfaces agent_timeout error with retry', async ({
		page,
		serverDefaultSourceDir
	}) => {
		// Mock boundary: `make e2e-test` only starts `drey-server` without a live
		// `drey-agent` process. Real WSS `ListDir` and `/api/v1/agents/{id}/fs/tree`
		// behavior are covered by Go tests (`internal/api/remote_agent_wave1a_test.go`),
		// and the OpenAPI adapter error-code mapping by Vitest (`tests/real-adapters.test.ts`).
		const server = serverDefaultSourceDir;
		await login(page, server);

		let remoteCalls = 0;
		let includeFilesParams: string[] = [];
		let failSlowOnce = true;
		await page.route('**/api/v1/agents', async (route) => {
			if (route.request().method() !== 'GET') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					agents: [
						{
							id: 'ag-mock-online',
							name: 'pve-online',
							hostname: 'pve-online',
							os: 'linux',
							arch: 'amd64',
							version: '0.1.2',
							token_prefix: 'drey_ag_mock',
							masked: 'drey_ag_••••mock',
							online: true,
							granted_repo_count: 1,
							created_at: '2026-12-25T00:00:00Z',
							last_seen_at: '2026-12-25T00:00:00Z'
						}
					]
				})
			});
		});

		await page.route('**/api/v1/agents/ag-mock-online/fs/tree**', async (route) => {
			remoteCalls += 1;
			const url = new URL(route.request().url());
			const reqPath = url.searchParams.get('path') || '/';
			const includeFiles = url.searchParams.get('include_files') === 'true';
			includeFilesParams.push(url.searchParams.get('include_files') ?? '');
			if (reqPath === '/slow') {
				if (failSlowOnce) {
					failSlowOnce = false;
					await route.fulfill({
						status: 504,
						contentType: 'application/problem+json',
						body: JSON.stringify({
							status: 504,
							title: 'agent_timeout',
							detail: 'directory listing timed out'
						})
					});
					return;
				}
				await route.fulfill({
					status: 200,
					contentType: 'application/json',
					body: JSON.stringify({
						path: '/slow',
						entries: includeFiles
							? [{ name: 'recovered.log', path: '/slow/recovered.log', is_dir: false, has_children: false, size: 64 }]
							: [],
						truncated: false
					})
				});
				return;
			}
			if (reqPath === '/srv') {
				const entries = [
					{ name: 'nested', path: '/srv/nested', is_dir: true, has_children: false },
					...(includeFiles
						? [{ name: 'remote.txt', path: '/srv/remote.txt', is_dir: false, has_children: false, size: 128 }]
						: [])
				];
				await route.fulfill({
					status: 200,
					contentType: 'application/json',
					body: JSON.stringify({
						path: '/srv',
						entries,
						truncated: false
					})
				});
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					path: '/',
					entries: [
						{ name: 'srv', path: '/srv', is_dir: true, has_children: true },
						{ name: 'slow', path: '/slow', is_dir: true, has_children: true }
					],
					truncated: false
				})
			});
		});

		await page.goto(`${server.baseURL}/sources/new`);
		const hostTrigger = page.locator('#source-host');
		await hostTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'pve-online' }).click();

		await expect(page.getByTestId('source-tree-current-path')).toHaveText('/');
		const srvRow = page.locator('[data-tree-row="/srv"]');
		await expect(srvRow).toBeVisible();
		await srvRow.getByRole('button', { name: 'Expand', exact: true }).click();
		await expect(page.locator('[data-tree-row="/srv/remote.txt"]')).toBeVisible();

		// Expanding a timed-out remote directory displays localized error + retry button;
		// retrying targets `/slow` directly instead of collapsing/reloading `/`.
		await page.locator('[data-tree-row="/slow"]').getByRole('button', { name: 'Expand', exact: true }).click();
		await expect(
			page.getByText('Timed out waiting for the remote Agent to list this directory.')
		).toBeVisible();
		await page.getByRole('button', { name: 'Retry', exact: true }).click();
		await expect(page.locator('[data-tree-row="/slow/recovered.log"]')).toBeVisible();
		await expect(page.locator('[data-tree-row="/srv/remote.txt"]')).toBeVisible();
		expect(includeFilesParams.every((value) => value === 'true')).toBe(true);
		expect(remoteCalls).toBe(4);
	});

	test('blocks YAML copy when Agents fail to load for a remote source and recovers on retry', async ({
		page,
		serverDefaultSourceDir
	}) => {
		const server = serverDefaultSourceDir;
		await login(page, server);

		const { status: agentStatus, data: agent } = await apiRequest<AgentPayload>(
			server,
			'POST',
			'/api/v1/agents',
			{ name: 'e2e-yaml-guard-agent' }
		);
		expect(agentStatus).toBe(201);

		const { status: sourceStatus, data: remoteSource } = await apiRequest<SourcePayload>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'e2e-yaml-guard-src', agent_id: agent.id, paths: ['/data'] }
		);
		expect(sourceStatus).toBe(201);

		let failAgentsOnce = true;
		await page.route('**/api/v1/agents', async (route) => {
			if (route.request().method() === 'GET' && failAgentsOnce) {
				failAgentsOnce = false;
				await route.fulfill({
					status: 500,
					contentType: 'application/problem+json',
					body: JSON.stringify({ status: 500, title: 'Internal Error', detail: 'agents down' })
				});
				return;
			}
			await route.continue();
		});

		await page.goto(`${server.baseURL}/sources/${remoteSource.id}`);
		await expect(
			page.getByText('Copy disabled: failed to load Agents, so agent_name cannot be resolved safely.')
		).toBeVisible();
		const copyButtons = page.getByRole('button', { name: 'Copy YAML', exact: true });
		await expect(copyButtons.first()).toBeDisabled();
		await expect(copyButtons.nth(1)).toBeDisabled();

		await page.getByRole('button', { name: 'Retry', exact: true }).click();
		await expect(page.locator('pre[aria-readonly="true"]')).toContainText(
			'agent_name: e2e-yaml-guard-agent'
		);
		await expect(copyButtons.first()).toBeEnabled();

		const { status: deleteStatus } = await apiRequest<void>(
			server,
			'DELETE',
			`/api/v1/sources/${remoteSource.id}`
		);
		expect(deleteStatus).toBe(204);
	});

	test('disables locate while tree is navigating and recovers cleanly without stuck skeleton', async ({
		page,
		serverDefaultSourceDir
	}) => {
		const server = serverDefaultSourceDir;
		const defaultDir = path.join(server.tempDir, 'default-sources');
		const selectedDir = path.join(defaultDir, 'app-data');
		await login(page, server);

		const { status: sourceStatus, data: localSource } = await apiRequest<SourcePayload>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'e2e-locate-guard-src', paths: [selectedDir] }
		);
		expect(sourceStatus).toBe(201);

		let releaseNav: (() => void) | undefined;
		let navStartedResolve: (() => void) | undefined;
		const navStarted = new Promise<void>((resolve) => {
			navStartedResolve = resolve;
		});

		await page.route('**/api/v1/fs/tree**', async (route) => {
			const url = new URL(route.request().url());
			if (url.searchParams.get('path') === server.tempDir) {
				navStartedResolve?.();
				await new Promise<void>((resolve) => {
					releaseNav = resolve;
				});
			}
			await route.continue();
		});

		await page.goto(`${server.baseURL}/sources/${localSource.id}/config`);
		const currentPath = page.getByTestId('source-tree-current-path');
		const parentButton = page.getByRole('button', { name: 'Parent directory', exact: true });
		const rootButton = page.getByRole('button', { name: 'Root directory', exact: true });
		const locateButton = page.getByRole('button', { name: selectedDir, exact: true }).first();

		await expect(currentPath).toHaveText(defaultDir);
		await expect(locateButton).toBeEnabled();

		// Trigger parent navigation and hold it in flight: nav buttons and locate button must be disabled.
		await parentButton.click();
		await navStarted;
		await expect(parentButton).toBeDisabled();
		await expect(rootButton).toBeDisabled();
		await expect(locateButton).toBeDisabled();

		// Release navigation: skeleton disappears, current path updates, buttons recover.
		releaseNav?.();
		await expect(currentPath).toHaveText(server.tempDir);
		await expect(page.locator(`[data-tree-row="${defaultDir}"]`)).toBeVisible();
		await expect(parentButton).toBeEnabled();
		await expect(rootButton).toBeEnabled();
		await expect(locateButton).toBeEnabled();

		const { status: deleteStatus } = await apiRequest<void>(
			server,
			'DELETE',
			`/api/v1/sources/${localSource.id}`
		);
		expect(deleteStatus).toBe(204);
	});

	test('preserves default_source_dir fallback strategy when retrying initial browse failure', async ({
		page,
		serverDefaultSourceDir
	}) => {
		const server = serverDefaultSourceDir;
		const defaultDir = path.join(server.tempDir, 'default-sources');
		await login(page, server);

		const requestedPaths: Array<string | null> = [];
		let failFallbackOnce = true;

		await page.route('**/api/v1/fs/tree**', async (route) => {
			const url = new URL(route.request().url());
			const reqPath = url.searchParams.get('path');
			requestedPaths.push(reqPath);
			if (reqPath === defaultDir) {
				await route.fulfill({
					status: 403,
					contentType: 'application/problem+json',
					body: JSON.stringify({
						status: 403,
						title: 'Forbidden',
						detail: 'path is outside the allowed browse roots'
					})
				});
				return;
			}
			if (reqPath === null && failFallbackOnce) {
				failFallbackOnce = false;
				await route.fulfill({
					status: 500,
					contentType: 'application/problem+json',
					body: JSON.stringify({
						status: 500,
						title: 'Internal Error',
						detail: 'temporary browse failure'
					})
				});
				return;
			}
			if (reqPath === null) {
				// Simulate server fallback returning the first allowed browse root
				// when DREY_DEFAULT_SOURCE_DIR is outside DREY_BROWSE_ROOTS.
				await route.fulfill({
					status: 200,
					contentType: 'application/json',
					body: JSON.stringify({
						path: server.tempDir,
						entries: [
							{ name: 'default-sources', path: defaultDir, is_dir: true, has_children: true }
						],
						truncated: false
					})
				});
				return;
			}
			await route.continue();
		});

		await page.goto(`${server.baseURL}/sources/new`);
		await expect(page.getByText('Directory tree unavailable', { exact: true })).toBeVisible();
		await page.getByRole('button', { name: 'Retry', exact: true }).click();
		await expect(page.getByTestId('source-tree-current-path')).toHaveText(server.tempDir);
		await expect(page.locator(`[data-tree-row="${defaultDir}"]`)).toBeVisible();

		// Initial attempt tried defaultDir (403) -> fallback (null, 500);
		// Retry reused the exact same initial strategy: defaultDir (403) -> fallback (null, 200).
		expect(requestedPaths).toEqual([defaultDir, null, defaultDir, null]);
	});
});
