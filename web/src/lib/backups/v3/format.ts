import { translate, type Locale } from '$lib/i18n/index.svelte';

export type DateInput = string | number | Date | null | undefined;

export function parseDate(value: DateInput): Date | null {
	if (value === null || value === undefined || value === '') return null;
	const date = value instanceof Date ? value : new Date(value);
	return Number.isNaN(date.getTime()) ? null : date;
}

export function formatNumber(value: number, locale: Locale = 'en'): string {
	try {
		return new Intl.NumberFormat(locale).format(value);
	} catch {
		return String(value);
	}
}

export function formatBytes(bytes: number | null | undefined, locale: Locale = 'en'): string {
	if (bytes === null || bytes === undefined || !Number.isFinite(bytes)) return '—';
	if (bytes <= 0) return '0 B';
	const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
	const exponent = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
	const value = bytes / 1024 ** exponent;
	if (exponent === 0) return `${formatNumber(Math.round(value), locale)} B`;
	const formatted = new Intl.NumberFormat(locale, {
		minimumFractionDigits: 0,
		maximumFractionDigits: value < 10 ? 1 : 1
	}).format(value);
	return `${formatted} ${units[exponent]}`;
}

export function compactDuration(ms: number, locale: Locale = 'en'): string {
	const totalSeconds = Math.max(0, Math.round(Math.abs(ms) / 1000));
	if (totalSeconds < 60) {
		return `${totalSeconds}${translate(locale, 'time.unit.secondShort')}`;
	}
	const totalMinutes = Math.floor(totalSeconds / 60);
	const seconds = totalSeconds % 60;
	if (totalMinutes < 60) {
		const minutePart = `${totalMinutes}${translate(locale, 'time.unit.minuteShort')}`;
		return seconds > 0 ? `${minutePart}${seconds}${translate(locale, 'time.unit.secondShort')}` : minutePart;
	}
	const totalHours = Math.floor(totalMinutes / 60);
	const minutes = totalMinutes % 60;
	if (totalHours < 24) {
		const hourPart = `${totalHours}${translate(locale, 'time.unit.hourShort')}`;
		return minutes > 0 ? `${hourPart}${minutes}${translate(locale, 'time.unit.minuteShort')}` : hourPart;
	}
	const days = Math.floor(totalHours / 24);
	const hours = totalHours % 24;
	const dayPart = `${days}${translate(locale, 'time.unit.dayShort')}`;
	return hours > 0 ? `${dayPart}${hours}${translate(locale, 'time.unit.hourShort')}` : dayPart;
}

/** Format elapsed duration (e.g. run duration) as compact `42s` / `1m 18s`. */
export function formatDuration(ms: number | null | undefined, locale: Locale = 'en'): string {
	if (ms === null || ms === undefined || !Number.isFinite(ms)) return '—';
	return compactDuration(ms, locale);
}

export function formatRelativeTime(
	target: DateInput,
	now: DateInput = new Date(),
	locale: Locale = 'en'
): string {
	const date = parseDate(target);
	if (!date) return translate(locale, 'time.unknown');
	const base = parseDate(now) ?? new Date();
	const diff = date.getTime() - base.getTime();
	if (Math.abs(diff) < 45_000) return translate(locale, 'time.justNow');
	const span = compactDuration(diff, locale);
	return diff > 0
		? translate(locale, 'time.in', { span })
		: translate(locale, 'time.ago', { span });
}

export function formatExact(
	value: DateInput,
	locale: Locale = 'en',
	timeZone?: string
): string {
	const date = parseDate(value);
	if (!date) return translate(locale, 'time.unknown');
	try {
		return new Intl.DateTimeFormat(locale, {
			year: 'numeric',
			month: '2-digit',
			day: '2-digit',
			hour: '2-digit',
			minute: '2-digit',
			second: '2-digit',
			hour12: false,
			timeZone: timeZone || undefined
		}).format(date);
	} catch {
		return date.toISOString();
	}
}

export function formatExactTooltip(value: DateInput, locale: Locale = 'en'): string {
	const local = formatExact(value, locale);
	const utc = formatExact(value, locale, 'UTC');
	return `${translate(locale, 'time.tooltip.local', { value: local })}\n${translate(locale, 'time.tooltip.utc', { value: utc })}`;
}

export function formatClockTime(value: DateInput, locale: Locale = 'en', timeZone?: string): string {
	const date = parseDate(value);
	if (!date) return '—';
	try {
		return new Intl.DateTimeFormat(locale, {
			hour: '2-digit',
			minute: '2-digit',
			hour12: false,
			timeZone: timeZone || undefined
		}).format(date);
	} catch {
		return '—';
	}
}

export function formatLocalShort(value: DateInput, locale: Locale = 'en', timeZone?: string): string {
	const date = parseDate(value);
	if (!date) return translate(locale, 'time.unknown');
	try {
		return new Intl.DateTimeFormat(locale, {
			month: 'short',
			day: 'numeric',
			hour: '2-digit',
			minute: '2-digit',
			hour12: false,
			timeZone: timeZone || undefined
		}).format(date);
	} catch {
		return date.toISOString();
	}
}
