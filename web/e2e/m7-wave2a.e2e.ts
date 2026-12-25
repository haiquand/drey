import { execFileSync } from 'node:child_process';
import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface RunRecord {
	id: string;
	status: string;
	parent_job_run?: {
		job_id?: string | null;
		job_name: string;
		job_run_id: string;
		run_number: number;
	};
}

interface JobRunRecord {
	id: string;
	status: string;
	run_number: number;
}

const TERMINAL_RUN = ['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'];
const TERMINAL_JOB = ['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'];

async function waitForRun(server: DreyServer, runId: string, timeout = 60_000): Promise<RunRecord> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<RunRecord>(server, 'GET', `/api/v1/runs/${runId}`);
		if (status === 200 && TERMINAL_RUN.includes(data.status)) return data;
		await new Promise((resolve) => setTimeout(resolve, 200));
	}
	throw new Error(`timed out waiting for run ${runId}`);
}

async function waitForJobRun(
	server: DreyServer,
	jobRunId: string,
	timeout = 60_000
): Promise<JobRunRecord> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<JobRunRecord>(
			server,
			'GET',
			`/api/v1/job-runs/${jobRunId}`
		);
		if (status === 200 && TERMINAL_JOB.includes(data.status)) return data;
		await new Promise((resolve) => setTimeout(resolve, 200));
	}
	throw new Error(`timed out waiting for job run ${jobRunId}`);
}

/**
 * White-box fixture helper: rewrites the persisted run status (and the owning
 * backup's cached last_run_status when this is its latest run) to exercise how
 * persisted canceled/interrupted states render in Backup list/detail/Overview.
 * This intentionally does not claim to cover the full cancel/disconnect
 * execution lifecycle, which is exercised by the smoke/unit suites.
 */
function setRunStatus(server: DreyServer, runId: string, status: string): void {
	const dbPath = path.join(server.dataDir, 'data', 'drey.db');
	const script = `const { DatabaseSync } = require('node:sqlite');
const db = new DatabaseSync(${JSON.stringify(dbPath)});
db.exec('PRAGMA busy_timeout = 5000');
db.prepare('UPDATE runs SET status = ? WHERE id = ?').run(${JSON.stringify(status)}, ${JSON.stringify(runId)});
db.prepare('UPDATE backups SET last_run_status = ? WHERE last_run_id = ?').run(${JSON.stringify(status)}, ${JSON.stringify(runId)});
db.close();`;
	execFileSync(process.execPath, ['-e', script], { stdio: 'pipe' });
}

async function createRepo(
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
			password: 'e2e-wave2a-repo-password-2026'
		}
	);
	expect(status).toBe(201);
	return data;
}

test.describe.serial('M7 Wave 2A backup statuses and via Job navigation', () => {
	test('backup historical view keeps Warning, Canceled, Interrupted plus Success and Failed badges', async ({
		page,
		serverWave2A
	}) => {
		const server = serverWave2A;
		await login(page, server);

		const repo = await createRepo(server, 'wave2a-status-repo');
		const sourceDir = path.join(server.tempDir, 'wave2a-status-source');
		const missingPath = path.join(server.tempDir, 'wave2a-status-missing');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'wave2a payload\n');

		const warnSource = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/sources', {
			name: 'wave2a-warn-source',
			paths: [sourceDir, missingPath]
		});
		expect(warnSource.status).toBe(201);
		const warnBackup = await apiRequest<{ id: string; name: string }>(server, 'POST', '/api/v1/backups', {
			name: 'wave2a-warn-backup',
			repo_id: repo.id,
			source_id: warnSource.data.id,
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		});
		expect(warnBackup.status).toBe(201);
		const warnStart = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/backups/${warnBackup.data.id}/backup`
		);
		expect(warnStart.status).toBe(202);
		const warnRun = await waitForRun(server, warnStart.data.id);
		expect(warnRun.status).toBe('completed_with_warnings');

		await page.goto(
			`${server.baseURL}/backups/${warnBackup.data.id}?run=${encodeURIComponent(warnRun.id)}`
		);
		await expect(page.getByText('Viewing historical run', { exact: true })).toBeVisible();
		await expect(page.getByText('Warning', { exact: true }).first()).toBeVisible();

		const failDir = path.join(server.tempDir, 'wave2a-status-fail-source');
		await fs.mkdir(failDir, { recursive: true });
		await fs.writeFile(path.join(failDir, 'payload.txt'), 'wave2a fail payload\n');
		const failSource = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/sources', {
			name: 'wave2a-fail-source',
			paths: [failDir]
		});
		expect(failSource.status).toBe(201);
		const failBackup = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/backups', {
			name: 'wave2a-fail-backup',
			repo_id: repo.id,
			source_id: failSource.data.id,
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		});
		expect(failBackup.status).toBe(201);
		await fs.rm(failDir, { recursive: true, force: true });
		const failStart = await apiRequest<RunRecord>(
			server,
			'POST',
			`/api/v1/backups/${failBackup.data.id}/backup`
		);
		expect(failStart.status).toBe(202);
		const failRun = await waitForRun(server, failStart.data.id);
		expect(failRun.status).toBe('failed');
		await page.goto(
			`${server.baseURL}/backups/${failBackup.data.id}?run=${encodeURIComponent(failRun.id)}`
		);
		await expect(page.getByText('Viewing historical run', { exact: true })).toBeVisible();
		await expect(page.getByText('Failed', { exact: true }).first()).toBeVisible();

		const okSourceDir = path.join(server.tempDir, 'wave2a-status-ok-source');
		await fs.mkdir(okSourceDir, { recursive: true });
		await fs.writeFile(path.join(okSourceDir, 'payload.txt'), 'wave2a ok payload\n');
		const okSource = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/sources', {
			name: 'wave2a-ok-source',
			paths: [okSourceDir]
		});
		expect(okSource.status).toBe(201);
		const okBackup = await apiRequest<{ id: string; name: string }>(server, 'POST', '/api/v1/backups', {
			name: 'wave2a-ok-backup',
			repo_id: repo.id,
			source_id: okSource.data.id,
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		});
		expect(okBackup.status).toBe(201);

		const triggerOkRun = async (): Promise<RunRecord> => {
			const start = await apiRequest<RunRecord>(
				server,
				'POST',
				`/api/v1/backups/${okBackup.data.id}/backup`
			);
			expect(start.status).toBe(202);
			return waitForRun(server, start.data.id);
		};
		const successRun = await triggerOkRun();
		expect(successRun.status).toBe('completed');
		const canceledRun = await triggerOkRun();
		const interruptedRun = await triggerOkRun();
		setRunStatus(server, canceledRun.id, 'canceled');
		setRunStatus(server, interruptedRun.id, 'interrupted');

		await page.goto(
			`${server.baseURL}/backups/${okBackup.data.id}?run=${encodeURIComponent(successRun.id)}`
		);
		await expect(page.getByText('Viewing historical run', { exact: true })).toBeVisible();
		await expect(page.getByText('Success', { exact: true }).first()).toBeVisible();

		await page.goto(
			`${server.baseURL}/backups/${okBackup.data.id}?run=${encodeURIComponent(canceledRun.id)}`
		);
		await expect(page.getByText('Viewing historical run', { exact: true })).toBeVisible();
		await expect(page.getByText('Canceled', { exact: true }).first()).toBeVisible();

		await page.goto(
			`${server.baseURL}/backups/${okBackup.data.id}?run=${encodeURIComponent(interruptedRun.id)}`
		);
		await expect(page.getByText('Viewing historical run', { exact: true })).toBeVisible();
		await expect(page.getByText('Interrupted', { exact: true }).first()).toBeVisible();
	});

	test('backup triggered by a Job links via Job <name> #<no> to the matching job run', async ({
		page,
		serverWave2A
	}) => {
		const server = serverWave2A;
		await login(page, server);

		const repo = await createRepo(server, 'wave2a-job-repo');
		const sourceDir = path.join(server.tempDir, 'wave2a-job-source');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'payload.txt'), 'wave2a job payload\n');
		const source = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/sources', {
			name: 'wave2a-job-source',
			paths: [sourceDir]
		});
		expect(source.status).toBe(201);
		const backup = await apiRequest<{ id: string; name: string }>(server, 'POST', '/api/v1/backups', {
			name: 'wave2a-job-backup',
			repo_id: repo.id,
			source_id: source.data.id,
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		});
		expect(backup.status).toBe(201);

		const jobName = 'wave2a-job-runner';
		const jobYaml = `version: 1
name: ${jobName}
steps:
  - id: run_backup
    uses: backup
    with:
      backup_name: ${backup.data.name}
`;
		const imported = await apiRequest(server, 'POST', '/api/v1/yaml/apply', { yaml: jobYaml });
		expect(imported.status).toBe(200);
		const jobList = await apiRequest<{ jobs: { id: string; name: string }[] }>(
			server,
			'GET',
			'/api/v1/jobs'
		);
		const importedJob = (jobList.data.jobs ?? []).find((item) => item.name === jobName);
		if (!importedJob) throw new Error(`${jobName} missing after yaml/apply`);
		const triggered = await apiRequest<{ job_run_id: string }>(
			server,
			'POST',
			`/api/v1/jobs/${importedJob.id}/run`
		);
		expect(triggered.status).toBe(202);
		const jobRun = await waitForJobRun(server, triggered.data.job_run_id);
		expect(jobRun.status).toBe('completed');

		let backupRun: RunRecord | undefined;
		const deadline = Date.now() + 30_000;
		while (Date.now() < deadline) {
			const { status, data } = await apiRequest<{ runs?: RunRecord[] }>(
				server,
				'GET',
				`/api/v1/runs?backup_id=${encodeURIComponent(backup.data.id)}`
			);
			if (status === 200) {
				backupRun = (data.runs ?? []).find(
					(run) => run.parent_job_run?.job_run_id === jobRun.id
				);
				if (backupRun) break;
			}
			await new Promise((resolve) => setTimeout(resolve, 200));
		}
		if (!backupRun) throw new Error('job-triggered backup run was not found');

		await page.goto(
			`${server.baseURL}/backups/${backup.data.id}?run=${encodeURIComponent(backupRun.id)}`
		);
		await expect(page.getByRole('heading', { name: backup.data.name, level: 1 })).toBeVisible();
		const viaJob = page.getByRole('link', {
			name: `via Job ${jobName} #${jobRun.run_number}`,
			exact: true
		});
		await expect(viaJob).toBeVisible();
		await expect(viaJob).toHaveAttribute(
			'href',
			`/jobs/${importedJob.id}?run=${encodeURIComponent(jobRun.id)}`
		);
		await viaJob.click();
		await expect(page).toHaveURL(
			new RegExp(`/jobs/${importedJob.id}\\?run=${encodeURIComponent(jobRun.id)}$`)
		);
		await expect(page.getByRole('heading', { name: jobName, level: 1 })).toBeVisible();
		await expect(page.locator('[data-job-status="completed"]').first()).toBeVisible();
	});

	test('Overview View failures matches Backup list Failed group and Warning pill coverage', async ({
		page,
		serverWave2AOverview
	}) => {
		const server = serverWave2AOverview;
		await login(page, server);
		const repo = await createRepo(server, 'wave2a-filter-repo');

		const createSource = async (name: string, paths: string[]) => {
			const response = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/sources', {
				name,
				paths
			});
			expect(response.status).toBe(201);
			return response.data;
		};
		const createBackup = async (name: string, sourceId: string) => {
			const response = await apiRequest<{ id: string }>(server, 'POST', '/api/v1/backups', {
				name,
				repo_id: repo.id,
				source_id: sourceId,
				schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
			});
			expect(response.status).toBe(201);
			return response.data;
		};
		const triggerBackup = async (backupId: string): Promise<RunRecord> => {
			const response = await apiRequest<RunRecord>(
				server,
				'POST',
				`/api/v1/backups/${backupId}/backup`
			);
			expect(response.status).toBe(202);
			return waitForRun(server, response.data.id);
		};

		const makeDirSource = async (label: string, dirName: string) => {
			const dir = path.join(server.tempDir, dirName);
			await fs.mkdir(dir, { recursive: true });
			await fs.writeFile(path.join(dir, 'payload.txt'), `${label} payload\n`);
			return { dir, source: await createSource(`wave2a-filter-${label}-source`, [dir]) };
		};

		const successFixture = await makeDirSource('success', 'wave2a-filter-success');
		const successBackup = await createBackup('wave2a-filter-success-backup', successFixture.source.id);
		expect((await triggerBackup(successBackup.id)).status).toBe('completed');

		const warningDir = path.join(server.tempDir, 'wave2a-filter-warning');
		await fs.mkdir(warningDir, { recursive: true });
		await fs.writeFile(path.join(warningDir, 'payload.txt'), 'warning payload\n');
		const warningSource = await createSource('wave2a-filter-warning-source', [
			warningDir,
			path.join(server.tempDir, 'wave2a-filter-warning-missing')
		]);
		const warningBackup = await createBackup('wave2a-filter-warning-backup', warningSource.id);
		expect((await triggerBackup(warningBackup.id)).status).toBe('completed_with_warnings');

		const canceledFixture = await makeDirSource('canceled', 'wave2a-filter-canceled');
		const canceledBackup = await createBackup('wave2a-filter-canceled-backup', canceledFixture.source.id);
		const canceledRun = await triggerBackup(canceledBackup.id);
		setRunStatus(server, canceledRun.id, 'canceled');

		const interruptedFixture = await makeDirSource('interrupted', 'wave2a-filter-interrupted');
		const interruptedBackup = await createBackup(
			'wave2a-filter-interrupted-backup',
			interruptedFixture.source.id
		);
		const interruptedRun = await triggerBackup(interruptedBackup.id);
		setRunStatus(server, interruptedRun.id, 'interrupted');

		const failFixture = await makeDirSource('failed', 'wave2a-filter-failed');
		const failedBackup = await createBackup('wave2a-filter-failed-backup', failFixture.source.id);
		await fs.rm(failFixture.dir, { recursive: true, force: true });
		expect((await triggerBackup(failedBackup.id)).status).toBe('failed');

		const { data: state } = await apiRequest<{
			backups: { name: string; last_run_status?: string }[];
		}>(server, 'GET', '/api/v1/state');
		const failedNames = state.backups
			.filter((backup) => ['failed', 'canceled', 'interrupted'].includes(backup.last_run_status ?? ''))
			.map((backup) => backup.name)
			.sort();
		expect(failedNames).toEqual([
			'wave2a-filter-canceled-backup',
			'wave2a-filter-failed-backup',
			'wave2a-filter-interrupted-backup'
		]);

		await page.goto(`${server.baseURL}/`);
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		const main = page.getByRole('main');
		await expect(
			main.getByText(`${failedNames.length} backups failed recently`, { exact: true })
		).toBeVisible({ timeout: 15_000 });
		await main.getByRole('link', { name: 'View failures', exact: true }).click();
		await expect(page).toHaveURL(/\/backups\?status=failed$/);
		await expect(
			page.getByRole('button', { name: `Failed (${failedNames.length})`, exact: true })
		).toBeVisible();
		for (const name of failedNames) {
			await expect(page.getByRole('link', { name, exact: true })).toBeVisible();
		}
		await expect(
			page.getByRole('link', { name: 'wave2a-filter-success-backup', exact: true })
		).toHaveCount(0);
		await expect(
			page.getByRole('link', { name: 'wave2a-filter-warning-backup', exact: true })
		).toHaveCount(0);

		const warningPill = page.getByRole('button', { name: 'Warning (1)', exact: true });
		await expect(warningPill).toBeVisible();
		await warningPill.click();
		await expect(
			page.getByRole('link', { name: 'wave2a-filter-warning-backup', exact: true })
		).toBeVisible();
		await expect(
			page.getByRole('link', { name: 'wave2a-filter-failed-backup', exact: true })
		).toHaveCount(0);
	});
});
