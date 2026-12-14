import { promises as fs } from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import type { AddressInfo } from 'node:net';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface StateResponse {
	repositories: { id: string; name: string }[];
	plans: { id: string; name: string }[];
	counts: { repos: number; plans: number; runs: number };
	default_repo_dir?: string;
}

interface RepositoryResponse {
	id: string;
	name: string;
	location: string;
}

interface PlanResponse {
	id: string;
	name: string;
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

interface ProcedureResponse {
	id: string;
	name: string;
}

interface ProcedureRunResponse {
	id: string;
	status: string;
	warnings: { message: string }[] | null;
}

const repoName = 'e2e-repo';
const planName = 'e2e-plan';
const procedureName = 'e2e-procedure';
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

async function waitForProcedureRun(
	server: DreyServer,
	procedureID: string,
	timeout = 60_000
): Promise<ProcedureRunResponse> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<{ runs: ProcedureRunResponse[] }>(
			server,
			'GET',
			`/api/v1/procedure-runs?procedure_id=${encodeURIComponent(procedureID)}`
		);
		if (status === 200) {
			const run = (data.runs ?? []).find((candidate) =>
				['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'].includes(candidate.status)
			);
			if (run) return run;
		}
		await new Promise((resolve) => setTimeout(resolve, 250));
	}
	throw new Error(`timed out waiting for procedure ${procedureID} to finish`);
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
			['Plans', state.counts.plans],
			['Runs', state.counts.runs],
			['Snapshots', 0]
		] as const;
		for (const [label, count] of expected) {
			const card = page.getByRole('main').getByRole('link', { name: new RegExp(label) }).first();
			await expect(card).toBeVisible();
			await expect(card).toContainText(String(count));
		}
		await expect(page.getByRole('heading', { name: 'Pending approvals', level: 2 })).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Warnings & errors', level: 2 })).toBeVisible();
	});

	test('Path 2: default repo path, strong password, plan with cron and manual backup', async ({ page, server }) => {
		await login(page, server);
		const { data: state } = await apiRequest<StateResponse>(server, 'GET', '/api/v1/state');
		const defaultRepoDir = state.default_repo_dir ?? path.join(server.dataDir, 'restic-repos');

		await page.goto(`${server.baseURL}/repositories`);
		await page.getByRole('button', { name: 'Add repository' }).first().click();
		const dialog = page.getByRole('dialog');
		await expect(dialog).toBeVisible();
		await dialog.locator('#repository-name').fill(repoName);

		const location = dialog.locator('#repository-location');
		await expect(location).toBeDisabled();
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

		sourceDir = path.join(server.tempDir, 'source');
		await fs.mkdir(path.join(sourceDir, 'nested'), { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'alpha.txt'), 'alpha from playwright\n');
		await fs.writeFile(path.join(sourceDir, 'nested', 'beta.txt'), 'beta from playwright\n');
		sourceSegments = sourceDir.split('/').filter(Boolean);

		await page.goto(`${server.baseURL}/plans`);
		await page.getByRole('button', { name: 'Create plan' }).first().click();
		const planDialog = page.getByRole('dialog');
		await expect(planDialog).toBeVisible();
		await planDialog.locator('#plan-name').fill(planName);
		await planDialog.locator('#plan-repo').selectOption({ label: repoName });
		await planDialog.locator('#plan-sources').fill(sourceDir);
		const cronFieldset = planDialog.locator('fieldset').filter({ hasText: 'Cron schedule' });
		await cronFieldset.getByRole('checkbox').check();
		await planDialog.locator('#plan-schedule-cron').fill('0 2 * * *');
		await planDialog.locator('#plan-schedule-timezone').fill('UTC');

		const createdPlan = page.waitForResponse(
			(response) => response.request().method() === 'POST' && response.url().endsWith('/api/v1/plans')
		);
		await planDialog.getByRole('button', { name: 'Create plan' }).click();
		expect((await createdPlan).status()).toBe(201);
		await expect(planDialog).toBeHidden();
		await expect(page.getByRole('heading', { name: planName, level: 2 })).toBeVisible();
		await expect(page.getByText('0 2 * * * · UTC · skip')).toBeVisible();

		const backupResponse = page.waitForResponse(
			(response) => response.request().method() === 'POST' && response.url().includes('/api/v1/plans/') && response.url().endsWith('/backup')
		);
		await page.getByRole('button', { name: 'Run backup', exact: true }).first().click();
		const backup = await backupResponse;
		expect(backup.status()).toBe(202);
		const queued = (await backup.json()) as RunResponse;
		const completed = await waitForRun(server, queued.id);
		expect(['completed', 'completed_with_warnings']).toContain(completed.status);
		await expect(page).toHaveURL(/\/runs\?run=/);
		await expect(page.getByText('Completed', { exact: true }).first()).toBeVisible({ timeout: 30_000 });
	});

	test('Path 3: descending snapshots, latest badge, expandable tree, breadcrumb and zip download', async ({
		page,
		server
	}) => {
		await login(page, server);
		const { data: plans } = await apiRequest<{ plans: PlanResponse[] }>(server, 'GET', '/api/v1/plans');
		const plan = plans.plans.find((candidate) => candidate.name === planName);
		if (!plan) throw new Error('plan from Path 2 was not found');
		await fs.writeFile(path.join(sourceDir, 'newer.txt'), 'second snapshot payload\n');
		await new Promise((resolve) => setTimeout(resolve, 1100));
		const { status, data: secondRun } = await apiRequest<RunResponse>(
			server,
			'POST',
			`/api/v1/plans/${plan.id}/backup`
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
		for (const segment of sourceSegments) {
			await expandTreeFolder(page, segment);
		}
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

		const sourceRow = treeRow(page, 'source');
		await sourceRow.getByRole('button', { name: 'Open', exact: true }).click();
		const breadcrumb = page.getByRole('navigation', { name: 'Snapshot path breadcrumb' });
		await expect(breadcrumb.getByRole('button', { name: 'source', exact: true })).toBeVisible();
		await page.getByRole('button', { name: 'Up one level' }).click();
		await expect(breadcrumb.getByRole('button', { name: 'source', exact: true })).toHaveCount(0);
	});

	test('Path 4: hook defaults, adjacent test button, procedure run warnings', async ({ page, server }) => {
		const webhook = http.createServer((request, response) => {
			if ((request.url ?? '').startsWith('/ok')) {
				response.writeHead(204).end();
				return;
			}
			response.writeHead(500, { 'Content-Type': 'text/plain' }).end('webhook failed intentionally');
		});
		await new Promise<void>((resolve) => webhook.listen(0, '127.0.0.1', resolve));
		const webhookPort = (webhook.address() as AddressInfo).port;
		const hookName = 'e2e-failing-hook';
		const hookURL = `http://127.0.0.1:${webhookPort}/fail`;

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
			await dialog.locator('#hook-url').fill(hookURL);
			await saveButton.click();
			await expect(dialog).toBeHidden();
			const hookRow = page.getByRole('row').filter({ hasText: hookName }).first();
			await expect(hookRow).toBeVisible();
			await hookRow.getByRole('button', { name: 'Test', exact: true }).click();
			await expect(page.getByText('Hook operation failed')).toBeVisible();

			await page.goto(`${server.baseURL}/procedures`);
			await page.getByRole('button', { name: 'Create procedure' }).first().click();
			const procedureDialog = page.getByRole('dialog');
			await expect(procedureDialog).toBeVisible();
			await procedureDialog.locator('#procedure-name').fill(procedureName);
			await procedureDialog.locator('#procedure-definition').fill(
				JSON.stringify({ steps: [{ id: 'plan', action: 'plan' }] }, null, 2)
			);
			const successHooks = procedureDialog.locator('fieldset').filter({ hasText: 'on_success' });
			await expect(successHooks.getByText(hookName)).toBeVisible();
			await successHooks.getByRole('checkbox').check();
			await procedureDialog.getByRole('button', { name: 'Create procedure' }).click();
			await expect(procedureDialog).toBeHidden();

			const { data: procedures } = await apiRequest<{ procedures: ProcedureResponse[] }>(
				server,
				'GET',
				'/api/v1/procedures'
			);
			const procedure = procedures.procedures.find((candidate) => candidate.name === procedureName);
			if (!procedure) throw new Error('procedure was not created');
			const row = page.getByRole('row').filter({ hasText: procedureName }).first();
			await row.getByRole('button', { name: 'Run', exact: true }).click();
			const run = await waitForProcedureRun(server, procedure.id);
			expect(run.status).not.toBe('failed');
			await expect.poll(async () => {
				const { data } = await apiRequest<{ runs: ProcedureRunResponse[] }>(
					server,
					'GET',
					`/api/v1/procedure-runs?procedure_id=${encodeURIComponent(procedure.id)}`
				);
				return data.runs?.[0]?.warnings?.length ?? 0;
			}, { timeout: 30_000 }).toBeGreaterThan(0);

			await page.reload();
			await expect(page.getByText(/warning/i).first()).toBeVisible({ timeout: 15_000 });
			await page.goto(`${server.baseURL}/procedures/runs/${run.id}`);
			await expect(page.getByText('Hook warnings (1)', { exact: true })).toBeVisible();
			await expect(page.getByText(/HTTP 500|non-2xx|hook returned/i).first()).toBeVisible();
		} finally {
			await new Promise<void>((resolve, reject) => webhook.close((error) => (error ? reject(error) : resolve())));
		}
	});
});
