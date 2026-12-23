import { en, type MessageKey } from './en';
import { zhCN } from './zh-CN';

export type Locale = 'en' | 'zh-CN';
export type { MessageKey };
export const dictionaries = { en, 'zh-CN': zhCN } as const;

const LOCALE_KEY = 'drey.locale';

function detectBrowserLocale(): Locale {
	try {
		if (typeof navigator === 'undefined') return 'en';
		const languages =
			Array.isArray(navigator.languages) && navigator.languages.length > 0
				? navigator.languages
				: [navigator.language];
		for (const language of languages) {
			if (typeof language === 'string' && language.toLowerCase().startsWith('zh')) return 'zh-CN';
		}
	} catch {
		// Restricted environments may throw on navigator access; fall back to English.
	}
	return 'en';
}

function readStoredLocale(): Locale | null {
	try {
		if (typeof window === 'undefined' || typeof localStorage === 'undefined') return null;
		const stored = localStorage.getItem(LOCALE_KEY);
		return stored === 'zh-CN' || stored === 'en' ? stored : null;
	} catch {
		return null;
	}
}

function persistLocale(locale: Locale): void {
	try {
		if (typeof window === 'undefined' || typeof localStorage === 'undefined') return;
		localStorage.setItem(LOCALE_KEY, locale);
	} catch {
		// Storage is best-effort and can be denied in privacy-restricted browsers.
	}
}

export function interpolate(template: string, params?: Record<string, string | number>): string {
	if (!params) return template;
	return template.replace(/\{(\w+)\}/g, (match, key: string) => {
		const value = params[key];
		return value === undefined || value === null ? match : String(value);
	});
}

export function translate(
	locale: Locale,
	key: MessageKey,
	params?: Record<string, string | number>
): string {
	const dictionary = dictionaries[locale] ?? en;
	const template = dictionary[key] ?? en[key] ?? key;
	return interpolate(template, params);
}

class I18nStore {
	locale = $state<Locale>('en');

	constructor() {
		this.locale = readStoredLocale() ?? detectBrowserLocale();
	}

	t(key: MessageKey, params?: Record<string, string | number>): string {
		return translate(this.locale, key, params);
	}

	setLocale(locale: Locale, options: { persist?: boolean } = {}): void {
		this.locale = locale;
		if (options.persist !== false) persistLocale(locale);
	}

	clearStoredLocale(): void {
		try {
			if (typeof window === 'undefined' || typeof localStorage === 'undefined') return;
			localStorage.removeItem(LOCALE_KEY);
		} catch {
			// Storage is best-effort and can be denied in privacy-restricted browsers.
		}
	}

	toggle(): void {
		this.setLocale(this.locale === 'en' ? 'zh-CN' : 'en');
	}
}

export const i18n = new I18nStore();

export function t(key: MessageKey, params?: Record<string, string | number>): string {
	return i18n.t(key, params);
}
