import type { CompressionMode, OverlapPolicy, RetentionPolicy } from './model';

export interface CanonicalYamlInput {
	name: string;
	repo_name: string;
	source_name: string;
	tags: string[];
	excludes?: string[];
	iexcludes?: string[];
	exclude_files?: string[];
	exclude_caches?: boolean;
	exclude_if_present?: string[];
	exclude_larger_than?: string;
	one_file_system?: boolean;
	host?: string;
	compression?: CompressionMode;
	skip_if_unchanged?: boolean;
	limit_upload?: number;
	limit_download?: number;
	read_concurrency?: number;
	retention: RetentionPolicy;
	schedule: {
		enabled: boolean;
		cron_expr: string;
		timezone: string;
		overlap_policy: OverlapPolicy;
	};
}

const SAFE_SCALAR = /^[A-Za-z0-9_./-]+$/;

function quoteScalar(value: string, forceDouble = false): string {
	if (!forceDouble && SAFE_SCALAR.test(value) && value !== '') return value;
	return JSON.stringify(value);
}

function quoteDouble(value: string): string {
	return JSON.stringify(value);
}

const RETENTION_KEYS: (keyof RetentionPolicy)[] = [
	'keep_last',
	'keep_daily',
	'keep_weekly',
	'keep_monthly',
	'keep_yearly'
];

/** Builds clean canonical YAML, omitting empty optional keys and disabled `on:`. */
export function buildCanonicalYaml(input: CanonicalYamlInput): string {
	const lines: string[] = ['version: 1'];
	lines.push(`name: ${quoteScalar(input.name.trim() || '')}`);
	lines.push(`repo_name: ${quoteScalar(input.repo_name.trim() || '')}`);
	lines.push(`source_name: ${quoteScalar(input.source_name.trim() || '')}`);

	const appendList = (key: string, values: string[] | undefined) => {
		const cleaned = (values ?? []).map((item) => item.trim()).filter((item) => item.length > 0);
		if (cleaned.length > 0) {
			lines.push(`${key}:`);
			for (const item of cleaned) {
				lines.push(`  - ${quoteScalar(item)}`);
			}
		}
	};
	appendList('excludes', input.excludes);
	appendList('iexcludes', input.iexcludes);
	appendList('exclude_files', input.exclude_files);
	if (input.exclude_caches) lines.push('exclude_caches: true');
	appendList('exclude_if_present', input.exclude_if_present);
	if (input.exclude_larger_than?.trim()) {
		lines.push(`exclude_larger_than: ${quoteScalar(input.exclude_larger_than.trim())}`);
	}
	if (input.one_file_system) lines.push('one_file_system: true');
	if (input.host?.trim()) lines.push(`host: ${quoteScalar(input.host.trim())}`);
	if (input.compression && input.compression !== 'auto') {
		lines.push(`compression: ${quoteScalar(input.compression)}`);
	}
	if (input.skip_if_unchanged) lines.push('skip_if_unchanged: true');
	if (typeof input.limit_upload === 'number' && input.limit_upload > 0) {
		lines.push(`limit_upload: ${Math.trunc(input.limit_upload)}`);
	}
	if (typeof input.limit_download === 'number' && input.limit_download > 0) {
		lines.push(`limit_download: ${Math.trunc(input.limit_download)}`);
	}
	if (typeof input.read_concurrency === 'number' && input.read_concurrency > 0) {
		lines.push(`read_concurrency: ${Math.trunc(input.read_concurrency)}`);
	}

	const tags = input.tags.map((tag) => tag.trim()).filter((tag) => tag.length > 0);
	if (tags.length > 0) {
		lines.push(`tags: [${tags.map((tag) => quoteScalar(tag)).join(', ')}]`);
	}

	const retentionLines: string[] = [];
	for (const key of RETENTION_KEYS) {
		const value = input.retention[key];
		if (typeof value === 'number' && Number.isFinite(value) && value > 0) {
			retentionLines.push(`  ${key}: ${Math.trunc(value)}`);
		}
	}
	if (retentionLines.length > 0) {
		lines.push('retention:');
		lines.push(...retentionLines);
	}

	if (input.schedule.enabled) {
		lines.push('on:');
		lines.push(`  cron: ${quoteDouble(input.schedule.cron_expr.trim())}`);
		lines.push(`  timezone: ${quoteScalar(input.schedule.timezone.trim() || 'UTC')}`);
		lines.push(`  overlap: ${quoteScalar(input.schedule.overlap_policy)}`);
	}

	return `${lines.join('\n')}\n`;
}

export type YamlTokenKind = 'plain' | 'key' | 'string' | 'number' | 'punct' | 'comment';

export interface YamlToken {
	text: string;
	kind: YamlTokenKind;
}

/** Tokenizes a single YAML line for safe, interpolation-only highlighting. */
export function tokenizeYamlLine(line: string): YamlToken[] {
	const keyMatch = /^(\s*)([A-Za-z0-9_]+)(:)(.*)$/.exec(line);
	if (!keyMatch) {
		return [{ text: line || ' ', kind: 'plain' }];
	}
	const [, indent, key, colon, rest] = keyMatch;
	const tokens: YamlToken[] = [
		{ text: indent, kind: 'plain' },
		{ text: key, kind: 'key' },
		{ text: colon, kind: 'punct' }
	];
	if (rest === '') return tokens;

	const value = rest.trimStart();
	const leading = rest.slice(0, rest.length - value.length);
	if (leading) tokens.push({ text: leading, kind: 'plain' });

	if (value === '') return tokens;

	if (value.startsWith('"') && value.endsWith('"') && value.length >= 2) {
		tokens.push({ text: value, kind: 'string' });
		return tokens;
	}
	if (value.startsWith('[') && value.endsWith(']')) {
		const inner = value.slice(1, -1);
		tokens.push({ text: '[', kind: 'punct' });
		const items = inner.split(',');
		items.forEach((item, index) => {
			const trimmed = item.trim();
			if (trimmed) {
				const isQuoted = trimmed.startsWith('"') && trimmed.endsWith('"');
				tokens.push({ text: isQuoted ? trimmed : trimmed, kind: isQuoted ? 'string' : 'plain' });
			}
			if (index < items.length - 1) tokens.push({ text: ', ', kind: 'punct' });
		});
		tokens.push({ text: ']', kind: 'punct' });
		return tokens;
	}
	if (/^-?\d+$/.test(value)) {
		tokens.push({ text: value, kind: 'number' });
		return tokens;
	}
	tokens.push({ text: value, kind: 'plain' });
	return tokens;
}

export function yamlTokenClass(kind: YamlTokenKind): string {
	switch (kind) {
		case 'key':
			return 'text-sky-700 dark:text-sky-400';
		case 'string':
			return 'text-emerald-700 dark:text-emerald-400';
		case 'number':
			return 'text-amber-700 dark:text-amber-400';
		case 'punct':
			return 'text-muted-foreground';
		default:
			return 'text-foreground';
	}
}
