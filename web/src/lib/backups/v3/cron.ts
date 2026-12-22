import cronstrue from 'cronstrue/i18n';
import 'cronstrue/locales/zh_CN.js';
import { CronExpressionParser } from 'cron-parser';
import { validateCronExpression } from '$lib/schedule';
import { translate, type Locale } from '$lib/i18n/index.svelte';
import type { BackupSchedule } from './model';

export interface CronPreview {
	valid: boolean;
	description: string;
	nextRun: Date | null;
	error?: string;
}

export function cronDescription(expression: string, locale: Locale): string | null {
	const trimmed = expression.trim();
	if (validateCronExpression(trimmed)) return null;
	try {
		return cronstrue.toString(trimmed, {
			locale: locale === 'zh-CN' ? 'zh_CN' : 'en',
			use24HourTimeFormat: true
		});
	} catch {
		return null;
	}
}

export function cronNextRun(
	expression: string,
	timezone: string,
	from: Date = new Date()
): Date | null {
	const trimmed = expression.trim();
	if (validateCronExpression(trimmed)) return null;
	try {
		const interval = CronExpressionParser.parse(trimmed, {
			currentDate: from,
			tz: timezone && timezone !== 'Local' ? timezone : 'UTC'
		});
		return interval.next().toDate();
	} catch {
		return null;
	}
}

export function parseCronPreview(
	expression: string,
	timezone: string,
	locale: Locale,
	from: Date = new Date()
): CronPreview {
	const validation = validateCronExpression(expression);
	if (validation) {
		return {
			valid: false,
			description: '',
			nextRun: null,
			error: translate(locale, 'backups.config.schedule.invalid')
		};
	}
	const description = cronDescription(expression, locale) ?? expression.trim();
	const nextRun = cronNextRun(expression, timezone, from);
	if (!nextRun) {
		return {
			valid: false,
			description,
			nextRun: null,
			error: translate(locale, 'backups.config.schedule.invalid')
		};
	}
	return {
		valid: true,
		description,
		nextRun
	};
}

function padHour(hour: string): string {
	return hour.padStart(2, '0');
}

export function formatScheduleShort(
	schedule: BackupSchedule | null | undefined,
	locale: Locale
): string {
	if (!schedule || !schedule.enabled || !schedule.cron_expr.trim()) {
		return translate(locale, 'backups.manualOnly');
	}
	const cron = schedule.cron_expr.trim();
	const parts = cron.split(/\s+/);
	if (parts.length !== 5) return cron;

	const [minute, hour, dom, month, dow] = parts;
	if (cron === '0 * * * *') return translate(locale, 'backups.schedule.everyHour');
	const everyHourMatch = /^0 \*\/(\d+) \* \* \*$/.exec(cron);
	if (everyHourMatch) {
		return translate(locale, 'backups.schedule.everyHours', { n: Number(everyHourMatch[1]) });
	}
	const everyMinuteMatch = /^\*\/(\d+) \* \* \* \*$/.exec(cron);
	if (everyMinuteMatch) {
		return translate(locale, 'backups.schedule.everyMinutes', { n: Number(everyMinuteMatch[1]) });
	}
	if (minute === '0' && /^\d+$/.test(hour) && dom === '*' && month === '*' && dow === '*') {
		return translate(locale, 'backups.schedule.daily', {
			time: `${padHour(hour)}:00`
		});
	}
	if (minute === '0' && /^\d+$/.test(hour) && dom === '*' && month === '*' && dow === '0') {
		return translate(locale, 'backups.schedule.weeklySun', {
			time: `${padHour(hour)}:00`
		});
	}
	const description = cronDescription(cron, locale);
	return description ?? cron;
}

export function timezoneOffsetLabel(timezone: string, date: Date = new Date()): string {
	try {
		const formatter = new Intl.DateTimeFormat('en-US', {
			timeZone: timezone,
			timeZoneName: 'shortOffset'
		});
		const part = formatter.formatToParts(date).find((item) => item.type === 'timeZoneName');
		return part?.value ?? '';
	} catch {
		return '';
	}
}

const FALLBACK_TIMEZONES = [
	'UTC',
	'Asia/Shanghai',
	'Asia/Tokyo',
	'Asia/Singapore',
	'Asia/Hong_Kong',
	'Asia/Kolkata',
	'Europe/London',
	'Europe/Berlin',
	'Europe/Paris',
	'Europe/Moscow',
	'America/New_York',
	'America/Chicago',
	'America/Denver',
	'America/Los_Angeles',
	'Australia/Sydney',
	'Pacific/Auckland'
];

export function listTimezones(): string[] {
	try {
		const supported =
			typeof Intl !== 'undefined' && typeof Intl.supportedValuesOf === 'function'
				? Intl.supportedValuesOf('timeZone')
				: [];
		const set = new Set<string>(['UTC', ...supported, ...FALLBACK_TIMEZONES]);
		return [...set].sort((left, right) => left.localeCompare(right));
	} catch {
		return [...FALLBACK_TIMEZONES];
	}
}

export function computeNextRunIso(
	cronExpr: string,
	timezone: string,
	from: Date = new Date()
): string | undefined {
	const next = cronNextRun(cronExpr, timezone, from);
	return next ? next.toISOString() : undefined;
}
