import type { components } from '$lib/api/schema';

export type Run = components['schemas']['RunResponse'];
export type Backup = components['schemas']['BackupResponse'];
export type Repository = components['schemas']['RepositoryResponse'];
export type RunAgent = Pick<components['schemas']['AgentResponse'], 'id' | 'name' | 'online' | 'revoked_at'>;

export type RunStatus =
	| 'running'
	| 'completed'
	| 'completed_with_warnings'
	| 'failed'
	| 'interrupted'
	| 'canceled';

export type StreamState = 'idle' | 'connecting' | 'live' | 'closed' | 'error';

export interface RunProgress {
	percent_done?: number;
	total_files?: number;
	files_done?: number;
	total_bytes?: number;
	bytes_done?: number;
	seconds_elapsed?: number;
	current_files?: string[] | null;
}

export interface RunWarning {
	message?: string;
	during?: string;
	item?: string;
	source?: string;
}

export interface RunSummary {
	files_new?: number;
	files_changed?: number;
	files_unmodified?: number;
	dirs_new?: number;
	dirs_changed?: number;
	dirs_unmodified?: number;
	data_blobs?: number;
	tree_blobs?: number;
	data_added?: number;
	data_added_packed?: number;
	total_files_processed?: number;
	total_bytes_processed?: number;
	total_duration?: number;
	backup_start?: string;
	backup_end?: string;
	snapshot_id?: string;
	dry_run?: boolean;
	warnings?: unknown;
	restic?: { warnings?: unknown } & Record<string, unknown>;
	[key: string]: unknown;
}

/** Extracts a display message from a persisted or streamed run warning. */
export function warningMessage(warning: unknown): string {
	if (typeof warning === 'string') return warning.trim();
	if (warning && typeof warning === 'object') {
		const record = warning as RunWarning & { message?: unknown };
		if (typeof record.message === 'string' && record.message.trim()) return record.message.trim();
		if (typeof record.item === 'string' && record.item.trim()) return record.item.trim();
	}
	return '';
}

/** Normalizes warning lists that may contain strings or core.Warning objects. */
export function warningMessages(value: unknown): string[] {
	if (typeof value === 'string') return value.trim() ? [value.trim()] : [];
	if (!Array.isArray(value)) return [];
	const messages: string[] = [];
	for (const item of value) {
		const message = warningMessage(item);
		if (message && !messages.includes(message)) messages.push(message);
	}
	return messages;
}

/** Reads persisted warnings from a RunResponse summary document (or top-level field). */
export function runWarnings(run: { summary?: unknown; warnings?: unknown }): string[] {
	const messages: string[] = [];
	const add = (value: unknown) => {
		for (const message of warningMessages(value)) {
			if (!messages.includes(message)) messages.push(message);
		}
	};
	add(run.warnings);
	const summary = run.summary;
	if (summary && typeof summary === 'object') {
		const doc = summary as { warnings?: unknown; restic?: { warnings?: unknown } };
		add(doc.warnings);
		add(doc.restic?.warnings);
	}
	return messages;
}

export function hasMissingPathWarning(messages: string[]): boolean {
	return messages.some((message) => /source path does not exist|missing/i.test(message));
}

/** The transport-agnostic event written by the Go SSE endpoint. */
export interface RunEvent {
	sequence?: number;
	time?: string;
	run_id?: string;
	repository?: string;
	operation?: string;
	type: string;
	message?: string;
	progress?: RunProgress;
	summary?: RunSummary;
	snapshot_id?: string;
	status?: string;
	exit_code?: number;
	warnings?: RunWarning[] | null;
	error?: string;
}

export interface RunApi {
	listRuns(): Promise<Run[]>;
	getRun(id: string): Promise<Run>;
	cancelRun(id: string): Promise<Run>;
	listBackups(): Promise<Backup[]>;
	listRepositories(): Promise<Repository[]>;
	listAgents?(): Promise<RunAgent[]>;
}

export interface RunsState {
	loading: boolean;
	error: string | null;
	runs: Run[];
	backups: Backup[];
	repositories: Repository[];
	agents: RunAgent[];
	selectedId: string | null;
	events: RunEvent[];
	streamState: StreamState;
	streamError: string | null;
	canceling: boolean;
}

export function createRunsState(): RunsState {
	return {
		loading: false,
		error: null,
		runs: [],
		backups: [],
		repositories: [],
		agents: [],
		selectedId: null,
		events: [],
		streamState: 'idle',
		streamError: null,
		canceling: false
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

const STATUS_META: Record<RunStatus, { label: string; variant: 'default' | 'success' | 'warning' | 'muted' | 'danger' }> = {
	running: { label: 'Running', variant: 'default' },
	completed: { label: 'Completed', variant: 'success' },
	completed_with_warnings: { label: 'Completed with warnings', variant: 'warning' },
	failed: { label: 'Failed', variant: 'danger' },
	interrupted: { label: 'Interrupted', variant: 'warning' },
	canceled: { label: 'Canceled', variant: 'muted' }
};

export function runStatusMeta(status: string): {
	label: string;
	variant: 'default' | 'success' | 'warning' | 'muted' | 'danger';
} {
	return STATUS_META[status as RunStatus] ?? { label: status || 'Unknown', variant: 'muted' };
}

export function isTerminalStatus(status: string): boolean {
	return (
		status === 'completed' ||
		status === 'completed_with_warnings' ||
		status === 'failed' ||
		status === 'interrupted' ||
		status === 'canceled'
	);
}

export function isTerminalEvent(event: RunEvent): boolean {
	if (
		event.type === 'run.completed' ||
		event.type === 'run.failed' ||
		event.type === 'run.canceled' ||
		event.type === 'run.interrupted'
	) {
		return true;
	}
	return typeof event.status === 'string' && isTerminalStatus(event.status);
}

export function clampProgressPercent(value: number): number {
	if (!Number.isFinite(value)) return 0;
	return Math.max(0, Math.min(100, Math.round(value)));
}

/** Computes a progress event's displayed percentage from restic progress fields. */
export function runEventProgressPercent(event: RunEvent): number {
	const percent = event.progress?.percent_done;
	if (typeof percent === 'number' && Number.isFinite(percent)) {
		return clampProgressPercent(percent * 100);
	}
	const done = event.progress?.bytes_done ?? 0;
	const total = event.progress?.total_bytes ?? 0;
	return total > 0 ? clampProgressPercent((done / total) * 100) : 0;
}

/**
 * Resolves the displayed progress once a run reaches a terminal state. Only
 * successful terminal runs converge on 100%; failed/canceled/interrupted runs
 * keep their last recorded percentage instead of pretending they finished.
 */
export function finalizeRunProgress(status: string, currentPercent: number): number {
	const clamped = clampProgressPercent(currentPercent);
	if (status === 'completed' || status === 'completed_with_warnings') return 100;
	return clamped;
}

/** Cancel is only available while a run is non-terminal and cancelable. */
export function canRequestCancel(run: { status: string; cancelable?: boolean }): boolean {
	return !isTerminalStatus(run.status) && run.cancelable !== false;
}

export function selectedRun(state: RunsState): Run | undefined {
	return state.runs.find((run) => run.id === state.selectedId);
}

export function backupName(backups: Backup[], backupId: string | undefined): string {
	if (!backupId) return 'Ad-hoc run';
	return backups.find((backup) => backup.id === backupId)?.name ?? backupId;
}

export function repositoryName(repositories: Repository[], repoId: string): string {
	return repositories.find((repository) => repository.id === repoId)?.name ?? repoId;
}

export function runNodeName(agents: { id: string; name: string }[], agentId: string | undefined): string {
	if (!agentId) return 'Local (Server)';
	return agents.find((agent) => agent.id === agentId)?.name ?? agentId;
}

function startedMillis(run: Run): number {
	const value = Date.parse(run.started_at);
	return Number.isNaN(value) ? 0 : value;
}

function sortRuns(runs: Run[]): Run[] {
	return [...runs].sort((left, right) => startedMillis(right) - startedMillis(left));
}

function upsertRun(runs: Run[], run: Run): Run[] {
	return sortRuns([...runs.filter((item) => item.id !== run.id), run]);
}

export async function loadRuns(state: RunsState, api: RunApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		const [runs, backups, repositories, agents] = await Promise.all([
			api.listRuns(),
			api.listBackups(),
			api.listRepositories(),
			api.listAgents ? api.listAgents() : Promise.resolve([])
		]);
		state.runs = sortRuns(runs);
		state.backups = backups;
		state.repositories = [...repositories].sort((left, right) =>
			left.name.localeCompare(right.name)
		);
		state.agents = [...agents].sort((left, right) => left.name.localeCompare(right.name));
		if (state.selectedId && !state.runs.some((run) => run.id === state.selectedId)) {
			state.selectedId = null;
			state.events = [];
			state.streamState = 'idle';
		}
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function selectRun(
	state: RunsState,
	api: RunApi,
	runId: string
): Promise<Run | null> {
	state.selectedId = runId;
	state.events = [];
	state.streamError = null;
	state.streamState = 'connecting';
	const known = state.runs.find((run) => run.id === runId);
	if (known) return known;
	try {
		const run = await api.getRun(runId);
		if (state.selectedId !== runId) return null;
		state.runs = upsertRun(state.runs, run);
		return run;
	} catch (error) {
		if (state.selectedId === runId) {
			state.streamState = 'error';
			state.streamError = describeError(error);
		}
		return null;
	}
}

export function applyRunEvent(state: RunsState, event: RunEvent): boolean {
	state.events = [...state.events, event].slice(-2000);
	const runId = event.run_id ?? state.selectedId;
	if (runId === state.selectedId) {
		const current = selectedRun(state);
		if (current) {
			const next: Run = { ...current };
			if (typeof event.status === 'string' && event.status) next.status = event.status;
			if (typeof event.exit_code === 'number') next.exit_code = event.exit_code;
			if (typeof event.snapshot_id === 'string' && event.snapshot_id) {
				next.snapshot_id = event.snapshot_id;
			}
			if (event.summary) next.summary = event.summary;
			if (event.warnings && event.warnings.length > 0) {
				const current =
					next.summary && typeof next.summary === 'object'
						? { ...(next.summary as RunSummary) }
						: ({} as RunSummary);
				const existing = Array.isArray(current.warnings) ? current.warnings : [];
				current.warnings = [...existing, ...event.warnings];
				next.summary = current;
			}
			if (event.error) next.error = event.error;
			if (event.type === 'run.failed' && !next.error && event.message) next.error = event.message;
			if (isTerminalEvent(event)) {
				next.cancelable = false;
				if (event.time) next.finished_at = event.time;
			}
			state.runs = upsertRun(state.runs, next);
		}
	}
	return isTerminalEvent(event);
}

export interface RefreshRunOptions {
	maxAttempts?: number;
	retryDelayMs?: number;
}

const REFRESH_RUN_MAX_ATTEMPTS = 5;
const REFRESH_RUN_RETRY_DELAY_MS = 50;

function retryDelay(ms: number): Promise<void> {
	if (ms <= 0) return Promise.resolve();
	return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Refetches one persisted run and upserts it into state. The SSE stream can
 * emit a terminal event before the server persists post-processing such as
 * missing-path warnings, so the runs page calls this after every terminal
 * event to converge on the stored status and summary. If the run in state is
 * already terminal, a lagging non-terminal persisted row must never downgrade
 * it; retry with bounded backoff until the persisted row is terminal.
 */
export async function refreshRun(
	state: RunsState,
	api: RunApi,
	runId = state.selectedId,
	options: RefreshRunOptions = {}
): Promise<Run | null> {
	if (!runId) return null;
	const current = state.runs.find((run) => run.id === runId);
	const guardTerminal = current !== undefined && isTerminalStatus(current.status);
	try {
		if (!guardTerminal) {
			const refreshed = await api.getRun(runId);
			state.runs = upsertRun(state.runs, refreshed);
			return refreshed;
		}
		const maxAttempts = Math.max(1, options.maxAttempts ?? REFRESH_RUN_MAX_ATTEMPTS);
		const baseDelay = Math.max(0, options.retryDelayMs ?? REFRESH_RUN_RETRY_DELAY_MS);
		for (let attempt = 0; attempt < maxAttempts; attempt += 1) {
			const refreshed = await api.getRun(runId);
			if (isTerminalStatus(refreshed.status)) {
				state.runs = upsertRun(state.runs, refreshed);
				return refreshed;
			}
			if (attempt < maxAttempts - 1) {
				await retryDelay(baseDelay * 2 ** attempt);
			}
		}
		return state.runs.find((run) => run.id === runId) ?? current ?? null;
	} catch (error) {
		if (state.selectedId === runId) {
			state.streamError = describeError(error);
		}
		return null;
	}
}

export async function cancelRun(
	state: RunsState,
	api: RunApi,
	runId = state.selectedId
): Promise<boolean> {
	if (!runId) {
		state.error = 'Select a run before canceling it.';
		return false;
	}
	state.canceling = true;
	state.error = null;
	try {
		const updated = await api.cancelRun(runId);
		state.runs = upsertRun(state.runs, updated);
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.canceling = false;
	}
}

export function formatRunTime(value: string | undefined): string {
	if (!value) return '—';
	const date = new Date(value);
	if (Number.isNaN(date.getTime())) return value;
	return new Intl.DateTimeFormat(undefined, {
		dateStyle: 'medium',
		timeStyle: 'short'
	}).format(date);
}

export function formatDuration(startedAt: string, finishedAt: string | undefined): string {
	if (!finishedAt) return 'In progress';
	const start = Date.parse(startedAt);
	const end = Date.parse(finishedAt);
	if (Number.isNaN(start) || Number.isNaN(end) || end < start) return '—';
	const seconds = Math.round((end - start) / 1000);
	if (seconds < 60) return `${seconds}s`;
	const minutes = Math.floor(seconds / 60);
	const rest = seconds % 60;
	if (minutes < 60) return `${minutes}m ${rest}s`;
	const hours = Math.floor(minutes / 60);
	return `${hours}h ${minutes % 60}m`;
}
