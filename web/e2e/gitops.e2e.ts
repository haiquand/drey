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
	commit_sha: string;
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
	commit_sha: string;
}

interface SourceListResponse {
	sources: Array<{ id: string; name: string; managed_by: string }>;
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

test.describe.serial('GitOps Sync UI flow', () => {
	test('create sync, show one-time webhook secret, plan/apply, lock badge and detach to UI', async ({
		page,
		serverGitOps
	}) => {
		const serverRef: DreyServer = serverGitOps;
		await login(page, serverRef);

		const syncName = 'e2e-gitops-sync';
		const repoName = 'e2e-gitops-repo';
		const sourceName = 'e2e-gitops-source';
		const hookName = 'e2e-gitops-hook';
		const backupName = 'e2e-gitops-backup';
		const jobName = 'e2e-gitops-job';

		const sourceDir = path.join(serverRef.tempDir, 'gitops-e2e-source');
		const repoDir = path.join(serverRef.tempDir, 'gitops-e2e-restic');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'gitops e2e payload\n');

		const bundleYAML = `version: 1
repositories:
  - name: ${repoName}
    type: local
    location: ${JSON.stringify(repoDir)}
    password: "e2e-gitops-repo-password-2026"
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
      secret: "e2e-gitops-hook-secret-2026"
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

		await page.goto(`${serverRef.baseURL}/syncs`);
		await expect(page.getByRole('heading', { name: 'GitOps Syncs', level: 1 })).toBeVisible();

		await page.getByRole('button', { name: 'Create sync', exact: true }).first().click();
		const formDialog = page.getByRole('dialog').filter({ hasText: 'Create GitOps sync' });
		await expect(formDialog).toBeVisible();
		await formDialog.locator('#sync-name').fill(syncName);
		await formDialog.locator('#sync-repo-url').fill(fixture.bare);
		await formDialog.locator('#sync-branch').fill('main');
		await formDialog.locator('#sync-scan-paths').fill('bundle');

		const createPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/syncs'
		);
		await formDialog.getByRole('button', { name: 'Create sync', exact: true }).click();
		const createResponse = await createPromise;
		expect(createResponse.status()).toBe(201);
		const created = (await createResponse.json()) as GitSyncCreateResponse;
		expect(created.id).toBeTruthy();
		expect(created.webhook_url).toContain(`/hooks/generic/sync/${created.id}`);
		expect(created.webhook_secret).toBeTruthy();

		const secretDialog = page.getByRole('dialog').filter({ hasText: 'GitOps sync created' });
		await expect(secretDialog).toBeVisible();
		await expect(secretDialog.getByText('Webhook secret shown once', { exact: true })).toBeVisible();
		const codeBlocks = secretDialog.locator('[data-slot="code-block"]');
		await expect(codeBlocks).toHaveCount(2);
		await expect(codeBlocks.nth(0).locator('code')).toHaveText(created.webhook_url);
		await expect(codeBlocks.nth(1).locator('code')).toHaveText(created.webhook_secret ?? '');
		await expect(secretDialog.getByText('One-time Webhook Secret', { exact: true })).toBeVisible();
		await secretDialog.getByRole('button', { name: 'Done', exact: true }).click();
		await expect(secretDialog).toBeHidden();
		await expect(page.getByText(created.webhook_secret ?? '', { exact: false })).toHaveCount(0);

		const syncRow = page.getByRole('row').filter({ hasText: syncName }).first();
		await expect(syncRow).toBeVisible();
		const planPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/plan`
		);
		await syncRow.getByRole('button', { name: 'Plan', exact: true }).click();
		const planResponse = await planPromise;
		expect(planResponse.status()).toBe(200);
		const plan = (await planResponse.json()) as SyncPlanResponse;
		expect(plan.commit_sha).toBe(fixture.commit);
		expect(plan.counts.create).toBe(5);

		const planDialog = page.getByRole('dialog').filter({ hasText: 'Diff & apply' });
		await expect(planDialog).toBeVisible();
		await expect(
			planDialog.getByText(`Diff & apply — ${syncName}`, { exact: true })
		).toBeVisible();
		await expect(planDialog.getByText(plan.commit_sha.slice(0, 8), { exact: true })).toBeVisible();
		await expect(planDialog.locator(`[title="${plan.commit_sha}"]`)).toBeVisible();
		await expect(planDialog.getByText('Create', { exact: true }).first()).toBeVisible();
		for (const name of [repoName, sourceName, hookName, backupName, jobName]) {
			await expect(planDialog.getByText(name, { exact: true })).toBeVisible();
		}

		const applyPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/syncs/${created.id}/apply`
		);
		await planDialog.getByRole('button', { name: 'Apply plan', exact: true }).click();
		const applyResponse = await applyPromise;
		expect(applyResponse.status()).toBe(200);
		const applied = (await applyResponse.json()) as ApplyResponse;
		expect(applied.status).toBe('succeeded');
		expect(applied.created).toBe(5);
		await expect(planDialog).toBeHidden();

		await page.goto(`${serverRef.baseURL}/sources`);
		await expect(page.getByRole('heading', { name: 'Sources', level: 1 })).toBeVisible();
		const sourceItem = page.locator('li').filter({ hasText: sourceName }).first();
		await expect(sourceItem).toBeVisible();
		await expect(sourceItem.getByText(`git:${syncName}`, { exact: true })).toBeVisible();
		await expect(sourceItem.getByRole('button', { name: 'Edit YAML', exact: true })).toBeDisabled();
		await sourceItem.locator('button').filter({ hasText: sourceName }).first().click();

		const detailCard = page
			.locator('[data-slot="card"]')
			.filter({ has: page.getByRole('button', { name: 'Delete', exact: true }) });
		await expect(detailCard).toBeVisible();
		await expect(detailCard.getByText(`git:${syncName}`, { exact: true }).first()).toBeVisible();
		const editButton = detailCard.getByRole('button', { name: 'Edit', exact: true });
		const deleteButton = detailCard.getByRole('button', { name: 'Delete', exact: true });
		await expect(editButton).toBeDisabled();
		await expect(deleteButton).toBeDisabled();

		const { status: listStatus, data: sourceList } = await apiRequest<SourceListResponse>(
			serverRef,
			'GET',
			'/api/v1/sources'
		);
		expect(listStatus).toBe(200);
		const managedSource = (sourceList.sources ?? []).find((source) => source.name === sourceName);
		expect(managedSource).toBeTruthy();
		expect(managedSource?.managed_by).toBe(`git:${syncName}`);

		await detailCard.getByRole('button', { name: 'Detach to UI', exact: true }).click();
		const confirmDialog = page.getByRole('dialog').filter({ hasText: 'Detach source to UI' });
		await expect(confirmDialog).toBeVisible();
		const detachPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/sources/${managedSource?.id}/detach`
		);
		await confirmDialog.getByRole('button', { name: 'Detach to UI', exact: true }).click();
		const detachResponse = await detachPromise;
		expect(detachResponse.status()).toBe(200);
		await expect(confirmDialog).toBeHidden();

		await expect(detailCard.getByText(`git:${syncName}`, { exact: true })).toHaveCount(0);
		await expect(page.getByText(`git:${syncName}`, { exact: true })).toHaveCount(0);
		await expect(editButton).toBeEnabled();
		await expect(deleteButton).toBeEnabled();
		await expect(sourceItem.getByRole('button', { name: 'Edit YAML', exact: true })).toBeEnabled();

		const { status: detachedStatus, data: detachedList } = await apiRequest<SourceListResponse>(
			serverRef,
			'GET',
			'/api/v1/sources'
		);
		expect(detachedStatus).toBe(200);
		const detachedSource = (detachedList.sources ?? []).find((source) => source.name === sourceName);
		expect(detachedSource?.managed_by).toBe('ui');
	});
});
