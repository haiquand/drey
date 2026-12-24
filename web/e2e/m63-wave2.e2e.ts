import { execFileSync } from 'node:child_process';
import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface CreatedRepository {
	id: string;
	name: string;
	location: string;
}

interface CreatedSource {
	id: string;
	name: string;
}

interface CreatedBackup {
	id: string;
	name: string;
}

interface SnapshotItem {
	id: string;
	short_id: string;
	repo_id: string;
	backup_id: string;
	backup_name: string;
	origin: string;
	tags: string[];
}

interface SnapshotListPayload {
	items: SnapshotItem[];
	total: number;
	page: number;
	limit: number;
	offline_repos: unknown[];
}

interface RunPayload {
	id: string;
	status: string;
	exit_code?: number;
	error?: string;
}

interface RepositoryTokenPayload {
	id: string;
	repo_id: string;
	name: string;
	masked: string;
	prefix: string;
	append_only: boolean;
	token?: string;
	revoked_at?: string;
}

interface AgentPayload {
	id: string;
	name: string;
	token?: string;
}

function terminalStatus(status: string): boolean {
	return ['completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted'].includes(status);
}

async function waitForRun(
	server: DreyServer,
	runID: string,
	timeout = 45_000
): Promise<RunPayload> {
	const deadline = Date.now() + timeout;
	while (Date.now() < deadline) {
		const { status, data } = await apiRequest<RunPayload>(
			server,
			'GET',
			`/api/v1/runs/${encodeURIComponent(runID)}`
		);
		if (status === 200 && terminalStatus(data.status)) return data;
		await new Promise((resolve) => setTimeout(resolve, 200));
	}
	throw new Error(`timed out waiting for run ${runID}`);
}

function runResticBackup(
	repoLocation: string,
	repoPassword: string,
	sourcePath: string,
	cacheDir: string
): void {
	execFileSync('restic', ['-r', repoLocation, 'backup', sourcePath], {
		encoding: 'utf8',
		stdio: ['ignore', 'pipe', 'pipe'],
		env: {
			...process.env,
			RESTIC_PASSWORD: repoPassword,
			RESTIC_CACHE_DIR: cacheDir
		}
	});
}

async function createLocalRepo(
	server: DreyServer,
	name: string,
	password: string
): Promise<{ repository: CreatedRepository; location: string }> {
	const location = path.join(server.tempDir, name);
	const { status, data } = await apiRequest<CreatedRepository>(server, 'POST', '/api/v1/repos', {
		name,
		type: 'local',
		location,
		origin: 'init',
		password
	});
	expect(status).toBe(201);
	return { repository: data, location };
}

async function createSource(
	server: DreyServer,
	name: string,
	paths: string[]
): Promise<CreatedSource> {
	const { status, data } = await apiRequest<CreatedSource>(server, 'POST', '/api/v1/sources', {
		name,
		paths
	});
	expect(status).toBe(201);
	return data;
}

async function createBackup(
	server: DreyServer,
	input: {
		name: string;
		repo_id: string;
		source_id: string;
		retention?: Record<string, number>;
	}
): Promise<CreatedBackup> {
	const { status, data } = await apiRequest<CreatedBackup>(server, 'POST', '/api/v1/backups', {
		...input,
		schedule: { enabled: false, timezone: 'UTC', overlap_policy: 'skip' }
	});
	expect(status).toBe(201);
	return data;
}

async function openSnapshotPath(
	page: import('@playwright/test').Page,
	sourceDir: string
): Promise<void> {
	for (const segment of sourceDir.split('/').filter(Boolean)) {
		const row = page
			.getByRole('row')
			.filter({ has: page.getByText(`${segment}/`, { exact: true }) })
			.first();
		await expect(row).toBeVisible();
		await row.click();
	}
}

test.describe.serial('M6.3 Wave 2 integration', () => {
	test('Snapshots: filters/pagination, single-level browser, downloads, restore, external detail', async ({
		page,
		serverM63
	}) => {
		const server = serverM63;
		await login(page, server);
		const repoPassword = 'wave2-snap-password-2026';
		const { repository: snapRepo, location: snapRepoDir } = await createLocalRepo(
			server,
			'wave2-snap-repo',
			repoPassword
		);
		const sourceDir = path.join(server.tempDir, 'wave2-snap-source');
		await fs.mkdir(path.join(sourceDir, 'nested'), { recursive: true });
		await fs.writeFile(path.join(sourceDir, 'root.txt'), 'root from wave2\n');
		await fs.writeFile(path.join(sourceDir, 'nested', 'inner.txt'), 'inner from wave2\n');
		await fs.mkdir(snapRepoDir, { recursive: true });
		const source = await createSource(server, 'wave2-snap-source', [sourceDir]);
		const backup = await createBackup(server, {
			name: 'wave2-snap-backup',
			repo_id: snapRepo.id,
			source_id: source.id,
			retention: { keep_last: 2 }
		});

		const { status: backupStartStatus, data: queuedRun } = await apiRequest<RunPayload>(
			server,
			'POST',
			`/api/v1/backups/${backup.id}/backup`
		);
		expect(backupStartStatus).toBe(202);
		const completedRun = await waitForRun(server, queuedRun.id);
		expect(['completed', 'completed_with_warnings']).toContain(completedRun.status);

		// Add 20 external restic snapshots so the cross-repository list spans two
		// UI pages and the backup filter narrows it to the Drey-managed snapshot.
		const cacheDir = path.join(server.tempDir, 'wave2-restic-cache');
		await fs.mkdir(cacheDir, { recursive: true });
		for (let index = 0; index < 20; index += 1) {
			await fs.writeFile(path.join(sourceDir, 'external.txt'), `external snapshot ${index}\n`);
			runResticBackup(snapRepoDir, repoPassword, sourceDir, cacheDir);
		}

		const { status: listStatus, data: snapshotList } = await apiRequest<SnapshotListPayload>(
			server,
			'GET',
			`/api/v1/snapshots?repo_id=${encodeURIComponent(snapRepo.id)}&limit=100`
		);
		expect(listStatus).toBe(200);
		expect(snapshotList.total).toBe(21);
		expect(snapshotList.items).toHaveLength(21);
		const dreySnapshot = snapshotList.items.find((item) => item.origin === 'drey');
		expect(dreySnapshot?.backup_id).toBe(backup.id);
		expect(snapshotList.items.filter((item) => item.origin === 'external')).toHaveLength(20);
		if (!dreySnapshot) throw new Error('Drey snapshot was not linked in list response');

		await page.goto(`${server.baseURL}/snapshots`);
		await expect(page.getByRole('heading', { name: 'Snapshots', level: 1 })).toBeVisible();
		const tableRows = page.locator('table').first().locator('tbody tr');
		const repoPill = page.getByRole('button', { name: 'wave2-snap-repo', exact: true });
		await expect(repoPill).toBeEnabled();

		// Repository pill filter isolates this suite's 21 snapshots regardless of
		// other fixtures sharing the worker server, then paginates 20 + 1.
		const repoFilterResponse = page.waitForResponse(
			(response) =>
				response.request().method() === 'GET' &&
				response.url().includes('/api/v1/snapshots?') &&
				response.url().includes(`repo_id=${encodeURIComponent(snapRepo.id)}`)
		);
		await repoPill.click();
		expect((await repoFilterResponse).status()).toBe(200);
		await expect(page.getByText('Page 1 of 2 · 21 snapshots', { exact: true })).toBeVisible();
		await expect(tableRows).toHaveCount(20);
		await expect(page.getByRole('button', { name: 'Previous' })).toBeDisabled();
		await page.getByRole('button', { name: 'Next' }).click();
		await expect(page.getByText('Page 2 of 2 · 21 snapshots', { exact: true })).toBeVisible();
		await expect(tableRows).toHaveCount(1);
		await expect(page.getByRole('button', { name: 'Next' })).toBeDisabled();
		await page.getByRole('button', { name: 'Previous' }).click();
		await expect(page.getByText('Page 1 of 2 · 21 snapshots', { exact: true })).toBeVisible();

		// Backup dropdown filters down to the single Drey-managed snapshot.
		await page.locator('[data-slot="select-trigger"]').first().click();
		const backupFilterResponse = page.waitForResponse(
			(response) =>
				response.request().method() === 'GET' &&
				response.url().includes('/api/v1/snapshots?') &&
				response.url().includes(`backup_id=${encodeURIComponent(backup.id)}`)
		);
		await page.locator('[data-slot="select-item"]').filter({ hasText: backup.name }).click();
		expect((await backupFilterResponse).status()).toBe(200);
		await expect(tableRows).toHaveCount(1);
		await expect(tableRows.first()).toContainText(`#${dreySnapshot.short_id}`);
		await expect(page.getByText('Page 1 of 1 · 1 snapshots', { exact: true })).toBeVisible();

		// Detail: single-level directory navigation, file + directory downloads.
		await tableRows.first().click();
		await expect(page).toHaveURL(
			new RegExp(`/snapshots/${encodeURIComponent(snapRepo.id)}/${encodeURIComponent(dreySnapshot.id)}$`)
		);
		await expect(
			page.getByRole('heading', { name: `#${dreySnapshot.short_id}`, level: 1 })
		).toBeVisible();
		await openSnapshotPath(page, sourceDir);
		const fileRow = page
			.getByRole('row')
			.filter({ has: page.getByText('root.txt', { exact: true }) })
			.first();
		await expect(fileRow).toBeVisible();
		const fileSizeCell = (await fileRow.locator('td').nth(1).innerText()).trim();
		expect(fileSizeCell).not.toBe('—');
		const directoryRow = page
			.getByRole('row')
			.filter({ has: page.getByText('nested/', { exact: true }) })
			.first();
		await expect(directoryRow).toBeVisible();
		await expect(directoryRow.locator('td').nth(1)).toHaveText('—');

		const [fileDownload] = await Promise.all([
			page.waitForEvent('download'),
			fileRow.getByRole('button', { name: 'Download root.txt', exact: true }).click()
		]);
		expect(fileDownload.suggestedFilename()).toBe('root.txt');
		const downloadedFile = path.join(server.tempDir, 'wave2-root-download.txt');
		await fileDownload.saveAs(downloadedFile);
		expect(await fs.readFile(downloadedFile, 'utf8')).toContain('root from wave2');

		const [zipDownload] = await Promise.all([
			page.waitForEvent('download'),
			directoryRow.getByRole('button', { name: 'Download nested as .zip', exact: true }).click()
		]);
		expect(zipDownload.suggestedFilename()).toMatch(/\.zip$/);
		const downloadedZip = path.join(server.tempDir, 'wave2-nested-download.zip');
		await zipDownload.saveAs(downloadedZip);
		expect((await fs.stat(downloadedZip)).size).toBeGreaterThan(0);

		// Restore dialog: validation and real submit.
		await page.getByRole('button', { name: 'Restore', exact: true }).click();
		const restoreDialog = page
			.getByRole('dialog')
			.filter({ has: page.locator('#snapshot-restore-target') });
		await expect(restoreDialog).toBeVisible();
		const targetInput = restoreDialog.locator('#snapshot-restore-target');
		await targetInput.fill('relative/restore');
		await restoreDialog.getByRole('button', { name: 'Start restore', exact: true }).click();
		await expect(
			restoreDialog.getByText('The target path must be absolute (start with "/").', {
				exact: true
			})
		).toBeVisible();
		await targetInput.fill('/tmp/restore-wave2/../escape');
		await restoreDialog.getByRole('button', { name: 'Start restore', exact: true }).click();
		await expect(
			restoreDialog.getByText('The target path must not contain ".." segments.', { exact: true })
		).toBeVisible();
		const restoreTarget = path.join(server.tempDir, 'wave2-restore-target');
		await targetInput.fill(restoreTarget);
		const restoreResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/repos/${snapRepo.id}/restore`
		);
		await restoreDialog.getByRole('button', { name: 'Start restore', exact: true }).click();
		const restoreResponse = await restoreResponsePromise;
		expect(restoreResponse.status()).toBe(202);
		const restoreRun = (await restoreResponse.json()) as RunPayload;
		await expect(restoreDialog).toBeHidden();
		await expect(
			page.getByText(`Restore started: #${dreySnapshot.short_id} → ${restoreTarget}`).first()
		).toBeVisible();
		const finishedRestore = await waitForRun(server, restoreRun.id);
		expect(finishedRestore.status).toBe('completed');
		await expect
			.poll(async () => {
				const restored = path.join(restoreTarget, sourceDir.replace(/^\//, ''), 'root.txt');
				return fs
					.readFile(restored, 'utf8')
					.then((content) => content.includes('root from wave2'))
					.catch(() => false);
			})
			.toBe(true);

		// External snapshot hides the Retention pill and Backup Log tab.
		const extPassword = 'wave2-external-password-2026';
		const { repository: extRepo, location: extRepoDir } = await createLocalRepo(
			server,
			'wave2-external-repo',
			extPassword
		);
		const extSourceDir = path.join(server.tempDir, 'wave2-external-source');
		await fs.mkdir(extSourceDir, { recursive: true });
		await fs.writeFile(path.join(extSourceDir, 'cli.txt'), 'created by restic CLI\n');
		await fs.mkdir(extRepoDir, { recursive: true });
		runResticBackup(extRepoDir, extPassword, extSourceDir, cacheDir);

		const { data: extList } = await apiRequest<SnapshotListPayload>(
			server,
			'GET',
			`/api/v1/snapshots?repo_id=${encodeURIComponent(extRepo.id)}&limit=10`
		);
		const externalSnapshot = extList.items.find((item) => item.origin === 'external');
		expect(externalSnapshot).toBeTruthy();
		if (!externalSnapshot) throw new Error('external restic snapshot was not listed');
		await page.goto(`${server.baseURL}/snapshots/${extRepo.id}/${externalSnapshot.id}`);
		await expect(
			page.getByRole('heading', { name: `#${externalSnapshot.short_id}`, level: 1 })
		).toBeVisible();
		await expect(page.getByText('External', { exact: true }).first()).toBeVisible();
		await expect(page.getByRole('button', { name: /Retention:/ })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Backup Log', exact: true })).toHaveCount(0);
		await expect(page.getByRole('button', { name: 'Files', exact: true })).toHaveCount(0);
		await expect(
			page.getByRole('row').filter({ has: page.getByText('tmp/', { exact: true }) }).first()
		).toBeVisible();
	});

	test('Sources: multi-level pages, tri-state picker, YAML preview/copy, guard and delete 409', async ({
		page,
		serverM63
	}) => {
		const server = serverM63;
		await login(page, server);
		await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], {
			origin: server.baseURL
		});

		// Fixtures for referenced delete protection and UI 409 handling.
		const { repository: srcRepo } = await createLocalRepo(
			server,
			'wave2-src-repo',
			'wave2-src-repo-password'
		);
		const referencedDir = path.join(server.tempDir, 'wave2-src-referenced');
		await fs.mkdir(referencedDir, { recursive: true });
		const referencedSource = await createSource(server, 'wave2-src-referenced', [referencedDir]);
		const referencedBackup = await createBackup(server, {
			name: 'wave2-src-referenced-backup',
			repo_id: srcRepo.id,
			source_id: referencedSource.id
		});

		await page.goto(`${server.baseURL}/sources/${referencedSource.id}`);
		await expect(
			page.getByRole('heading', { name: referencedSource.name, level: 1 })
		).toBeVisible();
		await expect(page.getByRole('button', { name: 'Delete', exact: true })).toBeDisabled();
		const { status: directDeleteStatus, data: directDeleteError } = await apiRequest<{
			detail?: string;
			title?: string;
		}>(server, 'DELETE', `/api/v1/sources/${referencedSource.id}`);
		expect(directDeleteStatus).toBe(409);
		expect(JSON.stringify(directDeleteError)).toContain(referencedBackup.name);

		// UI 409 behavior: source is unreferenced on page load, then a backup is
		// bound before confirming deletion and the backend rejects the delete.
		const raceDir = path.join(server.tempDir, 'wave2-src-race');
		await fs.mkdir(raceDir, { recursive: true });
		const raceSource = await createSource(server, 'wave2-src-race', [raceDir]);
		await page.goto(`${server.baseURL}/sources/${raceSource.id}/config`);
		await expect(
			page.getByRole('heading', { name: `Configure ${raceSource.name}`, level: 1 })
		).toBeVisible();
		const raceDeleteButton = page.getByRole('button', { name: 'Delete source', exact: true });
		await expect(raceDeleteButton).toBeEnabled();
		const raceBackup = await createBackup(server, {
			name: 'wave2-src-race-backup',
			repo_id: srcRepo.id,
			source_id: raceSource.id
		});
		await raceDeleteButton.click();
		const raceDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(raceDialog).toBeVisible();
		await raceDialog.locator('#delete-source-confirm').fill(raceSource.name);
		const raceDeletePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/sources/${raceSource.id}`
		);
		await raceDialog.getByRole('button', { name: 'I understand, delete', exact: true }).click();
		expect((await raceDeletePromise).status()).toBe(409);
		await expect(raceDialog).toBeVisible();
		const backupChip = page
			.getByRole('link', { name: raceBackup.name, exact: true })
			.first();
		await expect(backupChip).toBeVisible();
		await expect(backupChip).toHaveAttribute(
			'href',
			`/backups/${encodeURIComponent(raceBackup.id)}`
		);
		await expect(raceDialog.getByText(/referenced by backups/i).first()).toBeVisible();
		await raceDialog.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(raceDialog).toBeHidden();
		await expect(raceDeleteButton).toBeDisabled();
		await backupChip.click();
		await expect(page).toHaveURL(new RegExp(`/backups/${raceBackup.id}$`));
		await expect(page.getByRole('heading', { name: raceBackup.name, level: 1 })).toBeVisible();

		// New source page: tree tri-state, presets, live YAML, copy and unsaved guard.
		const pickerDir = path.join(server.tempDir, 'wave2-picker-src');
		await fs.mkdir(path.join(pickerDir, 'nested'), { recursive: true });
		await fs.writeFile(path.join(pickerDir, 'alpha.txt'), 'alpha\n');
		await fs.writeFile(path.join(pickerDir, 'nested', 'beta.txt'), 'beta\n');
		await page.goto(`${server.baseURL}/sources`);
		await expect(page.getByRole('heading', { name: 'Sources', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'New source', exact: true }).first().click();
		await expect(page).toHaveURL(/\/sources\/new$/);
		await expect(page.getByRole('heading', { name: 'New source', level: 1 })).toBeVisible();
		await page.locator('#source-name').fill('wave2-picked-source');
		const pickerRow = page.locator(`[data-tree-row="${pickerDir}"]`);
		await expect(pickerRow).toBeVisible();
		await pickerRow.getByRole('button', { name: 'Expand', exact: true }).click();
		await expect(page.locator(`[data-tree-row="${path.join(pickerDir, 'nested')}"]`)).toBeVisible();

		const parentCheckbox = page.getByRole('checkbox', { name: 'Select wave2-picker-src', exact: true });
		const nestedCheckbox = page.getByRole('checkbox', { name: 'Select nested', exact: true });
		const alphaCheckbox = page.getByRole('checkbox', { name: 'Select alpha.txt', exact: true });
		await parentCheckbox.check();
		await expect(page.getByRole('button', { name: `Remove ${pickerDir}`, exact: true })).toBeVisible();
		await expect(nestedCheckbox).toBeChecked();
		await expect(alphaCheckbox).toBeChecked();
		await alphaCheckbox.uncheck();
		const remainingPath = path.join(pickerDir, 'nested');
		await expect(page.getByRole('button', { name: `Remove ${remainingPath}`, exact: true })).toBeVisible();
		await expect(parentCheckbox).toHaveAttribute('aria-checked', 'mixed');
		await expect(alphaCheckbox).not.toBeChecked();
		await expect(nestedCheckbox).toBeChecked();
		await parentCheckbox.click();
		await expect(page.getByRole('button', { name: `Remove ${pickerDir}`, exact: true })).toBeVisible();
		await expect(parentCheckbox).toBeChecked();
		await expect(alphaCheckbox).toBeChecked();

		// Exclude presets and textarea stay in sync.
		await page.getByRole('button', { name: '+ *.tmp', exact: true }).click();
		await page.getByRole('button', { name: '+ node_modules/', exact: true }).click();
		const excludes = page.locator('#source-excludes');
		await expect(excludes).toHaveValue('*.tmp\nnode_modules/');

		const yamlPreview = page.locator('pre[aria-readonly="true"]');
		await expect(yamlPreview).toContainText('name: wave2-picked-source');
		await expect(yamlPreview).toContainText(pickerDir);
		await expect(yamlPreview).toContainText('*.tmp');
		await expect(yamlPreview).toContainText('node_modules/');

		await page.getByRole('button', { name: 'Copy YAML', exact: true }).click();
		await expect(page.getByText('YAML copied to clipboard', { exact: true })).toBeVisible();
		const clipboardText = await page.evaluate(() => navigator.clipboard.readText());
		expect(clipboardText).toContain('name: wave2-picked-source');
		expect(clipboardText).toContain(pickerDir);
		expect(clipboardText).toContain('*.tmp');

		// Unsaved changes guard: keep editing, then create successfully.
		await page.getByRole('link', { name: 'Sources', exact: true }).first().click();
		const unsavedDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(unsavedDialog).toBeVisible();
		await expect(unsavedDialog.getByText('Discard unsaved changes?', { exact: true })).toBeVisible();
		await unsavedDialog.getByRole('button', { name: 'Keep editing', exact: true }).click();
		await expect(unsavedDialog).toBeHidden();
		await expect(page).toHaveURL(/\/sources\/new$/);

		const createdSourcePromise = page.waitForResponse(
			(response) => response.request().method() === 'POST' && response.url().endsWith('/api/v1/sources')
		);
		await page.getByRole('button', { name: 'Create source', exact: true }).click();
		const createdSourceResponse = await createdSourcePromise;
		expect(createdSourceResponse.status()).toBe(201);
		const pickedSource = (await createdSourceResponse.json()) as CreatedSource;
		await expect(page).toHaveURL(new RegExp(`/sources/${pickedSource.id}$`));
		await expect(
			page.getByRole('heading', { name: 'wave2-picked-source', level: 1 })
		).toBeVisible();
		await expect(page.getByText('Not found', { exact: true })).toHaveCount(0);
		await expect(page.getByText('Read-only YAML', { exact: true })).toBeVisible();

		await page.goto(`${server.baseURL}/sources`);
		const pickedRow = page.getByRole('row').filter({ hasText: 'wave2-picked-source' }).first();
		await expect(pickedRow).toBeVisible();
		await expect(pickedRow).toContainText(pickerDir);
		await expect(pickedRow).toContainText('2 rules');
		await pickedRow.click();
		await expect(page).toHaveURL(new RegExp(`/sources/${pickedSource.id}$`));
		await page.getByRole('link', { name: 'Config', exact: true }).click();
		await expect(page).toHaveURL(new RegExp(`/sources/${pickedSource.id}/config$`));
		await expect(
			page.getByRole('heading', { name: 'Configure wave2-picked-source', level: 1 })
		).toBeVisible();
		// Locate requests only ancestors inside DREY_BROWSE_ROOTS (no 403 /tmp probe).
		await page.getByRole('button', { name: pickerDir, exact: true }).first().click();
		await expect(page.locator(`[data-tree-row="${pickerDir}"]`)).toHaveClass(
			/source-locate-flash/
		);

		// Delete success toast for an unreferenced source.
		const deleteDir = path.join(server.tempDir, 'wave2-src-delete');
		await fs.mkdir(deleteDir, { recursive: true });
		const deleteSource = await createSource(server, 'wave2-src-delete', [deleteDir]);
		await page.goto(`${server.baseURL}/sources/${deleteSource.id}/config`);
		await page.getByRole('button', { name: 'Delete source', exact: true }).click();
		const deleteDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(deleteDialog).toBeVisible();
		await deleteDialog.locator('#delete-source-confirm').fill(deleteSource.name);
		const deleteResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/sources/${deleteSource.id}`
		);
		await deleteDialog.getByRole('button', { name: 'I understand, delete', exact: true }).click();
		expect((await deleteResponsePromise).status()).toBe(204);
		await expect(
			page.getByText(`Deleted source: ${deleteSource.name}`, { exact: true })
		).toBeVisible();
		await expect(page).toHaveURL(/\/sources$/);
		await expect(page.getByRole('row').filter({ hasText: deleteSource.name })).toHaveCount(0);
	});

	test('Repositories: list/detail/config, REST form validation, Check, Unlock, tokens and cascade delete', async ({
		page,
		serverM63
	}) => {
		const server = serverM63;
		await login(page, server);
		const { repository: mainRepo, location: mainLocation } = await createLocalRepo(
			server,
			'wave2-repo-main',
			'wave2-repo-main-password'
		);
		const { repository: cascadeRepo } = await createLocalRepo(
			server,
			'wave2-repo-cascade',
			'wave2-repo-cascade-password'
		);

		// Repository list is a zero-probe 4-column table.
		await page.goto(`${server.baseURL}/repositories`);
		await expect(page.getByRole('heading', { name: 'Repositories', level: 1 })).toBeVisible();
		await expect(page.getByRole('row').filter({ hasText: 'wave2-repo-main' }).first()).toBeVisible();

		// New repository page: REST Basic Auth fields and validation.
		await page.getByRole('button', { name: 'New repository', exact: true }).first().click();
		await expect(page).toHaveURL(/\/repositories\/new$/);
		await page.locator('#repo-backend').click();
		await page.locator('[data-slot="select-item"]').filter({ hasText: 'REST Server' }).click();
		await expect(page.locator('#repo-backend')).toContainText('REST Server');
		const restLocation = page.locator('#repo-location-inp');
		await expect(restLocation).toBeEnabled();
		await page.locator('#repo-name-inp').fill('wave2-rest-form');
		await restLocation.fill('rest:https://backup.example/rest/wave2/');
		await page.locator('#repo-password').fill('wave2-rest-repo-pass');
		await page.locator('#repo-confirm-password').fill('wave2-rest-repo-pass');
		await page.locator('#repo-rest-auth').click();
		const restUsername = page.locator('#repo-rest-username');
		const restPassword = page.locator('#repo-rest-password');
		await expect(restUsername).toBeVisible();
		await expect(restPassword).toBeVisible();
		const createButton = page.getByRole('button', { name: 'Create repository', exact: true });
		await expect(page.getByText('Complete REST auth credentials', { exact: true })).toBeVisible();
		await expect(createButton).toBeDisabled();
		await restUsername.fill('drey-sync');
		await restPassword.fill('rest-form-secret');
		await expect(page.getByText('Ready to create', { exact: true })).toBeVisible();
		await expect(createButton).toBeEnabled();
		await restLocation.fill('rest:https://user:pass@backup.example/rest/wave2/');
		await expect(page.getByText('Remove credentials from the URL', { exact: true })).toBeVisible();
		await expect(createButton).toBeDisabled();
		await restLocation.fill('rest:https://backup.example/rest/wave2/');
		await expect(createButton).toBeEnabled();
		await page.getByRole('button', { name: 'Cancel', exact: true }).click();
		const leaveDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(leaveDialog).toBeVisible();
		await leaveDialog.getByRole('button', { name: 'Discard & leave', exact: true }).click();
		await expect(page).toHaveURL(/\/repositories$/);

		// Config: Local repository Location is locked after creation.
		await page.goto(`${server.baseURL}/repositories/${mainRepo.id}/config`);
		await expect(
			page.getByRole('heading', { name: 'Configure wave2-repo-main', level: 1 })
		).toBeVisible();
		const lockedLocation = page.locator('#repo-location-inp');
		await expect(lockedLocation).toBeDisabled();
		await expect(lockedLocation).toHaveValue(mainLocation);
		await expect(page.getByText('Locked', { exact: true })).toBeVisible();
		await expect(
			page.getByText(/Local path cannot be changed after creation/i)
		).toBeVisible();

		// Detail: Check (10% subset), Unlock and token lifecycle.
		await page.goto(`${server.baseURL}/repositories/${mainRepo.id}`);
		await expect(
			page.getByRole('heading', { name: 'wave2-repo-main', level: 1 })
		).toBeVisible();
		const checkResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/repos/${mainRepo.id}/check`
		);
		await page.getByRole('button', { name: 'Check', exact: true }).click();
		const checkResponse = await checkResponsePromise;
		expect(checkResponse.status()).toBe(200);
		expect(checkResponse.request().postDataJSON()).toEqual({ subset: '10%' });
		const checkRun = (await checkResponse.json()) as RunPayload;
		expect(checkRun.status).toBe('completed');
		expect(checkRun.exit_code).toBe(0);
		await expect(
			page.getByText('Quick check completed (10% subset): wave2-repo-main', { exact: true })
		).toBeVisible();
		await expect
			.poll(async () => {
				const text = await page.locator('body').innerText();
				return (
					text.includes('Maintenance Log') &&
					!text.includes('No maintenance operations recorded yet.')
				);
			})
			.toBe(true);

		await page.getByRole('button', { name: 'Unlock', exact: true }).click();
		const unlockDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(unlockDialog).toBeVisible();
		const unlockResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/repos/${mainRepo.id}/unlock`
		);
		await unlockDialog.getByRole('button', { name: 'Unlock repository', exact: true }).click();
		const unlockResponse = await unlockResponsePromise;
		expect(unlockResponse.status()).toBe(200);
		expect(unlockResponse.request().postDataJSON()).toEqual({ remove_all: false });
		await expect(
			page.getByText('Repository unlocked: wave2-repo-main', { exact: true })
		).toBeVisible();
		await expect(unlockDialog).toBeHidden();

		// Inline token creation: one-time plaintext reveal then revoke with warning.
		await page.getByRole('button', { name: 'Create token', exact: true }).first().click();
		const tokenForm = page.locator('form').filter({ has: page.locator('#inline-token-label') });
		await expect(tokenForm).toBeVisible();
		await tokenForm.locator('#inline-token-label').fill('wave2-ui-token');
		const tokenCreatePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === `/api/v1/repos/${mainRepo.id}/tokens`
		);
		await tokenForm.getByRole('button', { name: 'Create token', exact: true }).click();
		const tokenCreateResponse = await tokenCreatePromise;
		expect(tokenCreateResponse.status()).toBe(201);
		const createdToken = (await tokenCreateResponse.json()) as RepositoryTokenPayload;
		expect(createdToken.token).toMatch(/^drey_rp_/);
		expect(createdToken.masked).toMatch(/^drey_rp_••••[A-Za-z0-9_-]{4}$/);
		await expect(
			page.getByText('Copy this token now. Once closed, you will not be able to view it again.', {
				exact: true
			})
		).toBeVisible();
		await expect(page.getByText(createdToken.token ?? '', { exact: true }).first()).toBeVisible();
		await expect(page.getByText(createdToken.masked, { exact: true }).first()).toBeVisible();

		const { data: tokenList } = await apiRequest<{ tokens: RepositoryTokenPayload[] }>(
			server,
			'GET',
			`/api/v1/repos/${mainRepo.id}/tokens`
		);
		const persistedToken = tokenList.tokens.find((token) => token.id === createdToken.id);
		expect(persistedToken).toBeTruthy();
		expect('token' in (persistedToken ?? {})).toBe(false);
		expect(persistedToken?.append_only).toBe(true);

		const tokenRow = page.getByRole('row').filter({ hasText: 'wave2-ui-token' }).first();
		await tokenRow.getByRole('button', { name: 'Revoke', exact: true }).click();
		const revokeDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(revokeDialog).toBeVisible();
		await expect(
			revokeDialog.getByText(
				'This is the last active token. Revoking it will immediately close /rest/wave2-repo-main/ access.',
				{ exact: true }
			)
		).toBeVisible();
		const revokeResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname ===
					`/api/v1/repos/${mainRepo.id}/tokens/${createdToken.id}`
		);
		await revokeDialog.getByRole('button', { name: 'Revoke token', exact: true }).click();
		expect((await revokeResponsePromise).status()).toBe(204);
		await expect(
			page.getByText('Revoked token: wave2-ui-token', { exact: true })
		).toBeVisible();
		await expect(revokeDialog).toBeHidden();
		await expect(
			page.getByText('No active access tokens. External access to /rest/wave2-repo-main/ is currently closed.')
		).toBeVisible();

		// Cascade delete warning lists active tokens and agent grants before delete.
		const { status: cascadeTokenStatus, data: cascadeToken } = await apiRequest<RepositoryTokenPayload>(
			server,
			'POST',
			`/api/v1/repos/${cascadeRepo.id}/tokens`,
			{ name: 'wave2-cascade-token' }
		);
		expect(cascadeTokenStatus).toBe(201);
		const { status: agentStatus, data: agent } = await apiRequest<AgentPayload>(
			server,
			'POST',
			'/api/v1/agents',
			{ name: 'wave2-cascade-agent', hostname: 'wave2-agent-host' }
		);
		expect(agentStatus).toBe(201);
		const { status: grantStatus } = await apiRequest<unknown>(
			server,
			'PUT',
			`/api/v1/agents/${agent.id}/grants/${cascadeRepo.id}`,
			{ permission: 'append_only' }
		);
		expect(grantStatus).toBe(200);

		await page.goto(`${server.baseURL}/repositories/${cascadeRepo.id}/config`);
		await expect(
			page.getByRole('heading', { name: 'Configure wave2-repo-cascade', level: 1 })
		).toBeVisible();
		await page.getByRole('button', { name: 'Delete repository', exact: true }).click();
		const cascadeDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(cascadeDialog).toBeVisible();
		await expect(
			cascadeDialog.getByText('Delete repository "wave2-repo-cascade"?', { exact: true })
		).toBeVisible();
		await expect(
			cascadeDialog.getByText('The following runtime access will be permanently revoked:', {
				exact: true
			})
		).toBeVisible();
		await expect(cascadeDialog.getByText(/wave2-cascade-token/)).toBeVisible();
		await expect(cascadeDialog.getByText(/wave2-cascade-agent/)).toBeVisible();
		await cascadeDialog.locator('#delete-repository-confirm').fill('wave2-repo-cascade');
		const cascadeDeletePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/repos/${cascadeRepo.id}`
		);
		await cascadeDialog.getByRole('button', { name: 'I understand, delete', exact: true }).click();
		expect((await cascadeDeletePromise).status()).toBe(204);
		await expect(
			page.getByText('Removed repository config: wave2-repo-cascade', { exact: true })
		).toBeVisible();
		await expect(page).toHaveURL(/\/repositories$/);
		await expect(page.getByRole('row').filter({ hasText: 'wave2-repo-cascade' })).toHaveCount(0);
	});
});
