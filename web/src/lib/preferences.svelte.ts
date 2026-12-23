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
	saving = $state(false);
	private seq = 0;

	init(): void {
		const stored = readStoredPreferences();
		if (stored) {
			this.prefs = stored;
		} else {
			this.prefs = normalizePreferences({
				language: i18n.locale === 'zh-CN' ? 'zh' : 'en',
				theme: theme.mode,
				time_display: 'relative',
				time_format: '24h',
				timezone: ''
			});
		}
		this.apply();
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

	async load(api: PreferencesApi): Promise<void> {
		try {
			const document = normalizePreferences(await api.getPreferences());
			this.prefs = document;
			this.persist();
			this.apply();
			this.loaded = true;
		} catch {
			// Keep the mirrored/browser defaults when preferences cannot be loaded.
		}
	}

	async update(api: PreferencesApi, patch: PreferencesRequest): Promise<PreferencesUpdateResult> {
		const previous = { ...this.prefs };
		const optimistic = normalizePreferences({ ...this.prefs, ...patch });
		const seq = ++this.seq;
		this.prefs = optimistic;
		this.persist();
		this.apply();
		this.saving = true;
		try {
			const saved = normalizePreferences(await api.updatePreferences(optimistic));
			if (seq === this.seq) {
				this.prefs = saved;
				this.persist();
				this.apply();
			}
			return { ok: true };
		} catch (error) {
			if (seq === this.seq) {
				this.prefs = previous;
				this.persist();
				this.apply();
			}
			return { ok: false, error: failureMessage(error) };
		} finally {
			if (seq === this.seq) this.saving = false;
		}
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

	persist(): void {
		persistPreferences(this.prefs);
	}

	private apply(): void {
		const locale = preferencesLocale(this.prefs);
		try {
			i18n.setLocale(locale);
		} catch {
			// Locale application should never break boot.
		}
		try {
			theme.setMode(isThemePreference(this.prefs.theme) ? this.prefs.theme : 'system');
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
