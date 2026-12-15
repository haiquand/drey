<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createHooksApi } from '$lib/hooks/client';
	import { createHooksState, loadHooks, type HooksState } from '$lib/hooks/flow';
	import { createJobsApi } from '$lib/jobs/client';
	import {
		createJob,
		createJobRunState,
		createJobsState,
		deleteJob,
		formatDuration,
		formatTimestamp,
		importJobYaml,
		loadJobRuns,
		loadJobs,
		jobSummary,
		runJob,
		runStatusMeta,
		shortRunID,
		updateJob,
		type Job,
		type JobFormValues,
		type JobRunState,
		type JobsState
	} from '$lib/jobs/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import ImportYamlDialog from './ImportYamlDialog.svelte';
	import JobFormDialog from './JobFormDialog.svelte';

	const api = createJobsApi();
	const hooksApi = createHooksApi();
	const jobsState = $state<JobsState>(createJobsState());
	const runsState = $state<JobRunState>(createJobRunState());
	const hooksState = $state<HooksState>(createHooksState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Job | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Job | null>(null);
	let importOpen = $state(false);

	onMount(() => {
		void loadJobs(jobsState, api);
		void loadJobRuns(runsState, api);
		void loadHooks(hooksState, hooksApi);
	});

	function openCreate(): void {
		jobsState.error = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openImport(): void {
		jobsState.error = null;
		importOpen = true;
	}

	async function submitYamlImport(yaml: string): Promise<boolean> {
		const imported = await importJobYaml(jobsState, api, yaml);
		return imported !== null;
	}

	function openEdit(job: Job): void {
		jobsState.error = null;
		formTarget = job;
		formMode = 'edit';
		formOpen = true;
	}

	async function submitJob(values: JobFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createJob(jobsState, api, values)
				: formTarget
					? await updateJob(jobsState, api, formTarget.id, values)
					: null;
		return saved !== null;
	}

	function requestDelete(job: Job): void {
		jobsState.error = null;
		deleteTarget = job;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteJob(jobsState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function runNow(job: Job): Promise<void> {
		const result = await runJob(jobsState, api, job.id);
		if (result) await loadJobRuns(runsState, api);
	}

	async function refreshRuns(): Promise<void> {
		await loadJobRuns(runsState, api);
	}

	async function refreshJobs(): Promise<void> {
		await loadJobs(jobsState, api);
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Jobs</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Define multi-step workflows, run them on demand, and resolve approval steps. Runs can also be
				started by a schedule.
			</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button variant="outline" onclick={openImport}>Import YAML</Button>
			<Button onclick={openCreate}>Create job</Button>
		</div>
	</div>

	{#if jobsState.error}
		<Alert variant="error" title="Job operation failed">{jobsState.error}</Alert>
	{/if}
	{#if jobsState.notice}
		<Alert variant="success" title="Done">{jobsState.notice}</Alert>
	{/if}
	{#if hooksState.error}
		<Alert variant="warning" title="Lifecycle hooks unavailable">
			{hooksState.error} Jobs can still be edited without hook selections.
		</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<h2 class="text-sm font-semibold">Workflow definitions</h2>
			<div class="flex items-center gap-2">
				<Badge variant="muted">{jobsState.jobs.length} job{jobsState.jobs.length === 1 ? '' : 's'}</Badge>
				<Button
					variant="outline"
					size="sm"
					onclick={refreshJobs}
					disabled={jobsState.loading}
				>
					{jobsState.loading ? 'Refreshing…' : 'Refresh'}
				</Button>
			</div>
		</div>

		{#if jobsState.loading && jobsState.jobs.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">Loading jobs…</p>
		{:else if jobsState.jobs.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">
				No jobs yet. Create one to orchestrate plan, backup, check, forget or approval steps.
			</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[44rem] text-left text-sm">
					<caption class="sr-only">Job definitions</caption>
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
						{#each jobsState.jobs as job (job.id)}
							<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
								<td class="py-3 pr-3">
									<p class="font-medium">{job.name}</p>
									<p class="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">{job.id}</p>
								</td>
								<td class="py-3 pr-3"><Badge variant="default">{job.mode}</Badge></td>
								<td class="py-3 pr-3 text-xs text-slate-600 dark:text-slate-300">{jobSummary(job)}</td>
								<td class="py-3 pr-3 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
									{formatTimestamp(job.updated_at)}
								</td>
								<td class="py-3 text-right">
									<div class="flex flex-wrap justify-end gap-2">
										<Button
											size="sm"
											onclick={() => runNow(job)}
											disabled={jobsState.runningId !== null}
										>
											{jobsState.runningId === job.id ? 'Starting…' : 'Run'}
										</Button>
										<Button variant="outline" size="sm" onclick={() => openEdit(job)}>Edit</Button>
										<a
											class="inline-flex h-8 items-center rounded-lg border border-slate-300 px-3 text-xs font-medium hover:bg-slate-100 dark:border-slate-700 dark:hover:bg-slate-800"
											href={`/jobs/${encodeURIComponent(job.id)}`}
										>View YAML</a>
										<Button variant="danger" size="sm" onclick={() => requestDelete(job)}>Delete</Button>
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
			<h2 class="text-sm font-semibold">Recent job runs</h2>
			<Button variant="outline" size="sm" onclick={refreshRuns} disabled={runsState.loading}>
				{runsState.loading ? 'Refreshing…' : 'Refresh runs'}
			</Button>
		</div>

		{#if runsState.error}
			<div class="mt-4"><Alert variant="error" title="Cannot load job runs">{runsState.error}</Alert></div>
		{:else if runsState.loading && runsState.runs.length === 0}
			<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">Loading job runs…</p>
		{:else if runsState.runs.length === 0}
			<p class="mt-4 text-sm text-slate-500 dark:text-slate-400">No job runs yet.</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[40rem] text-left text-sm">
					<caption class="sr-only">Recent job runs</caption>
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
										href={`/jobs/runs/${encodeURIComponent(run.id)}`}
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

<JobFormDialog
	bind:open={formOpen}
	mode={formMode}
	job={formTarget}
	availableHooks={hooksState.hooks}
	saving={jobsState.mutating}
	error={jobsState.error}
	onSubmit={submitJob}
/>

<ImportYamlDialog
	bind:open={importOpen}
	busy={jobsState.mutating}
	error={jobsState.error}
	onImport={submitYamlImport}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete job"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this job?'}
	message="The job definition is removed. Existing job runs and schedules are kept, but schedules pointing at it can no longer start new runs."
	confirmLabel="Delete job"
	busy={jobsState.mutating}
	error={jobsState.error}
	onConfirm={confirmDelete}
/>
