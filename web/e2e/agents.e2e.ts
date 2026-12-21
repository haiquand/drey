import path from 'node:path';
import { apiRequest, expect, login, test } from './fixtures';

interface AgentResponse {
	id: string;
	name: string;
	token?: string;
	online: boolean;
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

test.describe.serial('Remote Agents UI', () => {
	test('create token, grant repo, bind remote backup, then revoke', async ({ page, serverAgents }) => {
		const server = serverAgents;
		await login(page, server);

		const repoName = 'e2e-agent-repo';
		const repoLocation = path.join(server.tempDir, 'agent-repo');
		const { status: repoStatus, data: repo } = await apiRequest<{ id: string; name: string }>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: repoName,
				type: 'local',
				location: repoLocation,
				origin: 'init',
				password: 'e2e-agent-repo-password-2026'
			}
		);
		expect(repoStatus).toBe(201);

		const agentName = 'e2e-remote-agent';
		await page.goto(`${server.baseURL}/agents`);
		await expect(page.getByRole('heading', { name: 'Agents', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Create Agent' }).first().click();

		const createDialog = page.getByRole('dialog');
		await expect(createDialog).toBeVisible();
		await createDialog.locator('#agent-name').fill(agentName);
		const createAgentPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/agents')
		);
		await createDialog.getByRole('button', { name: 'Create agent', exact: true }).click();
		const createAgentResponse = await createAgentPromise;
		expect(createAgentResponse.status()).toBe(201);
		const createdAgent = (await createAgentResponse.json()) as AgentResponse;
		expect(createdAgent.token).toMatch(/^drey_ag_/);

		await expect(createDialog.getByText('This token is shown once', { exact: true })).toBeVisible();
		await expect(createDialog.locator('#agent-created-token')).toHaveValue(createdAgent.token ?? '');
		const commandBlock = createDialog.locator('[data-slot="code-block"]').first();
		await expect(commandBlock).toBeVisible();
		await expect(commandBlock).toContainText(`drey-agent --server ${server.baseURL}`);
		await expect(commandBlock).toContainText(`--token ${createdAgent.token}`);
		await createDialog.getByRole('button', { name: 'Done', exact: true }).click();
		await expect(createDialog).toBeHidden();

		const agentRow = page.getByRole('row').filter({ hasText: agentName }).first();
		await expect(agentRow).toBeVisible();
		await expect(agentRow).toContainText('Offline');

		// Assign an append_only repository grant through the Grants dialog.
		await agentRow.getByRole('button', { name: 'Grants', exact: true }).click();
		const grantsDialog = page.getByRole('dialog');
		await expect(grantsDialog).toBeVisible();
		await expect(grantsDialog.getByText(`Repository grants · ${agentName}`, { exact: true })).toBeVisible();
		await expect(grantsDialog.locator('#grant-repo')).toContainText(repoName);
		await expect(grantsDialog.locator('#grant-permission')).toContainText('Append only');
		const saveGrantPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				response.url().includes(`/api/v1/agents/${createdAgent.id}/grants/${repo.id}`)
		);
		await grantsDialog.getByRole('button', { name: 'Save grant', exact: true }).click();
		const saveGrantResponse = await saveGrantPromise;
		expect(saveGrantResponse.status()).toBe(200);
		const savedGrant = (await saveGrantResponse.json()) as GrantResponse;
		expect(savedGrant.permission).toBe('append_only');
		await expect(grantsDialog.getByText(repoName, { exact: true }).first()).toBeVisible();
		await expect(grantsDialog.getByText('Append only', { exact: true }).first()).toBeVisible();
		await grantsDialog.getByRole('button', { name: 'Close', exact: true }).click();
		await expect(grantsDialog).toBeHidden();
		await expect(agentRow.locator('td').nth(4)).toContainText('1');

		// Create a Backup bound to the remote Agent using manual remote paths.
		await page.goto(`${server.baseURL}/backups`);
		await page.getByRole('button', { name: 'Create backup' }).first().click();
		const backupDialog = page.getByRole('dialog');
		await expect(backupDialog).toBeVisible();
		await backupDialog.locator('#backup-name').fill('e2e-agent-backup');
		await expect(backupDialog.locator('#backup-execution-node')).toContainText('Local (Server)');
		await expect(backupDialog.locator('#backup-source')).toBeVisible();

		await backupDialog.locator('#backup-execution-node').click();
		await page.getByRole('option', { name: new RegExp(agentName) }).click();
		await expect(backupDialog.locator('#backup-execution-node')).toContainText(agentName);
		await expect(backupDialog.locator('#backup-source')).toHaveCount(0);
		const remotePaths = backupDialog.locator('#backup-remote-paths');
		await expect(remotePaths).toBeVisible();
		await expect(backupDialog).toContainText(/evaluated\s+on the selected remote host/i);
		const remotePath = path.join(server.tempDir, 'remote-data');
		await remotePaths.fill(`${remotePath}\n${path.join(server.tempDir, 'remote-extra')}`);
		await backupDialog.locator('#backup-schedule-cron').fill('0 3 * * *');
		await backupDialog.locator('#backup-schedule-timezone').fill('UTC');

		const createBackupPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/backups')
		);
		await backupDialog.getByRole('button', { name: 'Create backup', exact: true }).click();
		const createBackupResponse = await createBackupPromise;
		expect(createBackupResponse.status()).toBe(201);
		const createdBackup = (await createBackupResponse.json()) as BackupResponse;
		expect(createdBackup.agent_id).toBe(createdAgent.id);
		expect(createdBackup.sources).toEqual([
			remotePath,
			path.join(server.tempDir, 'remote-extra')
		]);
		expect(createdBackup.source_id ?? '').toBe('');
		await expect(backupDialog).toBeHidden();
		await expect(page.getByRole('heading', { name: 'e2e-agent-backup', level: 2 })).toBeVisible();
		await expect(page.getByText(`Agent: ${agentName}`, { exact: true })).toBeVisible();
		await expect(page.getByText(remotePath, { exact: true })).toBeVisible();

		// Revoke the Agent and verify the status transitions to Revoked.
		await page.goto(`${server.baseURL}/agents`);
		const revokeRow = page.getByRole('row').filter({ hasText: agentName }).first();
		await expect(revokeRow).toBeVisible();
		await revokeRow.getByRole('button', { name: 'Revoke', exact: true }).click();
		const confirmDialog = page.getByRole('dialog');
		await expect(confirmDialog).toBeVisible();
		const revokePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				response.url().endsWith(`/api/v1/agents/${createdAgent.id}/revoke`)
		);
		await confirmDialog.getByRole('button', { name: 'Revoke Agent', exact: true }).click();
		const revokeResponse = await revokePromise;
		expect(revokeResponse.status()).toBe(200);
		await expect(confirmDialog).toBeHidden();
		await expect(revokeRow).toContainText('Revoked');

		const { status: agentStatus, data: revokedAgent } = await apiRequest<AgentResponse>(
			server,
			'GET',
			`/api/v1/agents/${createdAgent.id}`
		);
		expect(agentStatus).toBe(200);
		expect(revokedAgent.revoked_at).toBeTruthy();
	});
});
