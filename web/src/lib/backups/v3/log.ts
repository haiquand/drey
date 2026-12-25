/**
 * Pure parser for restic `--json` backup logs (v0.1.1 #10).
 *
 * Extracts the final summary metrics and human-readable non-status messages
 * while hiding high-frequency `{"message_type":"status",...}` progress lines.
 * Falls back gracefully for plain-text, legacy, or truncated/partial JSON logs.
 */

export interface ParsedBackupSummary {
	snapshot_id?: string;
	files_new?: number;
	files_changed?: number;
	files_unmodified?: number;
	files_deleted?: number;
	total_files_processed?: number;
	data_added?: number;
	total_bytes_processed?: number;
	total_duration_seconds?: number;
}

export interface ParsedBackupLogEntry {
	kind: 'error' | 'warning' | 'info' | 'add' | 'done' | 'stop' | 'text';
	text: string;
}

export interface ParsedBackupLog {
	hasStructuredOutput: boolean;
	summary: ParsedBackupSummary | null;
	entries: ParsedBackupLogEntry[];
	hiddenStatusCount: number;
}

function asFiniteNumber(value: unknown): number | undefined {
	return typeof value === 'number' && Number.isFinite(value) ? value : undefined;
}

function asNonEmptyString(value: unknown): string | undefined {
	if (typeof value !== 'string') return undefined;
	const trimmed = value.trim();
	return trimmed ? trimmed : undefined;
}

function classifyPlainLine(line: string): ParsedBackupLogEntry {
	if (line.includes('[ERR ]')) return { kind: 'error', text: line };
	if (line.includes('[WARN]')) return { kind: 'warning', text: line };
	if (line.includes('[ADD ]')) return { kind: 'add', text: line };
	if (line.includes('[DONE]')) return { kind: 'done', text: line };
	if (line.includes('[STOP]')) return { kind: 'stop', text: line };
	return { kind: 'text', text: line };
}

function formatVerboseStatus(obj: Record<string, unknown>): string | null {
	const action = asNonEmptyString(obj.action);
	const item = asNonEmptyString(obj.item);
	if (action && item) return `${action}: ${item}`;
	if (item) return item;
	const message = asNonEmptyString(obj.message);
	return message ?? null;
}

export function parseBackupLog(rawLines: readonly string[]): ParsedBackupLog {
	let hasStructuredOutput = false;
	let summary: ParsedBackupSummary | null = null;
	let hiddenStatusCount = 0;
	const entries: ParsedBackupLogEntry[] = [];

	for (const raw of rawLines) {
		const line = raw.trimEnd();
		if (!line.trim()) continue;

		const trimmed = line.trim();
		if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
			let parsed: unknown;
			try {
				parsed = JSON.parse(trimmed);
			} catch {
				entries.push(classifyPlainLine(line));
				continue;
			}
			if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
				entries.push(classifyPlainLine(line));
				continue;
			}
			const obj = parsed as Record<string, unknown>;
			const messageType = asNonEmptyString(obj.message_type);
			if (messageType === 'status') {
				hasStructuredOutput = true;
				hiddenStatusCount += 1;
				continue;
			}
			if (messageType === 'summary') {
				hasStructuredOutput = true;
				summary = {
					snapshot_id: asNonEmptyString(obj.snapshot_id),
					files_new: asFiniteNumber(obj.files_new),
					files_changed: asFiniteNumber(obj.files_changed),
					files_unmodified: asFiniteNumber(obj.files_unmodified),
					files_deleted: asFiniteNumber(obj.files_deleted),
					total_files_processed: asFiniteNumber(obj.total_files_processed),
					data_added: asFiniteNumber(obj.data_added),
					total_bytes_processed: asFiniteNumber(obj.total_bytes_processed),
					total_duration_seconds: asFiniteNumber(obj.total_duration)
				};
				continue;
			}
			if (messageType === 'error') {
				hasStructuredOutput = true;
				const errObj =
					obj.error && typeof obj.error === 'object' && !Array.isArray(obj.error)
						? (obj.error as Record<string, unknown>)
						: null;
				const msg =
					asNonEmptyString(obj.message) ??
					(errObj ? asNonEmptyString(errObj.message) : undefined) ??
					line;
				const item = asNonEmptyString(obj.item);
				entries.push({
					kind: 'error',
					text: item ? `${item}: ${msg}` : msg
				});
				continue;
			}
			if (messageType === 'verbose_status') {
				hasStructuredOutput = true;
				const text = formatVerboseStatus(obj);
				if (text) entries.push({ kind: 'info', text });
				continue;
			}
			if (messageType === 'exit_error') {
				hasStructuredOutput = true;
				const msg = asNonEmptyString(obj.message) ?? line;
				entries.push({ kind: 'error', text: msg });
				continue;
			}
			const genericMessage = asNonEmptyString(obj.message);
			if (genericMessage) {
				entries.push({ kind: 'info', text: genericMessage });
				continue;
			}
			entries.push(classifyPlainLine(line));
			continue;
		}

		entries.push(classifyPlainLine(line));
	}

	return {
		hasStructuredOutput,
		summary,
		entries,
		hiddenStatusCount
	};
}
