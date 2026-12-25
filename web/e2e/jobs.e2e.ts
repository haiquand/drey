import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface JobRecord {
	id: string;
	name: string;
	managed_by: string;
	definition: Record<string, unknown>;
	hooks: Record<string, unknown>;
}

interface JobRunRecord {
	id: string;
	job_id?: string;
	run_number: number;
	status: string;
	warnings?: { message: string; hook_name?: string; status_code?: number }[] | null;
	steps?: { step_id: string; status: string; run_id?: string; output: Record<string, unknown> }[] | null;
}

interface JobRunList {
	runs: JobRunRecord[] | null;
}

const TERMINAL = ['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'];

async function createJob(server: DreyServer, yaml: string): Promise<JobRecord> {
	const nameMatch = /^name:\s*(.+)$/m.exec(yaml);
	const jobName = nameMatch?.[1]?.trim();
	const { status } = await apiRequest(server, 'POST', '/api/v1/yaml/apply', {
		yaml
	});
	expect(status).toBe(200);
	const list = await apiRequest<{ jobs: JobRecord[] }>(server, 'GET', '/api/v1/jobs');
	expect(list.status).toBe(200);
	const found = (list.data.jobs ?? []).find((item) => item.name === jobName);
	if (!found) throw new Error(`applied job ${jobName ?? '<unknown>'} missing from GET /api/v1/jobs`);
	return found;
}

async function triggerJob(server: DreyServer, jobId: string): Promise<string> {
	const { status, data } = await apiRequest<{ job_run_id: string }>(
		server,
		'POST',
		`/api/v1/jobs/${encodeURIComponent(jobId)}/run`
	);
	expect(status).toBe(202);
	return data.job_run_id;
}

async function startJob(server: DreyServer, jobId: string): Promise<JobRunRecord> {
	const runId = await triggerJob(server, jobId);
	return waitForRunId(server, runId);
}

async function waitForRunId(
	server: DreyServer,
	runId: string,
	statuses: string[] = TERMINAL,
	timeout = 30_000
): Promise<JobRunRecord> {
	const deadline = Date.now() + timeout;
	let last: JobRunRecord | null = null;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<JobRunRecord>(
			server,
			'GET',
			`/api/v1/job-runs/${encodeURIComponent(runId)}`
		);
		if (status === 200) {
			last = data;
			if (statuses.includes(data.status)) return data;
		}
		await new Promise((resolve) => setTimeout(resolve, 150));
	}
	throw new Error(`timed out waiting for run ${runId} (last=${last?.status ?? 'none'})`);
}

async function waitForLatestRun(
	server: DreyServer,
	jobId: string,
	statuses: string[],
	timeout = 30_000
): Promise<JobRunRecord> {
	const deadline = Date.now() + timeout;
	let last: JobRunRecord | null = null;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<JobRunList>(
			server,
			'GET',
			`/api/v1/job-runs?job_id=${encodeURIComponent(jobId)}&limit=10`
		);
		if (status === 200) {
			last = (data.runs ?? [])[0] ?? null;
			if (last && statuses.includes(last.status)) return last;
		}
		await new Promise((resolve) => setTimeout(resolve, 150));
	}
	throw new Error(`timed out waiting for job ${jobId} (last=${last?.status ?? 'none'})`);
}

test.describe.serial('Jobs suite Wave 3', () => {
	test('list filters, run/cancel confirmation and waiting approval approve/reject', async ({
		page,
		serverJobs
	}) => {
		const server = serverJobs;
		const slowDelayMs = 8_000;
		const webhook = http.createServer((request, response) => {
			if ((request.url ?? '').startsWith('/slow')) {
				setTimeout(() => {
					if (!response.writableEnded) response.writeHead(204).end();
				}, slowDelayMs);
				return;
			}
			if ((request.url ?? '').startsWith('/fail')) {
				response.writeHead(500, { 'Content-Type': 'text/plain' }).end('intentional failure');
				return;
			}
			response.writeHead(204).end();
		});
		await new Promise<void>((resolve) => webhook.listen(0, '127.0.0.1', resolve));
		const port = (webhook.address() as AddressInfo).port;
		const base = `http://127.0.0.1:${port}`;

		try {
			await login(page, server);
			const approvalJob = await createJob(
				server,
				`version: 1
name: e2e-jobs-approval
steps:
  - id: gate
    uses: approval
    with:
      timeout: 1h
      message: Approve e2e jobs run
`
			);
			const failingJob = await createJob(
				server,
				`version: 1
name: e2e-jobs-failing
steps:
  - id: notify
    http:
      url: ${base}/fail
      method: POST
      body_template: '{"ok":false}'
`
			);
			const slowJob = await createJob(
				server,
				`version: 1
name: e2e-jobs-slow
steps:
  - id: slow
    http:
      url: ${base}/slow
      method: POST
`
			);

			const approvalRunId = await triggerJob(server, approvalJob.id);
			await waitForRunId(server, approvalRunId, ['waiting_approval']);
			await startJob(server, failingJob.id);

			await page.goto(`${server.baseURL}/jobs`);
			await expect(page.getByRole('heading', { name: 'Jobs', level: 1 })).toBeVisible();
			await expect(page.getByRole('button', { name: /^All \d+$/ })).toBeVisible();
			await expect(page.getByRole('button', { name: /^Waiting \d+$/ })).toBeVisible();
			await expect(page.getByRole('button', { name: /^Failed \d+$/ })).toBeVisible();

			// Filter pills use each job's latest run.
			await page.getByRole('button', { name: /^Waiting \d+$/ }).click();
			const approvalRow = page.getByRole('row').filter({ hasText: 'e2e-jobs-approval' }).first();
			await expect(approvalRow).toBeVisible();
			await expect(page.getByRole('row').filter({ hasText: 'e2e-jobs-failing' })).toHaveCount(0);
			await expect(approvalRow.getByRole('button', { name: 'Waiting for approval' })).toBeDisabled();

			await page.getByRole('button', { name: /^Failed \d+$/ }).click();
			const failingRow = page.getByRole('row').filter({ hasText: 'e2e-jobs-failing' }).first();
			await expect(failingRow).toBeVisible();
			await expect(page.getByRole('row').filter({ hasText: 'e2e-jobs-approval' })).toHaveCount(0);

			await page.getByRole('button', { name: /^All \d+$/ }).click();
			const slowRow = page.getByRole('row').filter({ hasText: 'e2e-jobs-slow' }).first();
			await expect(slowRow).toBeVisible();

			// Manual run from the list, then cancel through the confirm dialog.
			const runResponsePromise = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					new URL(response.url()).pathname === `/api/v1/jobs/${slowJob.id}/run`
			);
			await slowRow.getByRole('button', { name: 'Run now', exact: true }).click();
			expect((await runResponsePromise).status()).toBe(202);
			await expect(slowRow.getByText('Running', { exact: true }).first()).toBeVisible({
				timeout: 15_000
			});
			await page.getByRole('button', { name: /^Running \d+$/ }).click();
			await expect(slowRow).toBeVisible();

			await slowRow.getByRole('button', { name: 'Cancel run', exact: true }).click();
			const cancelDialog = page.getByRole('dialog');
			await expect(cancelDialog).toBeVisible();
			await expect(
				cancelDialog.getByRole('heading', { name: 'Cancel job run?', exact: true })
			).toBeVisible();
			const cancelResponsePromise = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					/^\/api\/v1\/job-runs\/[^/]+\/cancel$/.test(new URL(response.url()).pathname)
			);
			await cancelDialog.getByRole('button', { name: 'Cancel run', exact: true }).click();
			expect([200, 202]).toContain((await cancelResponsePromise).status());
			await expect(cancelDialog).toBeHidden();
			await page.getByRole('button', { name: /^All \d+$/ }).click();
			await expect(slowRow.getByText('Canceled', { exact: true }).first()).toBeVisible({
				timeout: 15_000
			});

			// Waiting approval detail: reject, then run again and approve.
			await approvalRow.getByRole('link', { name: 'e2e-jobs-approval', exact: true }).click();
			await expect(page).toHaveURL(new RegExp(`/jobs/${approvalJob.id}$`));
			const waitingTitle = page.getByText('Waiting for approval', { exact: true });
			await expect(waitingTitle).toBeVisible({ timeout: 15_000 });

			await page.getByRole('button', { name: 'Reject', exact: true }).click();
			const rejectDialog = page.getByRole('dialog');
			await expect(rejectDialog).toBeVisible();
			await rejectDialog.locator('#approval-actor').fill('alice');
			await rejectDialog.locator('#approval-reason').fill('window deferred');
			const rejectResponsePromise = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					/\/api\/v1\/job-runs\/[^/]+\/steps\/[^/]+\/reject$/.test(
						new URL(response.url()).pathname
					)
			);
			await rejectDialog.getByRole('button', { name: 'Reject step', exact: true }).click();
			expect((await rejectResponsePromise).status()).toBe(202);
			await expect(rejectDialog).toBeHidden();
			await expect(waitingTitle).toBeHidden({ timeout: 15_000 });
			await expect(page.locator('[data-job-status="failed"]').first()).toBeVisible({
				timeout: 15_000
			});

			const secondRunPromise = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					new URL(response.url()).pathname === `/api/v1/jobs/${approvalJob.id}/run`
			);
			await page.getByRole('button', { name: 'Run now', exact: true }).click();
			expect((await secondRunPromise).status()).toBe(202);
			await expect(waitingTitle).toBeVisible({ timeout: 15_000 });

			await page.getByRole('button', { name: 'Approve', exact: true }).click();
			const approveDialog = page.getByRole('dialog');
			await expect(approveDialog).toBeVisible();
			await approveDialog.locator('#approval-actor').fill('bob');
			const approveResponsePromise = page.waitForResponse(
				(response) =>
					response.request().method() === 'POST' &&
					/\/api\/v1\/job-runs\/[^/]+\/steps\/[^/]+\/approve$/.test(
						new URL(response.url()).pathname
					)
			);
			await approveDialog.getByRole('button', { name: 'Approve step', exact: true }).click();
			expect((await approveResponsePromise).status()).toBe(202);
			await expect(approveDialog).toBeHidden();
			await expect(waitingTitle).toBeHidden({ timeout: 15_000 });
			await expect(page.locator('[data-job-status="completed"]').first()).toBeVisible({
				timeout: 15_000
			});
			await expect(page.locator('[data-job-hooks]')).toBeVisible();
		} finally {
			webhook.closeAllConnections?.();
			await new Promise<void>((resolve) => webhook.close(() => resolve()));
		}
	});

	test('DAG detail, log filtering, params, masked hooks, run history dropdown and YAML copy', async ({
		page,
		serverJobs
	}) => {
		const server = serverJobs;
		const webhook = http.createServer((_request, response) => {
			response.writeHead(204).end();
		});
		await new Promise<void>((resolve) => webhook.listen(0, '127.0.0.1', resolve));
		const port = (webhook.address() as AddressInfo).port;
		const base = `http://127.0.0.1:${port}`;
		const inlineToken = 'inline-hook-path-token-2026';

		try {
			await login(page, server);
			await page
				.context()
				.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: server.baseURL });
			const job = await createJob(
				server,
				`version: 1
name: e2e-jobs-dag
hooks:
  on_success:
    - http:
        url: ${base}/hook/inline-secret-path?token=${inlineToken}
        method: POST
steps:
  - id: fetch_a
    http:
      url: ${base}/a
      method: GET
  - id: fetch_b
    needs: []
    http:
      url: ${base}/b
      method: GET
  - id: merge
    needs: [fetch_a, fetch_b]
    http:
      url: ${base}/merge
      method: POST
`
			);

			const runIds: string[] = [];
			for (let index = 0; index < 6; index += 1) {
				const { status, data } = await apiRequest<{ job_run_id: string }>(
					server,
					'POST',
					`/api/v1/jobs/${job.id}/run`
				);
				expect(status).toBe(202);
				runIds.push(data.job_run_id);
				const finished = await waitForRunId(server, data.job_run_id);
				expect(['completed', 'completed_with_warnings']).toContain(finished.status);
			}

			// A crafted ?run= from another job is ignored in favor of this job's latest run.
			const otherJob = await createJob(
				server,
				`version: 1
name: e2e-jobs-other
steps:
  - id: other_gate
    uses: approval
    with:
      timeout: 1h
`
			);
			const otherRunId = await triggerJob(server, otherJob.id);
			await waitForRunId(server, otherRunId, ['waiting_approval']);

			await page.goto(`${server.baseURL}/jobs/${job.id}?run=${otherRunId}`);
			await expect(page.getByRole('heading', { name: 'e2e-jobs-dag', level: 1 })).toBeVisible();
			const runSelector = page.getByRole('button', { name: 'Run history selector' });
			await expect(runSelector).toContainText('Run #6');
			await expect(page.getByText('Waiting for approval', { exact: true })).toHaveCount(0);
			await apiRequest<unknown>(
				server,
				'POST',
				`/api/v1/job-runs/${encodeURIComponent(otherRunId)}/cancel`
			);
			await waitForRunId(server, otherRunId, ['canceled']);

			// DAG nodes + SVG edges, click node to synchronize selection.
			await expect(page.locator('[data-flow-node]')).toHaveCount(3);
			await expect(page.locator('[data-job-dag] svg path[marker-end]')).toHaveCount(2);
			await page.locator('[data-flow-node="merge"]').click();
			await expect(page.locator('[data-step-nav="merge"][aria-current="true"]')).toBeVisible();
			await expect(page.locator('[data-flow-node="merge"]')).toHaveAttribute('aria-pressed', 'true');

			// Logs with real-time filter and highlight.
			const logBody = page.locator('[data-step-log]');
			await expect(logBody).toContainText('status_code');
			const logSearch = page.getByRole('textbox', { name: 'Search logs' });
			await logSearch.fill('STATUS_CODE');
			await expect(logBody).toContainText('status_code');
			await logSearch.fill('no-such-line');
			await expect(logBody).toContainText('No log lines match "no-such-line".');
			await logSearch.fill('');
			await expect(logBody).toContainText('duration_ms');

			// Params tab chips/output.
			await page.getByRole('tab', { name: 'Params', exact: true }).click();
			await expect(page.getByText('action: http', { exact: true })).toBeVisible();
			await expect(page.getByRole('heading', { name: 'Output', exact: true })).toBeVisible();
			await expect(page.getByText('duration_ms', { exact: false }).first()).toBeVisible();

			// Untitled inline HTTP hook is rendered as METHOD host only.
			const hookPill = page.locator('[data-hook-label]').first();
			await expect(hookPill).toBeVisible();
			await expect(hookPill).toHaveAttribute('data-hook-label', `POST 127.0.0.1:${port}`);
			const bodyText = await page.locator('body').innerText();
			expect(bodyText).not.toContain('/hook/inline-secret-path');
			expect(bodyText).not.toContain(inlineToken);
			expect(bodyText).not.toContain('/merge');

			// Run history dropdown: recent 5 + Activity link + history banner.
			await page.getByRole('tab', { name: 'Log', exact: true }).click();
			await runSelector.click();
			const items = page.getByRole('menuitem');
			await expect(items).toHaveCount(5);
			await expect(items.first()).toContainText('#6');
			await expect(items.last()).toContainText('#2');
			const activityLink = page.getByRole('link', { name: 'View all history in Activity →' });
			await expect(activityLink).toHaveAttribute('href', '/activity');
			await items.filter({ hasText: '#2' }).click();
			await expect(page).toHaveURL(/[?&]run=/);
			await expect(page.getByText('Viewing history run', { exact: true })).toBeVisible();
			await page.getByRole('button', { name: 'Back to current', exact: true }).click();
			await expect(page.getByText('Viewing history run', { exact: true })).toBeHidden();
			await expect(runSelector).toContainText('Run #6');

			// Legacy /jobs/runs/[id] route resolves to the job detail deep link.
			await page.goto(`${server.baseURL}/jobs/runs/${runIds[0]}`);
			await expect(page).toHaveURL(
				new RegExp(`/jobs/${job.id}\\?run=${encodeURIComponent(runIds[0])}$`)
			);
			await expect(page.getByText('Viewing history run', { exact: true })).toBeVisible();

			// Read-only YAML page with sanitized inline URLs and Copy YAML toast.
			await page.getByRole('link', { name: 'YAML', exact: true }).click();
			await expect(page).toHaveURL(new RegExp(`/jobs/${job.id}/yaml$`));
			await expect(page.getByRole('heading', { name: 'e2e-jobs-dag', level: 1 })).toBeVisible();
			const codeBlock = page.locator('[data-slot="code-block"]').first();
			await expect(codeBlock).toContainText('name: e2e-jobs-dag');
			const yamlText = (await codeBlock.locator('pre code').textContent()) ?? '';
			expect(yamlText).not.toContain(inlineToken);
			expect(yamlText).not.toContain('/hook/inline-secret-path');
			expect(page.getByRole('button', { name: 'Edit YAML', exact: true })).toHaveCount(0);
			await page.getByRole('button', { name: 'Copy YAML', exact: true }).click();
			await expect(page.getByText('YAML copied to clipboard', { exact: true })).toBeVisible();
			const clipboard = await page.evaluate(() => navigator.clipboard.readText());
			expect(clipboard).toContain('name: e2e-jobs-dag');
			expect(clipboard).not.toContain(inlineToken);
		} finally {
			webhook.closeAllConnections?.();
			await new Promise<void>((resolve) => webhook.close(() => resolve()));
		}
	});

	test('detail auto-refreshes an active run and preserves merged log/params selection', async ({
		page,
		serverJobs
	}) => {
		const server = serverJobs;
		const webhook = http.createServer((_request, response) => {
			setTimeout(() => {
				if (!response.writableEnded) response.writeHead(204).end();
			}, 5_000);
		});
		await new Promise<void>((resolve) => webhook.listen(0, '127.0.0.1', resolve));
		const port = (webhook.address() as AddressInfo).port;
		try {
			await login(page, server);
			const job = await createJob(
				server,
				`version: 1
name: e2e-jobs-refresh
steps:
  - id: slow_http
    http:
      url: http://127.0.0.1:${port}/delayed
      method: POST
`
			);
			const { status, data } = await apiRequest<{ job_run_id: string }>(
				server,
				'POST',
				`/api/v1/jobs/${job.id}/run`
			);
			expect(status).toBe(202);
			expect(data.job_run_id).toBeTruthy();

			await page.goto(`${server.baseURL}/jobs/${job.id}`);
			await expect(page.getByRole('heading', { name: 'e2e-jobs-refresh', level: 1 })).toBeVisible();
			await expect(page.locator('[data-job-status="running"]').first()).toBeVisible({
				timeout: 5_000
			});
			await page.getByRole('tab', { name: 'Params', exact: true }).click();
			await expect(page.getByRole('tab', { name: 'Params', exact: true })).toHaveAttribute(
				'aria-selected',
				'true'
			);
			await expect(page.locator('[data-job-status="completed"]').first()).toBeVisible({
				timeout: 15_000
			});
			await expect(page.getByRole('tab', { name: 'Params', exact: true })).toHaveAttribute(
				'aria-selected',
				'true'
			);
			await expect(page.locator('[data-step-nav="slow_http"][aria-current="true"]')).toBeVisible();
			await expect(page.getByText('duration_ms', { exact: false }).first()).toBeVisible();
		} finally {
			webhook.closeAllConnections?.();
			await new Promise<void>((resolve) => webhook.close(() => resolve()));
		}
	});
});
