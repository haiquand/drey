import { describe, expect, it } from 'vitest';
// @ts-expect-error node builtins are available in the vitest runtime
import { readFileSync } from 'node:fs';
// @ts-expect-error node builtins are available in the vitest runtime
import { fileURLToPath } from 'node:url';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import layoutSource from '../src/routes/+layout.svelte?raw';
import setupPageSource from '../src/routes/setup/+page.svelte?raw';
import loginPageSource from '../src/routes/login/+page.svelte?raw';
import settingsPageSource from '../src/routes/settings/+page.svelte?raw';
import backupsListSource from '../src/routes/backups/+page.svelte?raw';
import backupDetailSource from '../src/routes/backups/[id]/+page.svelte?raw';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import {
	authErrorText,
	passwordStrengthKey,
	passwordStrengthScore,
	validateSetupForm
} from '../src/lib/auth-validation';
import { translate } from '../src/lib/i18n/index.svelte';

const appCss = readFileSync(fileURLToPath(new URL('../src/app.css', import.meta.url)), 'utf8');

describe('M6.1 shell, tokens and toast foundation', () => {
	it('renders a 240px sidebar with exactly the six approved nav items and no version', () => {
		expect(appShellSource).toContain('--sidebar-width: 240px');
		for (const href of ['/', '/backups', '/snapshots', '/sources', '/repositories', '/settings']) {
			expect(appShellSource).toContain(`href: '${href}'`);
		}
		for (const banned of ['/agents', '/jobs', '/hooks', '/runs', '/syncs']) {
			expect(appShellSource).not.toContain(`href: '${banned}'`);
		}
		expect(appShellSource).toContain("nav.groups.operations");
		expect(appShellSource).toContain("nav.groups.resources");
		expect(appShellSource).toContain("nav.groups.system");
		expect(appShellSource).not.toContain('version');
		expect(appShellSource).toContain('ChevronUpIcon');
		expect(appShellSource.match(/<DropdownMenu\.Item/g)?.length).toBe(1);
		expect(appShellSource).toContain("nav.logOut");
		expect(appShellSource).toContain('max-w-[1360px]');
		expect(appShellSource).toContain('rounded-full');
	});

	it('uses a full-viewport centered Toaster in the root layout', () => {
		expect(layoutSource).toContain('<Toaster position="top-center" />');
		expect(layoutSource).not.toContain('LoginGate');
		expect(layoutSource).toContain("path === '/setup' || path === '/login'");
	});

	it('styles semantic pill toasts with full 100vw centering', () => {
		expect(appCss).toContain("[data-sonner-toaster][data-x-position='center']");
		expect(appCss).toContain('width: 100vw !important');
		expect(appCss).toContain("data-type='success'");
		expect(appCss).toContain("data-type='warning'");
		expect(appCss).toContain("data-type='error'");
		expect(appCss).toContain('#ecfdf5');
		expect(appCss).toContain('#fffbeb');
		expect(appCss).toContain('#fff1f2');
		expect(appCss).toContain('border-radius: 9999px !important');
	});

	it('aligns the design tokens with DESIGN.md light/dark palette and fonts', () => {
		expect(appCss).toContain('--background: #fafafa');
		expect(appCss).toContain('--foreground: #09090b');
		expect(appCss).toContain('--card: #111113');
		expect(appCss).toContain('--border: #e4e4e7');
		expect(appCss).toContain('JetBrains Mono');
		expect(appCss).toContain("'Inter Variable'");
		expect(backupsListSource).toContain('tabular-nums');
	});
});

describe('Auth UI contracts', () => {
	it('renders full-viewport setup without the app shell and with strength/mismatch guards', () => {
		expect(setupPageSource).toContain('AuthCanvas');
		expect(setupPageSource).toContain('max-w-[420px]');
		expect(setupPageSource).toContain("auth.setup.badge");
		expect(setupPageSource).toContain('passwordStrengthScore');
		expect(setupPageSource).toContain("auth.setup.mismatch");
		expect(setupPageSource).toContain('auth.setup');
		expect(setupPageSource).toContain("goto('/login'");
		expect(setupPageSource).not.toContain('AppShell');
		expect(setupPageSource).not.toContain('Sidebar');
	});

	it('renders minimal login with inline rose alert, no signup links and setup redirect', () => {
		expect(loginPageSource).toContain('AuthCanvas');
		expect(loginPageSource).toContain('max-w-[400px]');
		expect(loginPageSource).toContain('auth.error');
		expect(loginPageSource).toContain('Alert.Root');
		expect(loginPageSource).toContain('auth.login');
		expect(loginPageSource).toContain("goto('/setup'");
		expect(loginPageSource.toLowerCase()).not.toContain('sign up');
		expect(loginPageSource).not.toContain('Create account');
		expect(loginPageSource).not.toContain('AppShell');
	});

	it('validates password strength and setup form fields', () => {
		expect(passwordStrengthScore('')).toBe(0);
		expect(passwordStrengthScore('abc')).toBe(1);
		expect(passwordStrengthScore('password')).toBe(1);
		expect(passwordStrengthScore('password1')).toBe(2);
		expect(passwordStrengthScore('Password1')).toBe(3);
		expect(passwordStrengthScore('Password1!')).toBe(4);
		expect(passwordStrengthKey(4)).toBe('auth.setup.strengthStrong');
		expect(passwordStrengthKey(1)).toBe('auth.setup.strengthWeak');

		expect(
			validateSetupForm({ username: '', password: 'short', confirmPassword: 'different' })
		).toEqual({
			usernameError: true,
			passwordError: true,
			confirmError: true,
			valid: false
		});
		expect(
			validateSetupForm({
				username: 'owner',
				password: 'drey-owner-123',
				confirmPassword: 'drey-owner-123'
			}).valid
		).toBe(true);
	});

	it('maps auth error codes to translated messages', () => {
		expect(authErrorText('auth.error.invalidCredentials', (key) => translate('en', key))).toBe(
			'Invalid username or password.'
		);
		expect(authErrorText('auth.error.invalidCredentials', (key) => translate('zh-CN', key))).toBe(
			'用户名或密码无效。'
		);
		expect(authErrorText('raw error', (key) => translate('en', key))).toBe('raw error');
		expect(authErrorText(null, (key) => translate('en', key))).toBe('');
	});

	it('exposes version, language and theme controls on the lightweight settings page', () => {
		expect(settingsPageSource).toContain('settings.system.version');
		expect(settingsPageSource).toContain('LanguageToggle');
		expect(settingsPageSource).toContain('ThemeToggle');
		expect(settingsPageSource).toContain('api.getState');
	});
});

describe('M6.1 Do-Not hard rules on new surfaces', () => {
	const sources = {
		appShellSource,
		backupsListSource,
		backupDetailSource,
		backupEditorSource,
		setupPageSource,
		loginPageSource,
		settingsPageSource
	};

	it('never uses the banned "Backup jobs" term or multi-user role badges', () => {
		for (const [name, source] of Object.entries(sources)) {
			expect(source.toLowerCase(), name).not.toContain('backup jobs');
			expect(source, name).not.toContain('Admin / User');
			expect(source, name).not.toContain('role badge');
		}
	});

	it('never renders database UUIDs or uses right-side Sheet drawers for backups', () => {
		expect(backupsListSource).not.toContain('{backup.id}');
		expect(backupDetailSource).not.toContain('{backup.id}');
		expect(backupEditorSource).not.toContain('{backup.id}');
		for (const source of [backupsListSource, backupDetailSource, backupEditorSource]) {
			expect(source).not.toContain('Sheet');
		}
	});

	it('never uses type=number bindings in the new forms', () => {
		for (const source of [backupEditorSource, setupPageSource, loginPageSource]) {
			expect(source).not.toContain('type="number"');
		}
		expect(backupEditorSource).toContain('inputmode="numeric"');
	});

	it('does not render top sticky headers with Save/Cancel on New/Config', () => {
		expect(backupEditorSource).not.toContain('sticky top-0');
		expect(backupEditorSource).not.toContain('sticky top-');
	});
});
