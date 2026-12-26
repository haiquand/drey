import { translate, type Locale } from '$lib/i18n/index.svelte';
import { resolveDefaultTimezone, validateTimezone } from '$lib/schedule';
import { validateCronExpression } from '$lib/schedule';
import type {
	BackupRecord,
	BackupWriteInput,
	CompressionMode,
	OverlapPolicy,
	RetentionPolicy,
	SourceOption,
	RepositoryOption
} from './model';
import { buildCanonicalYaml } from './yaml';

export const RESTIC_SIZE_PATTERN = /^[0-9]+(?:[kKmMgGtT](?:i?[bB]?)?|[bB])?$/;

export function parseLineList(raw: string): string[] {
	return raw
		.split(/\r?\n/)
		.map((line) => line.trim())
		.filter((line) => line.length > 0);
}

export function formatLineList(values: readonly string[] | null | undefined): string {
	return (values ?? []).join('\n');
}

export function hasParentDirSegment(value: string): boolean {
	return value.replace(/\\/g, '/').split('/').includes('..');
}

export function hasPatternListError(raw: string): boolean {
	const items = parseLineList(raw);
	return items.some(
		(item) => /[\u0000-\u001f\u007f]/.test(item) || hasParentDirSegment(item)
	);
}

export function validateExcludeLargerThan(raw: string | null | undefined): boolean {
	const trimmed = String(raw ?? '').trim();
	if (!trimmed) return true;
	return RESTIC_SIZE_PATTERN.test(trimmed);
}

export function parseNonNegativeInt(raw: string | number | null | undefined): number | 'invalid' {
	const trimmed = String(raw ?? '').trim();
	if (!trimmed) return 0;
	if (!/^\d+$/.test(trimmed)) return 'invalid';
	const value = Number(trimmed);
	return Number.isSafeInteger(value) && value >= 0 ? value : 'invalid';
}

export function parseReadConcurrency(raw: string | number | null | undefined): number | 'invalid' {
	const parsed = parseNonNegativeInt(raw);
	if (parsed === 'invalid') return 'invalid';
	return parsed <= 32 ? parsed : 'invalid';
}

export function normalizeCompressionMode(raw: string | null | undefined): CompressionMode {
	if (raw === 'off' || raw === 'max') return raw;
	return 'auto';
}

export interface RetentionInputFields {
	keepLast: string;
	keepDaily: string;
	keepWeekly: string;
	keepMonthly: string;
	keepYearly: string;
}

export interface BackupScheduleDraft {
	enabled: boolean;
	cronExpr: string;
	timezone: string;
	overlapPolicy: OverlapPolicy;
}

export interface BackupDraft {
	name: string;
	tags: string[];
	source_id: string;
	repo_id: string;
	schedule: BackupScheduleDraft;
	retention: RetentionInputFields;
	excludesText: string;
	iexcludesText: string;
	excludeFilesText: string;
	excludeIfPresentText: string;
	excludeCaches: boolean;
	oneFileSystem: boolean;
	excludeLargerThan: string;
	host: string;
	compression: CompressionMode;
	skipIfUnchanged: boolean;
	limitUpload: string;
	limitDownload: string;
	readConcurrency: string;
}

export const RETENTION_FIELD_META: {
	field: keyof RetentionInputFields;
	key: keyof RetentionPolicy;
	labelKey:
		| 'backups.config.retention.keepLast'
		| 'backups.config.retention.daily'
		| 'backups.config.retention.weekly'
		| 'backups.config.retention.monthly'
		| 'backups.config.retention.yearly';
}[] = [
	{
		field: 'keepLast',
		key: 'keep_last',
		labelKey: 'backups.config.retention.keepLast'
	},
	{ field: 'keepDaily', key: 'keep_daily', labelKey: 'backups.config.retention.daily' },
	{ field: 'keepWeekly', key: 'keep_weekly', labelKey: 'backups.config.retention.weekly' },
	{ field: 'keepMonthly', key: 'keep_monthly', labelKey: 'backups.config.retention.monthly' },
	{ field: 'keepYearly', key: 'keep_yearly', labelKey: 'backups.config.retention.yearly' }
];

export function defaultOverlapFromSettings(
	settings: { default_overlap?: string | null } | null | undefined
): OverlapPolicy {
	return settings?.default_overlap === 'queue' ? 'queue' : 'skip';
}

export function emptyDraft(defaults?: {
	sourceId?: string;
	repoId?: string;
	timezone?: string;
	overlapPolicy?: OverlapPolicy;
}): BackupDraft {
	return {
		name: '',
		tags: [],
		source_id: defaults?.sourceId ?? '',
		repo_id: defaults?.repoId ?? '',
		schedule: {
			enabled: true,
			cronExpr: '',
			timezone: resolveDefaultTimezone(defaults?.timezone),
			overlapPolicy: defaults?.overlapPolicy === 'queue' ? 'queue' : 'skip'
		},
		retention: {
			keepLast: '',
			keepDaily: '',
			keepWeekly: '',
			keepMonthly: '',
			keepYearly: ''
		},
		excludesText: '',
		iexcludesText: '',
		excludeFilesText: '',
		excludeIfPresentText: '',
		excludeCaches: false,
		oneFileSystem: false,
		excludeLargerThan: '',
		host: '',
		compression: 'auto',
		skipIfUnchanged: false,
		limitUpload: '',
		limitDownload: '',
		readConcurrency: ''
	};
}

function zeroableIntInput(value: number | null | undefined): string {
	return typeof value === 'number' && Number.isFinite(value) && value > 0 ? String(value) : '';
}

function retentionInput(value: number | null | undefined): string {
	return typeof value === 'number' && Number.isFinite(value) && value > 0 ? String(value) : '';
}

export function draftFromBackup(backup: BackupRecord, defaultTimezone?: string): BackupDraft {
	const retention = backup.retention ?? {};
	const timezone = backup.schedule?.timezone || resolveDefaultTimezone(defaultTimezone);
	return {
		name: backup.name,
		tags: [...(backup.tags ?? [])],
		source_id: backup.source_id,
		repo_id: backup.repo_id,
		schedule: {
			enabled: Boolean(backup.schedule?.enabled),
			cronExpr: backup.schedule?.cron_expr ?? '',
			timezone,
			overlapPolicy: backup.schedule?.overlap_policy === 'queue' ? 'queue' : 'skip'
		},
		retention: {
			keepLast: retentionInput(retention.keep_last),
			keepDaily: retentionInput(retention.keep_daily),
			keepWeekly: retentionInput(retention.keep_weekly),
			keepMonthly: retentionInput(retention.keep_monthly),
			keepYearly: retentionInput(retention.keep_yearly)
		},
		excludesText: formatLineList(backup.excludes),
		iexcludesText: formatLineList(backup.iexcludes),
		excludeFilesText: formatLineList(backup.exclude_files),
		excludeIfPresentText: formatLineList(backup.exclude_if_present),
		excludeCaches: Boolean(backup.exclude_caches),
		oneFileSystem: Boolean(backup.one_file_system),
		excludeLargerThan: backup.exclude_larger_than ?? '',
		host: backup.host ?? '',
		compression: normalizeCompressionMode(backup.compression),
		skipIfUnchanged: Boolean(backup.skip_if_unchanged),
		limitUpload: zeroableIntInput(backup.limit_upload),
		limitDownload: zeroableIntInput(backup.limit_download),
		readConcurrency: zeroableIntInput(backup.read_concurrency)
	};
}

export function cloneDraft(draft: BackupDraft): BackupDraft {
	return {
		...draft,
		tags: [...draft.tags],
		schedule: { ...draft.schedule },
		retention: { ...draft.retention }
	};
}

export function parseTags(raw: string): string[] {
	const seen = new Set<string>();
	const tags: string[] = [];
	for (const entry of raw.split(/[,\n]+/)) {
		const tag = entry.trim();
		if (!tag || seen.has(tag)) continue;
		seen.add(tag);
		tags.push(tag);
	}
	return tags;
}

export function validateTag(raw: string): string | null {
	const tag = raw.trim();
	if (!tag) return null;
	if (/[\u0000-\u001f\u007f]/.test(tag)) return 'Tags must not contain control characters.';
	return null;
}

/** Explicit numeric parsing: empty means unlimited, invalid returns 'invalid'. */
export function parseRetentionNumber(raw: string): number | null | 'invalid' {
	const trimmed = raw.trim();
	if (!trimmed) return null;
	if (!/^\d+$/.test(trimmed)) return 'invalid';
	const value = Number(trimmed);
	return value > 0 ? value : 'invalid';
}

export function parseRetention(fields: RetentionInputFields): {
	policy: RetentionPolicy;
	invalidFields: (keyof RetentionInputFields)[];
} {
	const policy: RetentionPolicy = {};
	const invalidFields: (keyof RetentionInputFields)[] = [];
	for (const meta of RETENTION_FIELD_META) {
		const parsed = parseRetentionNumber(fields[meta.field]);
		if (parsed === 'invalid') {
			invalidFields.push(meta.field);
			continue;
		}
		if (typeof parsed === 'number') {
			policy[meta.key] = parsed;
		}
	}
	return { policy, invalidFields };
}

export function nameValidationMessage(
	code: 'required' | 'duplicate' | null,
	name: string,
	locale: Locale
): string {
	if (code === 'required') return translate(locale, 'backups.config.name.required');
	if (code === 'duplicate') return translate(locale, 'backups.config.name.duplicate', { name });
	return translate(locale, 'backups.config.name.available');
}

export function validateBackupName(
	name: string,
	backups: Pick<BackupRecord, 'id' | 'name'>[],
	selfId?: string | null
): 'required' | 'duplicate' | null {
	const trimmed = name.trim();
	if (!trimmed) return 'required';
	const duplicate = backups.some(
		(backup) => backup.id !== selfId && backup.name.trim() === trimmed
	);
	return duplicate ? 'duplicate' : null;
}

export interface DraftValidation {
	nameCode: 'required' | 'duplicate' | null;
	cronError: string | null;
	timezoneError: string | null;
	sourceMissing: boolean;
	repoMissing: boolean;
	tagsError: string | null;
	invalidRetentionFields: (keyof RetentionInputFields)[];
	excludesInvalid: boolean;
	iexcludesInvalid: boolean;
	excludeFilesInvalid: boolean;
	excludeIfPresentInvalid: boolean;
	excludeLargerThanInvalid: boolean;
	hostInvalid: boolean;
	limitUploadInvalid: boolean;
	limitDownloadInvalid: boolean;
	readConcurrencyInvalid: boolean;
	valid: boolean;
	warningKey:
		| 'backups.config.action.fillRequired'
		| 'backups.config.action.nameDuplicate'
		| 'backups.config.action.invalidCron'
		| 'backups.config.action.invalidRetention'
		| 'backups.config.action.invalidOptions'
		| 'backups.config.action.noSource'
		| 'backups.config.action.noRepository'
		| 'backups.config.action.ready';
}

export function validateDraft(
	draft: BackupDraft,
	options: {
		backups: Pick<BackupRecord, 'id' | 'name'>[];
		selfId?: string | null;
		locale?: Locale;
	}
): DraftValidation {
	const locale = options.locale ?? 'en';
	const nameCode = validateBackupName(draft.name, options.backups, options.selfId);
	const cronError =
		draft.schedule.enabled && validateCronExpression(draft.schedule.cronExpr)
			? translate(locale, 'backups.config.schedule.invalid')
			: null;
	const timezoneError = validateTimezone(draft.schedule.timezone);
	const sourceMissing = !draft.source_id.trim();
	const repoMissing = !draft.repo_id.trim();
	const tagsError = draft.tags.map((tag) => validateTag(tag)).find((error) => error !== null) ?? null;
	const { invalidFields } = parseRetention(draft.retention);
	const invalidRetentionFields = invalidFields;

	const excludesInvalid = hasPatternListError(draft.excludesText);
	const iexcludesInvalid = hasPatternListError(draft.iexcludesText);
	const excludeFilesInvalid = hasPatternListError(draft.excludeFilesText);
	const excludeIfPresentInvalid = hasPatternListError(draft.excludeIfPresentText);
	const excludeLargerThanInvalid = !validateExcludeLargerThan(draft.excludeLargerThan);
	const hostInvalid = /[\u0000-\u001f\u007f]/.test(String(draft.host ?? ''));
	const limitUploadInvalid = parseNonNegativeInt(draft.limitUpload) === 'invalid';
	const limitDownloadInvalid = parseNonNegativeInt(draft.limitDownload) === 'invalid';
	const readConcurrencyInvalid = parseReadConcurrency(draft.readConcurrency) === 'invalid';
	const hasOptionsError =
		excludesInvalid ||
		iexcludesInvalid ||
		excludeFilesInvalid ||
		excludeIfPresentInvalid ||
		excludeLargerThanInvalid ||
		hostInvalid ||
		limitUploadInvalid ||
		limitDownloadInvalid ||
		readConcurrencyInvalid;

	let warningKey: DraftValidation['warningKey'] = 'backups.config.action.ready';
	if (nameCode === 'required') warningKey = 'backups.config.action.fillRequired';
	else if (nameCode === 'duplicate') warningKey = 'backups.config.action.nameDuplicate';
	else if (cronError || timezoneError) warningKey = 'backups.config.action.invalidCron';
	else if (invalidRetentionFields.length > 0) warningKey = 'backups.config.action.invalidRetention';
	else if (hasOptionsError) warningKey = 'backups.config.action.invalidOptions';
	else if (sourceMissing) warningKey = 'backups.config.action.noSource';
	else if (repoMissing) warningKey = 'backups.config.action.noRepository';

	const valid =
		nameCode === null &&
		!cronError &&
		!timezoneError &&
		!sourceMissing &&
		!repoMissing &&
		!tagsError &&
		invalidRetentionFields.length === 0 &&
		!hasOptionsError;

	return {
		nameCode,
		cronError,
		timezoneError,
		sourceMissing,
		repoMissing,
		tagsError,
		invalidRetentionFields,
		excludesInvalid,
		iexcludesInvalid,
		excludeFilesInvalid,
		excludeIfPresentInvalid,
		excludeLargerThanInvalid,
		hostInvalid,
		limitUploadInvalid,
		limitDownloadInvalid,
		readConcurrencyInvalid,
		valid,
		warningKey: valid ? 'backups.config.action.ready' : warningKey
	};
}

export function draftToWriteInput(draft: BackupDraft): BackupWriteInput {
	const { policy } = parseRetention(draft.retention);
	const limitUpload = parseNonNegativeInt(draft.limitUpload);
	const limitDownload = parseNonNegativeInt(draft.limitDownload);
	const readConcurrency = parseReadConcurrency(draft.readConcurrency);
	return {
		name: draft.name.trim(),
		source_id: draft.source_id.trim(),
		repo_id: draft.repo_id.trim(),
		tags: draft.tags.map((tag) => tag.trim()).filter((tag) => tag.length > 0),
		excludes: parseLineList(draft.excludesText),
		iexcludes: parseLineList(draft.iexcludesText),
		exclude_files: parseLineList(draft.excludeFilesText),
		exclude_caches: Boolean(draft.excludeCaches),
		exclude_if_present: parseLineList(draft.excludeIfPresentText),
		exclude_larger_than: draft.excludeLargerThan.trim(),
		one_file_system: Boolean(draft.oneFileSystem),
		host: draft.host.trim(),
		compression: normalizeCompressionMode(draft.compression),
		skip_if_unchanged: Boolean(draft.skipIfUnchanged),
		limit_upload: typeof limitUpload === 'number' ? limitUpload : 0,
		limit_download: typeof limitDownload === 'number' ? limitDownload : 0,
		read_concurrency: typeof readConcurrency === 'number' ? readConcurrency : 0,
		retention: policy,
		schedule: {
			enabled: draft.schedule.enabled,
			cron_expr: draft.schedule.cronExpr.trim(),
			timezone: draft.schedule.timezone.trim() || 'UTC',
			overlap_policy: draft.schedule.overlapPolicy
		}
	};
}

export function draftToCanonicalYaml(
	draft: BackupDraft,
	sources: Pick<SourceOption, 'id' | 'name'>[],
	repositories: Pick<RepositoryOption, 'id' | 'name'>[]
): string {
	const { policy } = parseRetention(draft.retention);
	const sourceName = sources.find((source) => source.id === draft.source_id)?.name ?? '';
	const repoName = repositories.find((repo) => repo.id === draft.repo_id)?.name ?? '';
	const limitUpload = parseNonNegativeInt(draft.limitUpload);
	const limitDownload = parseNonNegativeInt(draft.limitDownload);
	const readConcurrency = parseReadConcurrency(draft.readConcurrency);
	return buildCanonicalYaml({
		name: draft.name,
		source_name: sourceName,
		repo_name: repoName,
		tags: draft.tags,
		excludes: parseLineList(draft.excludesText),
		iexcludes: parseLineList(draft.iexcludesText),
		exclude_files: parseLineList(draft.excludeFilesText),
		exclude_caches: draft.excludeCaches,
		exclude_if_present: parseLineList(draft.excludeIfPresentText),
		exclude_larger_than: draft.excludeLargerThan.trim(),
		one_file_system: draft.oneFileSystem,
		host: draft.host.trim(),
		compression: normalizeCompressionMode(draft.compression),
		skip_if_unchanged: draft.skipIfUnchanged,
		limit_upload: typeof limitUpload === 'number' ? limitUpload : 0,
		limit_download: typeof limitDownload === 'number' ? limitDownload : 0,
		read_concurrency: typeof readConcurrency === 'number' ? readConcurrency : 0,
		retention: policy,
		schedule: {
			enabled: draft.schedule.enabled,
			cron_expr: draft.schedule.cronExpr,
			timezone: draft.schedule.timezone,
			overlap_policy: draft.schedule.overlapPolicy
		}
	});
}

export function draftFingerprint(draft: BackupDraft): string {
	const retention = { ...draft.retention };
	for (const meta of RETENTION_FIELD_META) {
		retention[meta.field] = retention[meta.field].trim();
	}
	return JSON.stringify({
		name: draft.name,
		tags: draft.tags,
		source_id: draft.source_id,
		repo_id: draft.repo_id,
		schedule: {
			enabled: draft.schedule.enabled,
			cronExpr: draft.schedule.cronExpr.trim(),
			timezone: draft.schedule.timezone,
			overlapPolicy: draft.schedule.overlapPolicy
		},
		retention,
		excludesText: draft.excludesText.trim(),
		iexcludesText: draft.iexcludesText.trim(),
		excludeFilesText: draft.excludeFilesText.trim(),
		excludeIfPresentText: draft.excludeIfPresentText.trim(),
		excludeCaches: Boolean(draft.excludeCaches),
		oneFileSystem: Boolean(draft.oneFileSystem),
		excludeLargerThan: draft.excludeLargerThan.trim(),
		host: draft.host.trim(),
		compression: normalizeCompressionMode(draft.compression),
		skipIfUnchanged: Boolean(draft.skipIfUnchanged),
		limitUpload: String(draft.limitUpload ?? '').trim(),
		limitDownload: String(draft.limitDownload ?? '').trim(),
		readConcurrency: String(draft.readConcurrency ?? '').trim()
	});
}

export function isDraftDirty(draft: BackupDraft, initial: BackupDraft): boolean {
	return draftFingerprint(draft) !== draftFingerprint(initial);
}

export function retentionNaturalSummary(
	retention: RetentionPolicy,
	locale: Locale = 'en'
): string {
	const entries = RETENTION_FIELD_META.filter((meta) => {
		const value = retention[meta.key];
		return typeof value === 'number' && Number.isFinite(value) && value > 0;
	});
	if (entries.length === 0) return translate(locale, 'backups.retention.summary.none');
	const onlyLast =
		entries.length === 1 && entries[0].field === 'keepLast' && typeof retention.keep_last === 'number';
	if (onlyLast) {
		return translate(locale, 'backups.retention.summary.onlyLast', {
			n: retention.keep_last ?? 0
		});
	}
	const parts = entries.map((meta) => {
		const n = retention[meta.key] ?? 0;
		switch (meta.field) {
			case 'keepLast':
				return translate(locale, 'backups.retention.summary.partLast', { n });
			case 'keepDaily':
				return translate(locale, 'backups.retention.summary.partDaily', { n });
			case 'keepWeekly':
				return translate(locale, 'backups.retention.summary.partWeekly', { n });
			case 'keepMonthly':
				return translate(locale, 'backups.retention.summary.partMonthly', { n });
			default:
				return translate(locale, 'backups.retention.summary.partYearly', { n });
		}
	});
	return translate(locale, 'backups.retention.summary.prefix', { parts: parts.join(', ') });
}

export function retentionShortSummary(
	retention: RetentionPolicy | null | undefined,
	locale: Locale = 'en'
): string {
	const source = retention ?? {};
	const last =
		typeof source.keep_last === 'number' && source.keep_last > 0 ? source.keep_last : null;
	const day = typeof source.keep_daily === 'number' && source.keep_daily > 0 ? source.keep_daily : null;
	const week =
		typeof source.keep_weekly === 'number' && source.keep_weekly > 0 ? source.keep_weekly : null;
	const month =
		typeof source.keep_monthly === 'number' && source.keep_monthly > 0 ? source.keep_monthly : null;
	const year =
		typeof source.keep_yearly === 'number' && source.keep_yearly > 0 ? source.keep_yearly : null;

	const onlyLast = last !== null && day === null && week === null && month === null && year === null;
	if (onlyLast) return translate(locale, 'backups.retention.short.last', { n: last });
	const parts: string[] = [];
	if (day !== null) parts.push(translate(locale, 'backups.retention.short.day', { n: day }));
	if (week !== null) parts.push(translate(locale, 'backups.retention.short.week', { n: week }));
	if (month !== null) parts.push(translate(locale, 'backups.retention.short.month', { n: month }));
	if (year !== null) parts.push(translate(locale, 'backups.retention.short.year', { n: year }));
	if (last !== null && parts.length > 0) {
		// Keep the list compact; `last` is part of the policy too.
		parts.unshift(translate(locale, 'backups.retention.short.lastPart', { n: last }));
	}
	if (parts.length === 0) return translate(locale, 'backups.retention.short.none');
	return translate(locale, 'backups.retention.short.prefix', {
		parts: parts.join(' · ')
	});
}
