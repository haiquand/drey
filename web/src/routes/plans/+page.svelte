<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import { createPlansApi } from '$lib/plans/client';
	import {
		createPlan,
		createPlansState,
		deletePlan,
		loadPlans,
		repositoryName,
		retentionSummary,
		runPlanBackup,
		updatePlan,
		type Plan,
		type PlanFormValues,
		type PlansState
	} from '$lib/plans/flow';
	import { scheduleSummary } from '$lib/schedule';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import PlanFormDialog from './PlanFormDialog.svelte';

	const api = createPlansApi();
	const plansState = $state<PlansState>(createPlansState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Plan | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Plan | null>(null);

	onMount(() => {
		void loadPlans(plansState, api);
	});

	function openCreate(): void {
		if (plansState.repositories.length === 0) {
			plansState.error = 'Register a repository before creating a backup plan.';
			return;
		}
		plansState.error = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(plan: Plan): void {
		plansState.error = null;
		formTarget = plan;
		formMode = 'edit';
		formOpen = true;
	}

	function requestDelete(plan: Plan): void {
		plansState.error = null;
		deleteTarget = plan;
		deleteOpen = true;
	}

	async function submitPlan(values: PlanFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createPlan(plansState, api, values)
				: formTarget
					? await updatePlan(plansState, api, formTarget.id, values)
					: null;
		return saved !== null;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deletePlan(plansState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function runNow(plan: Plan): Promise<void> {
		const run = await runPlanBackup(plansState, api, plan.id);
		if (run) {
			await goto(`/runs?run=${encodeURIComponent(run.id)}`);
		}
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Plans</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Define what to back up, where it goes, and how long snapshots are retained. Run any plan on
				demand and follow it live.
			</p>
		</div>
		<Button onclick={openCreate} disabled={plansState.repositories.length === 0}>
			Create plan
		</Button>
	</div>

	{#if plansState.error}
		<Alert variant="error" title="Plan operation failed">{plansState.error}</Alert>
	{/if}
	{#if !plansState.loading && plansState.repositories.length === 0}
		<Alert variant="info" title="No repositories available">
			Register a repository on the Repositories page before creating a backup plan.
		</Alert>
	{/if}

	{#if plansState.loading}
		<Card class="p-6 text-sm text-slate-500 dark:text-slate-400">Loading plans…</Card>
	{:else if plansState.plans.length === 0}
		<Card class="p-10 text-center">
			<p class="text-sm font-medium">No backup plans yet</p>
			<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
				Create a plan to schedule consistent backups with restic.
			</p>
			<Button class="mt-4" size="sm" onclick={openCreate} disabled={plansState.repositories.length === 0}>
				Create plan
			</Button>
		</Card>
	{:else}
		<div class="space-y-4">
			{#each plansState.plans as plan (plan.id)}
				<Card class="p-5 md:p-6">
					<div class="flex flex-wrap items-start justify-between gap-4">
						<div class="min-w-0">
							<div class="flex flex-wrap items-center gap-2">
								<h2 class="truncate text-lg font-semibold">{plan.name}</h2>
								<Badge variant="muted">{repositoryName(plansState.repositories, plan.repo_id)}</Badge>
								<Badge variant="default">{plan.sources?.length ?? 0} source{(plan.sources?.length ?? 0) === 1 ? '' : 's'}</Badge>
							</div>
							<div class="mt-2 flex flex-wrap items-center gap-2 text-xs text-slate-500 dark:text-slate-400">
								<span>Retention: {retentionSummary(plan.retention)}</span>
								<span aria-hidden="true">·</span>
								<span>Schedule: {scheduleSummary(plan.schedule)}</span>
							</div>
							<div class="mt-2 flex items-center gap-1">
								<span class="font-mono text-xs text-slate-500 dark:text-slate-400">ID: {plan.id}</span>
								<CopyButton value={plan.id} label="Copy ID" />
							</div>
						</div>
						<div class="flex flex-wrap gap-2">
							<Button
								size="sm"
								onclick={() => runNow(plan)}
								disabled={plansState.runningPlanId !== null}
							>
								{plansState.runningPlanId === plan.id ? 'Starting…' : 'Run backup'}
							</Button>
							<Button variant="outline" size="sm" onclick={() => openEdit(plan)}>Edit</Button>
							<Button variant="danger" size="sm" onclick={() => requestDelete(plan)}>Delete</Button>
						</div>
					</div>

					<div class="mt-5 grid gap-4 lg:grid-cols-3">
						<div>
							<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Sources
							</p>
							{#if plan.sources && plan.sources.length > 0}
								<ul class="mt-2 space-y-1">
									{#each plan.sources as source (source)}
										<li class="break-all font-mono text-xs text-slate-700 dark:text-slate-300">{source}</li>
									{/each}
								</ul>
							{:else}
								<p class="mt-2 text-xs text-slate-500 dark:text-slate-400">No sources configured</p>
							{/if}
						</div>
						<div>
							<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Excludes
							</p>
							{#if plan.excludes && plan.excludes.length > 0}
								<ul class="mt-2 space-y-1">
									{#each plan.excludes as exclude (exclude)}
										<li class="break-all font-mono text-xs text-slate-700 dark:text-slate-300">{exclude}</li>
									{/each}
								</ul>
							{:else}
								<p class="mt-2 text-xs text-slate-500 dark:text-slate-400">No exclusions</p>
							{/if}
						</div>
						<div>
							<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Tags
							</p>
							{#if plan.tags && plan.tags.length > 0}
								<div class="mt-2 flex flex-wrap gap-1.5">
									{#each plan.tags as tag (tag)}
										<Badge variant="muted">{tag}</Badge>
									{/each}
								</div>
							{:else}
								<p class="mt-2 text-xs text-slate-500 dark:text-slate-400">No tags</p>
							{/if}
						</div>
					</div>
				</Card>
			{/each}
		</div>
	{/if}
</div>

<PlanFormDialog
	bind:open={formOpen}
	mode={formMode}
	plan={formTarget}
	repositories={plansState.repositories}
	saving={plansState.mutating}
	error={plansState.error}
	onSubmit={submitPlan}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete backup plan"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this backup plan?'}
	message="The plan is removed from Drey. Existing snapshots and run history are kept."
	confirmLabel="Delete plan"
	busy={plansState.mutating}
	error={plansState.error}
	onConfirm={confirmDelete}
/>
