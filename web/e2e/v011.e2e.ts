import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface RunRecord {
	id: string;
	status: string;
	snapshot_id?: string;
}

const TERMINAL_RUN = ['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'];

async function waitForRun(server: DreyServer, runId: string, timeout = 60_000): Promise<RunRecord> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<RunRecord>(server, 'GET', `/api/v1/runs/${runId}`);
		if (status === 200 && TERMINAL_RUN.includes(data.status)) return data;
		await new Promise((resolve) => setTimeout(resolve, 200));
	}
	throw new Error(`timed out waiting for run ${runId}`);
}

test.describe.serial('v0.1.1 bugfixes and UX polish', () => {
	test('#1 #2 #3 #16 settings PAT revoked badge, preferences toast, notifications configure button and history tabs', async ({
		page,
		serverV011
	}) => {
		const server = serverV011;
		await login(page, server);

		// #2: Preferences uses success toast instead of static bottom pill.
		await page.goto(`${server.baseURL}/settings`);
		await expect(page.getByRole('heading', { name: 'Preferences', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: '12-hour', exact: true }).click();
		await expect(page.getByText('Saved', { exact: true }).first()).toBeVisible();

		// #16: Settings tab switches push onto browser history stack.
		await page.getByRole('tab', { name: 'Notifications', exact: true }).click();
		await expect(page).toHaveURL(/tab=notifications/);

		// #3: Unconfigured signing secret button says "Configure" (distinct from "Save secret").
		await expect(page.getByRole('button', { name: 'Configure', exact: true })).toBeVisible();

		await page.getByRole('tab', { name: 'Account', exact: true }).click();
		await expect(page).toHaveURL(/tab=account/);

		// Browser back/forward navigates between Settings tabs cleanly.
		await page.goBack();
		await expect(page).toHaveURL(/tab=notifications/);
		await page.goForward();
		await expect(page).toHaveURL(/tab=account/);

		// #1: Create a PAT, revoke it, verify Revoked badge + hidden Revoke button persist on reload.
		await page.getByRole('button', { name: 'Create token', exact: true }).click();
		await page.getByPlaceholder('e.g. ci-nightly').fill('v011-revoke-pat');
		await page.getByRole('dialog').getByRole('button', { name: 'Create token', exact: true }).click();
		await expect(page.getByRole('dialog', { name: 'Copy your token now' })).toBeVisible();
		await page.getByRole('button', { name: 'I have saved it, close', exact: true }).click();

		const tokenRow = page.locator('div.divide-y > div', { hasText: 'v011-revoke-pat' });
		await expect(tokenRow).toBeVisible();
		await tokenRow.getByRole('button', { name: 'Revoke', exact: true }).click();
		await page.getByRole('button', { name: 'Revoke token', exact: true }).click();

		const revokedBadge = tokenRow.getByText('Revoked', { exact: true });
		await expect(revokedBadge).toBeVisible();
		await expect(revokedBadge).toHaveAttribute('title', /Revoked /);
		await expect(tokenRow.getByRole('button', { name: 'Revoke', exact: true })).toHaveCount(0);

		await page.reload();
		const reloadedRow = page.locator('div.divide-y > div', { hasText: 'v011-revoke-pat' });
		await expect(reloadedRow.getByText('Revoked', { exact: true })).toBeVisible();
		await expect(reloadedRow.getByRole('button', { name: 'Revoke', exact: true })).toHaveCount(0);
	});

	test('#5 #6 #8 #9 #10 #11 repository unlock log, prefiltered snapshots, backup detail links and smart log', async ({
		page,
		serverV011
	}) => {
		const server = serverV011;
		await login(page, server);

		const repoDir = path.join(server.tempDir, 'v011-repo');
		const repoRes = await apiRequest<{ id: string; name: string }>(server, 'POST', '/api/v1/repos', {
			name: 'v011-repo',
			type: 'local',
			location: repoDir,
			origin: 'init',
			password: 'e2e-v011-repo-password-2026'
		});
		expect(repoRes.status).toBe(201);
		const repo = repoRes.data;

		const sourceDir = path.join(server.tempDir, 'v011-source');
		await fs.mkdir(sourceDir, { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'hello.txt'), 'hello v011\n');
		const sourceRes = await apiRequest<{ id: string; name: string }>(server, 'POST', '/api/v1/sources', {
			name: 'v011-source',
			paths: [sourceDir]
		});
		expect(sourceRes.status).toBe(201);
		const source = sourceRes.data;

		const backupRes = await apiRequest<{ id: string; name: string }>(server, 'POST', '/api/v1/backups', {
			name: 'v011-backup',
			repo_id: repo.id,
			source_id: source.id,
			schedule: { enabled: false, cron_expr: '', timezone: 'UTC', overlap_policy: 'skip' }
		});
		expect(backupRes.status).toBe(201);
		const backup = backupRes.data;

		const startRes = await apiRequest<RunRecord>(server, 'POST', `/api/v1/backups/${backup.id}/backup`);
		expect(startRes.status).toBe(202);
		const finished = await waitForRun(server, startRes.data.id);
		expect(finished.status).toBe('completed');
		expect(finished.snapshot_id).toBeTruthy();

		// #5 & #8: Repository unlock writes maintenance log visible on /repositories/{id}.
		await page.goto(`${server.baseURL}/repositories/${encodeURIComponent(repo.id)}`);
		await page.getByRole('button', { name: 'Unlock', exact: true }).click();
		await page.getByRole('alertdialog').getByRole('button', { name: 'Unlock repository', exact: true }).click();
		await expect(page.getByText(/unlock|removed|no locks/i).first()).toBeVisible();

		// #5: Activity Runs list and Log Dialog render the localized "Unlock" badge (never generic "Run").
		await page.goto(`${server.baseURL}/activity`);
		const unlockRow = page.locator('tbody tr', { hasText: 'Unlock run' }).first();
		await expect(unlockRow).toBeVisible();
		await expect(unlockRow.locator('[data-slot="badge"]').filter({ hasText: /^Unlock$/ })).toBeVisible();
		await expect(unlockRow.locator('[data-slot="badge"]').filter({ hasText: /^Run$/ })).toHaveCount(0);
		await unlockRow.getByRole('button', { name: 'View log', exact: true }).click();
		const logDialog = page.getByRole('dialog');
		await expect(logDialog).toBeVisible();
		await expect(logDialog.locator('[data-slot="badge"]').filter({ hasText: /^Unlock$/ })).toBeVisible();
		await expect(logDialog.locator('[data-slot="badge"]').filter({ hasText: /^Run$/ })).toHaveCount(0);
		await page.keyboard.press('Escape');
		await expect(logDialog).toBeHidden();

		// #5: Overview recent activity also renders the localized "Unlock" badge.
		await page.goto(`${server.baseURL}/`);
		const overviewUnlockRow = page.locator('a', { hasText: 'Unlock run' }).first();
		await expect(overviewUnlockRow).toBeVisible();
		await expect(overviewUnlockRow.locator('[data-slot="badge"]').filter({ hasText: /^Unlock$/ })).toBeVisible();
		await expect(overviewUnlockRow.locator('[data-slot="badge"]').filter({ hasText: /^Run$/ })).toHaveCount(0);

		// #6: "View snapshots" links to /snapshots?repo_id=<id> and preselects the repository.
		await page.goto(`${server.baseURL}/repositories/${encodeURIComponent(repo.id)}`);
		const viewSnapshotsLink = page.getByRole('link', { name: 'View snapshots' });
		await expect(viewSnapshotsLink).toHaveAttribute(
			'href',
			`/snapshots?repo_id=${encodeURIComponent(repo.id)}`
		);
		await viewSnapshotsLink.click();
		await expect(page).toHaveURL(new RegExp(`/snapshots\\?repo_id=${repo.id}`));
		await expect(page.getByText('v011-backup').first()).toBeVisible();

		// #9 & #10 & #11: Backup detail badges, smart --json log parser + raw toggle, clickable recent snapshots.
		await page.goto(`${server.baseURL}/backups/${encodeURIComponent(backup.id)}`);
		await expect(page.getByRole('link', { name: /Source: v011-source/ })).toHaveAttribute(
			'href',
			`/sources/${encodeURIComponent(source.id)}`
		);
		await expect(page.getByRole('link', { name: /Repo: v011-repo/ })).toHaveAttribute(
			'href',
			`/repositories/${encodeURIComponent(repo.id)}`
		);
		await expect(page.getByText('Backup summary')).toBeVisible();
		await page.getByRole('button', { name: 'Raw log', exact: true }).click();
		await expect(page.getByRole('button', { name: 'Summary view', exact: true })).toBeVisible();
		await expect(page.locator('div.bg-zinc-950')).toContainText('"message_type"');

		const snapLink = page.locator(`a[href="/snapshots/${encodeURIComponent(repo.id)}/${encodeURIComponent(finished.snapshot_id!)}"]`);
		await expect(snapLink).toBeVisible();
		await snapLink.click();
		await expect(page).toHaveURL(new RegExp(`/snapshots/${repo.id}/${finished.snapshot_id}`));
	});

	test('#4 snapshots aggregate view handles duplicate snapshot IDs across repositories', async ({
		page,
		serverV011
	}) => {
		const server = serverV011;
		await login(page, server);

		await page.route('**/api/v1/snapshots**', async (route) => {
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					items: [
						{
							id: 'dup-snapshot-id-0001',
							short_id: 'dup00001',
							repo_id: 'repo-one',
							repo_name: 'local-vault',
							backup_id: 'bk-1',
							backup_name: 'dup-backup-a',
							source_name: 'src-a',
							retention_summary: 'Keep last 7',
							run_id: 'run-a',
							origin: 'drey',
							tags: [],
							time: '2026-12-25T10:00:00Z',
							files: 12,
							size_bytes: 2048,
							added: 12,
							modified: 0,
							deleted: 0
						},
						{
							id: 'dup-snapshot-id-0001',
							short_id: 'dup00001',
							repo_id: 'repo-two',
							repo_name: 'rest-vault',
							backup_id: 'bk-2',
							backup_name: 'dup-backup-b',
							source_name: 'src-b',
							retention_summary: 'Keep last 7',
							run_id: 'run-b',
							origin: 'drey',
							tags: [],
							time: '2026-12-25T10:00:00Z',
							files: 12,
							size_bytes: 2048,
							added: 12,
							modified: 0,
							deleted: 0
						}
					],
					total: 2,
					page: 1,
					limit: 20,
					offline_repos: []
				})
			});
		});

		await page.goto(`${server.baseURL}/snapshots`);
		await expect(page.getByText('dup-backup-a')).toBeVisible();
		await expect(page.getByText('dup-backup-b')).toBeVisible();
		await page.unroute('**/api/v1/snapshots**');
	});

	test('#13 #14 #16 job YAML compact lines, approval audit semantics and activity history tabs', async ({
		page,
		serverV011
	}) => {
		const server = serverV011;
		await login(page, server);

		const jobName = 'v011-approval-job';
		const jobRes = await apiRequest(server, 'POST', '/api/v1/yaml/apply', {
			yaml: `version: 1
name: ${jobName}
steps:
  - id: gate
    uses: approval
    with:
      timeout: 5m
      message: approve?
`
		});
		expect(jobRes.status).toBe(200);
		const jobList = await apiRequest<{ jobs: { id: string; name: string }[] }>(
			server,
			'GET',
			'/api/v1/jobs'
		);
		const job = (jobList.data.jobs ?? []).find((item) => item.name === jobName);
		if (!job) throw new Error(`${jobName} missing after yaml/apply`);

		// #13: JobYamlBlock uses inline spans with single newline separators (no double blank lines, preserves textContent).
		await page.goto(`${server.baseURL}/jobs/${encodeURIComponent(job.id)}/yaml`);
		const codeEl = page.locator('[data-slot="code-block"] pre code').first();
		await expect(codeEl).toBeVisible();
		const yamlCheck = await codeEl.evaluate((el) => {
			const hasBlockLine = Array.from(el.children).some(
				(child) => getComputedStyle(child).display === 'block'
			);
			const text = el.textContent ?? '';
			return { hasBlockLine, hasDoubleBlank: text.includes('\n\n'), hasNewline: text.includes('\n') };
		});
		expect(yamlCheck.hasBlockLine).toBe(false);
		expect(yamlCheck.hasDoubleBlank).toBe(false);
		expect(yamlCheck.hasNewline).toBe(true);

		// Trigger job and reject the approval step.
		const triggerRes = await apiRequest<{ job_run_id: string }>(
			server,
			'POST',
			`/api/v1/jobs/${encodeURIComponent(job.id)}/run`,
			{}
		);
		expect(triggerRes.status).toBe(202);
		const deadline = Date.now() + 15_000;
		let runNumber = 0;
		while (Date.now() < deadline) {
			const jr = await apiRequest<{ run_number: number; steps: { step_id: string; status: string }[] }>(
				server,
				'GET',
				`/api/v1/job-runs/${encodeURIComponent(triggerRes.data.job_run_id)}`
			);
			if (jr.status === 200) {
				runNumber = jr.data.run_number;
				if (jr.data.steps.some((s) => s.step_id === 'gate' && s.status === 'waiting_approval')) break;
			}
			await new Promise((resolve) => setTimeout(resolve, 150));
		}
		const rejectRes = await apiRequest(
			server,
			'POST',
			`/api/v1/job-runs/${encodeURIComponent(triggerRes.data.job_run_id)}/steps/gate/reject`,
			{ rejected_by: 'owner', reason: 'e2e verify' }
		);
		expect(rejectRes.status).toBe(202);

		// #16: Activity tab switches push history entries.
		await page.goto(`${server.baseURL}/activity`);
		await page.getByRole('tab', { name: 'Audit Logs', exact: true }).click();
		await expect(page).toHaveURL(/tab=audits/);

		// #14: Audit row shows readable "<job_name> #<run_number>" and "Rejected" (not green "Succeeded").
		const auditRow = page.locator('tbody tr', { hasText: 'job.reject' }).first();
		await expect(auditRow).toBeVisible();
		await expect(auditRow).toContainText(`v011-approval-job #${runNumber}`);
		await expect(auditRow).toContainText('Rejected');
		await expect(auditRow).not.toContainText('Succeeded');

		await page.goBack();
		await expect(page).toHaveURL(/\/activity$/);
		await page.goForward();
		await expect(page).toHaveURL(/tab=audits/);
	});
});
