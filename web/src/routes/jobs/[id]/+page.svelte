<script lang="ts">
	import { page } from '$app/state';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import { api as apiClient } from '$lib/api/client';
	import { createLatestRequestGuard } from '$lib/async/latest-request';
	import { createJobsApi } from '$lib/jobs/client';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import {
		createJobYamlState,
		createJobsState,
		formatJobYaml,
		loadJobYaml,
		updateJobYaml,
		type JobsState,
		type JobYamlState
	} from '$lib/jobs/flow';
	import JobYamlDialog from '../JobYamlDialog.svelte';

	const api = createJobsApi();
	const syncClient = createSyncsApi();
	const yamlState = $state<JobYamlState>(createJobYamlState());
	const jobsState = $state<JobsState>(createJobsState());
	const metaGuard = createLatestRequestGuard();
	const jobId = $derived(page.params.id ?? '');
	let loadedId = $state('');
	let editOpen = $state(false);
	let jobName = $state('');
	let managedBy = $state('');
	let metaLoading = $state(true);
	let metaLoaded = $state(false);
	let detachOpen = $state(false);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);
	const editLocked = $derived(metaLoading || !metaLoaded || isGitManaged(managedBy));

	$effect(() => {
		const id = jobId;
		if (id === loadedId) return;
		loadedId = id;
		jobName = '';
		managedBy = '';
		metaLoaded = false;
		metaLoading = Boolean(id);
		metaGuard.reset();
		if (!id) return;
		void load(id);
	});

	async function load(id: string): Promise<void> {
		if (!id) return;
		await Promise.all([loadJobYaml(yamlState, api, id), loadJobMeta(id)]);
	}

	async function loadJobMeta(id: string): Promise<void> {
		const { token } = metaGuard.next();
		const isCurrent = () => metaGuard.isLatest(token) && id === jobId;
		metaLoading = true;
		metaLoaded = false;
		managedBy = '';
		try {
			const { data, error, response } = await apiClient.GET('/api/v1/jobs/{id}', {
				params: { path: { id } }
			});
			if (!isCurrent()) return;
			if (error || !response.ok || !data) {
				jobName = '';
				managedBy = '';
				return;
			}
			jobName = data.name;
			managedBy = data.managed_by;
			metaLoaded = true;
		} catch {
			if (!isCurrent()) return;
			jobName = '';
			managedBy = '';
		} finally {
			if (isCurrent()) metaLoading = false;
		}
	}

	function requestDetach(): void {
		detachError = null;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!jobId) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachJob(jobId);
			detachOpen = false;
			await loadJobMeta(jobId);
		} catch (error) {
			detachError = describeSyncError(error);
		} finally {
			detachBusy = false;
		}
	}

	async function refresh(): Promise<void> {
		if (!jobId) return;
		await Promise.all([loadJobYaml(yamlState, api, jobId), loadJobMeta(jobId)]);
	}

	function openEdit(): void {
		if (editLocked) return;
		jobsState.error = null;
		jobsState.notice = null;
		editOpen = true;
	}

	function editTitle(): string {
		if (metaLoading) return 'Loading job metadata…';
		if (!metaLoaded) return 'Job metadata unavailable; editing is disabled until it loads.';
		if (isGitManaged(managedBy)) return gitManagedTitle(managedBy);
		return 'Edit job YAML';
	}

	async function submitYaml(yaml: string): Promise<boolean> {
		if (!jobId) return false;
		const saved = await updateJobYaml(jobsState, api, jobId, yaml);
		if (!saved) return false;
		await loadJobYaml(yamlState, api, jobId);
		return true;
	}

	async function validateYaml(yaml: string): Promise<string> {
		return formatJobYaml(api, yaml);
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<a class="text-xs font-medium text-indigo-600 underline-offset-2 hover:underline dark:text-indigo-300" href="/jobs">
				← Jobs
			</a>
			<h1 class="mt-2 text-2xl font-semibold tracking-tight">Job YAML</h1>
			<p class="mt-1 break-all font-mono text-xs text-slate-500 dark:text-slate-400">{jobId || 'unknown job'}</p>
			<div class="mt-2 flex flex-wrap items-center gap-2">
				{#if jobName}<span class="text-sm font-medium">{jobName}</span>{/if}
				<ManagedByBadge managedBy={managedBy} />
			</div>
		</div>
		<div class="flex flex-wrap gap-2">
			{#if isGitManaged(managedBy)}
				<Button variant="secondary" onclick={requestDetach}>Detach to UI</Button>
			{/if}
			<Button
				disabled={editLocked}
				title={editTitle()}
				onclick={openEdit}
			>
				Edit YAML
			</Button>
			<Button variant="outline" onclick={refresh} disabled={yamlState.loading}>
				{yamlState.loading ? 'Refreshing…' : 'Refresh'}
			</Button>
		</div>
	</div>

	{#if yamlState.error && yamlState.jobId === jobId}
		<Alert variant="error" title="Cannot render job YAML">{yamlState.error}</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-2">
			<h2 class="text-sm font-semibold">Canonical YAML preview</h2>
			<p class="text-xs text-slate-500 dark:text-slate-400">Generated live from the stored definition.</p>
		</div>
		<div class="mt-4">
			{#if yamlState.loading && !yamlState.yaml}
				<p class="text-sm text-slate-500 dark:text-slate-400">Loading job YAML…</p>
			{:else if yamlState.yaml && yamlState.jobId === jobId}
				<CodeBlock code={yamlState.yaml} language="yaml" title={`${jobId}.yaml`} />
			{:else}
				<p class="text-sm text-slate-500 dark:text-slate-400">No YAML rendered for this job.</p>
			{/if}
		</div>
	</Card>
</div>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="job"
	entityName={jobName || jobId}
	managedBy={managedBy}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
/>

<JobYamlDialog
	bind:open={editOpen}
	mode="edit"
	{jobId}
	saving={jobsState.mutating}
	error={jobsState.error}
	onSave={submitYaml}
	onFormat={validateYaml}
/>
