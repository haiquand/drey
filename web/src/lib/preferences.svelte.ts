import type { components } from '$lib/api/schema';
import { i18n, type Locale } from '$lib/i18n/index.svelte';
import { theme } from '$lib/theme.svelte';
import { isValidTimezone } from '$lib/schedule';
import { formatRelativeTime } from '$lib/backups/v3/format';

export type PreferencesDocument = components['schemas']['PreferencesDocument'];
export type PreferencesRequest = components['schemas']['PreferencesRequest'];

export type LanguagePreference = 'zh' | 'en' | 'system';
export type ThemePreference = 'light' | 'dark' | 'system';
export type TimeDisplayPreference = 'relative' | 'absolute';
export type TimeFormatPreference = '24h' | '12h';

export const PREFERENCES_STORAGE_KEY = 'drey.preferences';

export interface PreferencesApi {
	getPreferences(): Promise<PreferencesDocument>;
	updatePreferences(input: PreferencesRequest): Promise<PreferencesDocument>;
}

export interface PreferencesStateApi {
	getState(): Promise<{ default_timezone: string }>;
}

export interface PreferencesBootstrapApi extends PreferencesApi, PreferencesStateApi {}

export interface PreferencesUpdateResult {
	ok: boolean;
	error?: string;
}

export function defaultPreferences(): PreferencesDocument {
	return {
		language: 'system',
		theme: 'system',
		time_display: 'relative',
		time_format: '24h',
		timezone: ''
	};
}

export function isLanguagePreference(value: unknown): value is LanguagePreference {
	return value === 'zh' || value === 'en' || value === 'system';
}

export function isThemePreference(value: unknown): value is ThemePreference {
	return value === 'light' || value === 'dark' || value === 'system';
}

export function isTimeDisplayPreference(value: unknown): value is TimeDisplayPreference {
	return value === 'relative' || value === 'absolute';
}

export function isTimeFormatPreference(value: unknown): value is TimeFormatPreference {
	return value === '24h' || value === '12h';
}

export function normalizePreferences(input: unknown): PreferencesDocument {
	const raw = input && typeof input === 'object' ? (input as Record<string, unknown>) : {};
	const language = raw.language;
	const themeValue = raw.theme;
	const timeDisplay = raw.time_display;
	const timeFormat = raw.time_format;
	let timezone = typeof raw.timezone === 'string' ? raw.timezone.trim() : '';
	if (timezone && !isValidTimezone(timezone)) timezone = '';
	return {
		language: isLanguagePreference(language) ? language : 'system',
		theme: isThemePreference(themeValue) ? themeValue : 'system',
		time_display: isTimeDisplayPreference(timeDisplay) ? timeDisplay : 'relative',
		time_format: isTimeFormatPreference(timeFormat) ? timeFormat : '24h',
		timezone
	};
}

export function detectBrowserLanguage(): 'zh' | 'en' {
	try {
		if (typeof navigator === 'undefined') return 'en';
		const languages =
			Array.isArray(navigator.languages) && navigator.languages.length > 0
				? navigator.languages
				: [navigator.language];
		for (const language of languages) {
			if (typeof language === 'string' && language.toLowerCase().startsWith('zh')) return 'zh';
		}
	} catch {
		// Restricted environments may throw on navigator access; fall back to English.
	}
	return 'en';
}

export function detectBrowserTimezone(): string {
	try {
		const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone ?? '';
		const trimmed = timezone.trim();
		return trimmed && isValidTimezone(trimmed) ? trimmed : 'UTC';
	} catch {
		return 'UTC';
	}
}

export function preferencesLocale(prefs: PreferencesDocument): Locale {
	if (prefs.language === 'zh') return 'zh-CN';
	if (prefs.language === 'en') return 'en';
	return detectBrowserLanguage() === 'zh' ? 'zh-CN' : 'en';
}

export function resolveEffectiveTimezone(
	prefs: PreferencesDocument,
	serverTimezone = ''
): string {
	const chosen = (prefs.timezone || '').trim();
	if (chosen && isValidTimezone(chosen)) return chosen;
	const server = (serverTimezone || '').trim();
	if (server && server !== 'Local' && isValidTimezone(server)) return server;
	return '';
}

export function readStoredPreferences(): PreferencesDocument | null {
	try {
		if (typeof window === 'undefined' || typeof localStorage === 'undefined') return null;
		const raw = localStorage.getItem(PREFERENCES_STORAGE_KEY);
		if (!raw) return null;
		const parsed: unknown = JSON.parse(raw);
		if (!parsed || typeof parsed !== 'object') return null;
		return normalizePreferences(parsed);
	} catch {
		// Storage/JSON access is best-effort and can be denied or corrupted.
		return null;
	}
}

export function persistPreferences(prefs: PreferencesDocument): void {
	try {
		if (typeof window === 'undefined' || typeof localStorage === 'undefined') return;
		localStorage.setItem(PREFERENCES_STORAGE_KEY, JSON.stringify(normalizePreferences(prefs)));
	} catch {
		// Persisting the mirror is best-effort; never break the UI for it.
	}
}

export function clearStoredPreferences(): void {
	try {
		if (typeof window === 'undefined' || typeof localStorage === 'undefined') return;
		localStorage.removeItem(PREFERENCES_STORAGE_KEY);
	} catch {
		// Clearing the mirror is best-effort; never break auth transitions for it.
	}
}

export interface FormatPreferenceOptions {
	now?: Date;
	absolute?: boolean;
	includeSeconds?: boolean;
}

export function formatPreferenceTimestamp(
	prefs: PreferencesDocument,
	value: string | number | Date | null | undefined,
	serverTimezone = '',
	options: FormatPreferenceOptions = {}
): string {
	if (value === null || value === undefined || value === '') return '—';
	const date = value instanceof Date ? value : new Date(value);
	if (Number.isNaN(date.getTime())) return typeof value === 'string' ? value : '—';
	const locale = preferencesLocale(prefs);
	if (prefs.time_display === 'relative' && !options.absolute) {
		return formatRelativeTime(date, options.now ?? new Date(), locale);
	}
	const timeZone = resolveEffectiveTimezone(prefs, serverTimezone) || undefined;
	try {
		return new Intl.DateTimeFormat(locale, {
			year: 'numeric',
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			...(options.includeSeconds ? { second: '2-digit' } : {}),
			hour12: prefs.time_format === '12h',
			timeZone
		}).format(date);
	} catch {
		return date.toISOString();
	}
}

function failureMessage(error: unknown): string {
	if (typeof error === 'string' && error.trim()) return error;
	if (error instanceof Error && error.message.trim()) return error.message;
	return 'Could not save preferences.';
}

export class PreferencesStore {
	prefs = $state<PreferencesDocument>(defaultPreferences());
	serverTimezone = $state('');
	loaded = $state(false);
	loading = $state(false);
	saving = $state(false);
	private generation = 0;
	private activeLoad: Promise<void> | null = null;
	private saveActive = false;
	private saveEpoch = 0;
	private activeWaiters: Array<(result: PreferencesUpdateResult) => void> = [];
	private queuedWaiters: Array<(result: PreferencesUpdateResult) => void> = [];
	private queuedSave = false;
	private lastPersistedPrefs: PreferencesDocument | null = null;

	/** Clear the account mirror/state without touching explicit auth-page toggles. */
	resetUnauthenticated(): void {
		this.generation += 1;
		this.activeLoad = null;
		this.invalidateSaves();
		clearStoredPreferences();
		this.prefs = defaultPreferences();
		this.serverTimezone = '';
		this.loaded = false;
		this.loading = false;
	}

	private invalidateSaves(): void {
		this.saveEpoch += 1;
		this.saveActive = false;
		this.queuedSave = false;
		const waiters = [...this.activeWaiters, ...this.queuedWaiters];
		this.activeWaiters = [];
		this.queuedWaiters = [];
		this.lastPersistedPrefs = null;
		this.saving = false;
		this.resolveWaiters(waiters, { ok: false, error: 'Preferences were reset.' });
	}

	/** Clear account preferences and return to browser/system auth defaults. */
	resetForSignedOut(): void {
		this.resetUnauthenticated();
		i18n.clearStoredLocale();
		theme.clearStoredTheme();
		const locale: Locale = detectBrowserLanguage() === 'zh' ? 'zh-CN' : 'en';
		try {
			i18n.setLocale(locale, { persist: false });
		} catch {
			// Locale reset should never break logout.
		}
		try {
			theme.setMode('system', { persist: false });
		} catch {
			// Theme reset should never break logout.
		}
		try {
			if (typeof document !== 'undefined') document.documentElement.lang = locale;
		} catch {
			// Restricted browsers can block document mutation.
		}
	}

	applyStoredMirrorIfPresent(): boolean {
		const stored = readStoredPreferences();
		if (!stored) return false;
		this.prefs = stored;
		this.apply();
		return true;
	}

	detectInitialPreferences(): PreferencesDocument {
		return normalizePreferences({
			language: i18n.locale === 'zh-CN' ? 'zh' : 'en',
			theme: theme.dark ? 'dark' : 'light',
			time_display: 'relative',
			time_format: '24h',
			timezone: detectBrowserTimezone()
		});
	}

	/** Apply mirror (when present), then load account preferences + server timezone. */
	async activate(api: PreferencesBootstrapApi): Promise<void> {
		if (this.activeLoad) return this.activeLoad;
		const token = ++this.generation;
		this.applyStoredMirrorIfPresent();
		this.loading = true;
		let run: Promise<void>;
		run = (async () => {
			try {
				const [prefsResult, stateResult] = await Promise.allSettled([
					api.getPreferences(),
					api.getState()
				]);
				if (token !== this.generation) return;
				if (prefsResult.status === 'fulfilled') {
					this.prefs = normalizePreferences(prefsResult.value);
					this.lastPersistedPrefs = { ...this.prefs };
					this.persist();
					this.apply();
					this.loaded = true;
				}
				if (stateResult.status === 'fulfilled') {
					const timezone = stateResult.value?.default_timezone;
					if (typeof timezone === 'string' && timezone.trim()) {
						this.setServerTimezone(timezone);
					}
				}
			} finally {
				if (token === this.generation) {
					this.loading = false;
					this.activeLoad = null;
				}
			}
		})();
		this.activeLoad = run;
		return run;
	}

	async load(api: PreferencesApi): Promise<void> {
		const token = ++this.generation;
		try {
			const document = normalizePreferences(await api.getPreferences());
			if (token !== this.generation) return;
			this.prefs = document;
			this.lastPersistedPrefs = { ...this.prefs };
			this.persist();
			this.apply();
			this.loaded = true;
		} catch {
			// Keep the mirrored/browser defaults when preferences cannot be loaded.
		}
	}

	async loadServerTimezone(api: PreferencesStateApi): Promise<void> {
		const token = this.generation;
		try {
			const state = await api.getState();
			if (token !== this.generation) return;
			if (typeof state.default_timezone === 'string' && state.default_timezone.trim()) {
				this.setServerTimezone(state.default_timezone);
			}
		} catch {
			// Keep browser UTC fallback if state cannot be loaded.
		}
	}

	async update(api: PreferencesApi, patch: PreferencesRequest): Promise<PreferencesUpdateResult> {
		if (!this.saveActive && !this.lastPersistedPrefs) {
			this.lastPersistedPrefs = { ...this.prefs };
		}
		const optimistic = normalizePreferences({ ...this.prefs, ...patch });
		this.prefs = optimistic;
		this.persist();
		this.apply();
		this.saving = true;

		const result = new Promise<PreferencesUpdateResult>((resolve) => {
			if (this.saveActive) {
				this.queuedWaiters.push(resolve);
				this.queuedSave = true;
			} else {
				this.activeWaiters.push(resolve);
			}
		});

		if (!this.saveActive) {
			this.saveActive = true;
			const epoch = this.saveEpoch;
			void this.runSaveLoop(api, epoch);
		}
		return result;
	}

	private async runSaveLoop(api: PreferencesApi, epoch: number): Promise<void> {
		while (epoch === this.saveEpoch) {
			const waiters = this.activeWaiters;
			const submitted = { ...this.prefs };
			const baseline = this.lastPersistedPrefs ? { ...this.lastPersistedPrefs } : submitted;
			try {
				const saved = normalizePreferences(await api.updatePreferences(submitted));
				if (epoch !== this.saveEpoch) return;
				this.lastPersistedPrefs = { ...saved };
				if (!this.queuedSave) {
					this.prefs = { ...saved };
					this.persist();
					this.apply();
					this.activeWaiters = [];
					this.saveActive = false;
					this.saving = false;
					this.resolveWaiters(waiters, { ok: true });
					return;
				}
				this.activeWaiters = this.queuedWaiters;
				this.queuedWaiters = [];
				this.queuedSave = false;
				this.resolveWaiters(waiters, { ok: true });
			} catch (error) {
				if (epoch !== this.saveEpoch) return;
				const failedWaiters = [...waiters, ...this.queuedWaiters];
				this.activeWaiters = [];
				this.queuedWaiters = [];
				this.queuedSave = false;
				this.lastPersistedPrefs = { ...baseline };
				this.prefs = { ...baseline };
				this.persist();
				this.apply();
				this.saveActive = false;
				this.saving = false;
				this.resolveWaiters(failedWaiters, {
					ok: false,
					error: failureMessage(error)
				});
				return;
			}
		}
	}

	private resolveWaiters(
		waiters: Array<(result: PreferencesUpdateResult) => void>,
		result: PreferencesUpdateResult
	): void {
		for (const resolve of waiters) resolve(result);
	}

	setServerTimezone(timezone: string): void {
		this.serverTimezone = (timezone ?? '').trim();
	}

	formatTimestamp(
		value: string | number | Date | null | undefined,
		options: FormatPreferenceOptions = {}
	): string {
		return formatPreferenceTimestamp(this.prefs, value, this.serverTimezone, options);
	}

	formatAbsolute(
		value: string | number | Date | null | undefined,
		options: { includeSeconds?: boolean } = {}
	): string {
		return formatPreferenceTimestamp(
			{ ...this.prefs, time_display: 'absolute' },
			value,
			this.serverTimezone,
			{ ...options, absolute: true }
		);
	}

	formatClock(value: string | number | Date | null | undefined): string {
		if (value === null || value === undefined || value === '') return '—';
		const date = value instanceof Date ? value : new Date(value);
		if (Number.isNaN(date.getTime())) return typeof value === 'string' ? value : '—';
		const locale = preferencesLocale(this.prefs);
		const timeZone = resolveEffectiveTimezone(this.prefs, this.serverTimezone) || undefined;
		try {
			return new Intl.DateTimeFormat(locale, {
				hour: '2-digit',
				minute: '2-digit',
				hour12: this.prefs.time_format === '12h',
				timeZone
			}).format(date);
		} catch {
			return '—';
		}
	}

	formatShort(value: string | number | Date | null | undefined): string {
		if (value === null || value === undefined || value === '') return '—';
		const date = value instanceof Date ? value : new Date(value);
		if (Number.isNaN(date.getTime())) return typeof value === 'string' ? value : '—';
		const locale = preferencesLocale(this.prefs);
		const timeZone = resolveEffectiveTimezone(this.prefs, this.serverTimezone) || undefined;
		try {
			return new Intl.DateTimeFormat(locale, {
				month: 'short',
				day: 'numeric',
				hour: '2-digit',
				minute: '2-digit',
				hour12: this.prefs.time_format === '12h',
				timeZone
			}).format(date);
		} catch {
			return date.toISOString();
		}
	}

	formatTooltip(value: string | number | Date | null | undefined): string {
		if (value === null || value === undefined || value === '') return '';
		const local = this.formatAbsolute(value);
		const utc = formatPreferenceTimestamp(
			{ ...this.prefs, time_display: 'absolute', timezone: 'UTC' },
			value,
			'UTC',
			{ absolute: true }
		);
		return `${i18n.t('time.tooltip.local', { value: local })}\n${i18n.t('time.tooltip.utc', { value: utc })}`;
	}

	formatRelativeOrTimestamp(
		value: string | number | Date | null | undefined,
		now?: Date
	): string {
		return this.formatTimestamp(value, { now });
	}

	persist(): void {
		persistPreferences(this.prefs);
	}

	private apply(): void {
		const locale = preferencesLocale(this.prefs);
		try {
			i18n.setLocale(locale, { persist: false });
		} catch {
			// Locale application should never break boot.
		}
		try {
			theme.setMode(isThemePreference(this.prefs.theme) ? this.prefs.theme : 'system', {
				persist: false
			});
		} catch {
			// Theme application should never break boot.
		}
		try {
			if (typeof document !== 'undefined') document.documentElement.lang = locale;
		} catch {
			// Restricted browsers can block document mutation.
		}
	}
}

export const preferences = new PreferencesStore();
