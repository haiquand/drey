import { apiRequest, expect, login, test } from './fixtures';

interface PreferencesDocument {
	language: string;
	theme: string;
	time_display: string;
	time_format: string;
	timezone: string;
}

interface SystemSettingsResponse {
	max_concurrent_backups: number;
	default_overlap: string;
}

interface NotificationSettingsResponse {
	enabled: boolean;
	url: string;
	has_secret: boolean;
}

interface SopsKeyResponse {
	configured: boolean;
	source: string;
}

interface GitProviderResponse {
	id: string;
	name: string;
	provider_type: string;
	base_url: string;
	auth_type: string;
}

interface OwnerTokenResponse {
	id: string;
	name: string;
	masked: string;
	token?: string;
	expires_at?: string;
}

test.describe.serial('Settings suite', () => {
	test('5 tabs: preferences, system guard, notifications secret, tokens and credentials', async ({
		page,
		server
	}) => {
		await login(page, server);
		await page.goto(`${server.baseURL}/settings`);
		await expect(page.getByRole('heading', { name: 'Preferences', level: 1 })).toBeVisible();
		for (const label of ['Preferences', 'System', 'Notifications', 'Account', 'Credentials']) {
			await expect(page.getByRole('tab', { name: label, exact: true })).toBeVisible();
		}

		// Preferences: optimistic save and persistence.
		const prefPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/auth/preferences'
		);
		await page.getByRole('button', { name: '中文', exact: true }).click();
		expect((await prefPut).status()).toBe(200);
		const zhPrefs = await apiRequest<PreferencesDocument>(server, 'GET', '/api/v1/auth/preferences');
		expect(zhPrefs.data.language).toBe('zh');
		const prefPutBack = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/auth/preferences'
		);
		await page.getByRole('button', { name: 'English', exact: true }).click();
		expect((await prefPutBack).status()).toBe(200);

		// System: dirty guard, discard, then save overlap policy.
		await page.getByRole('tab', { name: 'System', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible();
		await expect(page.getByText('Runtime Status', { exact: true })).toBeVisible();
		const beforeSystem = await apiRequest<SystemSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/system'
		);
		await page
			.getByRole('button', { name: 'Increase max concurrent backups', exact: true })
			.click();
		await expect(page.getByText('Unsaved changes', { exact: true })).toBeVisible();
		await page.getByRole('link', { name: 'Backups', exact: true }).first().click();
		const guard = page.locator('[data-slot="alert-dialog-content"]');
		await expect(guard).toBeVisible();
		await guard.getByRole('button', { name: 'Keep editing', exact: true }).click();
		await expect(guard).toBeHidden();
		await page.getByRole('button', { name: 'Discard changes', exact: true }).click();
		await expect(page.getByText('Unsaved changes', { exact: true })).toHaveCount(0);
		await page.getByRole('button', { name: 'Queue', exact: true }).click();
		const systemPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/system'
		);
		await page.getByRole('button', { name: 'Save changes', exact: true }).click();
		expect((await systemPut).status()).toBe(200);
		const afterSystem = await apiRequest<SystemSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/system'
		);
		expect(afterSystem.data.default_overlap).toBe('queue');
		expect(afterSystem.data.max_concurrent_backups).toBe(beforeSystem.data.max_concurrent_backups);

		// Notifications: URL + toggle + secret replace/clear.
		await page.getByRole('tab', { name: 'Notifications', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'Notifications', level: 1 })).toBeVisible();
		await page.locator('#notify-url').fill('https://hooks.example.com/e2e');
		const urlPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/notifications'
		);
		await page.locator('#notify-url').blur();
		expect((await urlPut).status()).toBe(200);
		const togglePut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/notifications'
		);
		await page.locator('#notify-enabled').click();
		expect((await togglePut).status()).toBe(200);
		let notifications = await apiRequest<NotificationSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/notifications'
		);
		expect(notifications.data.enabled).toBe(true);
		expect(notifications.data.has_secret).toBe(false);

		await page.getByRole('button', { name: 'Save', exact: true }).click();
		await page.locator('#notify-secret-input').fill('secret-123');
		const secretPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/notifications'
		);
		await page.getByRole('button', { name: 'Save secret', exact: true }).click();
		const secretResponse = await secretPut;
		expect(secretResponse.status()).toBe(200);
		expect(await secretResponse.text()).not.toContain('secret-123');
		notifications = await apiRequest<NotificationSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/notifications'
		);
		expect(notifications.data.has_secret).toBe(true);
		await expect(page.locator('#notify-secret-input')).toHaveCount(0);
		await page.getByRole('button', { name: 'Clear', exact: true }).click();
		const clearDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(clearDialog).toBeVisible();
		const clearPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/notifications'
		);
		await clearDialog.getByRole('button', { name: 'Clear', exact: true }).click();
		expect((await clearPut).status()).toBe(200);
		notifications = await apiRequest<NotificationSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/notifications'
		);
		expect(notifications.data.has_secret).toBe(false);

		// Account: create PAT with expiry, reveal once, list masked, revoke.
		await page.getByRole('tab', { name: 'Account', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'Account', level: 1 })).toBeVisible();
		await page.getByRole('button', { name: 'Create token', exact: true }).click();
		const createDialog = page.getByRole('dialog').filter({ hasText: 'New personal API token' });
		await expect(createDialog).toBeVisible();
		await createDialog.locator('#token-name').fill('e2e-settings-pat');
		await createDialog.getByRole('button', { name: '90 days', exact: true }).click();
		const tokenCreate = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/auth/tokens'
		);
		await createDialog.getByRole('button', { name: 'Create token', exact: true }).click();
		const tokenResponse = await tokenCreate;
		expect(tokenResponse.status()).toBe(201);
		const createdToken = (await tokenResponse.json()) as OwnerTokenResponse;
		expect(createdToken.token).toMatch(/^drey_pat_/);
		expect(createdToken.expires_at).toBeTruthy();
		const revealDialog = page.getByRole('dialog').filter({ hasText: 'Copy your token now' });
		await expect(revealDialog).toBeVisible();
		await expect(revealDialog.locator('[data-slot="code-block"]')).toContainText(
			createdToken.token ?? ''
		);
		await revealDialog.getByRole('button', { name: 'I have saved it, close', exact: true }).click();
		await expect(revealDialog).toBeHidden();
		await expect(page.getByText(createdToken.token ?? '', { exact: true })).toHaveCount(0);
		const tokenRow = page
			.locator('div')
			.filter({ hasText: 'e2e-settings-pat' })
			.filter({ has: page.getByRole('button', { name: 'Revoke', exact: true }) })
			.last();
		await expect(tokenRow).toContainText(createdToken.masked);
		await tokenRow.getByRole('button', { name: 'Revoke', exact: true }).click();
		const revokeDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(revokeDialog).toBeVisible();
		const tokenDelete = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/auth/tokens/${createdToken.id}`
		);
		await revokeDialog.getByRole('button', { name: 'Revoke token', exact: true }).click();
		expect((await tokenDelete).status()).toBe(204);
		await expect(page.getByText('Token revoked: e2e-settings-pat', { exact: true })).toBeVisible();

		// Credentials: SOPS key save/clear, Git provider create/delete.
		await page.getByRole('tab', { name: 'Credentials', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'Credentials', level: 1 })).toBeVisible();
		await page.locator('#sops-age-key').fill('AGE-SECRET-KEY-1-E2ETESTKEY');
		const sopsPut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/sops-key'
		);
		await page.getByRole('button', { name: 'Save key', exact: true }).click();
		expect((await sopsPut).status()).toBe(200);
		const sopsAfterSave = await apiRequest<SopsKeyResponse>(
			server,
			'GET',
			'/api/v1/settings/sops-key'
		);
		expect(sopsAfterSave.data).toMatchObject({ configured: true, source: 'stored' });
		await expect(page.locator('#sops-age-key')).toHaveCount(0);
		await page.getByRole('button', { name: 'Clear', exact: true }).click();
		const sopsClearDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(sopsClearDialog).toBeVisible();
		const sopsDelete = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === '/api/v1/settings/sops-key'
		);
		await sopsClearDialog.getByRole('button', { name: 'Clear key', exact: true }).click();
		expect((await sopsDelete).status()).toBe(204);
		const sopsAfterClear = await apiRequest<SopsKeyResponse>(
			server,
			'GET',
			'/api/v1/settings/sops-key'
		);
		expect(sopsAfterClear.data).toMatchObject({ configured: false, source: 'none' });

		await page.getByRole('button', { name: 'Add provider', exact: true }).click();
		const providerDialog = page.getByRole('dialog').filter({ hasText: 'Add Git provider' });
		await expect(providerDialog).toBeVisible();
		await expect(providerDialog.locator('#provider-base-url')).toHaveValue('https://github.com');
		await providerDialog.locator('#provider-name').fill('e2e-settings-provider');
		await providerDialog.locator('#provider-token').fill('ghp_e2e_settings_token');
		const providerPost = page.waitForResponse(
			(response) =>
				response.request().method() === 'POST' &&
				new URL(response.url()).pathname === '/api/v1/git-providers'
		);
		await providerDialog.getByRole('button', { name: 'Add provider', exact: true }).click();
		const providerResponse = await providerPost;
		expect(providerResponse.status()).toBe(201);
		const createdProvider = (await providerResponse.json()) as GitProviderResponse;
		expect(createdProvider.auth_type).toBe('token');
		expect(createdProvider.base_url).toBe('https://github.com');
		const providerRow = page
			.locator('div')
			.filter({ hasText: 'e2e-settings-provider' })
			.filter({ has: page.getByRole('button', { name: 'Delete', exact: true }) })
			.last();
		await expect(providerRow).toBeVisible();
		await providerRow.getByRole('button', { name: 'Delete', exact: true }).click();
		const providerDeleteDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(providerDeleteDialog).toBeVisible();
		const providerDelete = page.waitForResponse(
			(response) =>
				response.request().method() === 'DELETE' &&
				new URL(response.url()).pathname === `/api/v1/git-providers/${createdProvider.id}`
		);
		await providerDeleteDialog
			.getByRole('button', { name: 'Delete provider', exact: true })
			.click();
		expect((await providerDelete).status()).toBe(204);
		await expect(page.getByText('Git provider deleted: e2e-settings-provider')).toBeVisible();
	});

	test('System tab prompts Save/Discard/Keep editing before switching away from a dirty draft', async ({
		page,
		server
	}) => {
		await login(page, server);
		await page.goto(`${server.baseURL}/settings?tab=system`);
		await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible();
		const before = await apiRequest<SystemSettingsResponse>(server, 'GET', '/api/v1/settings/system');
		const increase = page.getByRole('button', {
			name: 'Increase max concurrent backups',
			exact: true
		});
		const currentValue = async (): Promise<number> =>
			Number(await page.locator('span.font-mono.text-base.tabular-nums').first().innerText());
		const initialValue = await currentValue();
		const dialog = page.locator('[data-slot="alert-dialog-content"]');

		await increase.click();
		await expect(page.getByText('Unsaved changes', { exact: true })).toBeVisible();
		await page.getByRole('tab', { name: 'Notifications', exact: true }).click();
		await expect(dialog).toBeVisible();
		await expect(dialog.getByRole('button', { name: 'Keep editing', exact: true })).toBeVisible();
		await expect(
			dialog.getByRole('button', { name: 'Discard changes', exact: true })
		).toBeVisible();
		await expect(dialog.getByRole('button', { name: 'Save changes', exact: true })).toBeVisible();
		await dialog.getByRole('button', { name: 'Keep editing', exact: true }).click();
		await expect(dialog).toBeHidden();
		await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible();
		expect(await currentValue()).toBe(initialValue + 1);

		// Discard keeps the server value and switches tabs.
		await page.getByRole('tab', { name: 'Notifications', exact: true }).click();
		await expect(dialog).toBeVisible();
		await dialog.getByRole('button', { name: 'Discard changes', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'Notifications', level: 1 })).toBeVisible();
		const afterDiscard = await apiRequest<SystemSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/system'
		);
		expect(afterDiscard.data.max_concurrent_backups).toBe(before.data.max_concurrent_backups);

		// Save persists the draft and then switches tabs.
		await page.getByRole('tab', { name: 'System', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'System', level: 1 })).toBeVisible();
		expect(await currentValue()).toBe(initialValue);
		await increase.click();
		await page.getByRole('tab', { name: 'Account', exact: true }).click();
		await expect(dialog).toBeVisible();
		const savePut = page.waitForResponse(
			(response) =>
				response.request().method() === 'PUT' &&
				new URL(response.url()).pathname === '/api/v1/settings/system'
		);
		await dialog.getByRole('button', { name: 'Save changes', exact: true }).click();
		expect((await savePut).status()).toBe(200);
		await expect(page.getByRole('heading', { name: 'Account', level: 1 })).toBeVisible();
		const afterSave = await apiRequest<SystemSettingsResponse>(
			server,
			'GET',
			'/api/v1/settings/system'
		);
		expect(afterSave.data.max_concurrent_backups).toBe(initialValue + 1);
	});

	test('login reloads stored preferences and logout clears the local mirror', async ({
		page,
		server
	}) => {
		await login(page, server);
		await apiRequest(server, 'PUT', '/api/v1/auth/preferences', {
			language: 'zh',
			theme: 'dark',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'UTC'
		});
		// Logout resets local preference state and clears the mirror.
		await page.locator('button').filter({ hasText: 'owner' }).last().click();
		await page.getByRole('menuitem', { name: 'Log out', exact: true }).click();
		const logoutDialog = page.locator('[data-slot="alert-dialog-content"]');
		await expect(logoutDialog).toBeVisible();
		await logoutDialog.getByRole('button', { name: 'Log out', exact: true }).click();
		await expect(page).toHaveURL(/\/login$/);
		expect(await page.evaluate(() => localStorage.getItem('drey.preferences'))).toBeNull();
		await expect(page.getByRole('heading', { name: 'Sign in to Drey', level: 1 })).toBeVisible();

		// A fresh login immediately applies stored account preferences.
		await page.locator('#login-username').fill('owner');
		await page.locator('#login-password').fill('drey-e2e-owner-123');
		await page.getByRole('button', { name: 'Sign in', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible();
		await expect(page.getByRole('link', { name: '备份', exact: true })).toBeVisible();
		await expect(page.locator('html')).toHaveClass(/dark/);
		await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
		const stored = await page.evaluate(() => {
			const raw = localStorage.getItem('drey.preferences');
			return raw ? JSON.parse(raw) : null;
		});
		expect(stored).toMatchObject({
			language: 'zh',
			theme: 'dark',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'UTC'
		});

		// Restore defaults for any later tests sharing the worker server.
		await apiRequest(server, 'PUT', '/api/v1/auth/preferences', {
			language: 'en',
			theme: 'system',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
	});
});
