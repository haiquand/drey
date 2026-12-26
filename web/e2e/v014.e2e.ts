import path from 'node:path';
import { promises as fs } from 'node:fs';
import { apiRequest, expect, login, test } from './fixtures';

interface RepoPayload {
	id: string;
	name: string;
}

interface SourcePayload {
	id: string;
	name: string;
}

interface BackupPayload {
	id: string;
	name: string;
}

interface JobPayload {
	id: string;
	name: string;
}

interface RunPayload {
	id: string;
	status: string;
	snapshot_id?: string;
}

async function waitForBackupRun(
	server: Parameters<typeof apiRequest>[0],
	runId: string
): Promise<RunPayload> {
	const deadline = Date.now() + 30_000;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<RunPayload>(server, 'GET', `/api/v1/runs/${runId}`);
		if (status === 200 && ['completed', 'completed_with_warnings', 'failed', 'canceled'].includes(data.status)) {
			return data;
		}
		await new Promise((r) => setTimeout(r, 250));
	}
	throw new Error(`timed out waiting for backup run ${runId}`);
}

test.describe('v0.1.4: advanced backup options, skip_if_unchanged, repo chunker/copy, and job copy DAG', () => {
	test('creates backup with 7 exclusion rules + runtime options and preserves them on reload', async ({
		page,
		server
	}) => {
		await login(page, server);

		const repoDir = path.join(server.tempDir, 'v014-primary-repo');
		const srcDir = path.join(server.tempDir, 'v014-src');
		await fs.mkdir(srcDir, { recursive: true });
		await fs.writeFile(path.join(srcDir, 'file.txt'), 'hello v014\n');

		const { status: repoStatus, data: repo } = await apiRequest<RepoPayload>(server, 'POST', '/api/v1/repos', {
			name: 'v014-primary',
			type: 'local',
			origin: 'init',
			location: repoDir,
			password: 'e2e-v014-primary-pw'
		});
		expect(repoStatus).toBe(201);

		const { status: srcStatus, data: source } = await apiRequest<SourcePayload>(server, 'POST', '/api/v1/sources', {
			name: 'v014-docs',
			paths: [srcDir]
		});
		expect(srcStatus).toBe(201);

		await page.goto(`${server.baseURL}/backups/new`);
		await page.locator('#backup-name').fill('v014-full-opts');
		await page.locator('#backup-source').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: source.name }).click();
		await page.locator('#backup-repo').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: repo.name }).click();
		await page.locator('#backup-cron').fill('0 3 * * *');

		// Expand Advanced exclusions (collapsed by default).
		const exclToggle = page.getByTestId('backup-exclusions-panel').locator('button[aria-expanded]');
		await expect(exclToggle).toHaveAttribute('aria-expanded', 'false');
		await exclToggle.click();
		await expect(exclToggle).toHaveAttribute('aria-expanded', 'true');
		await page.locator('#backup-excludes').fill('*.tmp');
		await page.locator('#backup-iexcludes').fill('*.BAK');
		await page.locator('#backup-exclude-files').fill('/etc/drey/exclude.txt');
		await page.locator('#backup-exclude-if-present').fill('.nobackup');
		await page.locator('#backup-exclude-caches').click();
		await page.locator('#backup-one-file-system').click();
		await page.locator('#backup-exclude-larger-than').fill('100M');

		// Collapse again — values must stay preserved.
		await exclToggle.click();
		await expect(exclToggle).toHaveAttribute('aria-expanded', 'false');

		// Expand Advanced options (collapsed by default).
		const advToggle = page.locator('button[aria-controls="backup-advanced-body"]');
		await expect(advToggle).toHaveAttribute('aria-expanded', 'false');
		await advToggle.click();
		await page.locator('#backup-host').fill('homelab-01');
		await page.locator('#backup-compression').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'off' }).click();
		await page.locator('#backup-limit-upload').fill('1024');
		await page.locator('#backup-read-concurrency').fill('4');

		await page.getByRole('button', { name: /create backup|创建备份/i }).click();
		await page.waitForURL(
			(url) => /^\/backups\/[^/]+$/.test(url.pathname) && url.pathname !== '/backups/new'
		);

		// Navigate to config page and verify all values persisted on reload.
		await page.goto(`${page.url()}/config`);
		await page.getByTestId('backup-exclusions-panel').locator('button[aria-expanded]').click();
		await expect(page.locator('#backup-excludes')).toHaveValue('*.tmp');
		await expect(page.locator('#backup-iexcludes')).toHaveValue('*.BAK');
		await expect(page.locator('#backup-exclude-files')).toHaveValue('/etc/drey/exclude.txt');
		await expect(page.locator('#backup-exclude-if-present')).toHaveValue('.nobackup');
		await expect(page.locator('#backup-exclude-caches')).toHaveAttribute('data-state', 'checked');
		await expect(page.locator('#backup-one-file-system')).toHaveAttribute('data-state', 'checked');
		await expect(page.locator('#backup-exclude-larger-than')).toHaveValue('100M');

		await page.locator('button[aria-controls="backup-advanced-body"]').click();
		await expect(page.locator('#backup-host')).toHaveValue('homelab-01');
		await expect(page.locator('#backup-compression')).toContainText('off');
		await expect(page.locator('#backup-limit-upload')).toHaveValue('1024');
		await expect(page.locator('#backup-read-concurrency')).toHaveValue('4');
	});

	test('shows skipped-no-changes banner on second unchanged skip_if_unchanged backup run', async ({
		page,
		server
	}) => {
		await login(page, server);

		// Use a source dir outside shared /tmp so restic's parent-dir mtime check is deterministic.
		const localBase = await fs.mkdtemp(path.resolve(process.cwd(), '..', 'bin', 'e2e-skip-'));
		try {
			const repoDir = path.join(server.tempDir, 'v014-skip-repo');
			const srcDir = path.join(localBase, 'data');
			const tmpDir = path.join(localBase, 'tmp');
			await fs.mkdir(srcDir, { recursive: true });
			await fs.mkdir(tmpDir, { recursive: true });
			await fs.writeFile(path.join(srcDir, 'stable.txt'), 'unchanged\n');

			const { data: repo } = await apiRequest<RepoPayload>(server, 'POST', '/api/v1/repos', {
				name: 'v014-skip-repo',
				type: 'local',
				origin: 'init',
				location: repoDir,
				password: 'e2e-v014-skip-pw'
			});

			// Note: server default browse roots may not include localBase, so create backup directly
			// if allowed; fall back cleanly to API create using srcDir.
			const { status: bakStatus, data: bak } = await apiRequest<BackupPayload>(
				server,
				'POST',
				'/api/v1/backups',
				{
					name: 'v014-skip-bak',
					repo_id: repo.id,
					sources: [srcDir],
					skip_if_unchanged: true,
					tags: ['e2e-skip']
				}
			);
			expect(bakStatus).toBe(201);

			const run1 = await apiRequest<RunPayload>(server, 'POST', `/api/v1/backups/${bak.id}/backup`);
			expect(run1.status).toBe(202);
			const done1 = await waitForBackupRun(server, run1.data.id);
			expect(done1.status).toBe('completed');
			expect(done1.snapshot_id).toBeTruthy();

			const run2 = await apiRequest<RunPayload>(server, 'POST', `/api/v1/backups/${bak.id}/backup`);
			expect(run2.status).toBe(202);
			const done2 = await waitForBackupRun(server, run2.data.id);
			expect(done2.status).toBe('completed');
			expect(done2.snapshot_id || '').toBe('');

			await page.goto(`${server.baseURL}/backups/${bak.id}`);
			await expect(page.getByTestId('backup-skipped-no-changes')).toBeVisible();
		} finally {
			await fs.rm(localBase, { recursive: true, force: true });
		}
	});

	test('creates cold repo with copy_chunker_params_from, runs manual Copy dialog, and renders Job copy + continue_on always', async ({
		page,
		server
	}) => {
		await login(page, server);

		const primaryDir = path.join(server.tempDir, 'v014-321-primary');
		const coldDir = path.join(server.tempDir, 'v014-321-cold');
		const srcDir = path.join(server.tempDir, 'v014-321-src');
		await fs.mkdir(srcDir, { recursive: true });
		await fs.writeFile(path.join(srcDir, 'doc.txt'), '321 copy test\n');

		const { data: primary } = await apiRequest<RepoPayload>(server, 'POST', '/api/v1/repos', {
			name: 'r-primary',
			type: 'local',
			origin: 'init',
			location: primaryDir,
			password: 'e2e-321-primary-pw'
		});
		const { data: backup } = await apiRequest<BackupPayload>(server, 'POST', '/api/v1/backups', {
			name: 'b-primary',
			repo_id: primary.id,
			sources: [srcDir]
		});
		const run = await apiRequest<RunPayload>(server, 'POST', `/api/v1/backups/${backup.id}/backup`);
		expect(run.status).toBe(202);
		expect((await waitForBackupRun(server, run.data.id)).status).toBe('completed');

		// Create cold repo via UI reusing r-primary's chunker params.
		await page.goto(`${server.baseURL}/repositories/new`);
		await page.locator('#repo-name-inp').fill('r-cold');
		await page.locator('#repo-custom-path').click();
		await page.locator('#repo-location-inp').fill(coldDir);
		await page.locator('#repo-location-inp').blur();
		await page.locator('#repo-chunker-from').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'r-primary' }).click();
		await page.locator('#repo-password').fill('e2e-321-cold-pw');
		await page.locator('#repo-confirm-password').fill('e2e-321-cold-pw');
		await page.getByRole('button', { name: /create repository|创建仓库/i }).click();
		await page.waitForURL(/\/repositories\/[^/]+$/);

		// Trigger manual Copy dialog from target repo detail page.
		await page.getByRole('button', { name: /copy snapshots|复制快照/i }).click();
		await expect(page.locator('#copy-from-repo')).toContainText('r-primary');
		await page.getByRole('button', { name: /start copy|开始复制/i }).click();
		await expect(page.getByText(/copied 1 snapshot|已向 r-cold 复制 1 个快照/i)).toBeVisible({
			timeout: 30_000
		});

		// Apply a Job YAML containing uses: copy and continue_on: always, then verify DAG rendering.
		const jobYAML = `version: 1
jobs:
  - name: e2e-cold-copy
    steps:
      - id: mount
        http:
          url: http://127.0.0.1:9/mount
          method: POST
      - id: copy
        uses: copy
        needs: [mount]
        with:
          from_repo: r-primary
          to_repo: r-cold
      - id: unmount
        http:
          url: http://127.0.0.1:9/unmount
          method: POST
        needs: [copy]
        continue_on: always
`;
		const applyRes = await apiRequest(server, 'POST', '/api/v1/yaml/apply', { yaml: jobYAML });
		expect(applyRes.status).toBe(200);
		const jobsRes = await apiRequest<{ jobs: JobPayload[] }>(server, 'GET', '/api/v1/jobs');
		const job = jobsRes.data.jobs.find((item) => item.name === 'e2e-cold-copy');
		expect(job).toBeTruthy();

		await page.goto(`${server.baseURL}/jobs/${job!.id}`);
		await expect(page.locator('[data-flow-node="copy"]')).toContainText('r-primary → r-cold');
		await expect(page.locator('[data-flow-node="unmount"] [data-continue-on="always"]')).toBeVisible();
	});
});
