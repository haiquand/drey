import { describe, expect, it, vi } from 'vitest';
import runsPageSource from '../src/lib/components/RunsView.svelte?raw';
import runsRouteSource from '../src/routes/runs/+page.svelte?raw';
import activityPageSource from '../src/routes/activity/+page.svelte?raw';
import {
	applyRunEvent,
	canRequestCancel,
	cancelRun,
	clampProgressPercent,
	createRunsState,
	finalizeRunProgress,
	formatDuration,
	hasMissingPathWarning,
	isTerminalEvent,
	isTerminalStatus,
	loadRuns,
	backupName,
	refreshRun,
	repositoryName,
	runEventProgressPercent,
	runStatusMeta,
	runWarnings,
	selectRun,
	selectedRun,
	warningMessages,
	type Backup,
	type Repository,
	type Run,
	type RunApi,
	type RunEvent
} from '../src/lib/runs/flow';
import {
	parseRunEvent,
	parseSSEFrame,
	RunStreamError,
	runEventsUrl,
	SSEParser,
	streamRunEvents
} from '../src/lib/runs/sse';

const CREATED_AT = '2026-01-02T03:04:05Z';
const encoder = new TextEncoder();

function repository(overrides: Partial<Repository> = {}): Repository {
	return {
		id: 'repo-1',
		name: 'prod',
		type: 'local',
		location: '/srv/restic/prod',
		managed_by: 'ui',
		origin: 'init',
		password: '***',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function backup(overrides: Partial<Backup> = {}): Backup {
	return {
		id: 'backup-1',
		name: 'nightly',
		repo_id: 'repo-1',
		managed_by: 'ui',
		sources: ['/home/drey'],
		excludes: null,
		tags: null,
		retention: {},
		last_run_status: 'never_run',
		last_snapshot_id: '',
		last_snapshot_size: 0,
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function run(overrides: Partial<Run> = {}): Run {
	return {
		id: 'run-1',
		backup_id: 'backup-1',
		repo_id: 'repo-1',
		operation: 'backup',
		status: 'running',
		summary: {},
		started_at: CREATED_AT,
		cancelable: true,
		...overrides
	};
}

function createFakeApi(runs: Run[] = [run()]): RunApi {
	return {
		listRuns: vi.fn(async () => runs.map((item) => ({ ...item }))),
		getRun: vi.fn(async (id) => runs.find((item) => item.id === id) ?? run({ id })),
		cancelRun: vi.fn(async (id) => run({ id, cancelable: false })),
		listBackups: vi.fn(async () => [backup()]),
		listRepositories: vi.fn(async () => [repository()])
	};
}

describe('incremental SSE parsing', () => {
	it('parses CRLF frames with event, id, retry and data fields', () => {
		const parser = new SSEParser();
		expect(parser.push(': keepalive\r\n')).toEqual([]);
		const frames = parser.push(
			'event: run.started\r\nid: 7\r\nretry: 500\r\ndata: {"type":"run.started","message":"start"}\r\n\r\n'
		);
		expect(frames).toHaveLength(1);
		expect(frames[0]).toMatchObject({
			event: 'run.started',
			id: '7',
			retry: 500,
			data: '{"type":"run.started","message":"start"}'
		});
	});

	it('handles JSON split across arbitrary chunks and multiline data', () => {
		const parser = new SSEParser();
		expect(parser.push('event: run.progress\ndata: {"type":"run.progress",')).toEqual([]);
		const frames = parser.push('"message":"half"}\n\n');
		expect(parseRunEvent(frames[0])).toMatchObject({
			type: 'run.progress',
			message: 'half'
		});

		const multiline = parser.push(
			'event: run.started\ndata: {"type":"run.started",\ndata: "message":"multi"}\n\n'
		);
		expect(parseRunEvent(multiline[0])).toMatchObject({
			type: 'run.started',
			message: 'multi'
		});
	});

	it('flushes a final frame without a trailing blank line and ignores invalid JSON', () => {
		const parser = new SSEParser();
		parser.push('event: run.failed\ndata: {"type":"run.failed","message":"boom"}');
		const flushed = parser.flush();
		expect(parseRunEvent(flushed[0])).toMatchObject({ type: 'run.failed', message: 'boom' });
		expect(parseRunEvent({ event: 'run.failed', data: 'not-json' })).toBeNull();
		expect(parseSSEFrame(': comment only')).toBeNull();
	});
});

describe('authenticated SSE stream', () => {
	it('builds an encoded events URL', () => {
		expect(runEventsUrl('run 1', 'https://drey.example/')).toBe(
			'https://drey.example/api/v1/runs/run%201/events'
		);
		expect(runEventsUrl('run-1')).toBe('/api/v1/runs/run-1/events');
	});

	it('uses fetch with cookie credentials, parses events and stops at a terminal event', async () => {
		const body = new ReadableStream<Uint8Array>({
			start(controller) {
				controller.enqueue(
					encoder.encode(
						'event: run.started\ndata: {"type":"run.started","run_id":"run 1","message":"go"}\n\n'
					)
				);
				controller.enqueue(
					encoder.encode(
						'event: run.completed\ndata: {"type":"run.completed","status":"completed_with_warnings","message":"done"}\n\n'
					)
				);
				controller.close();
			}
		});
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(body, { status: 200 })
		);
		const events: RunEvent[] = [];

		await streamRunEvents({
			runID: 'run 1',
			baseUrl: 'https://drey.example/',
			fetchImpl: fetchMock as unknown as typeof fetch,
			onEvent: (event) => events.push(event)
		});

		expect(fetchMock).toHaveBeenCalledOnce();
		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toBe('https://drey.example/api/v1/runs/run%201/events');
		expect(init?.credentials).toBe('include');
		expect(init?.headers).toMatchObject({ Accept: 'text/event-stream' });
		expect(init?.headers).not.toHaveProperty('Authorization');
		expect(events.map((event) => event.type)).toEqual(['run.started', 'run.completed']);
		expect(events[1].status).toBe('completed_with_warnings');
	});

	it('never attaches a bearer token from browser storage', async () => {
		const body = new ReadableStream<Uint8Array>({
			start(controller) {
				controller.enqueue(
					encoder.encode(
						'event: run.completed\ndata: {"type":"run.completed","status":"completed","run_id":"run-1"}\n\n'
					)
				);
				controller.close();
			}
		});
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) => new Response(body, { status: 200 })
		);
		const events: RunEvent[] = [];
		await streamRunEvents({
			runID: 'run-1',
			fetchImpl: fetchMock as unknown as typeof fetch,
			onEvent: (event) => events.push(event)
		});
		expect(fetchMock).toHaveBeenCalledOnce();
		const [, init] = fetchMock.mock.calls[0];
		expect(init?.credentials).toBe('include');
		expect(init?.headers).not.toHaveProperty('Authorization');
		expect(events.map((event) => event.type)).toEqual(['run.completed']);
	});

	it('surfaces problem details from a failed stream response', async () => {
		const fetchMock = vi.fn(
			async () =>
				new Response(JSON.stringify({ detail: 'run not found' }), {
					status: 404,
					headers: { 'content-type': 'application/problem+json' }
				})
		);
		const error = await streamRunEvents({
			runID: 'missing',
			fetchImpl: fetchMock as unknown as typeof fetch,
			onEvent: vi.fn()
		}).catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(RunStreamError);
		expect((error as RunStreamError).message).toBe('run not found');
		expect((error as RunStreamError).status).toBe(404);
	});

	it('aborts the reader when the caller aborts the stream', async () => {
		const cancelMock = vi.fn();
		const body = new ReadableStream<Uint8Array>({
			start(controller) {
				controller.enqueue(
					encoder.encode('event: run.started\ndata: {"type":"run.started"}\n\n')
				);
			},
			cancel: cancelMock
		});
		const fetchMock = vi.fn(async () => new Response(body, { status: 200 }));
		const controller = new AbortController();
		const events: RunEvent[] = [];
		const promise = streamRunEvents({
			runID: 'run-1',
			fetchImpl: fetchMock as unknown as typeof fetch,
			signal: controller.signal,
			onEvent: (event) => events.push(event)
		});

		await vi.waitFor(() => expect(events.length).toBe(1));
		controller.abort();
		await expect(promise).resolves.toBeUndefined();
		expect(cancelMock).toHaveBeenCalledOnce();
	});
});

describe('runs state and status handling', () => {
	it('loads runs newest-first with backup and repository labels', async () => {
		const api = createFakeApi([
			run({ id: 'old', started_at: '2026-01-01T00:00:00Z' }),
			run({ id: 'new', started_at: '2026-01-03T00:00:00Z' })
		]);
		const state = createRunsState();

		await loadRuns(state, api);

		expect(state.runs.map((item) => item.id)).toEqual(['new', 'old']);
		expect(backupName(state.backups, 'backup-1')).toBe('nightly');
		expect(repositoryName(state.repositories, 'repo-1')).toBe('prod');
		expect(state.loading).toBe(false);
	});

	it('selects a run and applies live events including completed_with_warnings', async () => {
		const api = createFakeApi();
		const state = createRunsState();
		await loadRuns(state, api);
		await selectRun(state, api, 'run-1');

		expect(state.selectedId).toBe('run-1');
		expect(state.streamState).toBe('connecting');
		expect(selectedRun(state)?.id).toBe('run-1');

		const terminal = applyRunEvent(state, {
			type: 'run.completed',
			run_id: 'run-1',
			status: 'completed_with_warnings',
			exit_code: 3,
			time: '2026-01-02T03:10:00Z',
			message: 'completed with warnings'
		});

		expect(terminal).toBe(true);
		expect(state.events).toHaveLength(1);
		expect(selectedRun(state)?.status).toBe('completed_with_warnings');
		expect(selectedRun(state)?.exit_code).toBe(3);
		expect(selectedRun(state)?.finished_at).toBe('2026-01-02T03:10:00Z');
		expect(selectedRun(state)?.cancelable).toBe(false);
		expect(runStatusMeta('completed_with_warnings')).toEqual({
			label: 'Completed with warnings',
			variant: 'warning'
		});
		expect(isTerminalStatus('completed_with_warnings')).toBe(true);
		expect(isTerminalEvent({ type: 'run.progress' })).toBe(false);
	});

	it('cancels the selected run and updates its cancelable state', async () => {
		const api = createFakeApi();
		const state = createRunsState();
		await loadRuns(state, api);
		await selectRun(state, api, 'run-1');

		const canceled = await cancelRun(state, api, 'run-1');

		expect(canceled).toBe(true);
		expect(api.cancelRun).toHaveBeenCalledWith('run-1');
		expect(selectedRun(state)?.cancelable).toBe(false);
		expect(state.canceling).toBe(false);
		expect(state.error).toBeNull();
	});

	it('extracts persisted missing-path warnings from run summaries and live events', async () => {
		const persisted = run({
			status: 'completed_with_warnings',
			summary: {
				warnings: [
					{ message: 'source path does not exist: /missing', source: 'path_missing', item: '/missing' }
				]
			}
		});
		expect(runWarnings(persisted)).toEqual(['source path does not exist: /missing']);
		expect(hasMissingPathWarning(runWarnings(persisted))).toBe(true);
		expect(warningMessages(['first', { message: 'second' }, 'first'])).toEqual(['first', 'second']);

		const api = createFakeApi();
		const state = createRunsState();
		await loadRuns(state, api);
		await selectRun(state, api, 'run-1');
		applyRunEvent(state, {
			type: 'run.completed',
			run_id: 'run-1',
			status: 'completed_with_warnings',
			warnings: [{ message: 'source path does not exist: /gone', source: 'path_missing' }],
			time: '2026-01-02T03:10:00Z'
		});
		const selected = selectedRun(state);
		expect(runWarnings(selected ?? {})).toEqual(['source path does not exist: /gone']);
	});

	it('refetches the persisted run after a terminal SSE event to pick up warnings', async () => {
		const api = createFakeApi();
		const state = createRunsState();
		await loadRuns(state, api);
		await selectRun(state, api, 'run-1');

		const terminal = applyRunEvent(state, {
			type: 'run.completed',
			run_id: 'run-1',
			status: 'completed',
			exit_code: 0,
			time: '2026-01-02T03:10:00Z',
			message: 'completed'
		});
		expect(terminal).toBe(true);
		expect(selectedRun(state)?.status).toBe('completed');
		expect(runWarnings(selectedRun(state) ?? {})).toEqual([]);

		vi.mocked(api.getRun).mockResolvedValueOnce(
			run({
				id: 'run-1',
				status: 'completed_with_warnings',
				exit_code: 0,
				finished_at: '2026-01-02T03:10:01Z',
				cancelable: false,
				summary: {
					warnings: [
						{
							message: 'source path does not exist: /missing/path',
							source: 'path_missing',
							item: '/missing/path'
						}
					]
				}
			})
		);

		const refreshed = await refreshRun(state, api, 'run-1');

		expect(api.getRun).toHaveBeenCalledWith('run-1');
		expect(refreshed?.status).toBe('completed_with_warnings');
		expect(selectedRun(state)).toMatchObject({
			status: 'completed_with_warnings',
			exit_code: 0,
			finished_at: '2026-01-02T03:10:01Z',
			cancelable: false
		});
		expect(runWarnings(selectedRun(state) ?? {})).toEqual([
			'source path does not exist: /missing/path'
		]);
	});

	it('never downgrades a terminal run to a lagging non-terminal row', async () => {
		const api = createFakeApi();
		const state = createRunsState();
		await loadRuns(state, api);
		await selectRun(state, api, 'run-1');
		applyRunEvent(state, {
			type: 'run.completed',
			run_id: 'run-1',
			status: 'completed',
			exit_code: 0,
			time: '2026-01-02T03:10:00Z',
			message: 'completed'
		});
		expect(selectedRun(state)?.status).toBe('completed');

		vi.mocked(api.getRun)
			.mockResolvedValueOnce(run({ id: 'run-1', status: 'running', cancelable: true }))
			.mockResolvedValueOnce(
				run({
					id: 'run-1',
					status: 'completed_with_warnings',
					exit_code: 0,
					finished_at: '2026-01-02T03:10:01Z',
					cancelable: false,
					summary: {
						warnings: [
							{
								message: 'source path does not exist: /lagging/path',
								source: 'path_missing',
								item: '/lagging/path'
							}
						]
					}
				})
			);

		const refreshed = await refreshRun(state, api, 'run-1', { retryDelayMs: 0 });

		expect(api.getRun).toHaveBeenCalledTimes(2);
		expect(refreshed?.status).toBe('completed_with_warnings');
		expect(selectedRun(state)?.status).toBe('completed_with_warnings');
		expect(runWarnings(selectedRun(state) ?? {})).toEqual([
			'source path does not exist: /lagging/path'
		]);
	});

	it('keeps the terminal row when bounded retries only return non-terminal rows', async () => {
		const api = createFakeApi();
		const state = createRunsState();
		await loadRuns(state, api);
		await selectRun(state, api, 'run-1');
		applyRunEvent(state, {
			type: 'run.completed',
			run_id: 'run-1',
			status: 'completed',
			exit_code: 0,
			time: '2026-01-02T03:10:00Z',
			message: 'completed'
		});
		vi.mocked(api.getRun).mockResolvedValue(
			run({ id: 'run-1', status: 'running', cancelable: true })
		);

		const refreshed = await refreshRun(state, api, 'run-1', { retryDelayMs: 0 });

		expect(api.getRun).toHaveBeenCalledTimes(5);
		expect(refreshed?.status).toBe('completed');
		expect(selectedRun(state)?.status).toBe('completed');
		expect(selectedRun(state)?.cancelable).toBe(false);
	});

	it('refreshes the persisted run from connectRun after a terminal event', () => {
		expect(runsRouteSource).toContain('RunsView');
		expect(activityPageSource).toContain('RunsView');
		expect(runsPageSource).toContain("from '$lib/runs/sse'");
		expect(runsPageSource).toContain('sawTerminalEvent = true');
		expect(runsPageSource).toContain('await refreshRun(runsState, api, runId)');
	});

	it('computes event progress from percent_done or byte counts', () => {
		expect(clampProgressPercent(Number.NaN)).toBe(0);
		expect(clampProgressPercent(-5)).toBe(0);
		expect(clampProgressPercent(150)).toBe(100);
		expect(runEventProgressPercent({ type: 'run.progress', progress: { percent_done: 0.344 } })).toBe(34);
		expect(
			runEventProgressPercent({
				type: 'run.progress',
				progress: { bytes_done: 50, total_bytes: 200 }
			})
		).toBe(25);
		expect(runEventProgressPercent({ type: 'run.progress', progress: {} })).toBe(0);
	});

	it.each([
		['running', 34, 34],
		['completed', 34, 100],
		['completed_with_warnings', 34, 100],
		['failed', 34, 34],
		['canceled', 34, 34],
		['interrupted', 34, 34]
	])('finalizes %s progress from %i%% to %i%%', (status, current, expected) => {
		expect(finalizeRunProgress(status, current)).toBe(expected);
	});

	it('only allows canceling non-terminal, cancelable runs', () => {
		expect(canRequestCancel({ status: 'running', cancelable: true })).toBe(true);
		expect(canRequestCancel({ status: 'running', cancelable: false })).toBe(false);
		expect(canRequestCancel({ status: 'completed', cancelable: true })).toBe(false);
		expect(canRequestCancel({ status: 'completed_with_warnings', cancelable: true })).toBe(false);
		expect(canRequestCancel({ status: 'failed', cancelable: true })).toBe(false);
		expect(canRequestCancel({ status: 'canceled', cancelable: true })).toBe(false);
		expect(canRequestCancel({ status: 'interrupted', cancelable: true })).toBe(false);
	});

	it('renders terminal progress at 100% and hides Cancel run for terminal runs', () => {
		expect(runsPageSource).toContain('finalizeRunProgress');
		expect(runsPageSource).toContain('selectedTerminal');
		expect(runsPageSource).toContain('selectedSuccessTerminal');
		expect(runsPageSource).toContain('{#if !selectedTerminal}');
		expect(runsPageSource).toContain('canRequestCancel(selected)');
		expect(runsPageSource).toContain('liveProgressPercent');
	});

	it('formats durations defensively', () => {
		expect(formatDuration('2026-01-01T00:00:00Z', '2026-01-01T00:01:05Z')).toBe('1m 5s');
		expect(formatDuration('2026-01-01T00:00:00Z', undefined)).toBe('In progress');
		expect(formatDuration('bad', '2026-01-01T00:00:00Z')).toBe('—');
	});
});
