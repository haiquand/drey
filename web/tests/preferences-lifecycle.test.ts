import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import layoutSource from '../src/routes/+layout.svelte?raw';
import loginSource from '../src/routes/login/+page.svelte?raw';
import setupSource from '../src/routes/setup/+page.svelte?raw';
import authStoreSource from '../src/lib/auth.svelte.ts?raw';
import backupsPageSource from '../src/routes/backups/+page.svelte?raw';
import backupDetailSource from '../src/routes/backups/[id]/+page.svelte?raw';
import snapshotsPageSource from '../src/routes/snapshots/+page.svelte?raw';
import snapshotDetailSource from '../src/routes/snapshots/[repoId]/[snapId]/+page.svelte?raw';
import repositoriesPageSource from '../src/routes/repositories/+page.svelte?raw';
import repositoryDetailSource from '../src/routes/repositories/[id]/+page.svelte?raw';
import repositoryTokensSource from '../src/routes/repositories/RepositoryTokensCard.svelte?raw';
import runsTabSource from '../src/routes/activity/RunsTab.svelte?raw';
import jobsPageSource from '../src/routes/jobs/+page.svelte?raw';
import jobDetailSource from '../src/routes/jobs/[id]/+page.svelte?raw';
import approvalDialogSource from '../src/routes/jobs/runs/[id]/ApprovalDialog.svelte?raw';
import overviewPageSource from '../src/routes/+page.svelte?raw';
import agentsPageSource from '../src/routes/agents/+page.svelte?raw';
import hooksPageSource from '../src/routes/hooks/+page.svelte?raw';
import auditLogsSource from '../src/routes/activity/AuditLogsView.svelte?raw';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import pathsSource from '../src/lib/snapshots/paths.ts?raw';
import runsFlowSource from '../src/lib/runs/flow.ts?raw';
import jobsFlowSource from '../src/lib/jobs/flow.ts?raw';
import syncsFlowSource from '../src/lib/syncs/flow.ts?raw';
import { auth } from '../src/lib/auth.svelte';
import {
	PREFERENCES_STORAGE_KEY,
	PreferencesStore,
	defaultPreferences,
	detectBrowserTimezone,
	normalizePreferences,
	persistPreferences,
	preferences,
	readStoredPreferences,
	type PreferencesDocument
} from '../src/lib/preferences.svelte';
import { i18n } from '../src/lib/i18n/index.svelte';
import { theme } from '../src/lib/theme.svelte';
import { formatRunTime } from '../src/lib/runs/flow';
import { formatTimestamp as formatJobTimestamp } from '../src/lib/jobs/flow';
import { formatSyncTimestamp } from '../src/lib/syncs/flow';
import { formatSnapshotTime } from '../src/lib/snapshots/paths';

class MemoryStorage {
	private values = new Map<string, string>();
	getItem(key: string): string | null {
		return this.values.get(key) ?? null;
	}
	setItem(key: string, value: string): void {
		this.values.set(key, value);
	}
	removeItem(key: string): void {
		this.values.delete(key);
	}
	clear(): void {
		this.values.clear();
	}
}

function installStorage(): MemoryStorage {
	const storage = new MemoryStorage();
	vi.stubGlobal('window', {
		matchMedia: () => ({ matches: false, addEventListener: () => undefined })
	});
	vi.stubGlobal('localStorage', storage);
	return storage;
}

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

function prefs(overrides: Partial<PreferencesDocument> = {}): PreferencesDocument {
	return normalizePreferences({
		language: 'zh',
		theme: 'dark',
		time_display: 'absolute',
		time_format: '12h',
		timezone: 'Asia/Shanghai',
		...overrides
	});
}

describe('auth preference lifecycle', () => {
	beforeEach(() => {
		installStorage();
		i18n.setLocale('en', { persist: false });
		theme.setMode('light', { persist: false });
		preferences.resetUnauthenticated();
		preferences.setServerTimezone('');
		auth.authenticated = false;
		auth.username = '';
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		i18n.setLocale('en', { persist: false });
		theme.setMode('light', { persist: false });
		preferences.resetUnauthenticated();
		preferences.setServerTimezone('');
		auth.authenticated = false;
		auth.username = '';
	});

	it('clears the mirror on unauthenticated boot without overriding explicit auth toggles', () => {
		persistPreferences(prefs());
		i18n.setLocale('zh-CN');
		theme.setMode('dark');
		const store = new PreferencesStore();
		store.prefs = prefs();

		store.resetUnauthenticated();

		expect(localStorage.getItem(PREFERENCES_STORAGE_KEY)).toBeNull();
		expect(readStoredPreferences()).toBeNull();
		expect(store.prefs).toEqual(defaultPreferences());
		expect(store.loaded).toBe(false);
		expect(store.serverTimezone).toBe('');
		expect(i18n.locale).toBe('zh-CN');
		expect(theme.dark).toBe(true);
	});

	it('resets mirror and legacy toggle keys to browser/system defaults on logout/password change', () => {
		persistPreferences(prefs());
		i18n.setLocale('zh-CN');
		theme.setMode('dark');
		const store = new PreferencesStore();
		store.prefs = prefs();
		store.loaded = true;

		store.resetForSignedOut();

		expect(localStorage.getItem(PREFERENCES_STORAGE_KEY)).toBeNull();
		expect(localStorage.getItem('drey.locale')).toBeNull();
		expect(localStorage.getItem('drey.theme')).toBeNull();
		expect(store.prefs).toEqual(defaultPreferences());
		expect(store.loaded).toBe(false);
		expect(store.serverTimezone).toBe('');
		expect(i18n.locale).toBe('en');
		expect(theme.mode).toBe('system');
		expect(theme.dark).toBe(false);
	});

	it('detects setup preferences from browser/auth state instead of a stale mirror', () => {
		persistPreferences(prefs({ timezone: 'Pacific/Kiritimati' }));
		i18n.setLocale('en', { persist: false });
		theme.setMode('light', { persist: false });
		const store = new PreferencesStore();
		store.resetUnauthenticated();

		const initial = store.detectInitialPreferences();

		expect(initial.language).toBe('en');
		expect(initial.theme).toBe('light');
		expect(initial.timezone).toBe(detectBrowserTimezone());
		expect(initial.time_display).toBe('relative');
		expect(initial.time_format).toBe('24h');
	});

	it('applies the stored mirror first, then loads server preferences and default timezone', async () => {
		persistPreferences(
			prefs({ language: 'zh', theme: 'dark', time_display: 'relative', time_format: '24h', timezone: '' })
		);
		const store = new PreferencesStore();
		const prefsRequest = deferred<PreferencesDocument>();
		const stateRequest = deferred<{ default_timezone: string }>();
		const api = {
			getPreferences: vi.fn(() => prefsRequest.promise),
			updatePreferences: vi.fn(async () => store.prefs),
			getState: vi.fn(() => stateRequest.promise)
		};

		const activating = store.activate(api);
		expect(i18n.locale).toBe('zh-CN');
		expect(theme.dark).toBe(true);

		prefsRequest.resolve(
			prefs({ language: 'en', theme: 'dark', time_display: 'absolute', time_format: '12h', timezone: '' })
		);
		stateRequest.resolve({ default_timezone: 'Asia/Shanghai' });
		await activating;

		expect(store.prefs).toMatchObject({
			language: 'en',
			theme: 'dark',
			time_display: 'absolute',
			time_format: '12h',
			timezone: ''
		});
		expect(store.serverTimezone).toBe('Asia/Shanghai');
		expect(store.loaded).toBe(true);
		expect(i18n.locale).toBe('en');
		expect(theme.dark).toBe(true);
		expect(readStoredPreferences()).toMatchObject({
			time_display: 'absolute',
			time_format: '12h'
		});
		const formatted = store.formatTimestamp('2026-01-02T15:04:05Z', { absolute: true });
		expect(formatted).toContain('11:04');
		expect(formatted.toLowerCase()).toContain('pm');
	});

	it('hydrates the server default timezone for direct route entry', async () => {
		const store = new PreferencesStore();
		store.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'absolute',
			time_format: '24h',
			timezone: ''
		});
		await store.activate({
			getPreferences: vi.fn(async () => store.prefs),
			updatePreferences: vi.fn(async () => store.prefs),
			getState: vi.fn(async () => ({ default_timezone: 'Asia/Shanghai' }))
		});
		expect(store.serverTimezone).toBe('Asia/Shanghai');
		expect(store.formatTimestamp('2026-01-02T15:04:05Z')).toContain('23:04');
	});

	it('clears preference state and mirror when the auth session ends', async () => {
		const storage = installStorage();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
		persistPreferences(prefs());
		preferences.prefs = prefs();
		preferences.loaded = true;
		i18n.setLocale('zh-CN');
		theme.setMode('dark');
		auth.authenticated = true;
		auth.username = 'owner';
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(JSON.stringify({}), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					})
			)
		);

		await auth.logout();

		expect(auth.authenticated).toBe(false);
		expect(storage.getItem(PREFERENCES_STORAGE_KEY)).toBeNull();
		expect(preferences.prefs).toEqual(defaultPreferences());
		expect(preferences.loaded).toBe(false);
		expect(i18n.locale).toBe('en');
		expect(theme.mode).toBe('system');

		persistPreferences(prefs());
		preferences.prefs = prefs();
		preferences.loaded = true;
		i18n.setLocale('zh-CN');
		theme.setMode('dark');
		auth.authenticated = true;
		auth.clearSession();
		expect(auth.authenticated).toBe(false);
		expect(storage.getItem(PREFERENCES_STORAGE_KEY)).toBeNull();
		expect(preferences.prefs).toEqual(defaultPreferences());
		expect(i18n.locale).toBe('en');
		expect(theme.mode).toBe('system');
	});

	it('wires login, setup and layout to activate preferences and reset on sign-out', () => {
		expect(layoutSource).toContain('await preferences.activate(settingsApi)');
		expect(layoutSource).toContain('preferences.resetUnauthenticated()');
		expect(layoutSource).toContain('preferences.resetForSignedOut()');
		expect(layoutSource).not.toContain('preferences.init()');
		expect(layoutSource).toContain('authenticatedSession');
		expect(loginSource).toContain('await preferences.activate(settingsApi)');
		expect(setupSource).toContain('await preferences.activate(settingsApi)');
		expect(setupSource).toContain('preferences.detectInitialPreferences()');
		expect(authStoreSource).toContain('preferences.resetForSignedOut()');
	});
});

describe('time display preferences across primary screens', () => {
	afterEach(() => {
		preferences.prefs = defaultPreferences();
		preferences.setServerTimezone('');
	});

	it('routes Runs, Jobs, GitOps and Snapshot formatter helpers through preferences', () => {
		const value = '2026-01-02T15:04:05Z';
		preferences.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'absolute',
			time_format: '24h',
			timezone: 'UTC'
		});
		preferences.setServerTimezone('UTC');
		for (const format of [formatRunTime, formatJobTimestamp, formatSyncTimestamp, formatSnapshotTime]) {
			expect(format(value)).toContain('15:04');
		}

		preferences.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'Asia/Shanghai'
		});
		for (const format of [formatRunTime, formatJobTimestamp, formatSyncTimestamp, formatSnapshotTime]) {
			const formatted = format(value);
			expect(formatted).toContain('11:04');
			expect(formatted.toLowerCase()).toContain('pm');
		}

		preferences.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
		const later = new Date('2026-01-02T16:04:05Z');
		expect(formatRunTime(value, later)).toContain('ago');
		expect(formatJobTimestamp(value, later)).toContain('ago');
		expect(formatSyncTimestamp(value, later)).toContain('ago');
		expect(formatSnapshotTime('2020-01-01T00:00:00Z')).toContain('ago');
	});

	it('formats clocks and tooltips with the selected display timezone and format', () => {
		preferences.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'Asia/Shanghai'
		});
		preferences.setServerTimezone('UTC');
		expect(preferences.formatClock('2026-01-02T15:04:05Z')).toContain('11:04');
		const tooltip = preferences.formatTooltip('2026-01-02T15:04:05Z');
		expect(tooltip).toContain('Local:');
		expect(tooltip).toContain('UTC:');
		expect(tooltip).toContain('11:04');
		expect(tooltip).toContain('03:04');
		expect(tooltip).toContain('PM');
	});

	it('uses preferences on Backups, Snapshots, Repositories, Runs, Jobs, Overview, Agents, Hooks and Activity', () => {
		const directPreferencePages = [
			backupsPageSource,
			backupDetailSource,
			snapshotsPageSource,
			snapshotDetailSource,
			repositoriesPageSource,
			repositoryDetailSource,
			repositoryTokensSource,
			overviewPageSource,
			runsTabSource,
			agentsPageSource,
			hooksPageSource,
			auditLogsSource,
			approvalDialogSource,
			backupEditorSource
		];
		for (const source of directPreferencePages) {
			expect(source).toContain('preferences.');
			expect(source).not.toContain('new Intl.DateTimeFormat');
			expect(source).not.toContain('toLocaleString');
		}
		expect(runsTabSource).toContain('preferences.');
		for (const source of [runsFlowSource, jobsFlowSource, syncsFlowSource, pathsSource]) {
			expect(source).toContain('preferences.formatTimestamp');
		}
		expect(jobsPageSource).toContain('formatTimestamp');
		expect(jobDetailSource).toContain('formatTimestamp');
	});
});
