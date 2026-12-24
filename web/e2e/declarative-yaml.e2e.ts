import { promises as fs } from 'node:fs';
import path from 'node:path';
import { apiRequest, expect, login, test, type DreyServer } from './fixtures';

interface HookResponse {
	id: string;
	name: string;
	has_secret: boolean;
	enabled: boolean;
}

interface HookListResponse {
	hooks: HookResponse[];
}

interface RepositoryResponse {
	id: string;
	name: string;
	location: string;
	origin: string;
	password: string;
}

interface RepositoryListResponse {
	repositories: RepositoryResponse[];
}

test.describe.serial('Declarative YAML dual-mode and non-empty directory confirmation', () => {
	test('dual-mode: hook form -> View YAML CodeBlock copy -> Edit YAML -> live list sync', async ({
		page,
		serverDeclarativeYAML
	}) => {
		const server: DreyServer = serverDeclarativeYAML;
		await login(page, server);
		await page.context().grantPermissions(['clipboard-read', 'clipboard-write'], {
			origin: server.baseURL
		});

		const hookName = 'e2e-declarative-dual-hook';
		const hookSecret = 'e2e-declarative-hook-secret-0123456789';
		const initialURL = 'https://hooks.example.test/initial';
		const updatedURL = 'https://hooks.example.test/updated';

		await page.goto(`${server.baseURL}/hooks`);
		await page.getByRole('button', { name: 'Create hook' }).first().click();
		const formDialog = page.getByRole('dialog');
		await expect(formDialog).toBeVisible();
		await formDialog.locator('#hook-name').fill(hookName);
		await formDialog.locator('#hook-url').fill(initialURL);
		await formDialog.locator('#hook-secret').fill(hookSecret);
		await formDialog.getByRole('button', { name: 'Create hook' }).click();
		await expect(formDialog).toBeHidden();

		const createdRow = page.getByRole('row').filter({ hasText: hookName }).first();
		await expect(createdRow).toBeVisible();
		await expect(createdRow).toContainText(initialURL);
		await expect(createdRow).toContainText('configured');

		await createdRow.getByRole('button', { name: 'View YAML' }).click();
		const viewDialog = page.getByRole('dialog');
		await expect(viewDialog).toBeVisible();
		await expect(viewDialog).toContainText('View Hook YAML');
		const codeBlock = viewDialog.locator('[data-slot="code-block"]').first();
		await expect(codeBlock).toBeVisible();
		await expect(codeBlock).toContainText(`name: ${hookName}`);
		await expect(codeBlock).toContainText(`url: ${initialURL}`);
		const codeText = await codeBlock.locator('pre code').textContent();
		expect(codeText).not.toContain(hookSecret);
		expect(codeText).not.toContain('secret:');

		const copyButton = codeBlock.getByRole('button', { name: 'Copy code' });
		await expect(copyButton).toBeVisible();
		await copyButton.click();
		await expect(copyButton).toHaveAttribute('title', 'Copied');
		const clipboard = await page.evaluate(() => navigator.clipboard.readText());
		expect(clipboard).toBe(codeText);

		await viewDialog.getByRole('button', { name: 'Edit YAML' }).click();
		const editDialog = page.getByRole('dialog');
		await expect(editDialog).toBeVisible();
		await expect(editDialog).toContainText('Edit Hook YAML');
		const editor = editDialog.locator('#entity-yaml-editor');
		await expect(editor).toBeEnabled();
		await expect(editor).toHaveValue(new RegExp(`name:\\s*${hookName}`));
		const prefilled = await editor.inputValue();
		expect(prefilled).toContain(`url: ${initialURL}`);
		expect(prefilled).not.toContain(hookSecret);

		await editor.fill(prefilled.replace(initialURL, updatedURL));
		const formatResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/yaml/format')
		);
		await editDialog.getByRole('button', { name: 'Format / Validate' }).click();
		const formatResponse = await formatResponsePromise;
		expect(formatResponse.status()).toBe(200);
		await expect(editDialog.getByText('YAML is valid and formatted.', { exact: true })).toBeVisible();
		await expect(editor).toHaveValue(new RegExp(`url:\\s*${updatedURL}`));

		const updateResponsePromise = page.waitForResponse((response) => {
			if (response.request().method() !== 'PUT') return false;
			const pathname = new URL(response.url()).pathname;
			return /^\/api\/v1\/hooks\/[^/]+\/yaml$/.test(pathname);
		});
		await editDialog.getByRole('button', { name: 'Save changes' }).click();
		const updateResponse = await updateResponsePromise;
		expect(updateResponse.status()).toBe(200);
		await expect(editDialog).toBeHidden();

		const updatedRow = page.getByRole('row').filter({ hasText: hookName }).first();
		await expect(updatedRow).toBeVisible();
		await expect(updatedRow).toContainText(updatedURL);
		await expect(updatedRow).not.toContainText(initialURL);

		const { status, data } = await apiRequest<HookListResponse>(server, 'GET', '/api/v1/hooks');
		expect(status).toBe(200);
		const saved = (data.hooks ?? []).find((hook) => hook.name === hookName);
		expect(saved).toBeTruthy();
		expect(saved?.has_secret).toBe(true);
		expect(JSON.stringify(saved)).not.toContain(hookSecret);
	});

	test('Hook bundle Import YAML non-empty directory warning gates Apply bundle until exact repo name confirmation', async ({
		page,
		serverAllowNonEmptyInit
	}) => {
		const server: DreyServer = serverAllowNonEmptyInit;
		await login(page, server);

		const repoName = 'e2e-nonempty-confirmed';
		const repoPassword = 'e2e-nonempty-confirmed-secret';
		const nonEmptyDir = path.join(server.tempDir, 'nonempty-target');
		await fs.mkdir(nonEmptyDir, { recursive: true });
		await fs.writeFile(path.join(nonEmptyDir, 'keep.txt'), 'existing content must survive\n');

		const bundleYAML = `version: 1
repositories:
  - name: ${repoName}
    type: local
    location: ${nonEmptyDir}
    password: "${repoPassword}"
`;

		await page.goto(`${server.baseURL}/hooks`);
		await page.getByRole('button', { name: 'Import YAML' }).first().click();
		const dialog = page.getByRole('dialog');
		await expect(dialog).toBeVisible();
		await dialog.locator('#yaml-import-scope').selectOption('bundle');
		const editor = dialog.locator('#entity-yaml-editor');
		await editor.fill(bundleYAML);

		const planResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/yaml/plan')
		);
		await dialog.getByRole('button', { name: 'Plan bundle' }).click();
		const planResponse = await planResponsePromise;
		expect(planResponse.status()).toBe(200);

		await expect(
			dialog.getByText('Non-empty directory confirmation required', { exact: true })
		).toBeVisible();
		await expect(
			dialog.getByText(/non-empty directory is not a restic repository/i).first()
		).toBeVisible();
		await expect(dialog.getByText(/allow_init_nonempty_dir/i).first()).toBeVisible();
		await expect(dialog.getByText('enabled', { exact: true }).first()).toBeVisible();

		const confirmInput = dialog.locator('#confirm-repo-name-0');
		await expect(confirmInput).toBeVisible();
		await expect(confirmInput).toHaveAttribute('placeholder', repoName);
		const applyButton = dialog.getByRole('button', { name: 'Apply bundle' });
		await expect(applyButton).toBeDisabled();

		await confirmInput.fill('wrong-name');
		await expect(applyButton).toBeDisabled();
		await confirmInput.fill(repoName.toUpperCase());
		await expect(applyButton).toBeDisabled();
		await confirmInput.fill(repoName);
		await expect(applyButton).toBeEnabled();

		const applyResponsePromise = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' && response.url().endsWith('/api/v1/yaml/apply')
		);
		await applyButton.click();
		const applyResponse = await applyResponsePromise;
		expect(applyResponse.status()).toBe(200);
		await expect(dialog).toBeHidden();

		await page.goto(`${server.baseURL}/repositories`);
		const repoRow = page.getByRole('row').filter({ hasText: repoName }).first();
		await expect(repoRow).toBeVisible();
		await expect(repoRow).toContainText(nonEmptyDir);
		await repoRow.click();
		await expect(page).toHaveURL(/\/repositories\/[^/]+$/);
		await expect(page.getByRole('heading', { name: repoName, level: 1 })).toBeVisible();
		await expect(page.getByText(nonEmptyDir, { exact: true }).first()).toBeVisible();
		expect((await fs.stat(path.join(nonEmptyDir, 'config'))).isFile()).toBe(true);
		expect(await fs.readFile(path.join(nonEmptyDir, 'keep.txt'), 'utf8')).toBe(
			'existing content must survive\n'
		);

		const { status, data } = await apiRequest<RepositoryListResponse>(
			server,
			'GET',
			'/api/v1/repos'
		);
		expect(status).toBe(200);
		const created = (data.repositories ?? []).find((repo) => repo.name === repoName);
		expect(created).toBeTruthy();
		expect(created?.origin).toBe('init');
		expect(created?.location).toBe(nonEmptyDir);
		expect(created?.password).toBe('***');
		expect(JSON.stringify(created)).not.toContain(repoPassword);
	});
});
