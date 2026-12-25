import path from 'node:path';
import { promises as fs } from 'node:fs';
import { apiRequest, expect, login, test } from './fixtures';

interface AgentPayload {
	id: string;
	name: string;
	version?: string;
}

interface SourcePayload {
	id: string;
	name: string;
	agent_id?: string;
}

interface RepoPayload {
	id: string;
	name: string;
}

interface BackupPayload {
	id: string;
	name: string;
}

test.describe('v0.1.2 Wave 2B: backups inheritance/grants, agents update pill and gitops_only UI', () => {
	test('shows read-only execution host, offline/revoked warnings, unauthorized link, and clears warning after granting', async ({
		page,
		serverWave2B
	}) => {
		const server = serverWave2B;
		await login(page, server);

		const repoDir = path.join(server.tempDir, 'wave2b-repo');
		const localSrcDir = path.join(server.tempDir, 'wave2b-local-src');
		await fs.mkdir(localSrcDir, { recursive: true });
		await fs.writeFile(path.join(localSrcDir, 'hello.txt'), 'hello\n');

		const { status: repoStatus, data: repo } = await apiRequest<RepoPayload>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: 'w2b-local-repo',
				type: 'local',
				origin: 'init',
				location: repoDir,
				password: 'wave2b-strong-password-123!'
			}
		);
		expect(repoStatus).toBe(201);

		const { status: offlineAgentStatus, data: offlineAgent } = await apiRequest<AgentPayload>(
			server,
			'POST',
			'/api/v1/agents',
			{ name: 'w2b-pve-vm1' }
		);
		expect(offlineAgentStatus).toBe(201);

		const { status: revokedAgentStatus, data: revokedAgent } = await apiRequest<AgentPayload>(
			server,
			'POST',
			'/api/v1/agents',
			{ name: 'w2b-revoked-vm' }
		);
		expect(revokedAgentStatus).toBe(201);
		const { status: revokeRes } = await apiRequest<AgentPayload>(
			server,
			'POST',
			`/api/v1/agents/${revokedAgent.id}/revoke`
		);
		expect(revokeRes).toBe(200);

		const { status: localSrcStatus, data: localSource } = await apiRequest<SourcePayload>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'w2b-src-local', paths: [localSrcDir] }
		);
		expect(localSrcStatus).toBe(201);

		const { status: remoteSrcStatus, data: remoteSource } = await apiRequest<SourcePayload>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'w2b-src-remote', agent_id: offlineAgent.id, paths: ['/data'] }
		);
		expect(remoteSrcStatus).toBe(201);

		const { status: revokedSrcStatus, data: revokedSource } = await apiRequest<SourcePayload>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'w2b-src-revoked', agent_id: revokedAgent.id, paths: ['/data'] }
		);
		expect(revokedSrcStatus).toBe(201);

		await page.goto(`${server.baseURL}/backups/new`);
		await expect(page.getByRole('heading', { name: 'New backup', level: 1 })).toBeVisible();

		// Explicitly select our test repository so shared worker state never picks another repo.
		await page.locator('#backup-repo').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: repo.name }).click();

		// Local source shows no remote execution hint or grant warning.
		await page.locator('#backup-source').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: localSource.name }).click();
		await expect(page.getByTestId('backup-execution-host-hint')).toHaveCount(0);
		await expect(page.getByTestId('backup-agent-unauthorized-warning')).toHaveCount(0);

		// Remote source (waiting/offline agent, unauthorized repo) shows read-only host hint,
		// offline/waiting hint, and amber unauthorized alert linking to /agents/[id].
		await page.locator('#backup-source').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: remoteSource.name }).click();
		await expect(page.getByTestId('backup-execution-host-hint')).toContainText(
			'Executed by Agent w2b-pve-vm1'
		);
		await expect(page.getByTestId('backup-execution-host-hint')).toContainText(
			'Inherited from Source'
		);
		await expect(page.getByTestId('backup-agent-offline-hint')).toBeVisible();
		const warnBanner = page.getByTestId('backup-agent-unauthorized-warning');
		await expect(warnBanner).toBeVisible();
		const authLink = warnBanner.getByRole('link', { name: 'Authorize on Agent page' });
		await expect(authLink).toHaveAttribute('href', `/agents/${offlineAgent.id}`);

		// Revoked-agent source shows clear revoked warning and no grant action link.
		await page.locator('#backup-source').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: revokedSource.name }).click();
		await expect(page.getByTestId('backup-agent-revoked-warning')).toContainText(
			'Agent "w2b-revoked-vm" has been revoked'
		);
		await expect(page.getByTestId('backup-agent-unauthorized-warning')).toHaveCount(0);

		// Switch back to remoteSource and confirm save is NOT blocked.
		await page.locator('#backup-source').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: remoteSource.name }).click();
		await page.locator('#backup-name').fill('w2b-remote-backup');
		await page.locator('#backup-cron').fill('0 3 * * *');
		const createPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/backups'
		);
		await page.getByRole('button', { name: 'Create backup', exact: true }).click();
		const createRes = await createPromise;
		expect(createRes.status()).toBe(201);
		const created = (await createRes.json()) as BackupPayload;

		// Config page echoes inheritance hint + unauthorized link; follow link and grant repo.
		await page.goto(`${server.baseURL}/backups/${created.id}/config`);
		await expect(page.getByTestId('backup-execution-host-hint')).toContainText(
			'Executed by Agent w2b-pve-vm1'
		);
		await page
			.getByTestId('backup-agent-unauthorized-warning')
			.getByRole('link', { name: 'Authorize on Agent page' })
			.click();
		await expect(page).toHaveURL(new RegExp(`/agents/${offlineAgent.id}$`));

		const grantSwitch = page.getByRole('switch', {
			name: `Append-only access to ${repo.name}`
		});
		const grantPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === `/api/v1/agents/${offlineAgent.id}/grants/${repo.id}`
		);
		await grantSwitch.click();
		expect((await grantPromise).status()).toBe(200);

		// Return to backup config: warning is gone and authorized indicator is shown.
		await page.goto(`${server.baseURL}/backups/${created.id}/config`);
		await expect(page.getByTestId('backup-execution-host-hint')).toContainText(
			'Authorized (append_only)'
		);
		await expect(page.getByTestId('backup-agent-unauthorized-warning')).toHaveCount(0);

		// Clean up created resources.
		await apiRequest<void>(server, 'DELETE', `/api/v1/backups/${created.id}`);
		await apiRequest<void>(server, 'DELETE', `/api/v1/sources/${localSource.id}`);
		await apiRequest<void>(server, 'DELETE', `/api/v1/sources/${remoteSource.id}`);
		await apiRequest<void>(server, 'DELETE', `/api/v1/sources/${revokedSource.id}`);
		await apiRequest<void>(server, 'DELETE', `/api/v1/repos/${repo.id}`);
	});

	test('shows update available pill on agents list and detail only when versions differ and are non-empty', async ({
		page,
		serverWave2B
	}) => {
		const server = serverWave2B;
		await login(page, server);

		const stateRes = await apiRequest<{ version: { version: string } }>(
			server,
			'GET',
			'/api/v1/state'
		);
		expect(stateRes.status).toBe(200);
		const serverVersion = stateRes.data.version.version;
		const olderVersion = serverVersion === '0.0.1' ? '0.0.2' : '0.0.1';

		// Mock boundary: `make e2e-test` only runs `drey-server` without a live
		// `drey-agent` process, so version strings on agents are supplied via route mock.
		const mockedAgents = [
			{
				id: 'ag-mismatch',
				name: 'agent-old',
				token_prefix: 'drey_ag_old1',
				token_fingerprint: '1111111111111111',
				masked: 'drey_ag_••••old1',
				hostname: 'old-node',
				os: 'linux',
				arch: 'amd64',
				version: olderVersion,
				online: true,
				last_seen_at: '2026-12-26T00:00:00Z',
				granted_repo_count: 0,
				created_at: '2026-12-26T00:00:00Z',
				updated_at: '2026-12-26T00:00:00Z'
			},
			{
				id: 'ag-match',
				name: 'agent-same',
				token_prefix: 'drey_ag_sam1',
				token_fingerprint: '2222222222222222',
				masked: 'drey_ag_••••sam1',
				hostname: 'same-node',
				os: 'linux',
				arch: 'amd64',
				version: serverVersion,
				online: true,
				last_seen_at: '2026-12-26T00:00:00Z',
				granted_repo_count: 0,
				created_at: '2026-12-26T00:00:00Z',
				updated_at: '2026-12-26T00:00:00Z'
			},
			{
				id: 'ag-empty',
				name: 'agent-empty-ver',
				token_prefix: 'drey_ag_emp1',
				token_fingerprint: '3333333333333333',
				masked: 'drey_ag_••••emp1',
				hostname: 'empty-node',
				os: 'linux',
				arch: 'amd64',
				version: '',
				online: false,
				last_seen_at: '2026-12-26T00:00:00Z',
				granted_repo_count: 0,
				created_at: '2026-12-26T00:00:00Z',
				updated_at: '2026-12-26T00:00:00Z'
			}
		];

		await page.route('**/api/v1/agents', async (route) => {
			if (route.request().method() !== 'GET') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({ agents: mockedAgents })
			});
		});

		for (const item of mockedAgents) {
			await page.route(`**/api/v1/agents/${item.id}`, async (route) => {
				if (route.request().method() !== 'GET') {
					await route.continue();
					return;
				}
				await route.fulfill({
					status: 200,
					contentType: 'application/json',
					body: JSON.stringify({ ...item, bound_sources: [], bound_backups: [] })
				});
			});
			await page.route(`**/api/v1/agents/${item.id}/grants`, async (route) => {
				await route.fulfill({
					status: 200,
					contentType: 'application/json',
					body: JSON.stringify({ grants: [] })
				});
			});
		}

		// List page: exactly one update pill (only on agent-old).
		await page.goto(`${server.baseURL}/agents`);
		await expect(page.getByText('agent-old', { exact: true })).toBeVisible();
		await expect(page.getByTestId('agent-update-pill')).toHaveCount(1);
		const oldRow = page.locator('tr', { hasText: 'agent-old' });
		await expect(oldRow.getByTestId('agent-update-pill')).toHaveText('Update available');
		await expect(
			page.locator('tr', { hasText: 'agent-same' }).getByTestId('agent-update-pill')
		).toHaveCount(0);
		await expect(
			page.locator('tr', { hasText: 'agent-empty-ver' }).getByTestId('agent-update-pill')
		).toHaveCount(0);

		// Detail pages: pill shown only for mismatched version.
		await page.goto(`${server.baseURL}/agents/ag-mismatch`);
		await expect(page.getByTestId('agent-update-pill')).toHaveText('Update available');

		await page.goto(`${server.baseURL}/agents/ag-match`);
		await expect(page.getByText(serverVersion, { exact: true })).toBeVisible();
		await expect(page.getByTestId('agent-update-pill')).toHaveCount(0);

		await page.goto(`${server.baseURL}/agents/ag-empty`);
		await expect(page.getByRole('heading', { name: 'agent-empty-ver', level: 1 })).toBeVisible();
		await expect(page.getByTestId('agent-update-pill')).toHaveCount(0);
	});

	test('keeps default mode (gitops_only=false) unchanged', async ({ page, serverWave2B }) => {
		const server = serverWave2B;
		await login(page, server);

		await page.goto(`${server.baseURL}/repositories`);
		await expect(page.getByTestId('gitops-only-badge')).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'New repository', exact: true })).toBeVisible();

		await page.goto(`${server.baseURL}/sources`);
		await expect(page.getByTestId('gitops-only-badge')).toHaveCount(0);
		await expect(
			page.getByRole('button', { name: 'New source', exact: true }).first()
		).toBeVisible();

		await page.goto(`${server.baseURL}/backups`);
		await expect(page.getByTestId('gitops-only-badge')).toHaveCount(0);
		await expect(page.getByRole('link', { name: 'New backup', exact: true }).first()).toBeVisible();
	});

	test('locks declarative resource mutations and new/config routes in real DREY_GITOPS_ONLY=true mode', async ({
		page,
		serverGitOpsOnly
	}) => {
		const server = serverGitOpsOnly;
		await login(page, server);

		// Overview empty state hides create buttons and offers GitOps Sync.
		await expect(page.getByRole('link', { name: 'New backup', exact: true })).toHaveCount(0);
		await expect(page.getByRole('link', { name: 'Add repository', exact: true })).toHaveCount(0);
		await expect(page.getByRole('link', { name: 'Open GitOps Sync', exact: true })).toBeVisible();

		// List pages display strict-mode badge/banner and hide create buttons.
		await page.goto(`${server.baseURL}/repositories`);
		await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
		await expect(page.getByTestId('gitops-only-banner')).toBeVisible();
		await expect(page.getByRole('button', { name: 'New repository', exact: true })).toHaveCount(0);

		await page.goto(`${server.baseURL}/sources`);
		await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
		await expect(page.getByTestId('gitops-only-banner')).toBeVisible();
		await expect(page.getByRole('button', { name: 'New source', exact: true })).toHaveCount(0);

		await page.goto(`${server.baseURL}/backups`);
		await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
		await expect(page.getByTestId('gitops-only-banner')).toBeVisible();
		await expect(page.getByRole('link', { name: 'New backup', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Pause all', exact: true })).toBeVisible();

		// Direct navigation to forbidden new/config pages renders locked read-only view with no form.
		for (const route of [
			'/repositories/new',
			'/repositories/nonexistent/config',
			'/sources/new',
			'/sources/nonexistent/config',
			'/backups/new',
			'/backups/nonexistent/config'
		]) {
			await page.goto(`${server.baseURL}${route}`);
			await expect(page.getByTestId('gitops-only-locked-page')).toBeVisible();
			await expect(page.locator('input')).toHaveCount(0);
			await expect(page.locator('textarea')).toHaveCount(0);
		}

		// Non-declarative operational pages remain available.
		await page.goto(`${server.baseURL}/agents`);
		await expect(
			page.getByRole('button', { name: 'Register Agent', exact: true }).first()
		).toBeVisible();
		await page.goto(`${server.baseURL}/gitops`);
		await expect(page.getByRole('heading', { name: /GitOps/i, level: 1 })).toBeVisible();
		await page.goto(`${server.baseURL}/jobs`);
		await expect(page.getByRole('heading', { name: 'Jobs', level: 1 })).toBeVisible();
		await expect(
			page.getByText(
				'Read-only workflow definitions. Manage jobs through GitOps; inspect runs, DAG steps, logs, and hook status here.'
			)
		).toBeVisible();
		await expect(
			page.getByText(
				'Create jobs through GitOps to orchestrate backup, check, forget, and approval steps.'
			)
		).toBeVisible();
		await expect(page.getByText(/or API/i)).toHaveCount(0);
		await page.goto(`${server.baseURL}/snapshots`);
		await expect(page.getByRole('heading', { name: 'Snapshots', level: 1 })).toBeVisible();
		await page.goto(`${server.baseURL}/settings`);
		await expect(page.getByRole('tablist', { name: 'Settings sections' })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Preferences', level: 1 })).toBeVisible();

		// Real server rejects direct declarative writes with 403 gitops_only_mode.
		const blockedRepo = await apiRequest<{ error?: { code?: string } }>(
			server,
			'POST',
			'/api/v1/repos',
			{ name: 'e2e-blocked-repo', type: 'local', origin: 'init', location: path.join(server.tempDir, 'blocked-repo'), password: 'blocked-password-123!' }
		);
		expect(blockedRepo.status).toBe(403);
		expect(blockedRepo.data.error?.code).toBe('gitops_only_mode');
	});

	test('locks existing resource detail pages and backup enable switch in gitops_only mode', async ({
		page,
		serverWave2B
	}) => {
		const server = serverWave2B;
		await login(page, server);

		const repoDir = path.join(server.tempDir, 'w2b-lock-repo');
		const srcDir = path.join(server.tempDir, 'w2b-lock-src');
		await fs.mkdir(srcDir, { recursive: true });
		await fs.writeFile(path.join(srcDir, 'data.txt'), 'lock-test\n');

		const { status: repoStatus, data: repo } = await apiRequest<RepoPayload>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: 'w2b-lock-repo',
				type: 'local',
				origin: 'init',
				location: repoDir,
				password: 'wave2b-lock-password-123!'
			}
		);
		expect(repoStatus).toBe(201);

		const { status: srcStatus, data: source } = await apiRequest<SourcePayload>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'w2b-lock-src', paths: [srcDir] }
		);
		expect(srcStatus).toBe(201);

		const { status: backupStatus, data: backup } = await apiRequest<BackupPayload>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: 'w2b-lock-backup',
				repo_id: repo.id,
				source_id: source.id,
				schedule: { enabled: true, cron_expr: '0 4 * * *', timezone: 'UTC', overlap_policy: 'skip' }
			}
		);
		expect(backupStatus).toBe(201);

		// Flip gitops_only=true in GET /api/v1/state responses so real SQLite-backed
		// resources render under strict mode (real backend 403 enforcement is
		// covered above and in TestV012GitOpsOnlyModeSmoke).
		await page.route('**/api/v1/state', async (route) => {
			if (route.request().method() !== 'GET') {
				await route.continue();
				return;
			}
			const response = await route.fetch();
			const body = (await response.json()) as Record<string, unknown>;
			await route.fulfill({
				response,
				json: { ...body, gitops_only: true }
			});
		});

		try {
			// Backup list page: schedule enable switch is locked/disabled.
			await page.goto(`${server.baseURL}/backups`);
			await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
			const backupRow = page.locator('tr', { hasText: backup.name });
			await expect(backupRow).toBeVisible();
			await expect(backupRow.getByRole('switch')).toBeDisabled();

			// Repository detail: badge shown, Config hidden, Check & Unlock allowed.
			await page.goto(`${server.baseURL}/repositories/${repo.id}`);
			await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
			await expect(page.getByRole('link', { name: 'Config', exact: true })).toHaveCount(0);
			await expect(page.getByRole('button', { name: 'Check', exact: true })).toBeVisible();
			await expect(page.getByRole('button', { name: 'Unlock', exact: true })).toBeVisible();

			// Source detail: badge shown, Config/Delete hidden, Copy YAML allowed.
			await page.goto(`${server.baseURL}/sources/${source.id}`);
			await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
			await expect(page.getByRole('link', { name: 'Config', exact: true })).toHaveCount(0);
			await expect(page.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0);
			await expect(page.getByRole('button', { name: 'Copy YAML', exact: true }).first()).toBeVisible();

			// Backup detail: badge shown, Config/Delete hidden, Run now allowed.
			await page.goto(`${server.baseURL}/backups/${backup.id}`);
			await expect(page.getByTestId('gitops-only-badge')).toBeVisible();
			await expect(page.getByRole('link', { name: 'Config', exact: true })).toHaveCount(0);
			await expect(page.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0);
			await expect(page.getByRole('button', { name: 'Run now', exact: true })).toBeVisible();
		} finally {
			await apiRequest<void>(server, 'DELETE', `/api/v1/backups/${backup.id}`);
			await apiRequest<void>(server, 'DELETE', `/api/v1/sources/${source.id}`);
			await apiRequest<void>(server, 'DELETE', `/api/v1/repos/${repo.id}`);
		}
	});
});
