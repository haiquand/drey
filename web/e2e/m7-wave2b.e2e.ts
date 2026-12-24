import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, OWNER_PASSWORD, OWNER_USERNAME, test } from './fixtures';

const NEW_OWNER_PASSWORD = 'Drey-owner-456!';

test.describe.serial('M7 Wave 2B auth and validation matrix', () => {
	test('unauthenticated protected routes redirect, and password change kicks every old session', async ({
		browser,
		page,
		serverAuthMatrix
	}) => {
		const server = serverAuthMatrix;

		// Before first-run setup, protected routes must land on /setup and never
		// render the authenticated shell.
		await page.goto(`${server.baseURL}/backups`);
		await expect(page).toHaveURL(/\/setup$/);
		await expect(
			page.getByRole('heading', { name: 'Create owner account', level: 1 })
		).toBeVisible();
		await expect(page.getByRole('link', { name: 'Backups', exact: true })).toHaveCount(0);

		// First-run setup, then a second independent browser login.
		await page.locator('#setup-username').fill(OWNER_USERNAME);
		await page.locator('#setup-password').fill(OWNER_PASSWORD);
		await page.locator('#setup-confirm').fill(OWNER_PASSWORD);
		await page.getByRole('button', { name: 'Create account & continue' }).click();
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();

		const sessionA =
			(await page.context().cookies(server.baseURL)).find((cookie) => cookie.name === 'drey_session')
				?.value ?? '';
		expect(sessionA).not.toBe('');

		const secondContext = await browser.newContext({
			viewport: { width: 1440, height: 1400 }
		});
		const secondPage = await secondContext.newPage();
		const anonymousContext = await browser.newContext({
			viewport: { width: 1440, height: 1400 }
		});
		const anonymousPage = await anonymousContext.newPage();
		try {
			await secondPage.goto(`${server.baseURL}/login`);
			await secondPage.locator('#login-username').fill(OWNER_USERNAME);
			await secondPage.locator('#login-password').fill(OWNER_PASSWORD);
			await secondPage.getByRole('button', { name: 'Sign in', exact: true }).click();
			await expect(
				secondPage.getByRole('heading', { name: 'Overview', level: 1 })
			).toBeVisible();
			const sessionB =
				(await secondContext.cookies(server.baseURL)).find(
					(cookie) => cookie.name === 'drey_session'
				)?.value ?? '';
			expect(sessionB).not.toBe('');
			expect(sessionB).not.toBe(sessionA);

			// Once initialized, an unauthenticated protected route redirects to /login.
			await anonymousPage.goto(`${server.baseURL}/backups`);
			await expect(anonymousPage).toHaveURL(/\/login$/);
			await expect(
				anonymousPage.getByRole('heading', { name: 'Sign in to Drey', level: 1 })
			).toBeVisible();
			await expect(
				anonymousPage.getByRole('link', { name: 'Backups', exact: true })
			).toHaveCount(0);

			// Change the owner password from the first browser session.
			await page.goto(`${server.baseURL}/settings?tab=account`);
			await expect(page.getByRole('heading', { name: 'Account', level: 1 })).toBeVisible();
			await page.locator('#account-current-password').fill(OWNER_PASSWORD);
			await page.locator('#account-new-password').fill(NEW_OWNER_PASSWORD);
			await page.locator('#account-confirm-password').fill(NEW_OWNER_PASSWORD);
			const changePassword = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					new URL(response.url()).pathname === '/api/v1/auth/password'
			);
			await page.getByRole('button', { name: 'Update password', exact: true }).click();
			expect((await changePassword).status()).toBe(200);

			const successDialog = page.locator('[data-slot="alert-dialog-content"]');
			await expect(successDialog).toBeVisible();
			await expect(
				successDialog.getByRole('heading', { name: 'Password updated', exact: true })
			).toBeVisible();
			await successDialog.getByRole('button', { name: 'Go to sign in', exact: true }).click();
			await expect(page).toHaveURL(/\/login$/);

			// Every pre-change session token is rejected server-side, including the
			// one held by the second browser context.
			for (const token of [sessionA, sessionB]) {
				const status = await fetch(`${server.baseURL}/api/v1/state`, {
					headers: { Cookie: `drey_session=${token}` }
				}).then((response) => response.status);
				expect(status).toBe(401);
			}

			// The second browser is kicked out the next time it touches the app.
			await secondPage.goto(`${server.baseURL}/backups`);
			await expect(secondPage).toHaveURL(/\/login$/);
			await expect(
				secondPage.getByRole('heading', { name: 'Sign in to Drey', level: 1 })
			).toBeVisible();

			// Old password no longer works; the new password signs in cleanly.
			await page.locator('#login-username').fill(OWNER_USERNAME);
			await page.locator('#login-password').fill(OWNER_PASSWORD);
			await page.getByRole('button', { name: 'Sign in', exact: true }).click();
			await expect(page.getByText('Invalid username or password.', { exact: true })).toBeVisible();
			await page.locator('#login-password').fill(NEW_OWNER_PASSWORD);
			await page.getByRole('button', { name: 'Sign in', exact: true }).click();
			await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		} finally {
			await anonymousContext.close();
			await secondContext.close();
		}
	});

	test('form required and duplicate checks block repository, source, backup, agent and token submission', async ({
		page,
		serverWave2B
	}) => {
		const server = serverWave2B;
		await login(page, server);

		const sourceDir = path.join(server.tempDir, 'dup-source-dir');
		const { status: repoStatus, data: repo } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: 'dup-repo',
				type: 'local',
				location: path.join(server.tempDir, 'dup-repo'),
				origin: 'init',
				password: 'e2e-dup-repo-password-2026'
			}
		);
		expect(repoStatus).toBe(201);
		await fs.mkdir(sourceDir, { recursive: true });
		const { status: sourceStatus, data: source } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'dup-source', paths: [sourceDir] }
		);
		expect(sourceStatus).toBe(201);
		const { status: backupStatus } = await apiRequest<unknown>(server, 'POST', '/api/v1/backups', {
			name: 'dup-backup',
			repo_id: repo.id,
			source_id: source.id,
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		});
		expect(backupStatus).toBe(201);
		const { status: agentStatus } = await apiRequest<unknown>(server, 'POST', '/api/v1/agents', {
			name: 'dup-agent'
		});
		expect(agentStatus).toBe(201);
		const { status: tokenStatus } = await apiRequest<unknown>(
			server,
			'POST',
			'/api/v1/auth/tokens',
			{ name: 'dup-token' }
		);
		expect(tokenStatus).toBe(201);

		// Repository form: required name and duplicate name both disable submit.
		await page.goto(`${server.baseURL}/repositories/new`);
		await expect(page.getByRole('heading', { name: 'New repository', level: 1 })).toBeVisible();
		const createRepository = page.getByRole('button', {
			name: 'Create repository',
			exact: true
		});
		await expect(createRepository).toBeDisabled();
		await expect(page.getByText('Repository name is required', { exact: true })).toBeVisible();
		const repoName = page.locator('#repo-name-inp');
		await repoName.fill('dup-repo');
		await expect(
			page.getByText('Name "dup-repo" is already in use', { exact: true })
		).toBeVisible();
		await expect(createRepository).toBeDisabled();
		await repoName.fill('');
		await expect(page.getByText('Repository name is required', { exact: true })).toBeVisible();
		await expect(createRepository).toBeDisabled();

		// Source form: required name and duplicate name both disable submit.
		await page.goto(`${server.baseURL}/sources/new`);
		await expect(page.getByRole('heading', { name: 'New source', level: 1 })).toBeVisible();
		const createSource = page.getByRole('button', { name: 'Create source', exact: true });
		await expect(createSource).toBeDisabled();
		await expect(page.getByText('Source name is required', { exact: true })).toBeVisible();
		const sourceName = page.locator('#source-name');
		await sourceName.fill('dup-source');
		await expect(
			page.getByText('Name "dup-source" is already in use', { exact: true })
		).toBeVisible();
		await expect(createSource).toBeDisabled();
		await sourceName.fill('   ');
		await expect(createSource).toBeDisabled();

		// Backup form: required name, duplicate name, then unique name enables submit.
		await page.goto(`${server.baseURL}/backups/new`);
		await expect(page.getByRole('heading', { name: 'New backup', level: 1 })).toBeVisible();
		const createBackup = page.getByRole('button', { name: 'Create backup', exact: true });
		await expect(createBackup).toBeDisabled();
		await expect(page.getByText('Backup name is required.', { exact: true })).toBeVisible();
		await page.locator('#backup-name').fill('dup-backup');
		await expect(
			page.getByText('Name "dup-backup" is already in use.', { exact: true })
		).toBeVisible();
		await expect(page.getByText('Duplicate name', { exact: true })).toBeVisible();
		await expect(createBackup).toBeDisabled();
		await page.locator('#backup-name').fill('   ');
		await expect(page.getByText('Backup name is required.', { exact: true })).toBeVisible();
		await expect(createBackup).toBeDisabled();
		await page.locator('#backup-name').fill('unique-backup');
		await expect(page.getByText('Name is available.', { exact: true })).toBeVisible();
		// New backups default to a scheduled draft, so a valid cron is required too.
		await page.locator('#backup-cron').fill('0 2 * * *');
		await expect(page.getByText('Ready to create', { exact: true })).toBeVisible();
		await expect(createBackup).toBeEnabled();

		// Agent registration dialog: duplicate name disables create.
		await page.goto(`${server.baseURL}/agents`);
		await expect(page.getByRole('heading', { name: 'Agents', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Register Agent', exact: true }).first().click();
		const agentDialog = page.getByRole('dialog');
		await expect(agentDialog).toBeVisible();
		const agentName = agentDialog.locator('#agent-name');
		const createAgent = agentDialog.getByRole('button', {
			name: 'Create & continue',
			exact: true
		});
		await expect(createAgent).toBeDisabled();
		await agentName.fill('dup-agent');
		await expect(
			agentDialog.getByText('Name "dup-agent" is already in use', { exact: true })
		).toBeVisible();
		await expect(createAgent).toBeDisabled();
		await agentName.fill('');
		await expect(createAgent).toBeDisabled();

		// Personal token dialog: duplicate name stays open with an inline error.
		await page.goto(`${server.baseURL}/settings?tab=account`);
		await expect(page.getByRole('heading', { name: 'Account', level: 1 })).toBeVisible();
		await expect(page.getByText('dup-token', { exact: true }).first()).toBeVisible();
		await page.getByRole('button', { name: 'Create token', exact: true }).click();
		const tokenDialog = page.getByRole('dialog').filter({ hasText: 'New personal API token' });
		await expect(tokenDialog).toBeVisible();
		await tokenDialog.locator('#token-name').fill('dup-token');
		await tokenDialog.getByRole('button', { name: 'Create token', exact: true }).click();
		await expect(
			tokenDialog.getByText('A token with this name already exists.', { exact: true })
		).toBeVisible();
		await expect(tokenDialog).toBeVisible();
	});
});
