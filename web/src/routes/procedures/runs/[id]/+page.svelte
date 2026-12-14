<script lang="ts">
	import { page } from '$app/state';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createProceduresApi } from '$lib/procedures/client';
	import {
		approveProcedureStep,
		canCancelRun,
		cancelProcedureRun,
		createProcedureRunState,
		formatDuration,
		formatTimestamp,
		needsApproval,
		outputJSON,
		rejectProcedureStep,
		runStatusMeta,
		selectProcedureRun,
		stepStatusMeta,
		type ProcedureRunState,
		type ProcedureStepRun
	} from '$lib/procedures/flow';
	import ApprovalDialog from './ApprovalDialog.svelte';

	const api = createProceduresApi();
	const runState = $state<ProcedureRunState>(createProcedureRunState());
	const runId = $derived(page.params.id ?? '');
	let loadedId = $state('');

	let approvalOpen = $state(false);
	let approvalMode = $state<'approve' | 'reject'>('approve');
	let approvalStep = $state<ProcedureStepRun | null>(null);

	$effect(() => {
		const id = runId;
		if (!id || id === loadedId) return;
		loadedId = id;
		void load(id);
	});

	async function load(id: string): Promise<void> {
		if (!id) return;
		await selectProcedureRun(runState, api, id);
	}

	async function refresh(): Promise<void> {
		if (!runState.selected) return;
		await selectProcedureRun(runState, api, runState.selected.id);
	}

	async function cancel(): Promise<void> {
		if (!runState.selected) return;
		await cancelProcedureRun(runState, api, runState.selected.id);
	}

	function openDecision(step: ProcedureStepRun, mode: 'approve' | 'reject'): void {
		runState.actionError = null;
		approvalStep = step;
		approvalMode = mode;
		approvalOpen = true;
	}

	async function submitDecision(actor: string, reason: string): Promise<boolean> {
		if (!runState.selected || !approvalStep) return false;
		const runId = runState.selected.id;
		const stepId = approvalStep.step_id;
		const decided =
			approvalMode === 'approve'
				? await approveProcedureStep(runState, api, runId, stepId, actor)
				: await rejectProcedureStep(runState, api, runId, stepId, actor, reason);
		if (decided) await selectProcedureRun(runState, api, runId);
		return decided;
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<a class="text-xs font-medium text-indigo-600 underline-offset-2 hover:underline dark:text-indigo-300" href="/procedures">
				← Procedures
			</a>
			<h1 class="mt-2 text-2xl font-semibold tracking-tight">Procedure run</h1>
			<p class="mt-1 break-all font-mono text-xs text-slate-500 dark:text-slate-400">{runId || 'unknown run'}</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button variant="outline" onclick={refresh} disabled={runState.selectedLoading}>
				{runState.selectedLoading ? 'Refreshing…' : 'Refresh'}
			</Button>
			{#if canCancelRun(runState.selected)}
				<Button variant="danger" onclick={cancel} disabled={runState.canceling}>
					{runState.canceling ? 'Canceling…' : 'Cancel run'}
				</Button>
			{/if}
		</div>
	</div>

	{#if runState.actionError}
		<Alert variant="error" title="Action failed">{runState.actionError}</Alert>
	{/if}
	{#if runState.notice}
		<Alert variant="success" title="Done">{runState.notice}</Alert>
	{/if}

	{#if runState.selectedLoading && !runState.selected}
		<Card class="p-6 text-sm text-slate-500 dark:text-slate-400">Loading procedure run…</Card>
	{:else if !runState.selected}
		<Card class="p-6 text-sm text-slate-500 dark:text-slate-400">
			Procedure run {runId} was not found.
		</Card>
	{:else}
		{@const runMeta = runStatusMeta(runState.selected.status)}
		<Card class="p-6">
			<div class="flex flex-wrap items-center gap-3">
				<h2 class="text-sm font-semibold">Run summary</h2>
				<Badge variant={runMeta.tone}>{runMeta.label}</Badge>
				<Badge variant="muted">trigger: {runState.selected.trigger}</Badge>
				{#if runState.selected.schedule_id}<Badge variant="muted">schedule: {runState.selected.schedule_id}</Badge>{/if}
			</div>
			<dl class="mt-5 grid gap-4 text-sm sm:grid-cols-2 lg:grid-cols-4">
				<div>
					<dt class="text-xs text-slate-500 dark:text-slate-400">Procedure</dt>
					<dd class="mt-1 break-all font-mono text-xs">{runState.selected.procedure_id ?? '—'}</dd>
				</div>
				<div>
					<dt class="text-xs text-slate-500 dark:text-slate-400">Started</dt>
					<dd class="mt-1 text-xs">{formatTimestamp(runState.selected.started_at)}</dd>
				</div>
				<div>
					<dt class="text-xs text-slate-500 dark:text-slate-400">Finished</dt>
					<dd class="mt-1 text-xs">{formatTimestamp(runState.selected.finished_at)}</dd>
				</div>
				<div>
					<dt class="text-xs text-slate-500 dark:text-slate-400">Duration</dt>
					<dd class="mt-1 text-xs">{formatDuration(runState.selected.started_at, runState.selected.finished_at)}</dd>
				</div>
			</dl>
			{#if runState.selected.error_msg}
				<Alert variant="error" class="mt-4" title="Run error">{runState.selected.error_msg}</Alert>
			{/if}
			{#if runState.selected.warnings && runState.selected.warnings.length > 0}
				<Alert variant="warning" class="mt-4" title={`Hook warnings (${runState.selected.warnings.length})`}>
					<ul class="space-y-2">
						{#each runState.selected.warnings as warning, index (index)}
							<li class="rounded-lg border border-amber-200 p-2 dark:border-amber-500/30">
								<p class="font-medium">
									{warning.hook_name || warning.hook_id || 'Hook'}
									{#if warning.trigger}<span class="font-normal"> · {warning.trigger}</span>{/if}
									{#if warning.status_code}<span class="font-normal"> · HTTP {warning.status_code}</span>{/if}
								</p>
								<p class="mt-1 whitespace-pre-wrap break-words text-xs">{warning.message}</p>
								<p class="mt-1 text-xs opacity-75">{formatTimestamp(warning.at)}</p>
							</li>
						{/each}
					</ul>
				</Alert>
			{/if}
		</Card>

		<Card class="p-6">
			<h2 class="text-sm font-semibold">Steps</h2>
			{#if !runState.selected.steps || runState.selected.steps.length === 0}
				<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">This run has no step records yet.</p>
			{:else}
				<div class="mt-4 overflow-x-auto">
					<table class="w-full min-w-[56rem] text-left text-sm">
						<caption class="sr-only">Procedure steps for run {runState.selected.id}</caption>
						<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
							<tr class="border-b border-slate-200 dark:border-slate-800">
								<th scope="col" class="py-2 pr-3 font-medium">Step</th>
								<th scope="col" class="py-2 pr-3 font-medium">Action</th>
								<th scope="col" class="py-2 pr-3 font-medium">Status</th>
								<th scope="col" class="py-2 pr-3 font-medium">Attempt</th>
								<th scope="col" class="py-2 pr-3 font-medium">Deadline</th>
								<th scope="col" class="py-2 pr-3 font-medium">Approved by</th>
								<th scope="col" class="py-2 pr-3 font-medium">Error</th>
								<th scope="col" class="py-2 text-right font-medium">Actions</th>
							</tr>
						</thead>
						<tbody>
							{#each runState.selected.steps as step (step.id)}
								{@const stepMeta = stepStatusMeta(step.status)}
								<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
									<td class="py-2.5 pr-3">
										<p class="font-medium">{step.step_id}</p>
										{#if step.run_id}
											<p class="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">run {step.run_id}</p>
										{/if}
									</td>
									<td class="py-2.5 pr-3 text-xs">{step.action}</td>
									<td class="py-2.5 pr-3"><Badge variant={stepMeta.tone}>{stepMeta.label}</Badge></td>
									<td class="py-2.5 pr-3 text-xs">{step.attempt}</td>
									<td class="py-2.5 pr-3 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
										{formatTimestamp(step.approval_deadline)}
									</td>
									<td class="py-2.5 pr-3 text-xs">{step.approved_by || '—'}</td>
									<td class="py-2.5 pr-3 text-xs text-rose-600 dark:text-rose-300">{step.error_msg || '—'}</td>
									<td class="py-2.5 text-right">
										{#if needsApproval(step)}
											<div class="flex justify-end gap-2">
												<Button
													size="sm"
													onclick={() => openDecision(step, 'approve')}
													disabled={runState.decidingStepId !== null}
												>Approve</Button>
												<Button
													variant="danger"
													size="sm"
													onclick={() => openDecision(step, 'reject')}
													disabled={runState.decidingStepId !== null}
												>Reject</Button>
											</div>
										{:else}
											<span class="text-xs text-slate-400">—</span>
										{/if}
									</td>
								</tr>
								{#if outputJSON(step.output)}
									<tr class="border-b border-slate-100 last:border-0 dark:border-slate-800/60">
										<td colspan="8" class="pb-3">
											<details class="rounded-lg border border-slate-200 px-3 py-2 dark:border-slate-800">
												<summary class="cursor-pointer text-xs font-medium text-slate-600 dark:text-slate-300">Step output</summary>
												<pre class="mt-2 overflow-x-auto whitespace-pre-wrap font-mono text-xs text-slate-700 dark:text-slate-300">{outputJSON(step.output)}</pre>
											</details>
										</td>
									</tr>
								{/if}
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		</Card>
	{/if}
</div>

<ApprovalDialog
	bind:open={approvalOpen}
	mode={approvalMode}
	step={approvalStep}
	busy={runState.decidingStepId !== null}
	error={runState.actionError}
	onSubmit={submitDecision}
/>
