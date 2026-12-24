import { execFileSync } from 'node:child_process';
import { promises as fs } from 'node:fs';
import path from 'node:path';
import {
	apiRequest,
	expect,
	login,
	OWNER_PASSWORD,
	OWNER_USERNAME,
	test,
	type DreyServer
} from './fixtures';

interface CreatedRepository {
	id: string;
	name: string;
}

interface CreatedSource {
	id: string;
	name: string;
}

interface CreatedBackup {
	id: string;
	name: string;
	managed_by: string;
}

interface SyncPlanResponse {
	commit_sha: string;
	counts: { create: number };
}

function runGit(cwd: string, args: string[]): string {
	return execFileSync('git', args, {
		cwd,
		encoding: 'utf8',
		stdio: ['ignore', 'pipe', 'pipe'],
		env: {
			...process.env,
			GIT_CONFIG_NOSYSTEM: '1',
			GIT_TERMINAL_PROMPT: '0'
		}
	}).trim();
}

async function createGitFixture(
	workRoot: string,
	files: Record<string, string>
): Promise<{ bare: string; commit: string }> {
	const root = path.join(workRoot, 'backups-v3-gitops-fixture');
	const bare = path.join(root, 'repo.git');
	const work = path.join(root, 'work');
	await fs.mkdir(root, { recursive: true });
	runGit(root, ['init', '--bare', '-b', 'main', bare]);
	runGit(root, ['init', '-b', 'main', work]);
	runGit(work, ['config', 'user.email', 'e2e@example.test']);
	runGit(work, ['config', 'user.name', 'Drey E2E']);
	runGit(work, ['config', 'commit.gpgsign', 'false']);
	runGit(work, ['remote', 'add', 'origin', bare]);
	for (const [relPath, content] of Object.entries(files)) {
		const fullPath = path.join(work, relPath);
		await fs.mkdir(path.dirname(fullPath), { recursive: true });
		await fs.writeFile(fullPath, content, 'utf8');
	}
	runGit(work, ['add', '-A']);
	runGit(work, ['commit', '--allow-empty', '-m', 'e2e backups v3 bundle']);
	runGit(work, ['push', 'origin', 'main']);
	const commit = runGit(work, ['rev-parse', 'HEAD']);
	return { bare, commit };
}

test.describe.serial('Owner auth setup and login flow', () => {
	test('first-run setup, cookie session, logout and login errors', async ({ page, serverOwnerAuth }) => {
		const server = serverOwnerAuth;
		await page.goto(server.baseURL);
		await expect(page).toHaveURL(/\/setup$/);
		await expect(page.getByRole('heading', { name: 'Create owner account', level: 1 })).toBeVisible();
		await expect(page.getByRole('link', { name: 'Backups', exact: true })).toHaveCount(0);

		await page.locator('#setup-username').fill(OWNER_USERNAME);
		await page.locator('#setup-password').fill('short');
		await page.locator('#setup-confirm').fill('different');
		await expect(page.getByText('Passwords do not match.', { exact: true })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Create account & continue' })).toBeDisabled();

		await page.locator('#setup-password').fill('Drey-owner-123!');
		await expect(page.getByText('Strong', { exact: true })).toBeVisible();
		await page.locator('#setup-confirm').fill('Drey-owner-123!');
		await page.getByRole('button', { name: 'Create account & continue' }).click();
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();

		const cookies = await page.context().cookies(server.baseURL);
		const sessionCookie = cookies.find((cookie) => cookie.name === 'drey_session');
		expect(sessionCookie?.httpOnly).toBe(true);
		const revokedSessionToken = sessionCookie?.value ?? '';
		expect(revokedSessionToken).not.toBe('');

		// Re-login through the account capsule menu and verify logout.
		await page.goto(server.baseURL);
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		await page.locator('button').filter({ hasText: OWNER_USERNAME }).last().click();
		await page.getByRole('menuitem', { name: 'Log out', exact: true }).click();
		const logoutDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(logoutDialog).toBeVisible();
		await logoutDialog.getByRole('button', { name: 'Log out', exact: true }).click();
		await expect(page).toHaveURL(/\/login$/);

		// Logout is awaited: reload stays on /login, cookie is gone, and the old
		// session token is rejected server-side.
		await page.reload();
		await expect(page).toHaveURL(/\/login$/);
		await expect(page.getByRole('heading', { name: 'Sign in to Drey', level: 1 })).toBeVisible();
		const postLogoutCookies = await page.context().cookies(server.baseURL);
		expect(postLogoutCookies.some((cookie) => cookie.name === 'drey_session')).toBe(false);
		const revokedCheck = await fetch(`${server.baseURL}/api/v1/repos`, {
			headers: { Cookie: `drey_session=${revokedSessionToken}` }
		});
		expect(revokedCheck.status).toBe(401);

		// Registration is closed: /setup redirects to /login once initialized.
		await page.goto(`${server.baseURL}/setup`);
		await expect(page).toHaveURL(/\/login$/);
		await expect(page.getByRole('heading', { name: 'Sign in to Drey', level: 1 })).toBeVisible();

		// Wrong credentials show an inline rose alert.
		await page.locator('#login-username').fill(OWNER_USERNAME);
		await page.locator('#login-password').fill('wrong-password');
		await page.getByRole('button', { name: 'Sign in', exact: true }).click();
		await expect(page.getByText('Invalid username or password.', { exact: true })).toBeVisible();

		await page.locator('#login-password').fill('Drey-owner-123!');
		await page.getByRole('button', { name: 'Sign in', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
	});
});

test.describe.serial('Backups V3 real API flows', () => {
	test('list, global pause banner and centered Undo toast, detail, editor guards and GitOps read-only', async ({
		page,
		serverBackupsV3
	}) => {
		const server: DreyServer = serverBackupsV3;
		await login(page, server);

		const repoDir = path.join(server.tempDir, 'ui-restic-repo');
		const sourceDir = path.join(server.tempDir, 'ui-source');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'sample.txt'), 'ui source payload\n');

		const { status: repoStatus, data: repo } = await apiRequest<CreatedRepository>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: 'e2e-ui-repo',
				type: 'local',
				location: repoDir,
				origin: 'init',
				password: 'e2e-ui-repo-password-2026'
			}
		);
		expect(repoStatus).toBe(201);
		const { status: sourceStatus, data: source } = await apiRequest<CreatedSource>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'e2e-ui-source', paths: [sourceDir] }
		);
		expect(sourceStatus).toBe(201);
		const { status: backupStatus, data: backup } = await apiRequest<CreatedBackup>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: 'e2e-ui-backup',
				repo_id: repo.id,
				source_id: source.id,
				tags: ['daily', 'e2e'],
				retention: { keep_last: 3, keep_daily: 7 },
				schedule: {
					enabled: true,
					cron_expr: '0 3 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			}
		);
		expect(backupStatus).toBe(201);
		const { status: disposableStatus, data: disposable } = await apiRequest<CreatedBackup>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: 'e2e-delete-me',
				repo_id: repo.id,
				source_id: source.id,
				schedule: {
					enabled: false,
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			}
		);
		expect(disposableStatus).toBe(201);

		// Create a GitOps-managed backup through the real sync plan/apply flow.
		const gitRepoDir = path.join(server.tempDir, 'gitops-restic-repo');
		const gitSourceDir = path.join(server.tempDir, 'gitops-source');
		await fs.mkdir(gitSourceDir, { recursive: true });
		await fs.writeFile(path.join(gitSourceDir, 'gitops.txt'), 'gitops source payload\n');
		const bundleYAML = `version: 1
repositories:
  - name: e2e-gitops-repo
    type: local
    location: ${JSON.stringify(gitRepoDir)}
    password: "e2e-gitops-repo-password-2026"
sources:
  - name: e2e-gitops-source
    paths:
      - ${JSON.stringify(gitSourceDir)}
backups:
  - name: e2e-gitops-backup
    repo_name: e2e-gitops-repo
    source_name: e2e-gitops-source
    tags:
      - gitops
    retention:
      keep_last: 2
    on:
      cron: "0 4 * * *"
      timezone: UTC
      overlap: skip
`;
		const fixture = await createGitFixture(server.tempDir, {
			'bundle/bundle.yaml': bundleYAML
		});
		const { status: syncStatus, data: sync } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/syncs',
			{
				name: 'e2e-backups-sync',
				repo_url: fixture.bare,
				branch: 'main',
				scan_paths: ['bundle'],
				auth_type: 'none'
			}
		);
		expect(syncStatus).toBe(201);
		const { status: planStatus, data: plan } = await apiRequest<SyncPlanResponse>(
			server,
			'POST',
			`/api/v1/syncs/${sync.id}/plan`
		);
		expect(planStatus).toBe(200);
		expect(plan.commit_sha).toBe(fixture.commit);
		const { status: applyStatus } = await apiRequest<unknown>(
			server,
			'POST',
			`/api/v1/syncs/${sync.id}/apply`,
			{ expected_commit_sha: plan.commit_sha }
		);
		expect(applyStatus).toBe(200);
		const { data: backupList } = await apiRequest<{ backups: CreatedBackup[] }>(
			server,
			'GET',
			'/api/v1/backups'
		);
		const gitBackup = (backupList.backups ?? []).find(
			(candidate) => candidate.name === 'e2e-gitops-backup'
		);
		expect(gitBackup?.managed_by).toBe('git:e2e-backups-sync');
		if (!gitBackup) throw new Error('gitops backup was not created');

		await page.goto(`${server.baseURL}/backups`);
		await expect(page.getByRole('heading', { name: 'Backups', level: 1 })).toBeVisible();
		await expect(page.getByRole('link', { name: 'e2e-ui-backup', exact: true })).toBeVisible();
		await expect(page.getByRole('link', { name: 'e2e-gitops-backup', exact: true })).toBeVisible();

		const gitRow = page.getByRole('row').filter({ hasText: 'e2e-gitops-backup' }).first();
		await expect(gitRow.getByText('YAML', { exact: true })).toBeVisible();
		await expect(gitRow.getByRole('switch')).toBeDisabled();
		await expect(gitRow.getByRole('button', { name: 'Run now' })).toBeEnabled();

		// Pause all confirms counts, shows amber banner + centered Undo toast.
		await page.getByRole('button', { name: 'Pause all', exact: true }).click();
		const dialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(dialog).toBeVisible();
		await expect(dialog.getByText('1 UI-managed backups will pause.', { exact: true })).toBeVisible();
		await expect(dialog.getByText('1 GitOps-managed backups stay active.', { exact: true })).toBeVisible();
		await expect(dialog.getByText('2 UI-managed backups will pause.', { exact: true })).toHaveCount(0);
		await dialog.getByRole('button', { name: 'Pause all', exact: true }).click();
		await expect(dialog).toBeHidden();
		await expect(page.getByText('Global scheduling paused', { exact: true })).toBeVisible();

		const toast = page.locator('[data-sonner-toast]').filter({ hasText: 'Paused 1 backups' });
		await expect(toast).toBeVisible();
		await expect(toast.getByRole('button', { name: 'Undo', exact: true })).toBeVisible();
		const viewport = page.viewportSize();
		const toastBox = await toast.boundingBox();
		expect(viewport).toBeTruthy();
		expect(toastBox).toBeTruthy();
		if (viewport && toastBox) {
			const center = toastBox.x + toastBox.width / 2;
			expect(Math.abs(center - viewport.width / 2)).toBeLessThan(4);
		}
		const { data: pausedState } = await apiRequest<{ backups_paused: boolean }>(
			server,
			'GET',
			'/api/v1/state'
		);
		expect(pausedState.backups_paused).toBe(true);

		await toast.getByRole('button', { name: 'Undo', exact: true }).click();
		await expect(page.getByText('Global scheduling paused', { exact: true })).toHaveCount(0);
		const { data: resumedState } = await apiRequest<{ backups_paused: boolean }>(
			server,
			'GET',
			'/api/v1/state'
		);
		expect(resumedState.backups_paused).toBe(false);

		// Backup detail is a full page with latest-run cards and no UUID.
		await page.getByRole('link', { name: 'e2e-ui-backup', exact: true }).click();
		await expect(page).toHaveURL(new RegExp(`/backups/${backup.id}$`));
		await expect(page.getByRole('heading', { name: 'e2e-ui-backup', level: 1 })).toBeVisible();
		await expect(page.getByText('Last Run', { exact: true })).toBeVisible();
		await expect(page.getByText('Snapshot Size', { exact: true })).toBeVisible();
		await expect(page.getByText('Next Scheduled', { exact: true })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Recent Snapshots', level: 2 })).toBeVisible();
		const detailText = await page.locator('body').innerText();
		expect(detailText).not.toContain(backup.id);

		// Setting the global default overlap in Settings → System applies to new backups.
		await page.goto(`${server.baseURL}/settings?tab=system`);
		await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Queue', exact: true }).click();
		const overlapPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/system'
		);
		await page.getByRole('button', { name: 'Save changes', exact: true }).click();
		expect((await overlapPut).status()).toBe(200);

		await page.goto(`${server.baseURL}/backups/new`);
		await expect(page.getByRole('heading', { name: 'New backup', level: 1 })).toBeVisible();
		await expect(page.locator('[aria-readonly="true"]')).toContainText('overlap: queue');
		await page.locator('#backup-name').fill('e2e-default-overlap');
		await page.locator('#backup-cron').fill('0 3 * * *');
		const createBackupResponse = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/backups'
		);
		await page.getByRole('button', { name: 'Create backup', exact: true }).click();
		const createdOverlapResponse = await createBackupResponse;
		expect(createdOverlapResponse.status()).toBe(201);
		const createdOverlap = (await createdOverlapResponse.json()) as {
			id: string;
			schedule?: { overlap_policy?: string };
		};
		expect(createdOverlap.schedule?.overlap_policy).toBe('queue');
		const persistedOverlap = await apiRequest<{
			schedule?: { overlap_policy?: string };
		}>(server, 'GET', `/api/v1/backups/${createdOverlap.id}`);
		expect(persistedOverlap.status).toBe(200);
		expect(persistedOverlap.data.schedule?.overlap_policy).toBe('queue');
		await expect(page).toHaveURL(new RegExp(`/backups/${createdOverlap.id}$`));

		// New Backup dirty beforeNavigate AlertDialog: keep editing then discard.
		await page.goto(`${server.baseURL}/backups/new`);
		await expect(page.getByRole('heading', { name: 'New backup', level: 1 })).toBeVisible();
		await page.locator('#backup-name').fill('e2e-dirty-new');
		await expect(page.locator('[aria-readonly="true"]')).toContainText('name: e2e-dirty-new');
		await page.getByRole('link', { name: 'Backups', exact: true }).first().click();
		const unsavedDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(unsavedDialog).toBeVisible();
		await expect(unsavedDialog.getByText('Discard unsaved changes?', { exact: true })).toBeVisible();
		await unsavedDialog.getByRole('button', { name: 'Keep editing', exact: true }).click();
		await expect(unsavedDialog).toBeHidden();
		await expect(page).toHaveURL(/\/backups\/new$/);
		await page.getByRole('link', { name: 'Backups', exact: true }).first().click();
		await expect(unsavedDialog).toBeVisible();
		await unsavedDialog.getByRole('button', { name: 'Discard & leave', exact: true }).click();
		await expect(page).toHaveURL(/\/backups$/);

		// Config page: clean hides floating bar; dirty shows it + navigation guard.
		await page.goto(`${server.baseURL}/backups/${backup.id}/config`);
		await expect(page.getByRole('heading', { name: 'Configure e2e-ui-backup', level: 1 })).toBeVisible();
		await expect(page.getByText('Save changes', { exact: true })).toHaveCount(0);
		await page.locator('#backup-name').fill('e2e-ui-backup-edited');
		await expect(page.getByText('Unsaved changes', { exact: true })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toBeVisible();
		await page.getByRole('link', { name: 'Backups', exact: true }).first().click();
		await expect(unsavedDialog).toBeVisible();
		await unsavedDialog.getByRole('button', { name: 'Keep editing', exact: true }).click();
		await expect(unsavedDialog).toBeHidden();
		await page.getByRole('button', { name: 'Discard changes', exact: true }).click();
		await expect(page.getByText('Unsaved changes', { exact: true })).toHaveCount(0);
		await expect(page.locator('#backup-name')).toHaveValue('e2e-ui-backup');

		// Delete confirmation requires typing the exact backup name.
		await page.getByRole('button', { name: 'Delete backup', exact: true }).click();
		const deleteDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(deleteDialog).toBeVisible();
		await expect(deleteDialog.getByText('Delete "e2e-ui-backup"?', { exact: true })).toBeVisible();
		const deleteConfirm = deleteDialog.getByRole('button', {
			name: 'I understand, delete',
			exact: true
		});
		await expect(deleteConfirm).toBeDisabled();
		await deleteDialog.locator('#delete-confirm-input').fill('wrong-name');
		await expect(deleteConfirm).toBeDisabled();
		await deleteDialog.locator('#delete-confirm-input').fill('e2e-ui-backup');
		await expect(deleteConfirm).toBeEnabled();
		await deleteDialog.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(deleteDialog).toBeHidden();

		// Actually delete the disposable backup through the confirmed dialog.
		await page.goto(`${server.baseURL}/backups/${disposable.id}/config`);
		await expect(page.getByRole('heading', { name: 'Configure e2e-delete-me', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Delete backup', exact: true }).click();
		const actualDeleteDialog = page.locator('[data-slot="alert-dialog-content"]');
		await actualDeleteDialog.locator('#delete-confirm-input').fill('e2e-delete-me');
		const deleteResponse = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/backups/${disposable.id}`
		);
		await actualDeleteDialog
			.getByRole('button', { name: 'I understand, delete', exact: true })
			.click();
		expect((await deleteResponse).status()).toBe(204);
		await expect(page).toHaveURL(/\/backups$/);
		await expect(page.getByRole('link', { name: 'e2e-delete-me', exact: true })).toHaveCount(0);

		// GitOps backup config is fully read-only with no floating save bar.
		await page.goto(`${server.baseURL}/backups/${gitBackup.id}/config`);
		await expect(page.getByText('GitOps Read-only', { exact: true })).toBeVisible();
		await expect(
			page.getByText('Managed by external YAML file (GitOps)', { exact: true })
		).toBeVisible();
		await expect(page.locator('#backup-name')).toBeDisabled();
		await expect(page.locator('#backup-cron')).toBeDisabled();
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Delete backup', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Copy YAML', exact: true })).toBeEnabled();

		// GitOps detail allows manual run but hides delete.
		await page.goto(`${server.baseURL}/backups/${gitBackup.id}`);
		await expect(page.getByRole('heading', { name: 'e2e-gitops-backup', level: 1 })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Run now', exact: true })).toBeEnabled();
		await expect(page.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0);
		const gitDetailText = await page.locator('body').innerText();
		expect(gitDetailText).not.toContain(gitBackup.id);
	});
});

