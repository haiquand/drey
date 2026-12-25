import { execFileSync } from 'node:child_process';
import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

const REPO_NAME = 'm65-repo';
const SOURCE_NAME = 'm65-source';
const BACKUP_NAME = 'm65-backup';
const FAILING_SOURCE_NAME = 'm65-failing-source';
const FAILING_BACKUP_NAME = 'm65-failing-backup';
const APPROVAL_JOB_NAME = 'm65-approval-job';

interface StateBody {
	backups_paused: boolean;
	pending_sync_count: number;
	runs_last_24h: { total: number; succeeded: number; warnings: number; failed: number };
	backups: { id: string; name: string; last_run_status?: string }[];
	repositories: { id: string; name: string }[];
	recent_issues?: { id: string; operation?: string; status: string }[];
}

interface RunRecord {
	id: string;
	status: string;
	has_log?: boolean;
}

interface ActivityRunList {
	items: RunRecord[] | null;
	total: number;
}

interface AuditList {
	audits: unknown[] | null;
	total: number;
}

async function waitForRun(server: DreyServer, runId: string, timeout = 60_000): Promise<RunRecord> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<RunRecord>(server, 'GET', `/api/v1/runs/${runId}`);
		if (
			status === 200 &&
			['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'].includes(
				data.status
			)
		) {
			return data;
		}
		await new Promise((resolve) => setTimeout(resolve, 200));
	}
	throw new Error(`timed out waiting for run ${runId}`);
}

async function waitForJobRunStatus(
	server: DreyServer,
	runId: string,
	statuses: string[],
	timeout = 30_000
): Promise<{ id: string; status: string; job_id?: string; run_number?: number }> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<{
			id: string;
			status: string;
			job_id?: string;
			run_number?: number;
		}>(server, 'GET', `/api/v1/job-runs/${runId}`);
		if (status === 200 && statuses.includes(data.status)) return data;
		await new Promise((resolve) => setTimeout(resolve, 150));
	}
	throw new Error(`timed out waiting for job run ${runId}`);
}

function deleteRunLog(server: DreyServer, runId: string): void {
	const dbPath = path.join(server.dataDir, 'data', 'drey.db');
	const script = `const { DatabaseSync } = require('node:sqlite');
const db = new DatabaseSync(${JSON.stringify(dbPath)});
db.exec('PRAGMA busy_timeout = 5000');
db.prepare('DELETE FROM run_logs WHERE run_id = ?').run(${JSON.stringify(runId)});
db.close();`;
	execFileSync(process.execPath, ['-e', script], { stdio: 'pipe' });
}

test.describe.serial('M6.5 Wave 1B Overview and Activity', () => {
	test('Overview shows empty guide, real KPIs, failure/pause/pending banners and resumes scheduling', async ({
		page,
		serverM65
	}) => {
		const server = serverM65;
		await login(page, server);
		const main = page.getByRole('main');
		await expect(main.getByRole('link', { name: 'New backup', exact: true })).toBeVisible();
		await expect(main.getByRole('link', { name: 'Add repository', exact: true })).toBeVisible();
		await expect(main.getByRole('link', { name: /Healthy backups/ }).first()).toContainText('0/0');

		const repoDir = path.join(server.tempDir, 'm65-repo');
		const sourceDir = path.join(server.tempDir, 'm65-source');
		const failingSourceDir = path.join(server.tempDir, 'm65-failing-source');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.mkdir(failingSourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'm65 payload\n');
		await fs.writeFile(path.join(failingSourceDir, 'gone.txt'), 'will be removed\n');

		const { status: repoStatus, data: repo } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: REPO_NAME,
				type: 'local',
				location: repoDir,
				origin: 'init',
				password: 'm65-repo-password-2026'
			}
		);
		expect(repoStatus).toBe(201);
		const { status: sourceStatus, data: source } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: SOURCE_NAME, paths: [sourceDir] }
		);
		expect(sourceStatus).toBe(201);
		const { status: failingSourceStatus, data: failingSource } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: FAILING_SOURCE_NAME, paths: [failingSourceDir] }
		);
		expect(failingSourceStatus).toBe(201);
		const { status: backupStatus, data: backup } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: BACKUP_NAME,
				repo_id: repo.id,
				source_id: source.id,
				schedule: {
					enabled: true,
					cron_expr: '0 3 * * *',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			}
		);
		expect(backupStatus).toBe(201);
		const { status: failingBackupStatus, data: failingBackup } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: FAILING_BACKUP_NAME,
				repo_id: repo.id,
				source_id: failingSource.id,
				schedule: {
					enabled: false,
					cron_expr: '',
					timezone: 'UTC',
					overlap_policy: 'skip'
				}
			}
		);
		expect(failingBackupStatus).toBe(201);

		// Remove the failing source directory after creating the backup so the
		// run fails before restic starts and records a recent failed backup.
		await fs.rm(failingSourceDir, { recursive: true, force: true });
		const { status: failingStartStatus, data: failingQueued } = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/backups/${failingBackup.id}/backup`
		);
		expect(failingStartStatus).toBe(202);
		const failingRun = await waitForRun(server, failingQueued.id);
		expect(failingRun.status).toBe('failed');

		const { status: startStatus, data: queued } = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/backups/${backup.id}/backup`
		);
		expect(startStatus).toBe(202);
		const completed = await waitForRun(server, queued.id);
		expect(['completed', 'completed_with_warnings']).toContain(completed.status);

		const jobYaml = `version: 1
name: ${APPROVAL_JOB_NAME}
steps:
  - id: gate
    uses: approval
    with:
      timeout: 1h
`;
		const { status: importStatus } = await apiRequest(server, 'POST', '/api/v1/yaml/apply', {
			yaml: jobYaml
		});
		expect(importStatus).toBe(200);
		const jobNameMatch = /^name:\s*(.+)$/m.exec(jobYaml);
		const jobName = jobNameMatch?.[1]?.trim();
		const { data: jobsRes } = await apiRequest<{ jobs: { id: string; name: string }[] }>(
			server,
			'GET',
			'/api/v1/jobs'
		);
		const job = (jobsRes.jobs ?? []).find((candidate) => candidate.name === jobName);
		if (!job) throw new Error(`applied job ${jobName ?? '<unknown>'} missing`);
		const { status: triggerStatus, data: trigger } = await apiRequest<{ job_run_id: string }>(
			server,
			'POST',
			`/api/v1/jobs/${job.id}/run`
		);
		expect(triggerStatus).toBe(202);
		await waitForJobRunStatus(server, trigger.job_run_id, ['waiting_approval']);

		const pauseResponse = await apiRequest(server, 'POST', '/api/v1/backups/pause-all');
		expect(pauseResponse.status).toBe(200);

		await page.goto(`${server.baseURL}/`);
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		await expect(main.getByText('1 backup failed recently', { exact: true })).toBeVisible({
			timeout: 15_000
		});
		await expect(main.getByText('Global scheduling paused', { exact: true })).toBeVisible();
		await expect(main.getByText('1 items awaiting your review', { exact: true })).toBeVisible();
		const reviewJob = main.getByRole('link', { name: 'Review Job', exact: true });
		await expect(reviewJob).toHaveAttribute('href', '/jobs');
		await expect(main.getByRole('link', { name: /Healthy backups/ }).first()).toContainText('1/2');
		await expect(main.getByText('1 failed', { exact: true })).toBeVisible();
		await expect(main.getByText('Scheduling paused', { exact: true })).toBeVisible();

		const { data: stateBeforeResume } = await apiRequest<StateBody>(server, 'GET', '/api/v1/state');
		await expect(main.getByRole('link', { name: /Runs in last 24h/ }).first()).toContainText(
			String(stateBeforeResume.runs_last_24h.total)
		);

		const resumePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/backups/resume-all'
		);
		await main.getByRole('button', { name: 'Resume all', exact: true }).click();
		expect((await resumePromise).status()).toBe(200);
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Scheduling resumed' })).toBeVisible();
		await expect(main.getByText('Global scheduling paused', { exact: true })).toHaveCount(0);
		await expect(main.getByRole('link', { name: /Next scheduled run/ }).first()).toContainText(
			BACKUP_NAME
		);
		const { data: stateAfterResume } = await apiRequest<StateBody>(server, 'GET', '/api/v1/state');
		expect(stateAfterResume.backups_paused).toBe(false);

		await main.getByRole('link', { name: 'View failures', exact: true }).click();
		await expect(page).toHaveURL(/\/backups\?status=failed$/);
		await expect(page.getByRole('link', { name: FAILING_BACKUP_NAME, exact: true })).toBeVisible();
		await expect(page.getByRole('link', { name: BACKUP_NAME, exact: true })).toHaveCount(0);
	});

	test('Activity runs filter/jump/cancel/log modal and audit accordion/pagination', async ({
		page,
		serverM65
	}) => {
		const server = serverM65;
		await login(page, server);
		await page
			.context()
			.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: server.baseURL });

		const { data: state } = await apiRequest<StateBody>(server, 'GET', '/api/v1/state');
		const repo = state.repositories.find((candidate) => candidate.name === REPO_NAME);
		const backup = state.backups.find((candidate) => candidate.name === BACKUP_NAME);
		if (!repo || !backup) throw new Error('overview fixtures missing');

		const { status: checkStatus, data: checkRun } = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/repos/${repo.id}/check`
		);
		expect(checkStatus).toBe(200);
		expect(checkRun.status).toBe('completed');

		const { data: jobs } = await apiRequest<{ jobs: { id: string; name: string }[] }>(
			server,
			'GET',
			'/api/v1/jobs'
		);
		const approvalJob = jobs.jobs.find((candidate) => candidate.name === APPROVAL_JOB_NAME);
		if (!approvalJob) throw new Error('approval job missing');
		const { data: jobRuns } = await apiRequest<{
			runs: { id: string; status: string; run_number: number }[];
		}>(server, 'GET', `/api/v1/job-runs?job_id=${encodeURIComponent(approvalJob.id)}`);
		const waitingRun = (jobRuns.runs ?? []).find((run) => run.status === 'waiting_approval');
		if (!waitingRun) throw new Error('waiting approval job run missing');

		const { data: failingActivity } = await apiRequest<ActivityRunList>(
			server,
			'GET',
			`/api/v1/activity/runs?q=${encodeURIComponent(FAILING_BACKUP_NAME)}`
		);
		const failingRun = (failingActivity.items ?? [])[0];
		if (!failingRun) throw new Error('failing activity row missing');
		deleteRunLog(server, failingRun.id);

		const { data: backupActivity } = await apiRequest<ActivityRunList>(
			server,
			'GET',
			`/api/v1/activity/runs?q=${encodeURIComponent(BACKUP_NAME)}`
		);
		const backupRun = (backupActivity.items ?? [])[0];
		if (!backupRun) throw new Error('backup activity row missing');

		await page.goto(`${server.baseURL}/activity`);
		await expect(page.getByRole('heading', { name: 'Activity', level: 1 })).toBeVisible();
		await expect(page.getByRole('tab', { name: 'Runs', exact: true })).toHaveAttribute(
			'aria-selected',
			'true'
		);

		const jobRow = page.getByRole('row').filter({ hasText: APPROVAL_JOB_NAME }).first();
		await expect(jobRow).toBeVisible({ timeout: 15_000 });
		await expect(jobRow).toContainText(`#${waitingRun.run_number}`);
		await expect(jobRow.getByText('Waiting approval', { exact: true })).toBeVisible();
		await expect(jobRow.getByText('Running', { exact: true })).toHaveCount(0);
		await expect(jobRow).toContainText('steps');

		// Filters are sent to the server and reset pagination.
		const kindTrigger = page.locator('[data-slot="select-trigger"][aria-label="Type"]');
		await kindTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Jobs' }).click();
		await expect(jobRow).toBeVisible();
		await expect(
			page.getByRole('row').filter({ hasText: FAILING_BACKUP_NAME })
		).toHaveCount(0);

		await kindTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Maintenance' }).click();
		await expect(page.getByRole('row').filter({ hasText: REPO_NAME }).first()).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: APPROVAL_JOB_NAME })).toHaveCount(0);

		await kindTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'All' }).first().click();
		const statusTrigger = page.locator('[data-slot="select-trigger"][aria-label="Status"]');
		await statusTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Failed' }).first().click();
		await expect(
			page.getByRole('row').filter({ hasText: FAILING_BACKUP_NAME }).first()
		).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: APPROVAL_JOB_NAME })).toHaveCount(0);

		await statusTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'All' }).first().click();
		const search = page.getByRole('textbox', { name: 'Search by name…' });
		await search.fill(APPROVAL_JOB_NAME);
		await expect(page.getByRole('row').filter({ hasText: APPROVAL_JOB_NAME }).first()).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: BACKUP_NAME })).toHaveCount(0);
		await page.getByRole('button', { name: 'Clear search', exact: true }).click();
		await expect(page.getByRole('row').filter({ hasText: BACKUP_NAME }).first()).toBeVisible();

		// Row destinations for Job, Backup and Repo Check.
		await page
			.getByRole('row')
			.filter({ hasText: APPROVAL_JOB_NAME })
			.getByRole('link', { name: APPROVAL_JOB_NAME, exact: true })
			.click();
		await expect(page).toHaveURL(
			new RegExp(`/jobs/${approvalJob.id}\\?run=${encodeURIComponent(waitingRun.id)}$`)
		);
		await page.goBack();

		await page
			.getByRole('row')
			.filter({ hasText: BACKUP_NAME })
			.first()
			.getByRole('link', { name: BACKUP_NAME, exact: true })
			.click();
		await expect(page).toHaveURL(
			new RegExp(`/backups/${backup.id}\\?run=${encodeURIComponent(backupRun.id)}$`)
		);
		await expect(page.getByText('Viewing historical run', { exact: true })).toBeVisible();
		await page.goBack();

		await page
			.getByRole('row')
			.filter({ hasText: REPO_NAME })
			.first()
			.getByRole('link', { name: REPO_NAME, exact: true })
			.click();
		await expect(page).toHaveURL(new RegExp(`/repositories/${repo.id}$`));
		await page.goto(`${server.baseURL}/activity`);

		// Cancel confirmation against the waiting approval Job Run.
		const cancelTargetRow = page.getByRole('row').filter({ hasText: APPROVAL_JOB_NAME }).first();
		await expect(cancelTargetRow).toBeVisible({ timeout: 15_000 });
		await cancelTargetRow.getByRole('button', { name: 'Cancel run', exact: true }).click();
		const cancelDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(cancelDialog).toBeVisible();
		await expect(cancelDialog.getByRole('heading', { name: 'Cancel run?' })).toBeVisible();
		const cancelPromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				response.url().endsWith(`/api/v1/job-runs/${encodeURIComponent(waitingRun.id)}/cancel`)
		);
		await cancelDialog.getByRole('button', { name: 'Cancel run', exact: true }).click();
		expect([200, 202]).toContain((await cancelPromise).status());
		await expect(cancelDialog).toBeHidden();
		await expect(
			page.locator('[data-sonner-toast]').filter({ hasText: 'Cancel requested' })
		).toBeVisible();
		await expect(
			page.getByRole('row').filter({ hasText: APPROVAL_JOB_NAME }).first().getByText('Canceled', { exact: true })
		).toBeVisible({ timeout: 15_000 });

		// Read-only log Dialog with persisted log output.
		const backupRow = page.getByRole('row').filter({ hasText: BACKUP_NAME }).first();
		await backupRow.getByRole('button', { name: 'View log', exact: true }).click();
		const logDialog = page.getByRole('dialog');
		await expect(logDialog).toBeVisible();
		await expect(logDialog.getByRole('button', { name: 'Copy log', exact: true })).toBeVisible();
		const logBox = logDialog.locator('.max-h-80');
		await expect(logBox).toBeVisible();
		await expect.poll(async () => ((await logBox.innerText()).trim().length)).toBeGreaterThan(0);
		await logDialog.getByRole('button', { name: 'Copy log', exact: true }).click();
		await expect(page.locator('[data-sonner-toast]').filter({ hasText: 'Log copied' })).toBeVisible();
		await page.keyboard.press('Escape');
		await expect(logDialog).toBeHidden();

		// Recycled log empty state is neutral and never navigates to a 404.
		const failingRow = page.getByRole('row').filter({ hasText: FAILING_BACKUP_NAME }).first();
		await expect(failingRow).toBeVisible({ timeout: 15_000 });
		await failingRow.getByRole('button', { name: 'View log', exact: true }).click();
		const recycledDialog = page.getByRole('dialog');
		await expect(recycledDialog).toBeVisible();
		await expect(
			recycledDialog.getByText('Process log recycled under the snapshot retention policy', {
				exact: true
			})
		).toBeVisible();
		await expect(page).toHaveURL(/\/activity$/);
		await page.keyboard.press('Escape');
		await expect(recycledDialog).toBeHidden();

		// Emit repo_token / owner_api_token / owner_account audits so multi-type
		// resource groups are proven to include every backend resource type.
		const repoToken = await apiRequest(server, 'POST', `/api/v1/repos/${repo.id}/tokens`, {
			name: 'm65-repo-token'
		});
		expect([200, 201]).toContain(repoToken.status);
		const ownerToken = await apiRequest(server, 'POST', '/api/v1/auth/tokens', {
			name: 'm65-owner-token'
		});
		expect(ownerToken.status).toBe(201);
		const prefUpdate = await apiRequest(server, 'PUT', '/api/v1/auth/preferences', {
			language: 'en',
			theme: 'system',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
		expect(prefUpdate.status).toBe(200);

		// Generate enough audit records to exercise page-size pagination.
		for (let index = 0; index < 6; index += 1) {
			const paused = await apiRequest(server, 'POST', '/api/v1/backups/pause-all');
			expect(paused.status).toBe(200);
			const resumed = await apiRequest(server, 'POST', '/api/v1/backups/resume-all');
			expect(resumed.status).toBe(200);
		}
		const { data: auditOverview } = await apiRequest<AuditList>(
			server,
			'GET',
			'/api/v1/audits?limit=1'
		);
		expect(auditOverview.total).toBeGreaterThan(10);

		await page.goto(`${server.baseURL}/activity?tab=audits`);
		await expect(page.getByRole('tab', { name: 'Audit Logs', exact: true })).toHaveAttribute(
			'aria-selected',
			'true'
		);
		for (const column of ['Time', 'Action', 'Target', 'Trigger', 'Status']) {
			await expect(page.getByRole('columnheader', { name: column, exact: true })).toBeVisible();
		}
		const pageSizeTrigger = page.locator('[data-slot="select-trigger"][aria-label="Rows per page"]');
		await pageSizeTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: '10 / page' }).click();
		await expect(page.getByText(/Page 1 of \d+ · \d+ audit logs/)).toBeVisible();

		const auditTable = page.locator('table').first();
		await expect(auditTable.locator('tbody tr')).toHaveCount(10);
		const firstAuditRow = auditTable.locator('tbody tr').first();
		await firstAuditRow.click();
		const detail = auditTable.locator('tbody tr pre');
		await expect(detail).toBeVisible();
		await expect(detail).toContainText('"paused"');
		await expect(firstAuditRow).toHaveAttribute('aria-expanded', 'true');
		await firstAuditRow.click();
		await expect(auditTable.locator('tbody tr pre')).toHaveCount(0);

		await page.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(page.getByText(/Page 2 of \d+ · \d+ audit logs/)).toBeVisible();
		await page.getByRole('button', { name: 'Previous', exact: true }).click();
		await expect(page.getByText(/Page 1 of \d+ · \d+ audit logs/)).toBeVisible();

		const resourceTrigger = page.locator('[data-slot="select-trigger"][aria-label="Resource type"]');
		await resourceTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Backups' }).first().click();
		await expect(auditTable.locator('tbody tr').first()).toContainText('backups.');
		const auditSearch = page.getByRole('textbox', { name: 'Search audit…' });
		await auditSearch.fill('pause_all');
		await expect(page.getByText(/Page 1 of \d+ · \d+ audit logs/)).toBeVisible();
		await expect(auditTable.locator('tbody tr').first()).toContainText('backups.pause_all');
		await expect(
			auditTable.locator('tbody tr').filter({ hasText: 'backups.resume_all' })
		).toHaveCount(0);
		await page.getByRole('button', { name: 'Clear search', exact: true }).click();

		// Repositories group must include repo_token as well as repository records.
		await resourceTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Repositories' }).first().click();
		await expect(auditTable).toContainText('token.create');
		await expect(auditTable).toContainText('repo.check');

		// Auth & Settings group must include owner_api_token and owner_account records.
		await resourceTrigger.click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'Auth & Settings' }).first().click();
		await expect(auditTable).toContainText('api_token.create');
		await expect(auditTable).toContainText('preferences.update');
	});
});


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
	const root = path.join(workRoot, 'empty-overview-gitops');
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
	runGit(work, ['commit', '--allow-empty', '-m', 'e2e empty overview bundle']);
	runGit(work, ['push', 'origin', 'main']);
	const commit = runGit(work, ['rev-parse', 'HEAD']);
	return { bare, commit };
}

test.describe.serial('M6.5 Wave 1B empty overview banners and failure banner scope', () => {
	test('0-backup overview keeps paused and pending banners plus paused KPI', async ({
		page,
		serverM65Empty
	}) => {
		const server = serverM65Empty;
		await login(page, server);
		const main = page.getByRole('main');

		const repoName = 'm65-empty-bundle-repo';
		const repoDir = path.join(server.tempDir, 'm65-empty-bundle-repo');
		const bundleYAML = `version: 1
repositories:
  - name: ${repoName}
    type: local
    location: ${JSON.stringify(repoDir)}
    password: "m65-empty-bundle-password-2026"
`;
		const fixture = await createGitFixture(server.tempDir, {
			'bundle/bundle.yaml': bundleYAML
		});
		const { status: syncStatus, data: sync } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/syncs',
			{
				name: 'm65-empty-sync',
				repo_url: fixture.bare,
				branch: 'main',
				scan_paths: ['bundle'],
				auto_apply: false
			}
		);
		expect(syncStatus).toBe(201);
		const { status: planStatus } = await apiRequest(server, 'POST', `/api/v1/syncs/${sync.id}/plan`);
		expect(planStatus).toBe(200);

		const jobYaml = `version: 1
name: m65-empty-approval-job
steps:
  - id: gate
    uses: approval
    with:
      timeout: 1h
`;
		const { status: importStatus } = await apiRequest(server, 'POST', '/api/v1/yaml/apply', {
			yaml: jobYaml
		});
		expect(importStatus).toBe(200);
		const jobNameMatch = /^name:\s*(.+)$/m.exec(jobYaml);
		const jobName = jobNameMatch?.[1]?.trim();
		const { data: jobsRes } = await apiRequest<{ jobs: { id: string; name: string }[] }>(
			server,
			'GET',
			'/api/v1/jobs'
		);
		const job = (jobsRes.jobs ?? []).find((candidate) => candidate.name === jobName);
		if (!job) throw new Error(`applied job ${jobName ?? '<unknown>'} missing`);
		const { status: triggerStatus, data: trigger } = await apiRequest<{ job_run_id: string }>(
			server,
			'POST',
			`/api/v1/jobs/${job.id}/run`
		);
		expect(triggerStatus).toBe(202);
		await waitForJobRunStatus(server, trigger.job_run_id, ['waiting_approval']);

		const { data: stateBeforePause } = await apiRequest<StateBody>(server, 'GET', '/api/v1/state');
		expect(stateBeforePause.backups).toHaveLength(0);
		expect(stateBeforePause.pending_sync_count).toBe(1);
		const pauseResponse = await apiRequest(server, 'POST', '/api/v1/backups/pause-all');
		expect(pauseResponse.status).toBe(200);

		await page.goto(`${server.baseURL}/`);
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		// Empty guide stays visible.
		await expect(main.getByRole('link', { name: 'New backup', exact: true })).toBeVisible();
		await expect(main.getByRole('link', { name: 'Add repository', exact: true })).toBeVisible();
		// Global pause banner and pending banner are no longer swallowed by 0 backups.
		await expect(main.getByText('Global scheduling paused', { exact: true })).toBeVisible();
		await expect(main.getByText('2 items awaiting your review', { exact: true })).toBeVisible();
		await expect(main.getByRole('link', { name: 'Review Job', exact: true })).toHaveAttribute(
			'href',
			'/jobs'
		);
		await expect(main.getByRole('link', { name: 'Review GitOps', exact: true })).toHaveAttribute(
			'href',
			'/gitops'
		);
		const nextKpi = main.getByRole('link', { name: /Next scheduled run/ }).first();
		await expect(nextKpi).toContainText('Scheduling paused');
		await expect(nextKpi).not.toContainText('No scheduled runs');
		await expect(main.getByText(/backups failed recently/)).toHaveCount(0);
		await expect(main.getByRole('link', { name: 'View failures', exact: true })).toHaveCount(0);
	});

	test('non-backup failures and retried backup successes do not trigger the failure banner', async ({
		page,
		serverM65Empty
	}) => {
		const server = serverM65Empty;
		await login(page, server);
		const main = page.getByRole('main');

		const repoDir = path.join(server.tempDir, 'm65-retry-repo');
		const sourceDir = path.join(server.tempDir, 'm65-retry-source');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'm65 retry payload\n');

		const { status: repoStatus, data: repo } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/repos',
			{
				name: 'm65-retry-repo',
				type: 'local',
				location: repoDir,
				origin: 'init',
				password: 'm65-retry-password-2026'
			}
		);
		expect(repoStatus).toBe(201);
		const { status: sourceStatus, data: source } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: 'm65-retry-source', paths: [sourceDir] }
		);
		expect(sourceStatus).toBe(201);
		const { status: backupStatus, data: backup } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: 'm65-retry-backup',
				repo_id: repo.id,
				source_id: source.id,
				schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
			}
		);
		expect(backupStatus).toBe(201);

		// First run fails because the source directory disappears.
		await fs.rm(sourceDir, { recursive: true, force: true });
		const { status: failingStartStatus, data: failingQueued } = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/backups/${backup.id}/backup`
		);
		expect(failingStartStatus).toBe(202);
		const failedRun = await waitForRun(server, failingQueued.id);
		expect(failedRun.status).toBe('failed');

		// Retry succeeds; the old failed run stays in recent history.
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'm65 retry payload\n');
		const { status: retryStartStatus, data: retryQueued } = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/backups/${backup.id}/backup`
		);
		expect(retryStartStatus).toBe(202);
		const retriedRun = await waitForRun(server, retryQueued.id);
		expect(['completed', 'completed_with_warnings']).toContain(retriedRun.status);

		// A repo integrity check failure is a non-backup failure.
		await fs.rm(repoDir, { recursive: true, force: true });
		const { status: checkStatus, data: checkRun } = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/repos/${repo.id}/check`
		);
		expect(checkStatus).toBe(200);
		expect(checkRun.status).toBe('failed');

		const { data: stateAfter } = await apiRequest<StateBody>(server, 'GET', '/api/v1/state');
		expect(stateAfter.backups).toHaveLength(1);
		expect(stateAfter.backups[0].last_run_status).toBe('completed');
		expect(
			(stateAfter.recent_issues ?? []).some(
				(issue) => issue.operation === 'check' && issue.status === 'failed'
			)
		).toBe(true);

		await page.goto(`${server.baseURL}/`);
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		await expect(main.getByRole('link', { name: /Healthy backups/ }).first()).toContainText(
			'1/1',
			{ timeout: 15_000 }
		);
		await expect(main.getByText(/backups failed recently/)).toHaveCount(0);
		await expect(main.getByRole('link', { name: 'View failures', exact: true })).toHaveCount(0);
	});
});
