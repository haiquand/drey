import { promises as fs } from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import type { AddressInfo } from 'node:net';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface StateIssueResponse {
	id: string;
	kind: string;
	name: string;
	status: string;
	message: string;
	warnings?: string[] | null;
	timestamp: string;
}

interface StateResponse {
	repositories: { id: string; name: string }[];
	backups: { id: string; name: string }[];
	counts: { repos: number; backups: number; runs: number; snapshots: number };
	default_repo_dir?: string;
	default_timezone: string;
	snapshots_available: boolean;
	recent_issues: StateIssueResponse[] | null;
}

interface RepositoryResponse {
	id: string;
	name: string;
	location: string;
}

interface BackupResponse {
	id: string;
	name: string;
	source_id?: string;
	sources?: string[];
	schedule?: { enabled: boolean; cron_expr: string };
}

interface RunResponse {
	id: string;
	status: string;
}

interface SnapshotResponse {
	id: string;
	short_id?: string;
	time: string;
	is_latest: boolean;
}

interface JobResponse {
	id: string;
	name: string;
}

interface JobRunResponse {
	id: string;
	status: string;
	warnings: { message: string }[] | null;
}

const repoName = 'e2e-repo';
const backupName = 'e2e-backup';
const jobName = 'e2e-job';
const sourceName = 'e2e-source';
const missingSourceName = 'e2e-missing-source';
const missingBackupName = 'e2e-missing-path-backup';
const yamlJobName = 'e2e-yaml-job';
let sourceDir = '';
let sourceSegments: string[] = [];

async function waitForRun(server: DreyServer, runID: string, timeout = 60_000): Promise<RunResponse> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<RunResponse>(server, 'GET', `/api/v1/runs/${runID}`);
		if (status === 200 && ['completed', 'completed_with_warnings', 'failed', 'canceled'].includes(data.status)) {
			return data;
		}
		await new Promise((resolve) => setTimeout(resolve, 250));
	}
	throw new Error(`timed out waiting for run ${runID}`);
}

async function waitForJobRun(
	server: DreyServer,
	jobID: string,
	timeout = 60_000
): Promise<JobRunResponse> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<{ runs: JobRunResponse[] }>(
			server,
			'GET',
			`/api/v1/job-runs?job_id=${encodeURIComponent(jobID)}`
		);
		if (status === 200) {
			const run = (data.runs ?? []).find((candidate) =>
				['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'].includes(candidate.status)
			);
			if (run) return run;
		}
		await new Promise((resolve) => setTimeout(resolve, 250));
	}
	throw new Error(`timed out waiting for job ${jobID} to finish`);
}

async function expectTerminalRunView(
	page: import('@playwright/test').Page,
	statusLabel: 'Completed' | 'Completed with warnings'
): Promise<void> {
	const liveLogCard = page
		.locator('div.rounded-2xl')
		.filter({ has: page.getByRole('heading', { name: 'Live log', level: 2 }) })
		.first();
	await expect(liveLogCard).toBeVisible();
	await expect(
		liveLogCard.getByText(`Final status: ${statusLabel}`, { exact: true })
	).toBeVisible();
	await expect(liveLogCard.locator('div[style^="width:"]').first()).toHaveAttribute(
		'style',
		/width:\s*100%/
	);
	await expect(liveLogCard.getByText('100%', { exact: true }).first()).toBeVisible();
	await expect(page.locator('button:not([disabled])', { hasText: 'Cancel run' })).toHaveCount(0);
}

function treeRow(page: import('@playwright/test').Page, name: string) {
	return page.getByRole('row').filter({ has: page.getByRole('button', { name, exact: true }) }).first();
}

async function expandTreeFolder(page: import('@playwright/test').Page, name: string): Promise<void> {
	const expand = page.getByRole('button', { name: `Expand ${name}`, exact: true }).first();
	await expect(expand).toBeVisible();
	await expand.click();
}

test.describe.serial('Drey golden paths', () => {
	test('Path 1: admin token login and real overview stats', async ({ page, server }) => {
		await login(page, server);
		const { data: state } = await apiRequest<StateResponse>(server, 'GET', '/api/v1/state');
		const expected = [
			['Repositories', state.counts.repos],
			['Backups', state.counts.backups],
			['Runs', state.counts.runs],
			['Snapshots', state.counts.snapshots]
		] as const;
		for (const [label, count] of expected) {
			const card = page.getByRole('main').getByRole('link', { name: new RegExp(label) }).first();
			await expect(card).toBeVisible();
			await expect(card).toContainText(String(count));
		}
		await expect(page.getByRole('heading', { name: 'Pending approvals', level: 2 })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Warnings & errors', level: 2 })).toBeVisible();
	});

	test('Path 2: default repo path, strong password, backup with cron and manual backup', async ({ page, server }) => {
		await login(page, server);
		const { data: state } = await apiRequest<StateResponse>(server, 'GET', '/api/v1/state');
		const defaultRepoDir = state.default_repo_dir ?? path.join(server.dataDir, 'restic-repos');

		await page.goto(`${server.baseURL}/repositories`);
		await page.getByRole('button', { name: 'Add repository' }).first().click();
		const dialog = page.getByRole('dialog');
		await expect(dialog).toBeVisible();
		await expect(dialog.getByRole('button', { name: /validate path/i })).toHaveCount(0);
		await dialog.locator('#repository-name').fill(repoName);

		const location = dialog.locator('#repository-location');
		await expect(location).toBeDisabled();
		await expect(location).toHaveClass(/bg-slate-100/);
		await expect(location).toHaveClass(/cursor-not-allowed/);
		await expect(location).toHaveClass(/select-none/);
		await expect(location).toHaveValue(`${defaultRepoDir}/${repoName}`);
		const customPath = dialog.getByRole('checkbox');
		await customPath.check();
		await expect(location).toBeEnabled();
		await customPath.uncheck();
		await expect(location).toBeDisabled();
		await expect(location).toHaveValue(`${defaultRepoDir}/${repoName}`);

		await dialog.getByRole('button', { name: 'Generate strong password' }).click();
		const password = dialog.locator('#repository-password');
		await expect(password).toHaveAttribute('type', 'text');
		await expect(password).not.toHaveValue('');
		expect((await password.inputValue()).length).toBeGreaterThanOrEqual(16);

		await dialog.getByRole('button', { name: 'Create repository' }).click();
		await expect(dialog).toBeHidden();
		await expect(page.getByRole('heading', { name: repoName, level: 2 })).toBeVisible();

		// Attach mode auto-validates inline on debounce and blur without a validate button.
		await page.getByRole('button', { name: 'Add repository' }).first().click();
		const attachDialog = page.getByRole('dialog');
		await expect(attachDialog).toBeVisible();
		await expect(attachDialog.getByRole('button', { name: /validate path/i })).toHaveCount(0);
		await attachDialog.locator('#repository-origin').selectOption('attach');
		const attachLocation = attachDialog.locator('#repository-location');
		await expect(attachLocation).toBeEnabled();
		await attachLocation.fill(`${defaultRepoDir}/${repoName}`);
		await expect(attachDialog.getByText(/existing restic repository/i)).toBeVisible({ timeout: 10_000 });
		await expect(attachDialog.locator('#repository-name')).toHaveValue(repoName);
		await attachLocation.fill(path.join(server.tempDir, 'missing-attach-path'));
		await attachLocation.blur();
		await expect(attachDialog.getByText(/path does not exist/i)).toBeVisible({ timeout: 10_000 });
		await attachDialog.getByRole('button', { name: 'Close' }).click();
		await expect(attachDialog).toBeHidden();

		const { data: reposAfterCreate } = await apiRequest<{ repositories: { id: string; name: string }[] }>(
			server,
			'GET',
			'/api/v1/repos'
		);
		const createdRepo = reposAfterCreate.repositories.find((candidate) => candidate.name === repoName);
		if (!createdRepo) throw new Error('created repository was not found');

		sourceDir = path.join(server.tempDir, 'source');
		await fs.mkdir(path.join(sourceDir, 'nested'), { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'alpha.txt'), 'alpha from playwright\n');
		await fs.writeFile(path.join(sourceDir, 'nested', 'beta.txt'), 'beta from playwright\n');
		sourceSegments = sourceDir.split('/').filter(Boolean);

		// Path 2a: create a Source through the /sources FileTree picker backed by
		// GET /api/v1/fs/tree (rooted at the fixture's DREY_BROWSE_ROOTS temp dir).
		await page.goto(`${server.baseURL}/sources`);
		await page.getByRole('button', { name: 'Add source' }).first().click();
		const sourceDialog = page.getByRole('dialog');
		await expect(sourceDialog).toBeVisible();
		await sourceDialog.locator('#source-name').fill(sourceName);
		await expect(sourceDialog.getByRole('row').filter({ hasText: sourceDir })).toBeVisible();
		const expandSource = sourceDialog.getByRole('button', { name: 'Expand source', exact: true });
		await expect(expandSource).toBeVisible();
		await expandSource.click();
		await expect(sourceDialog.getByRole('row').filter({ hasText: 'nested' }).first()).toBeVisible();

		// M3.8 Source FileTree: selecting a parent stores only the parent path,
		// children render checked, and unchecking a child splits the parent into
		// the remaining sibling paths while leaving the parent indeterminate.
		const selectedPathsList = sourceDialog.getByLabel('Selected source paths');
		const sourceCheckbox = sourceDialog.getByRole('checkbox', { name: 'Select source', exact: true });
		const alphaCheckbox = sourceDialog.getByRole('checkbox', { name: 'Select alpha.txt', exact: true });
		const nestedCheckbox = sourceDialog.getByRole('checkbox', { name: 'Select nested', exact: true });
		await sourceCheckbox.check();
		await expect(selectedPathsList.locator('li')).toHaveCount(1);
		await expect(selectedPathsList.locator('li')).toHaveText(sourceDir);
		await expect(alphaCheckbox).toBeChecked();
		await expect(nestedCheckbox).toBeChecked();
		await alphaCheckbox.uncheck();
		await expect(selectedPathsList.locator('li')).toHaveCount(1);
		await expect(selectedPathsList.locator('li')).toHaveText(path.join(sourceDir, 'nested'));
		await expect(sourceCheckbox).toHaveAttribute('aria-checked', 'mixed');
		await expect(alphaCheckbox).not.toBeChecked();
		await expect(nestedCheckbox).toBeChecked();
		await sourceCheckbox.click();
		await expect(selectedPathsList.locator('li')).toHaveCount(1);
		await expect(selectedPathsList.locator('li')).toHaveText(sourceDir);
		await expect(sourceCheckbox).toBeChecked();
		await expect(alphaCheckbox).toBeChecked();

		const createdSourcePromise = page.waitForResponse(
			(response) => response.request().method() === 'POST' && response.url().endsWith('/api/v1/sources')
		);
		await sourceDialog.getByRole('button', { name: 'Create source' }).click();
		const createdSourceResponse = await createdSourcePromise;
		expect(createdSourceResponse.status()).toBe(201);
		const createdSource = (await createdSourceResponse.json()) as { id: string; name: string };
		await expect(sourceDialog).toBeHidden();
		const sourceListItem = page.locator('ul li button').filter({ hasText: sourceName }).first();
		await expect(sourceListItem).toBeVisible();
		await expect(sourceListItem).toContainText('1 path');
		await expect(sourceListItem).toContainText(sourceDir);

		// Path 2b: BackupFormDialog binds to the newly created Source.
		await page.goto(`${server.baseURL}/backups`);
		await page.getByRole('button', { name: 'Create backup' }).first().click();
		const backupDialog = page.getByRole('dialog');
		await expect(backupDialog).toBeVisible();
		await expect(backupDialog.locator('#backup-repo')).toHaveValue(createdRepo.id);
		await expect(backupDialog.locator('#backup-repo')).not.toContainText('Select a repository');
		const sourceTrigger = backupDialog.locator('#backup-source');
		await expect(sourceTrigger).toHaveText(sourceName);
		await expect(sourceTrigger).not.toContainText(createdSource.id);
		await expect(backupDialog.getByText(`Bound source: ${sourceName}`, { exact: true })).toBeVisible();
		await expect(backupDialog.getByText(sourceDir, { exact: true })).toBeVisible();
		const cronFieldset = backupDialog.locator('fieldset').filter({ hasText: 'Cron schedule' });
		await expect(cronFieldset.getByRole('checkbox')).toHaveCount(0);
		const browserTimezone = await page.evaluate(
			() => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
		);
		const expectedTimezone =
			state.default_timezone && state.default_timezone !== 'Local'
				? state.default_timezone
				: browserTimezone || 'UTC';
		await expect(backupDialog.locator('#backup-schedule-timezone')).toHaveValue(expectedTimezone);
		await backupDialog.locator('#backup-name').fill(backupName);
		await backupDialog.locator('#backup-schedule-cron').fill('0 2 * * *');
		await backupDialog.locator('#backup-schedule-timezone').fill('UTC');

		const createdBackup = page.waitForResponse(
			(response) => response.request().method() === 'POST' && response.url().endsWith('/api/v1/backups')
		);
		await backupDialog.getByRole('button', { name: 'Create backup' }).click();
		const createdBackupResponse = await createdBackup;
		expect(createdBackupResponse.status()).toBe(201);
		const createdBackupPayload = (await createdBackupResponse.json()) as BackupResponse;
		expect(createdBackupPayload.source_id).toBe(createdSource.id);
		expect(createdBackupPayload.sources).toEqual([sourceDir]);
		await expect(backupDialog).toBeHidden();
		await expect(page.getByRole('heading', { name: backupName, level: 2 })).toBeVisible();
		await expect(page.getByText(`Source: ${sourceName}`, { exact: true })).toBeVisible();
		await expect(page.getByText('0 2 * * * · UTC · skip')).toBeVisible();

		const backupResponse = page.waitForResponse(
			(response) => response.request().method() === 'POST' && response.url().includes('/api/v1/backups/') && response.url().endsWith('/backup')
		);
		await page.getByRole('button', { name: 'Run backup', exact: true }).first().click();
		const backup = await backupResponse;
		expect(backup.status()).toBe(202);
		const queued = (await backup.json()) as RunResponse;
		const completed = await waitForRun(server, queued.id);
		expect(['completed', 'completed_with_warnings']).toContain(completed.status);
		await expect(page).toHaveURL(/\/runs\?run=/);
		await expect(page.getByText('Completed', { exact: true }).first()).toBeVisible({ timeout: 30_000 });
		await expectTerminalRunView(page, 'Completed');
	});

	test('Path 3: descending snapshots, latest badge, expandable tree, breadcrumb and zip download', async ({
		page,
		server
	}) => {
		await login(page, server);
		const { data: backups } = await apiRequest<{ backups: BackupResponse[] }>(server, 'GET', '/api/v1/backups');
		const backup = backups.backups.find((candidate) => candidate.name === backupName);
		if (!backup) throw new Error('backup from Path 2 was not found');
		await fs.writeFile(path.join(sourceDir, 'newer.txt'), 'second snapshot payload\n');
		await new Promise((resolve) => setTimeout(resolve, 1100));
		const { status, data: secondRun } = await apiRequest<RunResponse>(
			server,
			'POST',
			`/api/v1/backups/${backup.id}/backup`
		);
		expect(status).toBe(202);
		const secondCompleted = await waitForRun(server, secondRun.id);
		expect(['completed', 'completed_with_warnings']).toContain(secondCompleted.status);

		const { data: snapshotList } = await apiRequest<{ snapshots: SnapshotResponse[] }>(
			server,
			'GET',
			`/api/v1/repos/${(await apiRequest<StateResponse>(server, 'GET', '/api/v1/state')).data.repositories.find((repo) => repo.name === repoName)?.id}/snapshots`
		);
		expect(snapshotList.snapshots.length).toBeGreaterThanOrEqual(2);

		await page.goto(`${server.baseURL}/snapshots`);
		const snapshotRow = page.locator('table').first().locator('tbody tr').first();
		await expect(snapshotRow).toBeVisible();
		const newest = snapshotList.snapshots[0];
		await expect(snapshotRow).toContainText(newest.short_id ?? newest.id.slice(0, 8));
		await expect(snapshotRow.getByText('latest', { exact: true })).toBeVisible();
		const rows = page.locator('table').first().locator('tbody tr');
		const firstTime = Date.parse((await rows.nth(0).locator('td').nth(1).innerText()).trim());
		const secondTime = Date.parse((await rows.nth(1).locator('td').nth(1).innerText()).trim());
		if (!Number.isNaN(firstTime) && !Number.isNaN(secondTime)) {
			expect(firstTime).toBeGreaterThanOrEqual(secondTime);
		}

		await page.locator('table').first().locator('tbody tr').first().getByRole('button', { name: 'Browse' }).click();
		await expect(page.getByRole('heading', { name: 'File tree', level: 2 })).toBeVisible();

		// M3.8 Snapshots Compact Folders: a single-subdirectory chain with no
		// files renders as one compacted folder node instead of one row per level.
		const compactedSourceName = sourceSegments.join('/');
		expect(sourceSegments.length).toBeGreaterThanOrEqual(2);
		await expect(
			page.getByRole('button', { name: `Expand ${compactedSourceName}`, exact: true })
		).toBeVisible();
		await expect(
			page.getByRole('button', { name: `Expand ${sourceSegments[0]}`, exact: true })
		).toHaveCount(0);
		const compactedSourceRow = treeRow(page, compactedSourceName);
		await expect(compactedSourceRow).toBeVisible();
		await expandTreeFolder(page, compactedSourceName);
		await expect(page.getByRole('row').filter({ hasText: 'alpha.txt' }).first()).toBeVisible();
		await expandTreeFolder(page, 'nested');
		const nestedRow = treeRow(page, 'nested');
		const [download] = await Promise.all([
			page.waitForEvent('download'),
			nestedRow.getByRole('button', { name: 'Download .zip' }).click()
		]);
		expect(download.suggestedFilename()).toMatch(/\.zip$/);
		const archivePath = path.join(server.tempDir, 'nested-download.zip');
		await download.saveAs(archivePath);
		expect((await fs.stat(archivePath)).size).toBeGreaterThan(0);

		const sourceRow = treeRow(page, compactedSourceName);
		await sourceRow.getByRole('button', { name: 'Open', exact: true }).click();
		const breadcrumb = page.getByRole('navigation', { name: 'Snapshot path breadcrumb' });
		await expect(breadcrumb.getByRole('button', { name: 'source', exact: true })).toBeVisible();
		await page.getByRole('button', { name: 'Up one level' }).click();
		await expect(breadcrumb.getByRole('button', { name: 'source', exact: true })).toHaveCount(0);
	});

	test('Path 4: hook defaults, adjacent test button, job run warnings', async ({ page, server }) => {
		let statelessRequests = 0;
		let statelessAuthorization = '';
		const webhook = http.createServer((request, response) => {
			if ((request.url ?? '').startsWith('/ok')) {
				statelessRequests += 1;
				statelessAuthorization = request.headers.authorization ?? '';
				response.writeHead(204).end();
				return;
			}
			response.writeHead(500, { 'Content-Type': 'text/plain' }).end('webhook failed intentionally');
		});
		await new Promise<void>((resolve) => webhook.listen(0, '127.0.0.1', resolve));
		const webhookPort = (webhook.address() as AddressInfo).port;
		const hookName = 'e2e-failing-hook';
		const hookURL = `http://127.0.0.1:${webhookPort}/fail`;
		const hookOKURL = `http://127.0.0.1:${webhookPort}/ok`;
		const transientSecret = 'e2e-transient-hook-secret-0123456789';

		try {
			await login(page, server);
			await page.goto(`${server.baseURL}/hooks`);
			await page.getByRole('button', { name: 'Create hook' }).first().click();
			const dialog = page.getByRole('dialog');
			await expect(dialog).toBeVisible();
			await expect(dialog.locator('#hook-headers')).toHaveValue(/Content-Type: application\/json/);
			const testButton = dialog.getByRole('button', { name: 'Test hook' });
			const saveButton = dialog.getByRole('button', { name: 'Create hook' });
			await expect(testButton).toBeVisible();
			await expect(saveButton).toBeVisible();
			await expect(testButton).toBeDisabled();
			const testBox = await testButton.boundingBox();
			const saveBox = await saveButton.boundingBox();
			if (testBox && saveBox) {
				expect(Math.abs(testBox.y - saveBox.y)).toBeLessThan(24);
				expect(testBox.x).toBeLessThan(saveBox.x);
			}
			await dialog.locator('#hook-name').fill(hookName);
			await dialog.locator('#hook-url').fill(hookOKURL);
			await dialog.locator('#hook-secret').fill(transientSecret);
			await expect(testButton).toBeEnabled();
			const statelessResponse = page.waitForResponse(
				(response) => response.request().method() === 'POST' && response.url().endsWith('/api/v1/hooks/test')
			);
			await testButton.click();
			const testResult = await statelessResponse;
			expect(testResult.status()).toBe(200);
			expect(await testResult.text()).not.toContain(transientSecret);
			await expect(dialog).toBeVisible();
			await expect(dialog.getByText('Hook test succeeded', { exact: true })).toBeVisible();
			await expect(dialog.getByText(/HTTP 204/)).toBeVisible();
			expect(statelessRequests).toBe(1);
			expect(statelessAuthorization).toBe(`Bearer ${transientSecret}`);
			const { data: beforeSave } = await apiRequest<{ hooks: unknown[] }>(server, 'GET', '/api/v1/hooks');
			expect(beforeSave.hooks ?? []).toHaveLength(0);

			await dialog.locator('#hook-url').fill(hookURL);
			await saveButton.click();
			await expect(dialog).toBeHidden();
			const hookRow = page.getByRole('row').filter({ hasText: hookName }).first();
			await expect(hookRow).toBeVisible();
			await hookRow.getByRole('button', { name: 'Test', exact: true }).click();
			await expect(page.getByText('Hook operation failed')).toBeVisible();

			await page.goto(`${server.baseURL}/jobs`);
			await page.getByRole('button', { name: 'Create job' }).first().click();
			const jobDialog = page.getByRole('dialog');
			await expect(jobDialog).toBeVisible();
			const jobYaml = `version: 1
name: ${jobName}
hooks:
  on_success: [${hookName}]
steps:
  - id: verify_repo
    uses: check
    with:
      repo_name: ${repoName}
    timeout: 1m
`;
			await jobDialog.locator('#job-yaml-editor').fill(jobYaml);
			const createJobResponsePromise = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					response.url().endsWith('/api/v1/jobs/import-yaml')
			);
			await jobDialog.getByRole('button', { name: 'Create job' }).click();
			const createJobResponse = await createJobResponsePromise;
			expect(createJobResponse.status()).toBe(201);
			await expect(jobDialog).toBeHidden();

			const { data: jobs } = await apiRequest<{ jobs: JobResponse[] }>(
				server,
				'GET',
				'/api/v1/jobs'
			);
			const job = jobs.jobs.find((candidate) => candidate.name === jobName);
			if (!job) throw new Error('job was not created');
			const row = page.getByRole('row').filter({ hasText: jobName }).first();
			await row.getByRole('button', { name: 'Run', exact: true }).click();
			const run = await waitForJobRun(server, job.id);
			expect(run.status).not.toBe('failed');
			await expect.poll(async () => {
				const { data } = await apiRequest<{ runs: JobRunResponse[] }>(
					server,
					'GET',
					`/api/v1/job-runs?job_id=${encodeURIComponent(job.id)}`
				);
				return data.runs?.[0]?.warnings?.length ?? 0;
			}, { timeout: 30_000 }).toBeGreaterThan(0);

			await page.goto(`${server.baseURL}/`);
			const issueLink = page.locator(`a[href="/jobs/runs/${run.id}"]`);
			await expect(issueLink).toBeVisible({ timeout: 15_000 });
			await expect(issueLink).toContainText(jobName);
			await expect(issueLink).toContainText(/HTTP 500|non-2xx|hook returned|warning/i);
			await issueLink.click();
			await expect(page).toHaveURL(new RegExp(`/jobs/runs/${run.id}$`));
			await expect(page.getByText('Hook warnings (1)', { exact: true })).toBeVisible();
			await expect(page.getByText(/HTTP 500|non-2xx|hook returned/i).first()).toBeVisible();
		} finally {
			await new Promise<void>((resolve, reject) => webhook.close((error) => (error ? reject(error) : resolve())));
		}
	});

	test('Path 5: partial missing path backup shows warnings on Runs and Overview', async ({ page, server }) => {
		await login(page, server);
		const { data: state } = await apiRequest<StateResponse>(server, 'GET', '/api/v1/state');
		const repo = state.repositories.find((candidate) => candidate.name === repoName);
		if (!repo) throw new Error('repository from Path 2 was not found');

		const existingDir = path.join(server.tempDir, 'missing-source-existing');
		await fs.mkdir(existingDir, { recursive: true });
		await fs.writeFile(path.join(existingDir, 'kept.txt'), 'partial backup payload\n');
		const missingPath = path.join(server.tempDir, 'missing-source-absent');
		await fs.rm(missingPath, { recursive: true, force: true });

		const { status: sourceStatus, data: createdSource } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/sources',
			{ name: missingSourceName, paths: [existingDir, missingPath] }
		);
		expect(sourceStatus).toBe(201);

		const { status: backupStatus, data: createdBackup } = await apiRequest<{ id: string }>(
			server,
			'POST',
			'/api/v1/backups',
			{
				name: missingBackupName,
				repo_id: repo.id,
				source_id: createdSource.id,
				schedule: { enabled: true, cron_expr: '0 1 * * *', timezone: 'UTC', overlap_policy: 'skip' }
			}
		);
		expect(backupStatus).toBe(201);

		await page.goto(`${server.baseURL}/backups`);
		const missingCardSource = page.getByText(missingBackupName, { exact: true }).first();
		await expect(missingCardSource).toBeVisible();
		await expect(page.getByText(`Source: ${missingSourceName}`, { exact: true })).toBeVisible();

		const { status: startStatus, data: queued } = await apiRequest<RunResponse>(
			server,
			'POST',
			`/api/v1/backups/${createdBackup.id}/backup`
		);
		expect(startStatus).toBe(202);
		const completed = await waitForRun(server, queued.id);
		expect(completed.status).toBe('completed_with_warnings');

		await page.goto(`${server.baseURL}/runs?run=${encodeURIComponent(queued.id)}`);
		await expect(page.getByRole('heading', { name: 'Runs', level: 1 })).toBeVisible();
		await expect(page.getByText('Completed with warnings', { exact: true }).first()).toBeVisible();
		await expect(page.getByText('Missing source path warnings (1)', { exact: true })).toBeVisible();
		await expect(
			page.getByText(`source path does not exist: ${missingPath}`, { exact: true }).first()
		).toBeVisible();
		await expectTerminalRunView(page, 'Completed with warnings');

		await page.goto(server.baseURL);
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		const issueLink = page.locator(`a[href="/runs?run=${queued.id}"]`);
		await expect(issueLink).toBeVisible({ timeout: 15_000 });
		await expect(issueLink).toContainText(missingBackupName);
		await expect(issueLink).toContainText('completed_with_warnings');
		await expect(issueLink).toContainText(`source path does not exist: ${missingPath}`);
	});

	test('Path 6: Job YAML import renders canonical CodeBlock preview and copy', async ({ page, server }) => {
		await login(page, server);
		await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], {
			origin: server.baseURL
		});
		const document = `version: 1
name: ${yamlJobName}
on:
  cron: "0 4 * * *"
  timezone: UTC
  overlap: skip
steps:
  - id: backup_step
    uses: backup
    with:
      backup_name: ${backupName}
    timeout: 1h
`;

		await page.goto(`${server.baseURL}/jobs`);
		await page.getByRole('button', { name: 'Create job' }).first().click();
		const importDialog = page.getByRole('dialog');
		await expect(importDialog).toBeVisible();
		await importDialog.locator('#job-yaml-editor').fill(document);
		const importResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/jobs/import-yaml')
		);
		await importDialog.getByRole('button', { name: 'Create job' }).click();
		const importResponse = await importResponsePromise;
		expect(importResponse.status()).toBe(201);
		const importedJob = (await importResponse.json()) as JobResponse;
		await expect(importDialog).toBeHidden();

		const jobRow = page.getByRole('row').filter({ hasText: yamlJobName }).first();
		await expect(jobRow).toBeVisible();
		await jobRow.getByRole('link', { name: 'View YAML' }).click();
		await expect(page).toHaveURL(new RegExp(`/jobs/${importedJob.id}$`));
		await expect(page.getByRole('heading', { name: 'Job YAML', level: 1 })).toBeVisible();

		const { status: yamlStatus, data: yamlResponse } = await apiRequest<{ yaml: string }>(
			server,
			'GET',
			`/api/v1/jobs/${importedJob.id}/yaml`
		);
		expect(yamlStatus).toBe(200);
		const codeBlock = page.locator('[data-slot="code-block"]').first();
		await expect(codeBlock).toBeVisible();
		await expect(codeBlock).toContainText(`name: ${yamlJobName}`);
		await expect(codeBlock).toContainText(`backup_name: ${backupName}`);
		await expect(codeBlock).toContainText('cron: "0 4 * * *"');
		expect(await codeBlock.locator('pre code').textContent()).toBe(yamlResponse.yaml);

		const copyButton = codeBlock.getByRole('button', { name: 'Copy code' });
		await expect(copyButton).toBeVisible();
		await copyButton.click();
		await expect(copyButton).toHaveAttribute('title', 'Copied');
		const clipboard = await page.evaluate(() => navigator.clipboard.readText());
		expect(clipboard).toBe(yamlResponse.yaml);
	});

	test('Path 7: Jobs unified YAML edit and auto-refreshing terminal run status', async ({
		page,
		server
	}) => {
		await login(page, server);
		const { data: jobsData } = await apiRequest<{ jobs: JobResponse[] }>(
			server,
			'GET',
			'/api/v1/jobs'
		);
		const job = jobsData.jobs.find((candidate) => candidate.name === yamlJobName);
		if (!job) throw new Error('job from Path 6 was not found');

		await page.goto(`${server.baseURL}/jobs`);
		const jobRow = page.getByRole('row').filter({ hasText: yamlJobName }).first();
		await expect(jobRow).toBeVisible();
		await jobRow.getByRole('button', { name: 'Edit', exact: true }).click();
		const dialog = page.getByRole('dialog');
		await expect(dialog).toBeVisible();
		const editor = dialog.locator('#job-yaml-editor');
		await expect(editor).toBeEnabled();
		await expect(editor).toHaveValue(new RegExp(`name:\\s*${yamlJobName}`));
		const prefilled = await editor.inputValue();
		expect(prefilled).toContain('version: 1');
		expect(prefilled).toContain(`backup_name: ${backupName}`);
		expect(prefilled).toContain('cron: "0 4 * * *"');

		const unformatted = `version: 1
name: ${yamlJobName}
on:
  cron: "30 5 * * *"
steps:
  - id: verify_repo
    uses: check
    with:
      repo_name: ${repoName}
      read_data_subset: 1/10
    timeout: 2m
`;
		await editor.fill(unformatted);
		const formatResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				response.url().endsWith('/api/v1/jobs/format-yaml')
		);
		await dialog.getByRole('button', { name: 'Format / Validate' }).click();
		const formatResponse = await formatResponsePromise;
		expect(formatResponse.status()).toBe(200);
		const formatted = (await formatResponse.json()) as { yaml: string };
		expect(formatted.yaml).toContain('cron: "30 5 * * *"');
		expect(formatted.yaml).toContain('timezone: UTC');
		expect(formatted.yaml).toContain('overlap: skip');
		await expect(dialog.getByText('YAML is valid and formatted.', { exact: true })).toBeVisible();
		await expect(editor).toHaveValue(formatted.yaml);

		const updateResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				response.url().endsWith(`/api/v1/jobs/${job.id}/yaml`)
		);
		await dialog.getByRole('button', { name: 'Save changes' }).click();
		const updateResponse = await updateResponsePromise;
		expect(updateResponse.status()).toBe(200);
		await expect(dialog).toBeHidden();
		const { status: afterYamlStatus, data: afterYaml } = await apiRequest<{ yaml: string }>(
			server,
			'GET',
			`/api/v1/jobs/${job.id}/yaml`
		);
		expect(afterYamlStatus).toBe(200);
		expect(afterYaml.yaml).toBe(formatted.yaml);
		expect(afterYaml.yaml).toContain('uses: check');
		expect(afterYaml.yaml).not.toContain('backup_step');

		// Clicking Run must update the Recent job runs status through the 2s
		// poller without a manual page reload.
		const runResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				response.url().endsWith(`/api/v1/jobs/${job.id}/run`)
		);
		await jobRow.getByRole('button', { name: 'Run', exact: true }).click();
		const runResponse = await runResponsePromise;
		expect(runResponse.status()).toBe(202);
		const runTrigger = (await runResponse.json()) as { job_run_id: string };
		expect(runTrigger.job_run_id).toBeTruthy();
		const runLink = page.locator(`a[href="/jobs/runs/${runTrigger.job_run_id}"]`);
		await expect(runLink).toBeVisible({ timeout: 15_000 });
		const runRow = page.getByRole('row').filter({ has: runLink });
		await expect(runRow.getByText(/^(Completed|Completed with warnings)$/)).toBeVisible({
			timeout: 15_000
		});
	});
});
