<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createHooksApi } from '$lib/hooks/client';
	import { createHooksState, loadHooks, type HooksState } from '$lib/hooks/flow';
	import { createProceduresApi } from '$lib/procedures/client';
	import {
		createProcedure,
		createProcedureRunState,
		createProceduresState,
		deleteProcedure,
		formatDuration,
		formatTimestamp,
		loadProcedureRuns,
		loadProcedures,
		procedureSummary,
		runProcedure,
		runStatusMeta,
		shortRunID,
		updateProcedure,
		type Procedure,
		type ProcedureFormValues,
		type ProcedureRunState,
		type ProceduresState
	} from '$lib/procedures/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import ProcedureFormDialog from './ProcedureFormDialog.svelte';

	const api = createProceduresApi();
	const hooksApi = createHooksApi();
	const proceduresState = $state<ProceduresState>(createProceduresState());
	const runsState = $state<ProcedureRunState>(createProcedureRunState());
	const hooksState = $state<HooksState>(createHooksState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Procedure | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Procedure | null>(null);

	onMount(() => {
		void loadProcedures(proceduresState, api);
		void loadProcedureRuns(runsState, api);
		void loadHooks(hooksState, hooksApi);
	});

	function openCreate(): void {
		proceduresState.error = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(procedure: Procedure): void {
		proceduresState.error = null;
		formTarget = procedure;
		formMode = 'edit';
		formOpen = true;
	}

	async function submitProcedure(values: ProcedureFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createProcedure(proceduresState, api, values)
				: formTarget
					? await updateProcedure(proceduresState, api, formTarget.id, values)
					: null;
		return saved !== null;
	}

	function requestDelete(procedure: Procedure): void {
		proceduresState.error = null;
		deleteTarget = procedure;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteProcedure(proceduresState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function runNow(procedure: Procedure): Promise<void> {
		const result = await runProcedure(proceduresState, api, procedure.id);
		if (result) await loadProcedureRuns(runsState, api);
	}

	async function refreshRuns(): Promise<void> {
		await loadProcedureRuns(runsState, api);
	}

	async function refreshProcedures(): Promise<void> {
		await loadProcedures(proceduresState, api);
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Procedures</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Define multi-step workflows, run them on demand, and resolve approval steps. Runs can also be
				started by a schedule.
			</p>
		</div>
		<Button onclick={openCreate}>Create procedure</Button>
	</div>

	{#if proceduresState.error}
		<Alert variant="error" title="Procedure operation failed">{proceduresState.error}</Alert>
	{/if}
	{#if proceduresState.notice}
		<Alert variant="success" title="Done">{proceduresState.notice}</Alert>
	{/if}
	{#if hooksState.error}
		<Alert variant="warning" title="Lifecycle hooks unavailable">
			{hooksState.error} Procedures can still be edited without hook selections.
		</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<h2 class="text-sm font-semibold">Workflow definitions</h2>
			<div class="flex items-center gap-2">
				<Badge variant="muted">{proceduresState.procedures.length} procedure{proceduresState.procedures.length === 1 ? '' : 's'}</Badge>
				<Button
					variant="outline"
					size="sm"
					onclick={refreshProcedures}
					disabled={proceduresState.loading}
				>
					{proceduresState.loading ? 'Refreshing…' : 'Refresh'}
				</Button>
			</div>
		</div>

		{#if proceduresState.loading && proceduresState.procedures.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">Loading procedures…</p>
		{:else if proceduresState.procedures.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">
				No procedures yet. Create one to orchestrate plan, backup, check, forget or approval steps.
			</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[44rem] text-left text-sm">
					<caption class="sr-only">Procedure definitions</caption>
					<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="py-2 pr-3 font-medium">Name</th>
							<th scope="col" class="py-2 pr-3 font-medium">Mode</th>
							<th scope="col" class="py-2 pr-3 font-medium">Contents</th>
							<th scope="col" class="py-2 pr-3 font-medium">Updated</th>
							<th scope="col" class="py-2 text-right font-medium">Actions</th>
						</tr>
					</thead>
					<tbody>
						{#each proceduresState.procedures as procedure (procedure.id)}
							<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
								<td class="py-3 pr-3">
									<p class="font-medium">{procedure.name}</p>
									<p class="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">{procedure.id}</p>
								</td>
								<td class="py-3 pr-3"><Badge variant="default">{procedure.mode}</Badge></td>
								<td class="py-3 pr-3 text-xs text-slate-600 dark:text-slate-300">{procedureSummary(procedure)}</td>
								<td class="py-3 pr-3 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
									{formatTimestamp(procedure.updated_at)}
								</td>
								<td class="py-3 text-right">
									<div class="flex flex-wrap justify-end gap-2">
										<Button
											size="sm"
											onclick={() => runNow(procedure)}
											disabled={proceduresState.runningId !== null}
										>
											{proceduresState.runningId === procedure.id ? 'Starting…' : 'Run'}
										</Button>
										<Button variant="outline" size="sm" onclick={() => openEdit(procedure)}>Edit</Button>
										<Button variant="danger" size="sm" onclick={() => requestDelete(procedure)}>Delete</Button>
									</div>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	</Card>

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<h2 class="text-sm font-semibold">Recent procedure runs</h2>
			<Button variant="outline" size="sm" onclick={refreshRuns} disabled={runsState.loading}>
				{runsState.loading ? 'Refreshing…' : 'Refresh runs'}
			</Button>
		</div>

		{#if runsState.error}
			<div class="mt-4"><Alert variant="error" title="Cannot load procedure runs">{runsState.error}</Alert></div>
		{:else if runsState.loading && runsState.runs.length === 0}
			<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">Loading procedure runs…</p>
		{:else if runsState.runs.length === 0}
			<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">No procedure runs yet.</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[40rem] text-left text-sm">
					<caption class="sr-only">Recent procedure runs</caption>
					<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="py-2 pr-3 font-medium">Run</th>
							<th scope="col" class="py-2 pr-3 font-medium">Status</th>
							<th scope="col" class="py-2 pr-3 font-medium">Trigger</th>
							<th scope="col" class="py-2 pr-3 font-medium">Started</th>
							<th scope="col" class="py-2 pr-3 font-medium">Duration</th>
							<th scope="col" class="py-2 text-right font-medium">Detail</th>
						</tr>
					</thead>
					<tbody>
						{#each runsState.runs as run (run.id)}
							{@const meta = runStatusMeta(run.status)}
							{@const warningCount = run.warnings?.length ?? 0}
							<tr class="border-b border-slate-100 last:border-0 dark:border-slate-800/60">
								<td class="py-2.5 pr-3 font-mono text-xs" title={run.id}>{shortRunID(run.id)}</td>
								<td class="py-2.5 pr-3">
									<div class="flex flex-wrap gap-1">
										<Badge variant={meta.tone}>{meta.label}</Badge>
										{#if warningCount > 0}
											<Badge variant="warning">{warningCount} warning{warningCount === 1 ? '' : 's'}</Badge>
										{/if}
									</div>
								</td>
								<td class="py-2.5 pr-3 text-xs">{run.trigger}</td>
								<td class="py-2.5 pr-3 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
									{formatTimestamp(run.started_at)}
								</td>
								<td class="py-2.5 pr-3 text-xs text-slate-500 dark:text-slate-400">
									{formatDuration(run.started_at, run.finished_at)}
								</td>
								<td class="py-2.5 text-right">
									<a
										class="text-xs font-medium text-indigo-600 underline-offset-2 hover:underline dark:text-indigo-300"
										href={`/procedures/runs/${encodeURIComponent(run.id)}`}
									>Open run</a>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	</Card>
</div>

<ProcedureFormDialog
	bind:open={formOpen}
	mode={formMode}
	procedure={formTarget}
	availableHooks={hooksState.hooks}
	saving={proceduresState.mutating}
	error={proceduresState.error}
	onSubmit={submitProcedure}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete procedure"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this procedure?'}
	message="The procedure definition is removed. Existing procedure runs and schedules are kept, but schedules pointing at it can no longer start new runs."
	confirmLabel="Delete procedure"
	busy={proceduresState.mutating}
	error={proceduresState.error}
	onConfirm={confirmDelete}
/>
