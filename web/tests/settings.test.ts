import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import settingsPageSource from '../src/routes/settings/+page.svelte?raw';
import preferencesTabSource from '../src/routes/settings/PreferencesTab.svelte?raw';
import systemTabSource from '../src/routes/settings/SystemTab.svelte?raw';
import notificationsTabSource from '../src/routes/settings/NotificationsTab.svelte?raw';
import accountTabSource from '../src/routes/settings/AccountTab.svelte?raw';
import credentialsTabSource from '../src/routes/settings/CredentialsTab.svelte?raw';
import setupPageSource from '../src/routes/setup/+page.svelte?raw';
import authStoreSource from '../src/lib/auth.svelte.ts?raw';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import type { NotificationSettings, SettingsApi } from '../src/lib/settings/client';
import {
	NOTIFICATION_PAYLOAD_PREVIEW,
	PROVIDER_TYPES,
	TOKEN_EXPIRY_OPTIONS,
	buildNotificationUpdate,
	buildProviderCreateRequest,
	buildProviderUpdateRequest,
	buildSystemUpdate,
	buildTokenCreateRequest,
	canDeleteProvider,
	canSendNotificationTest,
	clampConcurrency,
	describeSettingsError,
	emptyProviderForm,
	formatTokenExpiry,
	formatUptime,
	isSystemDraftDirty,
	mergeNotificationDraft,
	NotificationSaveCoordinator,
	isTokenExpired,
	isValidHttpUrl,
	nextProviderBaseUrl,
	notificationTestSummary,
	notificationUrlError,
	providerDefaultBaseUrl,
	providerToForm,
	shortCommit,
	systemDraftFromSettings,
	tokenMasked,
	validatePasswordChange,
	validateProviderForm,
	validateSopsAgeKey,
	validateSystemDraft,
	type NotificationSaveRequest
} from '../src/lib/settings/flow';
import {
	PREFERENCES_STORAGE_KEY,
	PreferencesStore,
	defaultPreferences,
	detectBrowserTimezone,
	formatPreferenceTimestamp,
	normalizePreferences,
	persistPreferences,
	preferencesLocale,
	readStoredPreferences,
	resolveEffectiveTimezone
} from '../src/lib/preferences.svelte';
import { i18n } from '../src/lib/i18n/index.svelte';
import { theme } from '../src/lib/theme.svelte';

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

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

describe('preferences normalization, mirroring and formatting', () => {
	beforeEach(() => {
		const storage = new MemoryStorage();
		vi.stubGlobal('window', {});
		vi.stubGlobal('localStorage', storage);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		i18n.setLocale('en');
		theme.setMode('light');
	});

	it('normalizes invalid values and defaults omitted fields', () => {
		expect(normalizePreferences({})).toEqual(defaultPreferences());
		expect(
			normalizePreferences({
				language: 'zh',
				theme: 'dark',
				time_display: 'absolute',
				time_format: '12h',
				timezone: ' Asia/Shanghai '
			})
		).toEqual({
			language: 'zh',
			theme: 'dark',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'Asia/Shanghai'
		});
		expect(
			normalizePreferences({
				language: 'fr',
				theme: 'blue',
				time_display: 'sometimes',
				time_format: '13h',
				timezone: 'Mars/Base'
			})
		).toEqual({
			language: 'system',
			theme: 'system',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
		expect(normalizePreferences('broken')).toEqual(defaultPreferences());
	});

	it('mirrors preferences to guarded localStorage storage', () => {
		const prefs = normalizePreferences({
			language: 'en',
			theme: 'dark',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'UTC'
		});
		persistPreferences(prefs);
		const stored = localStorage.getItem(PREFERENCES_STORAGE_KEY);
		expect(stored).toBeTruthy();
		expect(readStoredPreferences()).toEqual(prefs);
		localStorage.setItem(PREFERENCES_STORAGE_KEY, '{broken');
		expect(readStoredPreferences()).toBeNull();
	});

	it('formats timestamps with timezone, format and relative/absolute preferences', () => {
		const base = normalizePreferences({
			language: 'en',
			time_display: 'absolute',
			time_format: '24h',
			timezone: 'UTC'
		});
		const utc = formatPreferenceTimestamp(base, '2026-01-02T15:04:05Z', 'UTC');
		expect(utc).toContain('15:04');
		const twelve = formatPreferenceTimestamp(
			{ ...base, time_format: '12h' },
			'2026-01-02T15:04:05Z',
			'UTC'
		);
		expect(twelve).toContain('03:04');
		expect(twelve.toLowerCase()).toContain('pm');
		const shanghai = formatPreferenceTimestamp(
			{ ...base, timezone: 'Asia/Shanghai' },
			'2026-01-02T15:04:05Z',
			'UTC'
		);
		expect(shanghai).toContain('23:04');
		const relative = formatPreferenceTimestamp(
			{ ...base, time_display: 'relative' },
			'2026-01-02T03:00:00Z',
			'UTC',
			{ now: new Date('2026-01-02T03:05:00Z') }
		);
		expect(relative).toContain('ago');
		expect(resolveEffectiveTimezone({ ...base, timezone: '' }, 'Asia/Shanghai')).toBe(
			'Asia/Shanghai'
		);
		expect(resolveEffectiveTimezone(base, 'Asia/Shanghai')).toBe('UTC');
		expect(preferencesLocale({ ...base, language: 'zh' })).toBe('zh-CN');
		expect(detectBrowserTimezone()).toBeTruthy();
	});

	it('optimistically saves preferences, mirrors them and rolls back on failure', async () => {
		const store = new PreferencesStore();
		store.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
		const pending = deferred<ReturnType<typeof defaultPreferences>>();
		const api: Pick<SettingsApi, 'getPreferences' | 'updatePreferences'> = {
			getPreferences: vi.fn(async () => store.prefs),
			updatePreferences: vi.fn(() => pending.promise)
		};
		const saving = store.update(api as SettingsApi, { theme: 'dark' });
		expect(store.prefs.theme).toBe('dark');
		expect(JSON.parse(localStorage.getItem(PREFERENCES_STORAGE_KEY) ?? '{}').theme).toBe('dark');
		expect(api.updatePreferences).toHaveBeenCalledWith(
			expect.objectContaining({ language: 'en', theme: 'dark', timezone: '' })
		);
		pending.resolve(normalizePreferences({ ...store.prefs, timezone: 'UTC' }));
		await expect(saving).resolves.toEqual({ ok: true });
		expect(store.prefs.timezone).toBe('UTC');
		expect(JSON.parse(localStorage.getItem(PREFERENCES_STORAGE_KEY) ?? '{}').timezone).toBe('UTC');

		const failing = deferred<ReturnType<typeof defaultPreferences>>();
		api.updatePreferences = vi.fn(() => failing.promise);
		const rollback = store.update(api as SettingsApi, { theme: 'light' });
		expect(store.prefs.theme).toBe('light');
		failing.reject(new Error('preferences save failed'));
		await expect(rollback).resolves.toEqual({ ok: false, error: 'preferences save failed' });
		expect(store.prefs.theme).toBe('dark');
		expect(JSON.parse(localStorage.getItem(PREFERENCES_STORAGE_KEY) ?? '{}').theme).toBe('dark');
	});

	it('serializes and coalesces concurrent preference changes so the latest document is persisted', async () => {
		const store = new PreferencesStore();
		store.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
		const submitted: ReturnType<typeof defaultPreferences>[] = [];
		const resolvers: Array<(doc: ReturnType<typeof defaultPreferences>) => void> = [];
		const updatePreferences = vi.fn(
			(input: Parameters<SettingsApi['updatePreferences']>[0]) => {
				submitted.push(normalizePreferences(input));
				return new Promise<ReturnType<typeof defaultPreferences>>((resolve) => {
					resolvers.push(resolve);
				});
			}
		);
		const api: Pick<SettingsApi, 'getPreferences' | 'updatePreferences'> = {
			getPreferences: vi.fn(async () => store.prefs),
			updatePreferences
		};

		const first = store.update(api as SettingsApi, { language: 'zh' });
		const second = store.update(api as SettingsApi, { theme: 'dark' });
		const third = store.update(api as SettingsApi, { time_format: '12h' });
		expect(updatePreferences).toHaveBeenCalledTimes(1);
		expect(submitted[0]).toMatchObject({
			language: 'zh',
			theme: 'light',
			time_format: '24h'
		});
		expect(store.prefs).toMatchObject({
			language: 'zh',
			theme: 'dark',
			time_format: '12h'
		});

		resolvers[0](normalizePreferences(submitted[0]));
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(updatePreferences).toHaveBeenCalledTimes(2);
		expect(submitted[1]).toMatchObject({
			language: 'zh',
			theme: 'dark',
			time_format: '12h'
		});
		expect(store.saving).toBe(true);

		resolvers[1](normalizePreferences(submitted[1]));
		await expect(first).resolves.toEqual({ ok: true });
		await expect(second).resolves.toEqual({ ok: true });
		await expect(third).resolves.toEqual({ ok: true });
		expect(store.prefs).toMatchObject({
			language: 'zh',
			theme: 'dark',
			time_format: '12h'
		});
		expect(store.saving).toBe(false);
		expect(JSON.parse(localStorage.getItem(PREFERENCES_STORAGE_KEY) ?? '{}')).toMatchObject({
			language: 'zh',
			theme: 'dark',
			time_format: '12h'
		});
	});

	it('rolls back queued optimistic changes to the last persisted document when a save fails', async () => {
		const store = new PreferencesStore();
		store.prefs = normalizePreferences({
			language: 'en',
			theme: 'light',
			time_display: 'relative',
			time_format: '24h',
			timezone: ''
		});
		const submitted: ReturnType<typeof defaultPreferences>[] = [];
		const pending = [deferred<ReturnType<typeof defaultPreferences>>(), deferred<ReturnType<typeof defaultPreferences>>()];
		const updatePreferences = vi.fn(
			(input: Parameters<SettingsApi['updatePreferences']>[0]) => {
				submitted.push(normalizePreferences(input));
				return pending[submitted.length - 1].promise;
			}
		);
		const api: Pick<SettingsApi, 'getPreferences' | 'updatePreferences'> = {
			getPreferences: vi.fn(async () => store.prefs),
			updatePreferences
		};

		const first = store.update(api as SettingsApi, { language: 'zh' });
		const second = store.update(api as SettingsApi, { theme: 'dark' });
		expect(updatePreferences).toHaveBeenCalledTimes(1);
		pending[0].resolve(normalizePreferences(submitted[0]));
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(updatePreferences).toHaveBeenCalledTimes(2);
		expect(submitted[1]).toMatchObject({ language: 'zh', theme: 'dark' });

		pending[1].reject(new Error('queued save failed'));
		await expect(first).resolves.toEqual({ ok: true });
		await expect(second).resolves.toEqual({
			ok: false,
			error: 'queued save failed'
		});
		expect(store.prefs).toMatchObject({ language: 'zh', theme: 'light' });
		expect(JSON.parse(localStorage.getItem(PREFERENCES_STORAGE_KEY) ?? '{}')).toMatchObject({
			language: 'zh',
			theme: 'light'
		});
		expect(store.saving).toBe(false);
	});

	it('loads preferences from the backend and applies language and theme', async () => {
		const store = new PreferencesStore();
		const doc = normalizePreferences({
			language: 'zh',
			theme: 'dark',
			time_display: 'absolute',
			time_format: '12h',
			timezone: 'Asia/Shanghai'
		});
		await store.load({
			getPreferences: vi.fn(async () => doc),
			updatePreferences: vi.fn(async () => doc)
		});
		expect(store.prefs).toEqual(doc);
		expect(store.loaded).toBe(true);
		expect(i18n.locale).toBe('zh-CN');
		expect(theme.dark).toBe(true);
	});

	it('detects setup preferences and wires them into setup submission', () => {
		const store = new PreferencesStore();
		store.resetUnauthenticated();
		const initial = store.detectInitialPreferences();
		expect(initial.timezone).toBeTruthy();
		expect(['zh', 'en']).toContain(initial.language);
		expect(['light', 'dark']).toContain(initial.theme);
		expect(initial.time_display).toBe('relative');
		expect(initial.time_format).toBe('24h');
		expect(setupPageSource).toContain('preferences.detectInitialPreferences()');
		expect(authStoreSource).toContain('if (preferences) body.preferences = preferences;');
	});
});

describe('notifications settings flow', () => {
	it('omits secret to preserve, sends empty string to clear and value to replace', () => {
		const preserve = buildNotificationUpdate({ enabled: true, url: 'https://hooks.example/x' });
		expect(preserve).toEqual({
			enabled: true,
			url: 'https://hooks.example/x',
			events: ['on_error']
		});
		expect('secret' in preserve).toBe(false);

		const clear = buildNotificationUpdate({
			enabled: false,
			url: ' https://hooks.example/x ',
			secretAction: { type: 'clear' }
		});
		expect(clear.secret).toBe('');
		expect(clear.url).toBe('https://hooks.example/x');

		const replace = buildNotificationUpdate({
			enabled: true,
			url: 'https://hooks.example/x',
			events: ['on_error'],
			secretAction: { type: 'replace', value: 'secret-value' }
		});
		expect(replace.secret).toBe('secret-value');
	});

	it('validates URLs and gates the test action', () => {
		expect(isValidHttpUrl('https://hooks.example.com/a')).toBe(true);
		expect(isValidHttpUrl('http://127.0.0.1:8080/hook')).toBe(true);
		expect(isValidHttpUrl('ftp://hooks.example.com')).toBe(false);
		expect(isValidHttpUrl('https://user:pass@hooks.example.com')).toBe(false);
		expect(isValidHttpUrl('not a url')).toBe(false);
		expect(notificationUrlError('', true)).toBe('required');
		expect(notificationUrlError('', false)).toBeNull();
		expect(notificationUrlError('ftp://x', true)).toBe('invalid');
		expect(
			canSendNotificationTest({
				enabled: true,
				url: 'https://hooks.example.com',
				has_secret: false,
				events: ['on_error']
			})
		).toBe(true);
		expect(
			canSendNotificationTest({
				enabled: false,
				url: 'https://hooks.example.com',
				has_secret: false,
				events: ['on_error']
			})
		).toBe(false);
	});

	it('summarizes test results and exposes the backend payload shape', () => {
		expect(
			notificationTestSummary({ ok: true, status_code: 200, duration_ms: 128 })
		).toBe('OK · HTTP 200 · 128 ms');
		expect(
			notificationTestSummary({
				ok: false,
				status_code: 500,
				duration_ms: 42,
				error: 'delivery failed'
			})
		).toContain('delivery failed');
		const payload = JSON.parse(NOTIFICATION_PAYLOAD_PREVIEW) as Record<string, unknown>;
		for (const key of [
			'event',
			'status',
			'backup',
			'job',
			'repository',
			'source',
			'error',
			'at'
		]) {
			expect(payload).toHaveProperty(key);
		}
	});
});

describe('system settings flow', () => {
	it('tracks dirty state, validates fields and respects the ENV concurrency lock', () => {
		const saved = {
			max_concurrent_backups: 4,
			default_overlap: 'skip',
			max_concurrent_backups_env_locked: false,
			default_overlap_changed: false
		};
		const draft = systemDraftFromSettings(saved);
		expect(isSystemDraftDirty(draft, saved)).toBe(false);
		expect(isSystemDraftDirty({ ...draft, defaultOverlap: 'queue' }, saved)).toBe(true);
		expect(validateSystemDraft({ maxConcurrentBackups: 0, defaultOverlap: 'skip' })).toBe(
			'settings.system.errors.concurrency'
		);
		expect(validateSystemDraft({ maxConcurrentBackups: 17, defaultOverlap: 'skip' })).toBe(
			'settings.system.errors.concurrency'
		);
		expect(validateSystemDraft({ maxConcurrentBackups: 4, defaultOverlap: 'queue' })).toBeNull();
		expect(buildSystemUpdate({ maxConcurrentBackups: 8, defaultOverlap: 'queue' }, saved, false)).toEqual({
			max_concurrent_backups: 8,
			default_overlap: 'queue'
		});
		expect(buildSystemUpdate({ maxConcurrentBackups: 8, defaultOverlap: 'queue' }, saved, true)).toEqual({
			default_overlap: 'queue'
		});
		expect(buildSystemUpdate({ maxConcurrentBackups: 8, defaultOverlap: 'queue' }, saved, true)).not.toHaveProperty(
			'max_concurrent_backups'
		);
		expect(clampConcurrency(0)).toBe(1);
		expect(clampConcurrency(99)).toBe(16);
		expect(formatUptime(14 * 86400 + 6 * 3600)).toBe('14d 6h');
		expect(formatUptime(3 * 3600 + 12 * 60)).toBe('3h 12m');
		expect(formatUptime(42 * 60)).toBe('42m');
		expect(formatUptime(9)).toBe('9s');
		expect(shortCommit('abcdef123456')).toBe('abcdef1');
		expect(shortCommit('')).toBe('dev');
	});
});

describe('notifications concurrent save coordination', () => {
	function updated(enabled: boolean, url: string): NotificationSettings {
		return { enabled, url, has_secret: false, events: ['on_error'] };
	}

	it('preserves URL edits typed during an in-flight toggle PUT and flushes a queued save', async () => {
		const sends: NotificationSaveRequest[] = [];
		const resolvers: Array<(value: NotificationSettings) => void> = [];
		const send = vi.fn(
			(request: NotificationSaveRequest) =>
				new Promise<NotificationSettings>((resolve) => {
					sends.push(request);
					resolvers.push(resolve);
				})
		);
		const draft = { enabled: false, url: 'https://hooks.example/a' };
		const coordinator = new NotificationSaveCoordinator();
		coordinator.setPersisted({ ...draft });
		const onUpdate = (
			_response: NotificationSettings,
			next: { enabled: boolean; url: string }
		) => {
			draft.enabled = next.enabled;
			draft.url = next.url;
		};

		// Toggle starts a PUT with the old URL snapshot.
		draft.enabled = true;
		const first = coordinator.save(() => ({ ...draft }), onUpdate, send);
		expect(sends).toHaveLength(1);
		expect(sends[0].draft).toEqual({ enabled: true, url: 'https://hooks.example/a' });

		// User edits the URL and blurs while the first PUT is still in flight.
		draft.url = 'https://hooks.example/b';
		const queued = coordinator.save(() => ({ ...draft }), onUpdate, send);
		expect(sends).toHaveLength(1);

		// First response must not overwrite the typed URL, then the queued save flushes it.
		resolvers[0](updated(true, 'https://hooks.example/a'));
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(draft.url).toBe('https://hooks.example/b');
		expect(sends).toHaveLength(2);
		expect(sends[1].draft).toEqual({ enabled: true, url: 'https://hooks.example/b' });

		resolvers[1](updated(true, 'https://hooks.example/b'));
		await expect(first).resolves.toBe(true);
		await expect(queued).resolves.toBe(true);
		expect(draft).toEqual({ enabled: true, url: 'https://hooks.example/b' });
		expect(coordinator.busy).toBe(false);
	});

	it('flushes a blur/change event received during an in-flight URL save', async () => {
		const sends: NotificationSaveRequest[] = [];
		const resolvers: Array<(value: NotificationSettings) => void> = [];
		const send = vi.fn(
			(request: NotificationSaveRequest) =>
				new Promise<NotificationSettings>((resolve) => {
					sends.push(request);
					resolvers.push(resolve);
				})
		);
		const draft = { enabled: true, url: 'https://hooks.example/a' };
		const coordinator = new NotificationSaveCoordinator();
		coordinator.setPersisted({ ...draft });
		const onUpdate = (
			_response: NotificationSettings,
			next: { enabled: boolean; url: string }
		) => {
			draft.enabled = next.enabled;
			draft.url = next.url;
		};

		const first = coordinator.save(() => ({ ...draft }), onUpdate, send);
		draft.url = 'https://hooks.example/b';
		const blurred = coordinator.save(() => ({ ...draft }), onUpdate, send);
		resolvers[0](updated(true, 'https://hooks.example/a'));
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(sends).toHaveLength(2);
		expect(sends[1].draft.url).toBe('https://hooks.example/b');
		resolvers[1](updated(true, 'https://hooks.example/b'));
		await expect(first).resolves.toBe(true);
		await expect(blurred).resolves.toBe(true);
		expect(draft.url).toBe('https://hooks.example/b');
		expect(coordinator.isDraftPersisted(draft)).toBe(true);
	});

	it('merges response fields only when the draft has not changed since submission', () => {
		expect(
			mergeNotificationDraft(
				{ enabled: true, url: 'https://hooks.example/b' },
				{ enabled: true, url: 'https://hooks.example/a' },
				{ enabled: true, url: 'https://hooks.example/a' }
			)
		).toEqual({ enabled: true, url: 'https://hooks.example/b' });
		expect(
			mergeNotificationDraft(
				{ enabled: false, url: 'https://hooks.example/a' },
				{ enabled: true, url: 'https://hooks.example/a' },
				{ enabled: true, url: 'https://hooks.example/a' }
			)
		).toEqual({ enabled: false, url: 'https://hooks.example/a' });
		expect(notificationsTabSource).toContain('NotificationSaveCoordinator');
		expect(notificationsTabSource).toContain('isDraftPersisted');
		expect(notificationsTabSource).not.toContain('if (saving) return;');
	});
});

describe('system settings tab switch guard', () => {
	it('prompts Save/Discard/Keep editing when leaving a dirty System tab', () => {
		expect(settingsPageSource).toContain('systemDirty');
		expect(settingsPageSource).toContain('tabSwitchOpen');
		expect(settingsPageSource).toContain('saveAndSwitchTab');
		expect(settingsPageSource).toContain('discardAndSwitchTab');
		expect(settingsPageSource).toContain('keepEditingTab');
		expect(settingsPageSource).toContain('await systemActions.save()');
		expect(settingsPageSource).toContain('systemActions?.discard()');
		expect(systemTabSource).toContain('onDirtyChange');
		expect(systemTabSource).toContain('registerActions');
		expect(systemTabSource).toContain('type SystemTabActions');
	});
});

describe('account password and token flow', () => {
	it('validates password change fields and error codes', () => {
		expect(validatePasswordChange({ current: '', next: '', confirm: '' })).toEqual({
			current: 'settings.account.password.errors.currentRequired',
			next: 'settings.account.password.errors.newRequired',
			confirm: 'settings.account.password.errors.confirmRequired',
			valid: false
		});
		expect(
			validatePasswordChange({ current: 'old-password', next: 'short', confirm: 'short' }).next
		).toBe('settings.account.password.errors.tooShort');
		expect(
			validatePasswordChange({
				current: 'same-password',
				next: 'same-password',
				confirm: 'same-password'
			}).next
		).toBe('settings.account.password.errors.sameAsCurrent');
		expect(
			validatePasswordChange({
				current: 'old-password',
				next: 'new-password-123',
				confirm: 'different'
			}).confirm
		).toBe('settings.account.password.errors.mismatch');
		expect(
			validatePasswordChange({
				current: 'old-password',
				next: 'new-password-123',
				confirm: 'new-password-123'
			}).valid
		).toBe(true);
		expect(accountTabSource).toContain('passwordStrengthScore');
		expect(accountTabSource).toContain('grid-cols-4');
	});

	it('builds PAT create requests with expiry choices and formats masked/expired state', () => {
		expect(TOKEN_EXPIRY_OPTIONS.map((option) => option.value)).toEqual(['never', '90', '1y']);
		expect(buildTokenCreateRequest(' ci ', 'never')).toEqual({ name: 'ci' });
		expect(buildTokenCreateRequest('ci', 'never')).not.toHaveProperty('expires_in_days');
		expect(buildTokenCreateRequest('ci', '90')).toEqual({ name: 'ci', expires_in_days: 90 });
		expect(buildTokenCreateRequest('ci', '1y')).toEqual({ name: 'ci', expires_in_days: 365 });
		expect(tokenMasked({ masked: 'drey_pat_••••abcd' })).toBe('drey_pat_••••abcd');
		expect(tokenMasked({ masked: '' })).toBe('drey_pat_••••');
		const now = new Date('2026-01-02T00:00:00Z');
		expect(isTokenExpired({ expires_at: '2026-01-01T00:00:00Z' }, now)).toBe(true);
		expect(isTokenExpired({ expires_at: '2026-02-01T00:00:00Z' }, now)).toBe(false);
		expect(isTokenExpired({}, now)).toBe(false);
		expect(formatTokenExpiry({}, now)).toBe('never');
		expect(formatTokenExpiry({ expires_at: '2026-01-01T00:00:00Z' }, now)).toBe('expired');
		expect(formatTokenExpiry({ expires_at: '2026-01-12T00:00:00Z' }, now)).toBe('10d');
	});
});

describe('credentials providers and SOPS flow', () => {
	it('autofills provider defaults only when the base URL was not customized', () => {
		expect(PROVIDER_TYPES).toEqual(['github', 'gitea', 'forgejo', 'gitlab', 'generic']);
		expect(providerDefaultBaseUrl('github')).toBe('https://github.com');
		expect(providerDefaultBaseUrl('gitlab')).toBe('https://gitlab.com');
		expect(providerDefaultBaseUrl('gitea')).toBe('');
		const form = emptyProviderForm('github');
		expect(form.baseUrl).toBe('https://github.com');
		expect(nextProviderBaseUrl('github', 'gitlab', 'https://github.com', false)).toBe(
			'https://gitlab.com'
		);
		expect(nextProviderBaseUrl('github', 'gitlab', 'https://github.com', true)).toBe(
			'https://github.com'
		);
		expect(nextProviderBaseUrl('github', 'gitea', 'https://git.example.com', false)).toBe(
			'https://git.example.com'
		);
		expect(nextProviderBaseUrl('github', 'gitea', 'https://github.com', false)).toBe('');
	});

	it('validates provider forms, preserves blank edit secrets and disables referenced deletes', () => {
		const base = emptyProviderForm('github');
		expect(validateProviderForm({ ...base, name: '' }, 'create')).toBe(
			'settings.credentials.providers.errors.nameRequired'
		);
		expect(validateProviderForm({ ...base, name: 'gh', baseUrl: '' }, 'create')).toBe(
			'settings.credentials.providers.errors.urlRequired'
		);
		expect(validateProviderForm({ ...base, name: 'gh', baseUrl: 'ftp://x' }, 'create')).toBe(
			'settings.credentials.providers.errors.urlInvalid'
		);
		expect(
			validateProviderForm({ ...base, name: 'gh', baseUrl: 'https://github.com', authSecret: '' }, 'create')
		).toBe('settings.credentials.providers.errors.secretRequired');
		expect(
			validateProviderForm({ ...base, name: 'gh', baseUrl: 'https://github.com', authSecret: '' }, 'edit')
		).toBeNull();

		const create = buildProviderCreateRequest({
			...base,
			name: ' gh-main ',
			providerType: 'github',
			baseUrl: 'https://github.com/',
			authSecret: ' ghp_secret '
		});
		expect(create).toEqual({
			name: 'gh-main',
			provider_type: 'github',
			base_url: 'https://github.com',
			auth_type: 'token',
			auth_secret: 'ghp_secret'
		});
		expect(create).not.toHaveProperty('username');

		const update = buildProviderUpdateRequest(
			{
				...base,
				name: 'gh-main',
				providerType: 'github',
				baseUrl: 'https://github.com',
				authSecret: ''
			},
			{ auth_type: 'token', has_auth_secret: true }
		);
		expect(update).toEqual({
			name: 'gh-main',
			provider_type: 'github',
			base_url: 'https://github.com',
			auth_type: 'token'
		});
		expect(update).not.toHaveProperty('auth_secret');
		const provider = {
			id: 'p1',
			name: 'gh',
			provider_type: 'github',
			base_url: 'https://github.com',
			auth_type: 'token',
			has_auth_secret: true,
			used_by_count: 2,
			created_at: '2026-01-02T03:04:05Z',
			updated_at: '2026-01-02T03:04:05Z'
		};
		expect(canDeleteProvider(provider)).toBe(false);
		expect(canDeleteProvider({ ...provider, used_by_count: 0 })).toBe(true);
		expect(providerToForm(provider)).toMatchObject({
			id: 'p1',
			name: 'gh',
			providerType: 'github',
			baseUrl: 'https://github.com',
			authSecret: ''
		});
	});

	it('validates SOPS age private keys and surfaces server errors', () => {
		expect(validateSopsAgeKey('AGE-SECRET-KEY-1-ABC123')).toEqual({
			ok: true,
			value: 'AGE-SECRET-KEY-1-ABC123'
		});
		expect(validateSopsAgeKey('  AGE-SECRET-KEY-1-ABC123  ')).toEqual({
			ok: true,
			value: 'AGE-SECRET-KEY-1-ABC123'
		});
		expect(validateSopsAgeKey('')).toEqual({ ok: false, code: 'empty' });
		expect(validateSopsAgeKey('AGE-PLUGIN-1-X')).toEqual({ ok: false, code: 'prefix' });
		expect(validateSopsAgeKey('AGE-SECRET-KEY-1-A\nB')).toEqual({ ok: false, code: 'multiline' });
		expect(validateSopsAgeKey('AGE-SECRET-KEY-1-A B')).toEqual({ ok: false, code: 'multiline' });
		expect(validateSopsAgeKey(`AGE-SECRET-KEY-1-${'A'.repeat(5000)}`)).toEqual({
			ok: false,
			code: 'tooLong'
		});
		expect(describeSettingsError(new Error('env locked'))).toBe('env locked');
	});
});

describe('settings typed API adapter', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
	});

	it('sends notification updates with omitted secret and surfaces HTTP errors', async () => {
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) =>
				new Response(
					JSON.stringify({
						enabled: true,
						url: 'https://hooks.example.com',
						has_secret: false,
						events: ['on_error']
					}),
					{ status: 200, headers: { 'content-type': 'application/json' } }
				)
		);
		vi.stubGlobal('fetch', fetchMock);
		const { createSettingsApi } = await import('../src/lib/settings/client');
		const api = createSettingsApi();
		const result = await api.updateNotificationSettings({
			enabled: true,
			url: 'https://hooks.example.com',
			events: ['on_error']
		});
		expect(result.enabled).toBe(true);
		const request = fetchMock.mock.calls[0]?.[0] as Request;
		expect(request.method).toBe('PUT');
		expect(new URL(request.url).pathname).toBe('/api/v1/settings/notifications');
		expect(request.credentials).toBe('include');
		const body = JSON.parse(await request.clone().text()) as Record<string, unknown>;
		expect(body).toEqual({
			enabled: true,
			url: 'https://hooks.example.com',
			events: ['on_error']
		});
		expect('secret' in body).toBe(false);

		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(JSON.stringify({ detail: 'locked by DREY_MAX_CONCURRENT_BACKUPS' }), {
						status: 409,
						headers: { 'content-type': 'application/problem+json' }
					})
			)
		);
		await expect(api.updateSystemSettings({ max_concurrent_backups: 5 })).rejects.toMatchObject({
			status: 409,
			message: 'locked by DREY_MAX_CONCURRENT_BACKUPS'
		});
	});

	it('wires the credentials and account endpoints', async () => {
		const requests: Request[] = [];
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = new Request(input, init);
				requests.push(request);
				const url = new URL(request.url);
				if (url.pathname === '/api/v1/settings/sops-key') {
					if (request.method === 'DELETE') return new Response(null, { status: 204 });
					return new Response(
						JSON.stringify({ configured: true, source: 'stored', updated_at: '2026-01-02T03:04:05Z' }),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					);
				}
				if (url.pathname === '/api/v1/git-providers' && request.method === 'GET') {
					return new Response(JSON.stringify({ providers: [] }), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				if (url.pathname === '/api/v1/auth/tokens' && request.method === 'GET') {
					return new Response(JSON.stringify({ tokens: [] }), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				if (url.pathname === '/api/v1/auth/password') {
					return new Response(JSON.stringify({}), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				return new Response(null, { status: 404 });
			})
		);
		const { createSettingsApi } = await import('../src/lib/settings/client');
		const api = createSettingsApi();
		await api.updateSopsKeySettings('AGE-SECRET-KEY-1-X');
		await api.deleteSopsKeySettings();
		await expect(api.listGitProviders()).resolves.toEqual([]);
		await expect(api.listOwnerTokens()).resolves.toEqual([]);
		await api.changePassword({ current_password: 'old', new_password: 'new-password' });
		const paths = requests.map((request) => `${request.method} ${new URL(request.url).pathname}`);
		expect(paths).toEqual([
			'PUT /api/v1/settings/sops-key',
			'DELETE /api/v1/settings/sops-key',
			'GET /api/v1/git-providers',
			'GET /api/v1/auth/tokens',
			'POST /api/v1/auth/password'
		]);
		expect(JSON.parse(await requests[0].clone().text())).toEqual({
			private_key: 'AGE-SECRET-KEY-1-X'
		});
	});
});

describe('settings UI source contracts', () => {
	it('renders five segmented tabs and reuses prototype geometry/components', () => {
		for (const tab of ['preferences', 'system', 'notifications', 'account', 'credentials']) {
			expect(settingsPageSource).toContain(`'${tab}'`);
		}
		expect(settingsPageSource).toContain('role="tablist"');
		expect(preferencesTabSource).toContain('rounded-full');
		expect(preferencesTabSource).not.toContain('type="number"');
		expect(systemTabSource).toContain('rounded-full');
		expect(notificationsTabSource).toContain('NOTIFICATION_PAYLOAD_PREVIEW');
		expect(notificationsTabSource).toContain('type={showSecret ? \'text\' : \'password\'}');
		expect(notificationsTabSource).toContain('AlertDialog.Root');
		expect(accountTabSource).toContain('LogoutConfirmDialog');
		expect(accountTabSource).not.toContain('Owner badge');
		expect(credentialsTabSource).toContain('Tooltip.Root');
		expect(credentialsTabSource).toContain('sops_enabled');
		expect(credentialsTabSource).not.toContain('fieldUsername');
		expect(credentialsTabSource).not.toContain('HTTP Basic');
		expect(appShellSource).toContain('LogoutConfirmDialog');
	});

	it('never displays UUIDs or role badges in the new settings screens', () => {
		const sources = [
			settingsPageSource,
			preferencesTabSource,
			systemTabSource,
			notificationsTabSource,
			accountTabSource,
			credentialsTabSource
		];
		for (const source of sources) {
			expect(source).not.toContain('{token.id}');
			expect(source).not.toContain('{provider.id}');
			expect(source).not.toContain('{sync.id}');
			expect(source).not.toContain('Admin / User');
		}
	});
});
