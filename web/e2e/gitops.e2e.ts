import { execFileSync } from 'node:child_process';
import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface GitSyncCreateResponse {
	id: string;
	name: string;
	webhook_url: string;
	webhook_secret?: string;
}

interface SyncPlanResponse {
	sync_id: string;
	sync_name: string;
	managed_by: string;
	commit_sha: string;
	aggregated_yaml?: string;
	items: Array<{
		entity_type: string;
		name: string;
		action: string;
		file?: string;
		line?: number;
		location?: string;
		fields?: Array<{ field: string; old: unknown; new: unknown; secret?: boolean }>;
	}>;
	counts: {
		create: number;
		update: number;
		delete: number;
		conflict: number;
		warning: number;
		unchanged: number;
	};
}

interface ApplyResponse {
	status: string;
	created: number;
	updated: number;
	deleted: number;
	applied: number;
	commit_sha: string;
}

interface RotateSecretResponse {
	webhook_secret?: string;
}

interface SourceListResponse {
	sources: Array<{ id: string; name: string; managed_by: string }>;
}

interface RepoListResponse {
	repositories: Array<{ id: string; name: string; managed_by: string }>;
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
	const root = path.join(workRoot, 'gitops-fixture');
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
	runGit(work, ['commit', '--allow-empty', '-m', 'e2e gitops bundle']);
	runGit(work, ['push', 'origin', 'main']);
	const commit = runGit(work, ['rev-parse', 'HEAD']);
	return { bare, commit };
}

test.describe.serial('GitOps suite flow', () => {
	test('list → new → secret dialog → detail/plan/apply → webhooks/rotate → config guard → delete conflict/cascade → no Detach UI', async ({
		page,
		serverGitOps
	}) => {
		const serverRef: DreyServer = serverGitOps;
		await login(page, serverRef);
		await page
			.context()
			.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: serverRef.baseURL });

		const syncName = 'e2e-gitops-sync';
		const repoName = 'e2e-gitops-repo';
		const sourceName = 'e2e-gitops-source';
		const hookName = 'e2e-gitops-hook';
		const backupName = 'e2e-gitops-backup';
		const jobName = 'e2e-gitops-job';
		const repoPassword = 'e2e-gitops-repo-password-2026';
		const hookSecret = 'e2e-gitops-hook-secret-2026';

		const sourceDir = path.join(serverRef.tempDir, 'gitops-e2e-source');
		const repoDir = path.join(serverRef.tempDir, 'gitops-e2e-restic');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'gitops e2e payload\n');

		const bundleYAML = `version: 1
description: "E2E GitOps declarative bundle"
repositories:
  - name: ${repoName}
    type: local
    location: ${JSON.stringify(repoDir)}
    password: "${repoPassword}"
sources:
  - name: ${sourceName}
    paths:
      - ${JSON.stringify(sourceDir)}
    excludes:
      - "*.tmp"
hooks:
  - name: ${hookName}
    enabled: true
    http:
      url: https://hooks.example.test/e2e-gitops
      method: POST
      secret: "${hookSecret}"
backups:
  - name: ${backupName}
    repo_name: ${repoName}
    source_name: ${sourceName}
    tags:
      - daily
jobs:
  - name: ${jobName}
    hooks:
      on_success:
        - ${hookName}
    steps:
      - id: run
        uses: backup
        with:
          backup_name: ${backupName}
`;
		const fixture = await createGitFixture(serverRef.tempDir, {
			'bundle/bundle.yaml': bundleYAML
		});

		// /syncs keeps redirecting to /gitops and the list has no platform audit tab.
		await page.goto(`${serverRef.baseURL}/syncs`);
		await expect(page).toHaveURL(/\/gitops$/);
		await expect(page.getByRole('heading', { name: 'GitOps', level: 1 })).toBeVisible();
		await expect(page.getByRole('link', { name: 'New sync', exact: true }).first()).toBeVisible();
		await expect(page.getByText('Audit Log', { exact: true })).toHaveCount(0);

		await page.getByRole('link', { name: 'New sync', exact: true }).first().click();
		await expect(page).toHaveURL(/\/gitops\/new$/);
		await expect(page.getByRole('heading', { name: 'New sync', level: 1 })).toBeVisible();
		const createButton = page.getByRole('button', { name: 'Create sync', exact: true });
		await expect(createButton).toBeDisabled();
		await page.locator('#sync-name').fill(syncName);
		await page.locator('#sync-repo-url').fill(fixture.bare);
		await page.locator('#sync-branch').fill('main');
		await page.locator('#sync-scan-paths').fill('bundle');
		await expect(createButton).toBeEnabled();

		const createPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/syncs'
		);
		await createButton.click();
		const createResponse = await createPromise;
		expect(createResponse.status()).toBe(201);
		const created = (await createResponse.json()) as GitSyncCreateResponse;
		expect(created.id).toBeTruthy();
		expect(created.webhook_url).toBe(`/hooks/generic/sync/${syncName}`);
		expect(created.webhook_secret).toBeTruthy();

		const secretDialog = page.getByRole('dialog').filter({ hasText: 'GitOps sync created' });
		await expect(secretDialog).toBeVisible();
		await expect(secretDialog.getByText('Webhook secret shown once', { exact: true })).toBeVisible();
		const codeBlocks = secretDialog.locator('[data-slot="code-block"]');
		await expect(codeBlocks).toHaveCount(2);
		await expect(codeBlocks.nth(0).locator('code')).toHaveText(created.webhook_url);
		await expect(codeBlocks.nth(1).locator('code')).toHaveText(created.webhook_secret ?? '');
		await secretDialog.getByRole('button', { name: 'Done', exact: true }).click();
		await expect(page).toHaveURL(new RegExp(`/gitops/${created.id}$`));
		await expect(page.getByText(created.webhook_secret ?? '', { exact: false })).toHaveCount(0);

		// Detail page: flat header, managed resources before the first plan.
		await expect(page.getByRole('heading', { name: syncName, level: 1 })).toBeVisible();
		await expect(page.getByText('Managed Resources', { exact: true })).toBeVisible();
		await expect(page.getByText(`${fixture.bare} · main · bundle`, { exact: false })).toBeVisible();
		await expect(page.getByText('E2E GitOps declarative bundle', { exact: true })).toHaveCount(0);

		// Create a UI-managed source with the same name to force an M5 #8 conflict (file:line + field diff).
		const conflictDir = path.join(serverRef.tempDir, 'gitops-conflict-source');
		await fs.mkdir(conflictDir, { recursive: true });
		const { status: conflictSourceStatus, data: conflictSource } = await apiRequest<{ id: string }>(
			serverRef,
			'POST',
			'/api/v1/sources',
			{ name: sourceName, paths: [conflictDir] }
		);
		expect(conflictSourceStatus).toBe(201);

		// Refresh plan; verify Plan Diff conflict file:line + DB/Git fields, 7-char commit and masked YAML.
		const planPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/plan`
		);
		await page.getByRole('button', { name: 'Refresh', exact: true }).click();
		const planResponse = await planPromise;
		expect(planResponse.status()).toBe(200);
		const conflictPlan = (await planResponse.json()) as SyncPlanResponse;
		expect(conflictPlan.commit_sha).toBe(fixture.commit);
		expect(conflictPlan.counts.conflict).toBe(1);
		await expect(page.getByText('E2E GitOps declarative bundle', { exact: true })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Plan Diff', exact: true })).toBeVisible();
		await expect(page.getByText('Conflicts block apply', { exact: true }).first()).toBeVisible();
		for (const name of [repoName, sourceName, hookName, backupName, jobName]) {
			await expect(page.getByText(name, { exact: true }).first()).toBeVisible();
		}
		const shortCommit = conflictPlan.commit_sha.slice(0, 7);
		await expect(page.getByText(shortCommit, { exact: false }).first()).toBeVisible();
		await expect(page.getByText(conflictPlan.commit_sha, { exact: false })).toHaveCount(0);
		const conflictItem = conflictPlan.items.find((entry) => entry.action === 'conflict');
		expect(conflictItem).toBeTruthy();
		expect(conflictItem?.file).toContain('bundle.yaml');
		expect(conflictItem?.line ?? 0).toBeGreaterThan(0);
		const conflictRow = page.locator('[data-plan-item-action="conflict"]').first();
		await expect(conflictRow).toBeVisible();
		const locationPill = conflictRow.locator('[data-location-pill]').first();
		await expect(locationPill).toBeVisible();
		await expect(locationPill).toContainText('bundle.yaml:');
		await expect(conflictRow.getByText('managed_by', { exact: true })).toBeVisible();
		await expect(conflictRow.getByText('ui', { exact: true }).first()).toBeVisible();
		await expect(conflictRow.getByText(`git:${syncName}`, { exact: true }).first()).toBeVisible();
		const applyButton = page.getByRole('button', { name: 'Apply plan', exact: true });
		await expect(applyButton).toBeDisabled();

		const yamlButton = page.getByRole('button', { name: 'View aggregated YAML', exact: true });
		await expect(yamlButton).toBeEnabled();
		await yamlButton.click();
		const yamlDialog = page.getByRole('dialog').filter({ hasText: 'Aggregated YAML preview' });
		await expect(yamlDialog).toBeVisible();
		const yamlCode = yamlDialog.locator('[data-slot="code-block"] code');
		await expect(yamlCode).toBeVisible();
		const yamlText = (await yamlCode.textContent()) ?? '';
		expect(yamlText).toContain('***');
		expect(yamlText).not.toContain(repoPassword);
		expect(yamlText).not.toContain(hookSecret);
		await yamlDialog.getByRole('button', { name: 'Close', exact: true }).first().click();
		await expect(yamlDialog).toBeHidden();

		// Remove the UI conflict source and regenerate a clean plan.
		const { status: conflictDeleteStatus } = await apiRequest<unknown>(
			serverRef,
			'DELETE',
			`/api/v1/sources/${conflictSource.id}`
		);
		expect(conflictDeleteStatus).toBe(204);
		const cleanPlanPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/plan`
		);
		await page.getByRole('button', { name: 'Refresh', exact: true }).click();
		const cleanPlanResponse = await cleanPlanPromise;
		expect(cleanPlanResponse.status()).toBe(200);
		const plan = (await cleanPlanResponse.json()) as SyncPlanResponse;
		expect(plan.commit_sha).toBe(fixture.commit);
		expect(plan.counts.create).toBe(5);
		expect(plan.counts.conflict).toBe(0);
		await expect(page.getByText('bundle.yaml:', { exact: false })).toHaveCount(0);
		await expect(applyButton).toBeEnabled();
		const plannedPill = page.locator('[data-commit-state="planned"]').first();
		await expect(plannedPill).toBeVisible();
		await expect(plannedPill).toContainText(`planned: ${plan.commit_sha.slice(0, 7)}`);
		await expect(page.locator('[data-commit-state="applied"]')).toHaveCount(0);

		// Apply plan confirmation dialog -> green toast -> Managed Resources visible.
		await page.getByRole('button', { name: 'Apply plan', exact: true }).click();
		const applyDialog = page.getByRole('dialog').filter({ hasText: 'Apply plan —' });
		await expect(applyDialog).toBeVisible();
		await expect(applyDialog.getByText(shortCommit, { exact: false }).first()).toBeVisible();
		const applyPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/apply`
		);
		await applyDialog.getByRole('button', { name: 'Apply plan', exact: true }).click();
		const applyResponse = await applyPromise;
		expect(applyResponse.status()).toBe(200);
		const applied = (await applyResponse.json()) as ApplyResponse;
		expect(applied.status).toBe('succeeded');
		expect(applied.created).toBe(5);
		await expect(applyDialog).toBeHidden();
		await expect(page.getByText('Plan Diff', { exact: true })).toHaveCount(0);
		await expect(page.getByText('Managed Resources', { exact: true })).toBeVisible();
		const appliedPill = page.locator('[data-commit-state="applied"]').first();
		await expect(appliedPill).toBeVisible();
		await expect(appliedPill).toContainText(shortCommit);
		for (const name of [repoName, sourceName, backupName]) {
			await expect(page.getByText(name, { exact: true }).first()).toBeVisible();
		}
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Applied' })).toBeVisible();

		// List shows 7-char applied commit and a working refresh control.
		await page.goto(`${serverRef.baseURL}/gitops`);
		await expect(page.getByRole('heading', { name: 'GitOps', level: 1 })).toBeVisible();
		const syncRow = page.getByRole('row').filter({ hasText: syncName }).first();
		await expect(syncRow).toBeVisible();
		await expect(syncRow).toContainText(shortCommit);
		await expect(syncRow).not.toContainText(plan.commit_sha);
		await expect(syncRow).not.toContainText('Audit Log');
		const listPlanPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/plan`
		);
		await syncRow.getByRole('button', { name: `Refresh plan for ${syncName}` }).click();
		expect((await listPlanPromise).status()).toBe(200);
		await expect(syncRow.getByText('No changes', { exact: true })).toBeVisible();
		await syncRow.click();
		await expect(page).toHaveURL(new RegExp(`/gitops/${created.id}$`));

		// Webhooks card: toggle switch, rotate secret one-time reveal + hide.
		await expect(page.getByRole('heading', { name: 'Webhooks', exact: true })).toBeVisible();
		const webhookSwitch = page.getByRole('switch', { name: 'Webhook enabled' });
		await expect(webhookSwitch).toHaveAttribute('aria-checked', 'true');
		const patchOffPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PATCH' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}`
		);
		await webhookSwitch.click();
		const patchOff = await patchOffPromise;
		expect(patchOff.status()).toBe(200);
		expect(patchOff.request().postDataJSON()).toMatchObject({ webhook_enabled: false });
		await expect(webhookSwitch).toHaveAttribute('aria-checked', 'false');
		const patchOnPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PATCH' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}`
		);
		await webhookSwitch.click();
		expect((await patchOnPromise).status()).toBe(200);
		await expect(webhookSwitch).toHaveAttribute('aria-checked', 'true');

		await page.getByRole('button', { name: 'Rotate secret', exact: true }).click();
		const rotateDialog = page.locator('[data-slot="alert-dialog-content"]').filter({ hasText: 'Rotate webhook secret?' });
		await expect(rotateDialog).toBeVisible();
		const rotatePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/rotate-webhook-secret`
		);
		await rotateDialog.getByRole('button', { name: 'Rotate secret', exact: true }).click();
		const rotateResponse = await rotatePromise;
		expect(rotateResponse.status()).toBe(200);
		const rotated = (await rotateResponse.json()) as RotateSecretResponse;
		expect(rotated.webhook_secret).toBeTruthy();
		await expect(rotateDialog).toBeHidden();
		const revealedSecretInput = page.getByLabel('Webhook secret', { exact: true });
		await expect(revealedSecretInput).toHaveValue(rotated.webhook_secret ?? '');
		await expect(page.getByText('Store this secret now', { exact: false })).toBeVisible();
		await page.getByRole('button', { name: 'Hide secret', exact: true }).click();
		await expect(revealedSecretInput).toHaveCount(0);
		await expect(page.getByText(rotated.webhook_secret ?? '', { exact: false })).toHaveCount(0);
		await page.reload();
		await expect(page.getByRole('heading', { name: syncName, level: 1 })).toBeVisible();
		await expect(page.getByText(rotated.webhook_secret ?? '', { exact: false })).toHaveCount(0);

		// Sync audit history is local; full platform audit links to Activity.
		await expect(page.getByRole('heading', { name: 'Sync Audit History', exact: true })).toBeVisible();
		const auditTable = page.locator('table').filter({ hasText: 'sync.apply' });
		await expect(auditTable).toBeVisible();
		await expect(auditTable.getByText('sync.plan', { exact: true }).first()).toBeVisible();
		await expect(page.getByRole('link', { name: 'Open Activity', exact: true })).toHaveAttribute(
			'href',
			'/activity?tab=audits'
		);

		// Config form: immutable name, dirty bar, unsaved guard, discard, save PATCH.
		await page.getByRole('button', { name: 'Config', exact: true }).click();
		await expect(page).toHaveURL(new RegExp(`/gitops/${created.id}/config$`));
		await expect(page.getByRole('heading', { name: `Configure ${syncName}`, level: 1 })).toBeVisible();
		await expect(page.locator('#sync-name')).toBeDisabled();
		await expect(page.getByText('Sync names are immutable after creation', { exact: false })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toHaveCount(0);
		await page.locator('#sync-branch').fill('release');
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toBeVisible();
		await page
			.getByRole('navigation', { name: 'breadcrumb' })
			.getByRole('link', { name: 'GitOps', exact: true })
			.click();
		const leaveDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(leaveDialog).toBeVisible();
		await expect(leaveDialog.getByText('Discard unsaved changes?', { exact: true })).toBeVisible();
		await leaveDialog.getByRole('button', { name: 'Keep editing', exact: true }).click();
		await expect(page).toHaveURL(new RegExp(`/gitops/${created.id}/config$`));
		await page.getByRole('button', { name: 'Discard changes', exact: true }).click();
		await expect(page.locator('#sync-branch')).toHaveValue('main');
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toHaveCount(0);
		await page.locator('#sync-poll-interval').fill('30');
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toBeDisabled();
		await page.locator('#sync-poll-interval').fill('60');
		await expect(page.getByRole('button', { name: 'Save changes', exact: true })).toBeEnabled();
		const patchConfigPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PATCH' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}`
		);
		await page.getByRole('button', { name: 'Save changes', exact: true }).click();
		const patchConfig = await patchConfigPromise;
		expect(patchConfig.status()).toBe(200);
		expect(patchConfig.request().postDataJSON()).toMatchObject({ poll_interval_sec: 60 });
		await expect(page).toHaveURL(new RegExp(`/gitops/${created.id}$`));
		const { data: savedSync } = await apiRequest<{ poll_interval_sec: number }>(
			serverRef,
			'GET',
			`/api/v1/syncs/${created.id}`
		);
		expect(savedSync.poll_interval_sec).toBe(60);

		// Git-managed source detail stays read-only with no Detach UI and retired endpoint 404.
		const { data: sourceList } = await apiRequest<SourceListResponse>(
			serverRef,
			'GET',
			'/api/v1/sources'
		);
		const managedSource = (sourceList.sources ?? []).find((source) => source.name === sourceName);
		expect(managedSource?.managed_by).toBe(`git:${syncName}`);
		await page.goto(`${serverRef.baseURL}/sources`);
		await expect(page.getByRole('heading', { name: 'Sources', level: 1 })).toBeVisible();
		const sourceRow = page.getByRole('row').filter({ hasText: sourceName }).first();
		await expect(sourceRow).toBeVisible();
		await expect(sourceRow.getByText('YAML', { exact: true })).toBeVisible();
		await sourceRow.click();
		await expect(page).toHaveURL(/\/sources\/[^/]+$/);
		await expect(page.getByRole('heading', { name: sourceName, level: 1 })).toBeVisible();
		await expect(page.getByText(`git:${syncName}`, { exact: true }).first()).toBeVisible();
		await expect(page.getByRole('button', { name: 'Detach to UI', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'View YAML', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Edit YAML', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Import YAML', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Copy YAML', exact: true }).first()).toBeVisible();
		await expect(page.getByRole('button', { name: 'Delete', exact: true })).toHaveCount(0);
		const detachResponse = await fetch(
			`${serverRef.baseURL}/api/v1/sources/${managedSource?.id}/detach`,
			{ method: 'POST', headers: { Cookie: serverRef.sessionCookie ?? '' } }
		);
		expect([404, 405]).toContain(detachResponse.status);

		// Hooks page also has no Detach button for Git-managed hooks.
		await page.goto(`${serverRef.baseURL}/hooks`);
		const hookRow = page.getByRole('row').filter({ hasText: hookName }).first();
		await expect(hookRow).toBeVisible();
		await expect(hookRow.getByRole('button', { name: 'Detach to UI', exact: true })).toHaveCount(0);
		await expect(hookRow.getByRole('button', { name: 'Edit', exact: true })).toBeDisabled();

		// Create an external UI backup referencing managed resources; delete is blocked 409 persistently.
		const { data: repoList } = await apiRequest<RepoListResponse>(
			serverRef,
			'GET',
			'/api/v1/repos'
		);
		const managedRepo = (repoList.repositories ?? []).find((repo) => repo.name === repoName);
		expect(managedRepo).toBeTruthy();
		const externalBackupName = 'e2e-external-ui-backup';
		const { status: externalStatus, data: externalBackup } = await apiRequest<{ id: string }>(
			serverRef,
			'POST',
			'/api/v1/backups',
			{
				name: externalBackupName,
				repo_id: managedRepo?.id,
				source_id: managedSource?.id,
				schedule: { enabled: false, timezone: 'UTC', overlap_policy: 'skip' }
			}
		);
		expect(externalStatus).toBe(201);

		await page.goto(`${serverRef.baseURL}/gitops/${created.id}`);
		await expect(page.getByRole('heading', { name: syncName, level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Delete', exact: true }).click();
		const deleteDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(deleteDialog).toBeVisible();
		await expect(deleteDialog.getByText(`Delete sync "${syncName}"?`, { exact: true })).toBeVisible();
		await expect(deleteDialog.getByText(repoName, { exact: false }).first()).toBeVisible();
		await expect(deleteDialog.getByText(/never deleted by deleting a sync/i)).toBeVisible();
		const deleteConfirm = deleteDialog.getByRole('button', { name: 'Delete sync', exact: true });
		await expect(deleteConfirm).toBeDisabled();
		await deleteDialog.locator('#delete-sync-confirm').fill('wrong-name');
		await expect(deleteConfirm).toBeDisabled();
		await deleteDialog.locator('#delete-sync-confirm').fill(syncName);
		await expect(deleteConfirm).toBeEnabled();
		const conflictPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}`
		);
		await deleteConfirm.click();
		const conflictResponse = await conflictPromise;
		expect(conflictResponse.status()).toBe(409);
		await expect(deleteDialog).toBeVisible();
		await expect(
			deleteDialog.getByText('Deletion blocked by external references', { exact: true })
		).toBeVisible();
		await expect(deleteDialog.getByText(externalBackupName, { exact: false }).first()).toBeVisible();
		await deleteDialog.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(deleteDialog).toBeHidden();

		// Remove the external reference, then delete cascades DB rows and preserves disk restic data.
		const { status: removeExternal } = await apiRequest<unknown>(
			serverRef,
			'DELETE',
			`/api/v1/backups/${externalBackup.id}`
		);
		expect(removeExternal).toBe(204);
		await page.getByRole('button', { name: 'Delete', exact: true }).click();
		const deleteDialog2 = page.locator('[data-slot="alert-dialog-content"]');
		await expect(deleteDialog2).toBeVisible();
		await deleteDialog2.locator('#delete-sync-confirm').fill(syncName);
		const deletePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}`
		);
		await deleteDialog2.getByRole('button', { name: 'Delete sync', exact: true }).click();
		expect((await deletePromise).status()).toBe(204);
		await expect(page).toHaveURL(/\/gitops$/);
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: `Deleted sync: ${syncName}` })).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: syncName })).toHaveCount(0);

		const { status: goneStatus } = await apiRequest<unknown>(
			serverRef,
			'GET',
			`/api/v1/syncs/${created.id}`
		);
		expect(goneStatus).toBe(404);
		const { data: sourcesAfter } = await apiRequest<SourceListResponse>(
			serverRef,
			'GET',
			'/api/v1/sources'
		);
		expect((sourcesAfter.sources ?? []).some((source) => source.name === sourceName)).toBe(false);
		expect((await fs.stat(path.join(repoDir, 'config'))).isFile()).toBe(true);
	});
});
