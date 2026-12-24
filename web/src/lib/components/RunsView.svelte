<script lang="ts">
	let { embedded = false }: { embedded?: boolean } = $props();
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createRunsApi } from '$lib/runs/client';
	import {
		applyRunEvent,
		canRequestCancel,
		cancelRun,
		createRunsState,
		finalizeRunProgress,
		formatDuration,
		formatRunTime,
		hasMissingPathWarning,
		isTerminalStatus,
		loadRuns,
		backupName,
		repositoryName,
		refreshRun,
		runEventProgressPercent,
		runNodeName,
		runStatusMeta,
		runWarnings,
		selectRun,
		selectedRun,
		type Run,
		type RunsState,
		type StreamState
	} from '$lib/runs/flow';
	import { RunStreamError, streamRunEvents } from '$lib/runs/sse';

	const api = createRunsApi();
	const runsState = $state<RunsState>(createRunsState());

	let streamController: AbortController | null = null;
	let logElement = $state<HTMLDivElement | null>(null);
	let notice = $state<string | null>(null);

	const selected = $derived(selectedRun(runsState));
	const selectedStatus = $derived(selected ? runStatusMeta(selected.status) : null);
	const selectedTerminal = $derived(selected ? isTerminalStatus(selected.status) : false);
	const selectedSuccessTerminal = $derived(
		selected !== undefined &&
			(selected.status === 'completed' || selected.status === 'completed_with_warnings')
	);
	const selectedWarnings = $derived(selected ? runWarnings(selected) : []);
	const lastProgressIndex = $derived.by(() => {
		for (let index = runsState.events.length - 1; index >= 0; index -= 1) {
			if (runsState.events[index]?.progress) return index;
		}
		return -1;
	});
	const liveProgressPercent = $derived.by(() => {
		if (!selected) return null;
		if (lastProgressIndex < 0) {
			if (selectedSuccessTerminal) return 100;
			return selectedTerminal ? 0 : null;
		}
		const event = runsState.events[lastProgressIndex];
		const raw = event ? runEventProgressPercent(event) : 0;
		return finalizeRunProgress(selected.status, raw);
	});
	const liveProgressLabel = $derived(
		selectedTerminal && selectedStatus ? `Final status: ${selectedStatus.label}` : 'Live progress'
	);
	const liveProgressBarClass = $derived.by(() => {
		switch (selected?.status) {
			case 'failed':
				return 'bg-rose-400';
			case 'canceled':
			case 'interrupted':
				return 'bg-slate-400';
			case 'completed_with_warnings':
				return 'bg-amber-400';
			default:
				return 'bg-indigo-400';
		}
	});

	onMount(() => {
		let disposed = false;
		void (async () => {
			await loadRuns(runsState, api);
			if (disposed) return;
			const requested = page.url.searchParams.get('run');
			const runId = requested ?? runsState.runs[0]?.id;
			if (runId) await connectRun(runId);
		})();
		return () => {
			disposed = true;
			stopStream();
		};
	});

	$effect(() => {
		const count = runsState.events.length;
		if (count > 0 && logElement) logElement.scrollTop = logElement.scrollHeight;
	});

	function stopStream(): void {
		streamController?.abort();
		streamController = null;
	}

	async function connectRun(runId: string): Promise<void> {
		stopStream();
		notice = null;
		const run = await selectRun(runsState, api, runId);
		if (!run) return;

		const controller = new AbortController();
		streamController = controller;
		let sawTerminalEvent = false;
		try {
			await streamRunEvents({
				runID: runId,
				baseUrl: import.meta.env?.VITE_API_BASE_URL ?? '',
				signal: controller.signal,
				onOpen: () => {
					if (runsState.selectedId === runId && !controller.signal.aborted) {
						runsState.streamState = 'live';
					}
				},
				onEvent: (event) => {
					if (runsState.selectedId !== runId) return;
					const terminal = applyRunEvent(runsState, event);
					if (terminal) {
						sawTerminalEvent = true;
						runsState.streamState = 'closed';
					}
				}
			});
			if (
				runsState.selectedId === runId &&
				!controller.signal.aborted &&
				runsState.streamState !== 'closed'
			) {
				runsState.streamState = 'closed';
			}
			// The core event bus emits run.completed before the API persists
			// missing-path warnings and promotes the status to
			// completed_with_warnings. Refetch the stored run after terminal
			// events so the live view converges on the authoritative row.
			if (sawTerminalEvent && !controller.signal.aborted) {
				await refreshRun(runsState, api, runId);
			}
		} catch (error) {
			if (runsState.selectedId === runId && !controller.signal.aborted) {
				runsState.streamState = 'error';
				runsState.streamError =
					error instanceof RunStreamError ? error.message : 'The live event stream failed.';
			}
		} finally {
			if (streamController === controller) streamController = null;
		}
	}

	async function selectRunRow(run: Run): Promise<void> {
		if (run.id === runsState.selectedId) return;
		await connectRun(run.id);
	}

	async function refresh(): Promise<void> {
		await loadRuns(runsState, api);
		const runId = runsState.selectedId ?? runsState.runs[0]?.id;
		if (runId) await connectRun(runId);
	}

	async function cancelCurrent(): Promise<void> {
		if (!selected) return;
		notice = null;
		const canceled = await cancelRun(runsState, api, selected.id);
		if (canceled) notice = 'Cancel requested. Waiting for the run to stop.';
	}

	function streamLabel(streamState: StreamState): string {
		switch (streamState) {
			case 'connecting':
				return 'Connecting';
			case 'live':
				return 'Live';
			case 'closed':
				return 'Stream closed';
			case 'error':
				return 'Stream error';
			default:
				return 'Idle';
		}
	}

	function streamVariant(streamState: StreamState): 'default' | 'success' | 'warning' | 'muted' | 'danger' {
		switch (streamState) {
			case 'connecting':
				return 'warning';
			case 'live':
				return 'success';
			case 'error':
				return 'danger';
			default:
				return 'muted';
		}
	}

	function eventVariant(type: string): 'default' | 'success' | 'warning' | 'muted' | 'danger' {
		if (type === 'run.completed') return 'success';
		if (type === 'run.failed') return 'danger';
		if (type === 'run.warning') return 'warning';
		if (type === 'run.started') return 'default';
		return 'muted';
	}

	function eventLabel(type: string): string {
		return type.replace(/^run\./, '').replace(/_/g, ' ');
	}

	function formatBytes(value: number | undefined): string {
		if (typeof value !== 'number' || !Number.isFinite(value)) return '—';
		const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
		let size = value;
		let unit = 0;
		while (size >= 1024 && unit < units.length - 1) {
			size /= 1024;
			unit++;
		}
		return `${size >= 10 || unit === 0 ? Math.round(size) : size.toFixed(1)} ${units[unit]}`;
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		{#if !embedded}
			<div>
				<h1 class="text-2xl font-semibold tracking-tight">Runs</h1>
				<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
					Follow backup and restore executions. The selected run streams live progress over an
					authenticated SSE connection.
				</p>
			</div>
		{:else}
			<div>
				<h2 class="text-lg font-semibold tracking-tight">Runs</h2>
				<p class="mt-1 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
					Follow backup and restore executions with live progress over an authenticated SSE connection.
				</p>
			</div>
		{/if}
		<Button variant="outline" onclick={refresh} disabled={runsState.loading}>Refresh</Button>
	</div>

	{#if runsState.error}
		<Alert variant="error" title="Runs unavailable">{runsState.error}</Alert>
	{/if}
	{#if notice}
		<Alert variant="success" title="Cancel requested">{notice}</Alert>
	{/if}

	<div class="grid items-start gap-6 lg:grid-cols-[minmax(0,24rem)_minmax(0,1fr)]">
		<Card class="overflow-hidden">
			<div class="flex items-center justify-between gap-3 border-b border-slate-200 p-5 dark:border-slate-800">
				<div>
					<h2 class="text-base font-semibold">Run history</h2>
					<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
						{runsState.runs.length} run{runsState.runs.length === 1 ? '' : 's'}
					</p>
				</div>
				<Badge variant="muted">{runsState.runs.length}</Badge>
			</div>

			{#if runsState.loading}
				<p class="p-5 text-sm text-slate-500 dark:text-slate-400">Loading runs…</p>
			{:else if runsState.runs.length === 0}
				<div class="m-5 rounded-xl border border-dashed border-slate-300 p-6 text-center dark:border-slate-700">
					<p class="text-sm font-medium">No runs yet</p>
					<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
						Start a backup from the Backups page to see it here.
					</p>
				</div>
			{:else}
				<ul class="max-h-[36rem] divide-y divide-slate-200 overflow-y-auto dark:divide-slate-800">
					{#each runsState.runs as run (run.id)}
						{@const meta = runStatusMeta(run.status)}
						<li>
							<button
								type="button"
								class="w-full p-4 text-left transition hover:bg-slate-50 dark:hover:bg-slate-800/60 {runsState.selectedId ===
								run.id
									? 'bg-indigo-50/70 dark:bg-indigo-500/10'
									: ''}"
								aria-current={runsState.selectedId === run.id ? 'true' : undefined}
								onclick={() => selectRunRow(run)}
							>
								<div class="flex flex-wrap items-center justify-between gap-2">
									<span class="truncate font-mono text-xs text-slate-600 dark:text-slate-300">
										{run.id.slice(0, 12)}
									</span>
									<Badge variant={meta.variant}>{meta.label}</Badge>
								</div>
								<p class="mt-1 text-sm font-medium">
									{run.operation} · {backupName(runsState.backups, run.backup_id)}
								</p>
								<p class="mt-1 truncate text-xs text-slate-500 dark:text-slate-400">
									{repositoryName(runsState.repositories, run.repo_id)} · {formatRunTime(run.started_at)}
									{#if run.agent_id} · Agent {runNodeName(runsState.agents, run.agent_id)}{/if}
								</p>
							</button>
						</li>
					{/each}
				</ul>
			{/if}
		</Card>

		{#if selected}
			<div class="space-y-6">
				<Card class="p-6">
					<div class="flex flex-wrap items-start justify-between gap-3">
						<div>
							<div class="flex flex-wrap items-center gap-2">
								<h2 class="text-xl font-semibold">{selected.operation} run</h2>
								{#if selectedStatus}<Badge variant={selectedStatus.variant}>{selectedStatus.label}</Badge>{/if}
								{#if selected.agent_id}
									<Badge variant="default">
										Agent: {runNodeName(runsState.agents, selected.agent_id)}
									</Badge>
								{/if}
								<Badge variant={streamVariant(runsState.streamState)}>
									{streamLabel(runsState.streamState)}
								</Badge>
							</div>
							<p class="mt-1 break-all font-mono text-xs text-slate-500 dark:text-slate-400">
								{selected.id}
							</p>
						</div>
						{#if !selectedTerminal}
							<Button
								variant="danger"
								size="sm"
								disabled={!canRequestCancel(selected) || runsState.canceling}
								onclick={cancelCurrent}
							>
								{runsState.canceling ? 'Canceling…' : 'Cancel run'}
							</Button>
						{/if}
					</div>

					<dl class="mt-6 grid gap-4 sm:grid-cols-2">
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Backup
							</dt>
							<dd class="mt-1 text-sm">{backupName(runsState.backups, selected.backup_id)}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Repository
							</dt>
							<dd class="mt-1 text-sm">{repositoryName(runsState.repositories, selected.repo_id)}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Execution node
							</dt>
							<dd class="mt-1 text-sm">{runNodeName(runsState.agents, selected.agent_id)}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Started
							</dt>
							<dd class="mt-1 text-sm">{formatRunTime(selected.started_at)}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Duration
							</dt>
							<dd class="mt-1 text-sm">
								{formatDuration(selected.started_at, selected.finished_at)}
							</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Exit code
							</dt>
							<dd class="mt-1 text-sm">{selected.exit_code ?? '—'}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Snapshot
							</dt>
							<dd class="mt-1 break-all font-mono text-xs">{selected.snapshot_id ?? '—'}</dd>
						</div>
					</dl>

					{#if selected.error}
						<Alert variant="error" class="mt-5" title="Run error">{selected.error}</Alert>
					{/if}
					{#if selectedWarnings.length > 0}
						<Alert
							variant="warning"
							class="mt-5"
							title={hasMissingPathWarning(selectedWarnings)
								? `Missing source path warnings (${selectedWarnings.length})`
								: `Run warnings (${selectedWarnings.length})`}
						>
							<ul class="list-disc space-y-1 pl-4">
								{#each selectedWarnings as warning, warningIndex (warningIndex)}
									<li class="break-words">{warning}</li>
								{/each}
							</ul>
						</Alert>
					{/if}
					{#if runsState.streamError}
						<Alert variant="error" class="mt-5" title="Live stream">{runsState.streamError}</Alert>
					{/if}
				</Card>

				<Card class="overflow-hidden">
					<div class="flex items-center justify-between gap-3 border-b border-slate-200 p-5 dark:border-slate-800">
						<div>
							<h2 class="text-base font-semibold">Live log</h2>
							<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
								Authenticated SSE stream from /api/v1/runs/{selected.id}/events
							</p>
						</div>
						<Badge variant="muted">{runsState.events.length} event{runsState.events.length === 1 ? '' : 's'}</Badge>
					</div>

					{#if liveProgressPercent !== null}
						<div class="border-b border-slate-200 px-5 py-3 dark:border-slate-800">
							<div class="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
								<span>{liveProgressLabel}</span>
								<span>{liveProgressPercent}%</span>
							</div>
							<div class="mt-1 h-1.5 overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
								<div
									class={`h-full rounded-full transition-all ${liveProgressBarClass}`}
									style={`width: ${liveProgressPercent}%`}
								></div>
							</div>
						</div>
					{/if}

					<div
						class="max-h-[32rem] overflow-y-auto bg-slate-950 p-4 font-mono text-xs text-slate-200"
						bind:this={logElement}
					>
						{#if runsState.events.length === 0}
							<p class="text-slate-400">
								{runsState.streamState === 'error' ? 'No events received.' : 'Waiting for events…'}
							</p>
						{:else}
							<ul class="space-y-3">
								{#each runsState.events as event, index (event.sequence ?? `${event.type}-${index}`)}
									{@const eventPercent =
										selected && index === lastProgressIndex && liveProgressPercent !== null
											? liveProgressPercent
											: runEventProgressPercent(event)}
									<li>
										<div class="flex flex-wrap items-center gap-2">
											<Badge variant={eventVariant(event.type)}>{eventLabel(event.type)}</Badge>
											<span class="text-slate-400">{formatRunTime(event.time)}</span>
											{#if event.sequence !== undefined}
												<span class="text-slate-500">#{event.sequence}</span>
											{/if}
										</div>
										{#if event.message}
											<p class="mt-1 whitespace-pre-wrap break-words text-slate-100">{event.message}</p>
										{/if}
										{#if event.progress}
											<div class="mt-2">
												<div class="flex items-center justify-between text-slate-400">
													<span>
														{event.progress.files_done ?? 0}/{event.progress.total_files ?? '?'} files ·
														{formatBytes(event.progress.bytes_done)} / {formatBytes(event.progress.total_bytes)}
													</span>
													<span>{eventPercent}%</span>
												</div>
												<div class="mt-1 h-1.5 overflow-hidden rounded-full bg-slate-800">
													<div
														class={`h-full rounded-full transition-all ${selected && index === lastProgressIndex ? liveProgressBarClass : 'bg-indigo-400'}`}
														style={`width: ${eventPercent}%`}
													></div>
												</div>
											</div>
										{/if}
										{#if event.snapshot_id}
											<p class="mt-1 text-emerald-300">snapshot {event.snapshot_id}</p>
										{/if}
										{#if event.status}
											<p class="mt-1 text-slate-400">status: {event.status}</p>
										{/if}
										{#if event.exit_code !== undefined}
											<p class="mt-1 text-slate-400">exit code: {event.exit_code}</p>
										{/if}
										{#if event.error}
											<p class="mt-1 whitespace-pre-wrap break-words text-rose-300">{event.error}</p>
										{/if}
										{#if event.warnings && event.warnings.length > 0}
											<ul class="mt-1 space-y-1 text-amber-300">
												{#each event.warnings as warning, warningIndex (warningIndex)}
													<li>warning: {warning.message ?? 'unreadable source'}</li>
												{/each}
											</ul>
										{/if}
										{#if event.summary}
											<p class="mt-1 text-slate-300">
												summary: {event.summary.files_new ?? 0} new files, {event.summary.files_changed ?? 0}
												changed, {formatBytes(event.summary.total_bytes_processed)} processed
											</p>
										{/if}
									</li>
								{/each}
							</ul>
						{/if}
					</div>
				</Card>
			</div>
		{:else}
			<Card class="p-10 text-center">
				<p class="text-sm font-medium">Select a run</p>
				<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
					Choose a run from the history to inspect its details and live event log.
				</p>
			</Card>
		{/if}
	</div>
</div>
