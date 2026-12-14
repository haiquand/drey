import type { components } from '$lib/api/schema';

export type Schedule = components['schemas']['ScheduleResponse'];
export type ScheduleRequest = components['schemas']['ScheduleRequest'];
export type OverlapPolicy = 'skip' | 'queue';

export interface ScheduleFormValues {
	enabled: boolean;
	cronExpr: string;
	timezone: string;
	overlapPolicy: OverlapPolicy;
}

export type ScheduleBuild =
	| { ok: true; payload: ScheduleRequest }
	| { ok: false; error: string };

export function emptyScheduleForm(): ScheduleFormValues {
	return {
		enabled: false,
		cronExpr: '',
		timezone: 'UTC',
		overlapPolicy: 'skip'
	};
}

export function scheduleToForm(schedule: Schedule | null | undefined): ScheduleFormValues {
	if (!schedule) return emptyScheduleForm();
	return {
		enabled: schedule.enabled,
		cronExpr: schedule.cron_expr ?? '',
		timezone: schedule.timezone || 'UTC',
		overlapPolicy: schedule.overlap_policy === 'queue' ? 'queue' : 'skip'
	};
}

/** Mirrors the backend: exactly five cron fields, no descriptors or CRON_TZ. */
export function validateCronExpression(raw: string): string | null {
	const expression = raw.trim();
	if (!expression) return 'Cron expression is required.';
	if (/^CRON_TZ=/i.test(expression)) return 'Use the timezone field instead of CRON_TZ.';
	if (expression.startsWith('@')) return 'Natural-language descriptors such as @daily are not supported.';
	const fields = expression.split(/\s+/);
	if (fields.length !== 5) {
		return 'Cron expression must have exactly five fields (minute hour day-of-month month day-of-week).';
	}
	for (const field of fields) {
		if (!/^[A-Za-z0-9*/,\-?LW#]+$/.test(field)) {
			return `Cron field "${field}" contains unsupported characters.`;
		}
	}
	return null;
}

export function validateTimezone(raw: string): string | null {
	const timezone = raw.trim();
	if (!timezone) return null;
	try {
		new Intl.DateTimeFormat('en-US', { timeZone: timezone });
		return null;
	} catch {
		return `Unknown timezone "${timezone}". Use an IANA name such as UTC or Asia/Shanghai.`;
	}
}

/**
 * Builds the embedded schedule payload. An inactive schedule without a cron
 * expression is allowed so existing schedules can be disabled without losing
 * their cron/timezone fields; the API merges partial updates safely.
 */
export function buildScheduleRequest(form: ScheduleFormValues): ScheduleBuild {
	const cronExpr = form.cronExpr.trim();
	if (!form.enabled && cronExpr === '') {
		return {
			ok: true,
			payload: {
				enabled: false,
				timezone: form.timezone.trim() || 'UTC',
				overlap_policy: form.overlapPolicy
			}
		};
	}
	const cronError = validateCronExpression(cronExpr);
	if (cronError) return { ok: false, error: cronError };
	const timezoneError = validateTimezone(form.timezone);
	if (timezoneError) return { ok: false, error: timezoneError };
	if (form.overlapPolicy !== 'skip' && form.overlapPolicy !== 'queue') {
		return { ok: false, error: 'Overlap policy must be skip or queue.' };
	}
	return {
		ok: true,
		payload: {
			enabled: form.enabled,
			cron_expr: cronExpr,
			timezone: form.timezone.trim() || 'UTC',
			overlap_policy: form.overlapPolicy
		}
	};
}

export function scheduleSummary(schedule: Schedule | null | undefined): string {
	if (!schedule || !schedule.enabled || !schedule.cron_expr) return 'No cron schedule';
	return `${schedule.cron_expr} · ${schedule.timezone || 'UTC'} · ${schedule.overlap_policy || 'skip'}`;
}
