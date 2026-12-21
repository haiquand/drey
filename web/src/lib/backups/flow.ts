import type { components } from '$lib/api/schema';
import {
	buildScheduleRequest,
	isValidTimezone,
	requiredScheduleForm,
	resolveDefaultTimezone,
	scheduleToForm,
	type ScheduleFormValues,
	type ScheduleRequest
} from '$lib/schedule';

export type Backup = components['schemas']['BackupResponse'];
export type Repository = components['schemas']['RepositoryResponse'];
export type BackupAgent = Pick<components['schemas']['AgentResponse'], 'id' | 'name' | 'online' | 'revoked_at'>;
export type Source = components['schemas']['SourceResponse'];
export type Run = components['schemas']['RunResponse'];
export type CreateBackupRequest = components['schemas']['CreateBackupRequest'];
export type UpdateBackupRequest = components['schemas']['UpdateBackupRequest'];

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

/**
 * Runtime values can arrive as numbers or null from numeric text inputs. Keep
 * the type wide so validation never throws on them.
 */
export type RetentionFieldValue = string | number | null | undefined;

export interface RetentionFields {
	keepLast: RetentionFieldValue;
	keepDaily: RetentionFieldValue;
	keepWeekly: RetentionFieldValue;
	keepMonthly: RetentionFieldValue;
	keepYearly: RetentionFieldValue;
}

export interface BackupFormValues {
	name: string;
	repoId: string;
	sourceId: string;
	tags: string;
	retention: RetentionFields;
	schedule: ScheduleFormValues;
	/** Empty string means Local (Server); otherwise a registered Agent id. */
	agentId?: string;
	/** Newline/comma separated paths evaluated on the remote Agent host. */
	remotePaths?: string;
}

export interface BackupPayload {
	name: string;
	repo_id: string;
	source_id?: string;
	agent_id?: string;
	sources?: string[];
	tags: string[];
	retention: Record<string, number>;
	schedule: ScheduleRequest;
}

export type BackupValidation =
	| { ok: true; payload: BackupPayload }
	| { ok: false; error: string };

export interface BackupApi {
	listRepositories(): Promise<Repository[]>;
	listSources(): Promise<Source[]>;
	listAgents?(): Promise<BackupAgent[]>;
	listBackups(): Promise<Backup[]>;
	createBackup(input: CreateBackupRequest): Promise<Backup>;
	updateBackup(id: string, input: UpdateBackupRequest): Promise<Backup>;
	deleteBackup(id: string): Promise<void>;
	startBackup(id: string): Promise<Run>;
}

export interface BackupsState {
	loading: boolean;
	error: string | null;
	backups: Backup[];
	repositories: Repository[];
	sources: Source[];
	agents: BackupAgent[];
	mutating: boolean;
	runningBackupId: string | null;
}

export function createBackupsState(): BackupsState {
	return {
		loading: false,
		error: null,
		backups: [],
		repositories: [],
		sources: [],
		agents: [],
		mutating: false,
		runningBackupId: null
	};
}

export function emptyBackupForm(
	repoId = '',
	defaultTimezone = 'UTC',
	sourceId = ''
): BackupFormValues {
	return {
		name: '',
		repoId,
		sourceId,
		agentId: '',
		remotePaths: '',
		tags: '',
		retention: {
			keepLast: '',
			keepDaily: '',
			keepWeekly: '',
			keepMonthly: '',
			keepYearly: ''
		},
		schedule: requiredScheduleForm(defaultTimezone)
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

/** Splits newline/comma separated textarea input into trimmed entries. */
export function parseBackupList(raw: string): string[] {
	return raw
		.split(/[\n,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
}

function hasParentSegment(value: string): boolean {
	return value.split(/[\\/]/).includes('..');
}

function retentionNumber(
	label: string,
	raw: RetentionFieldValue
): { value?: number; error?: string } {
	const trimmed =
		typeof raw === 'number'
			? Number.isFinite(raw)
				? String(raw)
				: ''
			: typeof raw === 'string'
				? raw.trim()
				: '';
	if (!trimmed) return {};
	if (!/^\d+$/.test(trimmed) || Number(trimmed) <= 0) {
		return { error: `${label} must be a positive whole number.` };
	}
	return { value: Number(trimmed) };
}

const RETENTION_FIELDS: { field: keyof RetentionFields; key: string; label: string }[] = [
	{ field: 'keepLast', key: 'keep_last', label: 'Keep last' },
	{ field: 'keepDaily', key: 'keep_daily', label: 'Keep daily' },
	{ field: 'keepWeekly', key: 'keep_weekly', label: 'Keep weekly' },
	{ field: 'keepMonthly', key: 'keep_monthly', label: 'Keep monthly' },
	{ field: 'keepYearly', key: 'keep_yearly', label: 'Keep yearly' }
];

function isAbsoluteRemotePath(value: string): boolean {
	return value.startsWith('/') || /^[A-Za-z]:[\\/]/.test(value);
}

export function buildBackupPayload(form: BackupFormValues): BackupValidation {
	const name = form.name.trim();
	if (!name) return { ok: false, error: 'Backup name is required.' };
	const repoId = form.repoId.trim();
	if (!repoId) return { ok: false, error: 'Choose a repository for this backup.' };
	const agentId = (form.agentId ?? '').trim();
	const sourceId = form.sourceId.trim();
	let remotePaths: string[] = [];
	if (agentId) {
		remotePaths = parseBackupList(form.remotePaths ?? '');
		if (remotePaths.length === 0) {
			return { ok: false, error: 'Enter at least one remote source path.' };
		}
		for (const remotePath of remotePaths) {
			if (CONTROL_CHARS.test(remotePath)) {
				return { ok: false, error: 'Remote source paths must not contain control characters.' };
			}
			if (!isAbsoluteRemotePath(remotePath)) {
				return { ok: false, error: 'Remote source paths must be absolute paths.' };
			}
			if (remotePath.split(/[\\/]/).includes('..')) {
				return { ok: false, error: 'Remote source paths must not contain ".." segments.' };
			}
		}
	} else if (!sourceId) {
		return { ok: false, error: 'Choose a source for this backup.' };
	}

	const tags = parseBackupList(form.tags);
	for (const tag of tags) {
		if (CONTROL_CHARS.test(tag)) {
			return { ok: false, error: 'Tags must not contain control characters.' };
		}
	}

	const retention: Record<string, number> = {};
	for (const field of RETENTION_FIELDS) {
		const parsed = retentionNumber(field.label, form.retention[field.field]);
		if (parsed.error) return { ok: false, error: parsed.error };
		if (parsed.value !== undefined) retention[field.key] = parsed.value;
	}

	const schedule = buildScheduleRequest({ ...form.schedule, enabled: true });
	if (!schedule.ok) return { ok: false, error: schedule.error };

	if (agentId) {
		return {
			ok: true,
			payload: {
				name,
				repo_id: repoId,
				source_id: '',
				agent_id: agentId,
				sources: remotePaths,
				tags,
				retention,
				schedule: schedule.payload
			}
		};
	}

	return {
		ok: true,
		payload: {
			name,
			repo_id: repoId,
			source_id: sourceId,
			tags,
			retention,
			schedule: schedule.payload
		}
	};
}

function retentionFieldValue(value: unknown): string {
	if (typeof value === 'number' && Number.isFinite(value)) return String(value);
	if (typeof value === 'string') return value;
	return '';
}

export function backupToForm(backup: Backup, defaultTimezone = 'UTC'): BackupFormValues {
	const retention = (backup.retention ?? {}) as Record<string, unknown>;
	const fields: RetentionFields = {
		keepLast: '',
		keepDaily: '',
		keepWeekly: '',
		keepMonthly: '',
		keepYearly: ''
	};
	for (const field of RETENTION_FIELDS) {
		fields[field.field] = retentionFieldValue(retention[field.key]);
	}
	let schedule = backup.schedule
		? scheduleToForm(backup.schedule)
		: requiredScheduleForm(resolveDefaultTimezone(defaultTimezone));
	if (backup.schedule && !isValidTimezone(schedule.timezone)) {
		schedule = { ...schedule, timezone: resolveDefaultTimezone(defaultTimezone) };
	}
	return {
		name: backup.name,
		repoId: backup.repo_id ?? '',
		sourceId: backup.source_id ?? '',
		agentId: backup.agent_id ?? '',
		remotePaths: backup.agent_id ? (backup.sources ?? []).join('\n') : '',
		tags: (backup.tags ?? []).join('\n'),
		retention: fields,
		schedule: { ...schedule, enabled: true }
	};
}

export function retentionSummary(retention: Record<string, unknown> | undefined): string {
	const source = retention ?? {};
	const parts = RETENTION_FIELDS.flatMap((field) => {
		const value = source[field.key];
		if (typeof value !== 'number' && typeof value !== 'string') return [];
		if (String(value).trim() === '' || String(value) === '0') return [];
		const label = field.label.toLowerCase().replace('keep ', '');
		return [`${label} ${value}`];
	});
	return parts.length > 0 ? parts.join(' · ') : 'No retention policy';
}

function sortBackups(backups: Backup[]): Backup[] {
	return [...backups].sort((left, right) => left.name.localeCompare(right.name));
}

export function repositoryName(repositories: Repository[], repoId: string | undefined): string {
	if (!repoId) return 'No repository';
	return repositories.find((repository) => repository.id === repoId)?.name ?? repoId;
}

export function sourceForBackup(sources: Source[], backup: Backup): Source | undefined {
	if (!backup.source_id) return undefined;
	return sources.find((source) => source.id === backup.source_id);
}

export function sourceName(sources: Source[], sourceId: string | undefined): string {
	if (!sourceId) return 'Unbound source';
	return sources.find((source) => source.id === sourceId)?.name ?? sourceId;
}

/** Bound source paths, falling back to the denormalised backup mirror. */
export function boundSourcePaths(sources: Source[], backup: Backup): string[] {
	return sourceForBackup(sources, backup)?.paths ?? backup.sources ?? [];
}

export async function loadBackups(state: BackupsState, api: BackupApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [backups, repositories, sources, agents] = await Promise.all([
			api.listBackups(),
			api.listRepositories(),
			api.listSources ? api.listSources() : Promise.resolve([]),
			api.listAgents ? api.listAgents() : Promise.resolve([])
		]);
		state.backups = sortBackups(backups);
		state.repositories = [...repositories].sort((left, right) =>
			left.name.localeCompare(right.name)
		);
		state.sources = [...sources].sort((left, right) => left.name.localeCompare(right.name));
		state.agents = [...agents].sort((left, right) => left.name.localeCompare(right.name));
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createBackup(
	state: BackupsState,
	api: BackupApi,
	form: BackupFormValues
): Promise<Backup | null> {
	const validation = buildBackupPayload(form);
	if (!validation.ok) {
		state.error = validation.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	try {
		const created = await api.createBackup(validation.payload);
		state.backups = sortBackups([...state.backups.filter((backup) => backup.id !== created.id), created]);
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateBackup(
	state: BackupsState,
	api: BackupApi,
	backupId: string,
	form: BackupFormValues
): Promise<Backup | null> {
	const validation = buildBackupPayload(form);
	if (!validation.ok) {
		state.error = validation.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	try {
		const updatePayload: BackupPayload = { ...validation.payload };
		if (updatePayload.agent_id === undefined) updatePayload.agent_id = '';
		const updated = await api.updateBackup(backupId, updatePayload);
		state.backups = sortBackups(
			state.backups.map((backup) => (backup.id === backupId ? updated : backup))
		);
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteBackup(
	state: BackupsState,
	api: BackupApi,
	backupId: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	try {
		await api.deleteBackup(backupId);
		state.backups = state.backups.filter((backup) => backup.id !== backupId);
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function runBackup(
	state: BackupsState,
	api: BackupApi,
	backupId: string
): Promise<Run | null> {
	state.runningBackupId = backupId;
	state.error = null;
	try {
		return await api.startBackup(backupId);
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.runningBackupId = null;
	}
}
