import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface AgentResponse {
	id: string;
	name: string;
	token?: string;
	masked: string;
	online: boolean;
	last_seen_at?: string;
	revoked_at?: string;
	granted_repo_count: number;
}

interface GrantResponse {
	id: string;
	agent_id: string;
	repo_id: string;
	permission: string;
}

interface BackupResponse {
	id: string;
	name: string;
	agent_id?: string;
	source_id?: string;
	sources?: string[];
}

async function createLocalRepo(
	server: DreyServer,
	name: string
): Promise<{ id: string; name: string }> {
	const location = path.join(server.tempDir, name);
	const { status, data } = await apiRequest<{ id: string; name: string }>(
		server,
		'POST',
		'/api/v1/repos',
		{
			name,
			type: 'local',
			location,
			origin: 'init',
			password: 'e2e-agent-repo-password-2026'
		}
	);
	expect(status).toBe(201);
	return data;
}

async function createAgent(
	server: DreyServer,
	name: string
): Promise<AgentResponse> {
	const { status, data } = await apiRequest<AgentResponse>(server, 'POST', '/api/v1/agents', {
		name
	});
	expect(status).toBe(201);
	return data;
}

async function bindSourceAndBackup(
	server: DreyServer,
	repoId: string,
	agentId: string,
	sourceName: string,
	backupName: string
): Promise<{ sourceId: string; backupId: string }> {
	const { status: sourceStatus, data: source } = await apiRequest<{ id: string; name: string }>(
		server,
		'POST',
		'/api/v1/sources',
		{
			name: sourceName,
			agent_id: agentId,
			paths: [
				path.join(server.tempDir, `${sourceName}-a`),
				path.join(server.tempDir, `${sourceName}-b`)
			]
		}
	);
	expect(sourceStatus).toBe(201);
	const { status: backupStatus, data: backup } = await apiRequest<BackupResponse>(
		server,
		'POST',
		'/api/v1/backups',
		{
			name: backupName,
			repo_id: repoId,
			source_id: source.id,
			agent_id: agentId,
			schedule: {
				enabled: false,
				cron_expr: '',
				timezone: 'UTC',
				overlap_policy: 'skip'
			}
		}
	);
	expect(backupStatus).toBe(201);
	return { sourceId: source.id, backupId: backup.id };
}

test.describe.serial('Remote Agents UI', () => {
	test('register flow validates name, reveals token once, and generates CLI/Docker commands', async ({
		page,
		serverAgents
	}) => {
		const server = serverAgents;
		await login(page, server);
		await page
			.context()
			.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: server.baseURL });

		await createLocalRepo(server, 'e2e-agent-register-repo');
		const agentName = 'e2e-remote-agent';

		await page.goto(`${server.baseURL}/agents`);
		await expect(page.getByRole('heading', { name: 'Agents', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Register Agent', exact: true }).first().click();

		const dialog = page.getByRole('dialog');
		await expect(dialog).toBeVisible();
		await expect(dialog.getByRole('heading', { name: 'Register Agent', exact: true })).toBeVisible();

		const nameInput = dialog.locator('#agent-name');
		await nameInput.fill('Bad Name');
		await expect(dialog.getByText('Use lowercase letters, digits, hyphens or underscores', { exact: false })).toBeVisible();
		await expect(dialog.getByRole('button', { name: 'Create & continue', exact: true })).toBeDisabled();

		await nameInput.fill(agentName);
		await expect(dialog.getByText('Name available', { exact: true })).toBeVisible();

		const createPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/agents')
		);
		await dialog.getByRole('button', { name: 'Create & continue', exact: true }).click();
		const createResponse = await createPromise;
		expect(createResponse.status()).toBe(201);
		const createdAgent = (await createResponse.json()) as AgentResponse;
		expect(createdAgent.token).toMatch(/^drey_ag_/);
		const token = createdAgent.token ?? '';

		await expect(dialog.getByText('Copy this token now', { exact: true })).toBeVisible();
		await expect(dialog.locator('#agent-created-token')).toHaveText(token);

		const commandBlock = dialog.locator('[data-slot="agent-startup-command"]');
		await expect(commandBlock).toContainText(`DREY_AGENT_TOKEN='${token}'`);
		await expect(commandBlock).toContainText(`DREY_SERVER_URL='${server.baseURL}'`);
		await expect(commandBlock).not.toContainText('/api/v1/agents/ws');
		await expect(commandBlock).not.toContainText('--token');

		await dialog.getByRole('tab', { name: 'Docker', exact: true }).click();
		await expect(commandBlock).toContainText('ghcr.io/haiquand/drey-agent:latest');
		await expect(commandBlock).toContainText('-v /path/to/backup:/data:ro');
		await expect(commandBlock).toContainText(`-e DREY_AGENT_TOKEN='${token}'`);
		await expect(commandBlock).toContainText(`-e DREY_SERVER_URL='${server.baseURL}'`);
		await expect(commandBlock).not.toContainText('/api/v1/agents/ws');
		await expect(commandBlock).not.toContainText('--token');

		// Closing before copying must be intercepted by the one-time-token guard.
		await dialog.getByRole('button', { name: 'Close', exact: true }).click();
		const guardDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(guardDialog).toBeVisible();
		await expect(guardDialog.getByRole('heading', { name: 'Token not copied yet', exact: true })).toBeVisible();
		await guardDialog.getByRole('button', { name: 'Keep copying', exact: true }).click();
		await expect(dialog).toBeVisible();
		await expect(dialog.locator('#agent-created-token')).toHaveText(token);

		await dialog.getByRole('button', { name: 'Copy token', exact: true }).click();
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Agent token copied' })).toBeVisible();
		await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(token);

		await dialog.getByRole('button', { name: "I've saved it, close", exact: true }).click();
		await expect(dialog).toBeHidden();

		const agentRow = page.getByRole('row').filter({ hasText: agentName }).first();
		await expect(agentRow).toBeVisible();
		await expect(agentRow).toContainText('Waiting for first connection');
		await expect(agentRow).toContainText('drey_ag_••••');
		await expect(agentRow).not.toContainText(token);
	});

	test('detail grants append_only, shows bound resources, revokes into read-only and blocks bound delete', async ({
		page,
		serverAgents
	}) => {
		const server = serverAgents;
		await login(page, server);

		const repo = await createLocalRepo(server, 'e2e-agent-detail-repo');
		const agent = await createAgent(server, 'e2e-detail-agent');

		await page.goto(`${server.baseURL}/agents`);
		const agentRow = page.getByRole('row').filter({ hasText: 'e2e-detail-agent' }).first();
		await expect(agentRow).toBeVisible();
		await agentRow.getByRole('link', { name: 'e2e-detail-agent', exact: true }).click();
		await expect(page).toHaveURL(new RegExp(`/agents/${agent.id}$`));

		await expect(page.getByRole('heading', { name: 'e2e-detail-agent', level: 1 })).toBeVisible();
		await expect(page.getByText('Waiting for first connection — node details will be reported automatically once the agent comes online.', { exact: true })).toBeVisible();
		await expect(page.getByText('drey_ag_••••', { exact: false }).first()).toBeVisible();
		for (const label of ['Hostname', 'OS / Arch', 'Agent version', 'Last seen', 'Created at']) {
			await expect(page.getByText(label, { exact: true })).toBeVisible();
		}

		const authCard = page.locator('[data-slot="card"]').filter({ hasText: 'Authorized repositories' }).first();
		await expect(authCard).toBeVisible();
		await expect(authCard.getByText('append_only', { exact: true }).first()).toBeVisible();
		await expect(authCard.getByText('This agent can only append new snapshots', { exact: false })).toBeVisible();
		await expect(authCard.getByText('Full', { exact: true })).toHaveCount(0);
		await expect(authCard.getByText(repo.name, { exact: true })).toBeVisible();

		const grantSwitch = authCard.getByRole('switch', { name: `Append-only access to ${repo.name}` });
		await expect(grantSwitch).toHaveAttribute('aria-checked', 'false');
		const grantPromise = page.waitForRequest(
			(request) =>
				request.method() === 'PUT' &&
				request.url().includes(`/api/v1/agents/${agent.id}/grants/${repo.id}`)
		);
		const grantResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				response.url().includes(`/api/v1/agents/${agent.id}/grants/${repo.id}`)
		);
		await grantSwitch.click();
		const grantRequest = await grantPromise;
		expect(grantRequest.postDataJSON()).toEqual({ permission: 'append_only' });
		const grantResponse = await grantResponsePromise;
		expect(grantResponse.status()).toBe(200);
		const savedGrant = (await grantResponse.json()) as GrantResponse;
		expect(savedGrant.permission).toBe('append_only');
		await expect(grantSwitch).toHaveAttribute('aria-checked', 'true');
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: `Append access granted: ${repo.name}` })).toBeVisible();

		const boundCard = page.locator('[data-slot="card"]').filter({ hasText: 'Bound resources' }).first();
		await expect(boundCard.getByText('No sources or backups bound yet', { exact: true })).toBeVisible();

		const { sourceId, backupId } = await bindSourceAndBackup(
			server,
			repo.id,
			agent.id,
			'e2e-detail-source',
			'e2e-detail-backup'
		);

		await page.reload();
		await expect(page.getByRole('heading', { name: 'e2e-detail-agent', level: 1 })).toBeVisible();
		const loadedBound = page.locator('[data-slot="card"]').filter({ hasText: 'Bound resources' }).first();
		const sourceLink = loadedBound.getByRole('link', { name: /e2e-detail-source/ });
		await expect(sourceLink).toBeVisible();
		await expect(sourceLink).toContainText('2 paths');
		await expect(sourceLink).toHaveAttribute('href', `/sources/${sourceId}`);
		const backupLink = loadedBound.getByRole('link', { name: /e2e-detail-backup/ });
		await expect(backupLink).toBeVisible();
		await expect(backupLink).toHaveAttribute('href', `/backups/${backupId}`);
		// Bound sources use a neutral path-count pill, never Backup's Success badge.
		// Remote sources live on the Agent host, so the server never reports local missing_paths.
		await expect(sourceLink).not.toContainText('Success');
		await expect(sourceLink).not.toContainText('Some paths are missing on the server host');

		await page.getByRole('button', { name: 'Revoke', exact: true }).click();
		const revokeDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(revokeDialog).toBeVisible();
		await expect(revokeDialog.getByRole('heading', { name: 'Revoke agent "e2e-detail-agent"?', exact: true })).toBeVisible();
		const revokePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				response.url().endsWith(`/api/v1/agents/${agent.id}/revoke`)
		);
		await revokeDialog.getByRole('button', { name: 'Revoke agent', exact: true }).click();
		expect((await revokePromise).status()).toBe(200);
		await expect(revokeDialog).toBeHidden();
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Agent revoked: e2e-detail-agent' })).toBeVisible();
		await expect(page.getByText('Revoked', { exact: true }).first()).toBeVisible();
		await expect(page.getByRole('button', { name: 'Revoke', exact: true })).toHaveCount(0);
		await expect(page.getByText('This agent has been revoked', { exact: true })).toBeVisible();
		await expect(page.getByText('Read-only', { exact: true })).toBeVisible();
		const lockedSwitch = page.getByRole('switch', { name: `Append-only access to ${repo.name}` });
		await expect(lockedSwitch).toBeDisabled();

		const deleteButton = page.getByRole('button', { name: 'Delete', exact: true });
		await expect(deleteButton).toBeDisabled();
		const blockedTrigger = page.locator('span[aria-label^="Still bound to"]').first();
		await blockedTrigger.hover();
		const tooltip = page.locator('[data-slot="tooltip-content"]').first();
		await expect(tooltip).toBeVisible();
		await expect(tooltip).toContainText('e2e-detail-source');
		await expect(tooltip).toContainText('e2e-detail-backup');

		await page.goto(`${server.baseURL}/agents`);
		const revokedRow = page.getByRole('row').filter({ hasText: 'e2e-detail-agent' }).first();
		await expect(revokedRow).toBeVisible();
		await expect(revokedRow).toContainText('Revoked');
		const quickDelete = revokedRow.getByRole('button', { name: 'Delete agent', exact: true });
		await expect(quickDelete).toBeDisabled();
		await revokedRow.locator('span[aria-label^="Still bound to"]').first().hover();
		const listTooltip = page.locator('[data-slot="tooltip-content"]').first();
		await expect(listTooltip).toBeVisible();
		await expect(listTooltip).toContainText('e2e-detail-source');
		await expect(listTooltip).toContainText('e2e-detail-backup');
	});

	test('backend 409 on delete shows reference names and unbound delete requires exact name', async ({
		page,
		serverAgents
	}) => {
		const server = serverAgents;
		await login(page, server);

		const repo = await createLocalRepo(server, 'e2e-agent-conflict-repo');
		const agent = await createAgent(server, 'e2e-conflict-agent');
		await page.goto(`${server.baseURL}/agents/${agent.id}`);
		await expect(page.getByRole('heading', { name: 'e2e-conflict-agent', level: 1 })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Delete', exact: true })).toBeEnabled();

		// Bind after detail load so the UI still thinks deletion is possible and
		// the backend 409 path must surface the reference names gracefully.
		await bindSourceAndBackup(
			server,
			repo.id,
			agent.id,
			'e2e-conflict-source',
			'e2e-conflict-backup'
		);

		await page.getByRole('button', { name: 'Delete', exact: true }).click();
		const deleteDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(deleteDialog).toBeVisible();
		await expect(deleteDialog.getByRole('heading', { name: 'Delete agent "e2e-conflict-agent"?', exact: true })).toBeVisible();
		const confirmInput = deleteDialog.locator('#delete-agent-confirm');
		await confirmInput.fill('e2e-conflict-agent');
		const deletePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				response.url().endsWith(`/api/v1/agents/${agent.id}`)
		);
		await deleteDialog.getByRole('button', { name: 'I understand, delete', exact: true }).click();
		expect((await deletePromise).status()).toBe(409);
		await expect(deleteDialog.getByText('Agent is still bound', { exact: true })).toBeVisible();
		await expect(deleteDialog).toContainText('e2e-conflict-source');
		await expect(deleteDialog).toContainText('e2e-conflict-backup');
		await expect(deleteDialog).toBeVisible();
		await deleteDialog.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(deleteDialog).toBeHidden();

		// A revoked, unbound agent can be deleted from the list via exact-name confirmation.
		const deletable = await createAgent(server, 'e2e-delete-agent');
		const revokeResponse = await apiRequest(server, 'POST', `/api/v1/agents/${deletable.id}/revoke`);
		expect(revokeResponse.status).toBe(200);
		await page.goto(`${server.baseURL}/agents`);
		const row = page.getByRole('row').filter({ hasText: 'e2e-delete-agent' }).first();
		await expect(row).toBeVisible();
		await expect(row).toContainText('Revoked');
		await row.getByRole('button', { name: 'Delete agent', exact: true }).click();
		const listDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(listDialog).toBeVisible();
		const listConfirm = listDialog.locator('#delete-agent-confirm');
		const confirmButton = listDialog.getByRole('button', { name: 'I understand, delete', exact: true });
		await listConfirm.fill('wrong-name');
		await expect(confirmButton).toBeDisabled();
		await listConfirm.fill('e2e-delete-agent');
		await expect(confirmButton).toBeEnabled();
		const listDeletePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				response.url().endsWith(`/api/v1/agents/${deletable.id}`)
		);
		await confirmButton.click();
		expect((await listDeletePromise).status()).toBe(204);
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Deleted agent: e2e-delete-agent' })).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: 'e2e-delete-agent' })).toHaveCount(0);
	});

	test('deleting an unbound agent from detail returns to /agents', async ({ page, serverAgents }) => {
		const server = serverAgents;
		await login(page, server);
		const agent = await createAgent(server, 'e2e-detail-delete-agent');
		await page.goto(`${server.baseURL}/agents/${agent.id}`);
		await expect(page.getByRole('heading', { name: 'e2e-detail-delete-agent', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Delete', exact: true }).click();
		const dialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(dialog).toBeVisible();
		await dialog.locator('#delete-agent-confirm').fill('e2e-detail-delete-agent');
		const deletePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				response.url().endsWith(`/api/v1/agents/${agent.id}`)
		);
		await dialog.getByRole('button', { name: 'I understand, delete', exact: true }).click();
		expect((await deletePromise).status()).toBe(204);
		await expect(page).toHaveURL(/\/agents$/);
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Deleted agent: e2e-detail-delete-agent' })).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: 'e2e-detail-delete-agent' })).toHaveCount(0);
	});
});
