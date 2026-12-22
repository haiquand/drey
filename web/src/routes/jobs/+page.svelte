<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import { createJobsApi } from '$lib/jobs/client';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import {
		createJobRunPoller,
		createJobRunState,
		createJobsState,
		deleteJob,
		formatDuration,
		formatJobYaml,
		formatTimestamp,
		hasActiveJobRuns,
		importJobYaml,
		jobSummary,
		loadJobRuns,
		loadJobs,
		runJob,
		runStatusMeta,
		shortRunID,
		updateJobYaml,
		type Job,
		type JobRunPoller,
		type JobRunState,
		type JobsState
	} from '$lib/jobs/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import JobYamlDialog from './JobYamlDialog.svelte';

	const api = createJobsApi();
	const syncClient = createSyncsApi();
	const jobsState = $state<JobsState>(createJobsState());
	const runsState = $state<JobRunState>(createJobRunState());

	let yamlOpen = $state(false);
	let yamlMode = $state<'create' | 'edit'>('create');
	let yamlTarget = $state<Job | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Job | null>(null);
	let detachOpen = $state(false);
	let detachTarget = $state<Job | null>(null);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);
	let poller: JobRunPoller | null = null;
	let destroyed = false;

	onMount(() => {
		void (async () => {
			await Promise.all([loadJobs(jobsState, api), loadJobRuns(runsState, api)]);
			syncPoller();
		})();
	});

	onDestroy(() => {
		destroyed = true;
		stopPoller();
	});

	function ensurePoller(): void {
		if (destroyed || poller) return;
		poller = createJobRunPoller({
			poll: async () => {
				await Promise.all([loadJobs(jobsState, api), loadJobRuns(runsState, api)]);
				syncPoller();
			}
		});
		poller.start();
	}

	function stopPoller(): void {
		poller?.stop();
		poller = null;
	}

	function syncPoller(force = false): void {
		if (destroyed) return;
		if (force || hasActiveJobRuns(runsState.runs)) {
			ensurePoller();
		} else {
			stopPoller();
		}
	}

	function openCreate(): void {
		jobsState.error = null;
		jobsState.notice = null;
		yamlTarget = null;
		yamlMode = 'create';
		yamlOpen = true;
	}

	function openEdit(job: Job): void {
		jobsState.error = null;
		jobsState.notice = null;
		yamlTarget = job;
		yamlMode = 'edit';
		yamlOpen = true;
	}

	async function submitYaml(yaml: string): Promise<boolean> {
		const saved =
			yamlMode === 'create'
				? await importJobYaml(jobsState, api, yaml)
				: yamlTarget
					? await updateJobYaml(jobsState, api, yamlTarget.id, yaml)
					: null;
		return saved !== null;
	}

	async function validateYaml(yaml: string): Promise<string> {
		return formatJobYaml(api, yaml);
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

	function requestDetach(job: Job): void {
		detachError = null;
		detachTarget = job;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!detachTarget) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachJob(detachTarget.id);
			detachTarget = null;
			detachOpen = false;
			await loadJobs(jobsState, api);
		} catch (error) {
			detachError = describeSyncError(error);
		} finally {
			detachBusy = false;
		}
	}

	async function runNow(job: Job): Promise<void> {
		const result = await runJob(jobsState, api, job.id);
		if (result) {
			ensurePoller();
			await loadJobRuns(runsState, api);
			syncPoller();
		}
	}

	async function refreshRuns(): Promise<void> {
		await loadJobRuns(runsState, api);
		syncPoller();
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
			<Button onclick={openCreate}>Create job</Button>
		</div>
	</div>

	{#if jobsState.error}
		<Alert variant="error" title="Job operation failed">{jobsState.error}</Alert>
	{/if}
	{#if jobsState.notice}
		<Alert variant="success" title="Done">{jobsState.notice}</Alert>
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
									<div class="mt-1"><ManagedByBadge managedBy={job.managed_by} /></div>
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
										<Button
											variant="outline"
											size="sm"
											disabled={isGitManaged(job.managed_by)}
											title={isGitManaged(job.managed_by)
												? gitManagedTitle(job.managed_by)
												: 'Edit job YAML'}
											onclick={() => openEdit(job)}
										>
											Edit
										</Button>
										{#if isGitManaged(job.managed_by)}
											<Button variant="secondary" size="sm" onclick={() => requestDetach(job)}>
												Detach to UI
											</Button>
										{/if}
										<a
											class="inline-flex h-8 items-center rounded-lg border border-slate-300 px-3 text-xs font-medium hover:bg-slate-100 dark:border-slate-700 dark:hover:bg-slate-800"
											href={`/jobs/${encodeURIComponent(job.id)}`}
										>View YAML</a>
										<Button
											variant="danger"
											size="sm"
											disabled={isGitManaged(job.managed_by)}
											title={isGitManaged(job.managed_by)
												? gitManagedTitle(job.managed_by)
												: 'Delete job'}
											onclick={() => requestDelete(job)}
										>
											Delete
										</Button>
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

<JobYamlDialog
	bind:open={yamlOpen}
	mode={yamlMode}
	job={yamlTarget}
	saving={jobsState.mutating}
	error={jobsState.error}
	onSave={submitYaml}
	onFormat={validateYaml}
/>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="job"
	entityName={detachTarget?.name ?? ''}
	managedBy={detachTarget?.managed_by ?? ''}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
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
