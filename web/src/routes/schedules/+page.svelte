<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createSchedulesApi } from '$lib/schedules/client';
	import {
		createSchedule,
		createSchedulesState,
		deleteSchedule,
		formatTimestamp,
		loadSchedules,
		overlapPolicyLabel,
		procedureName,
		toggleSchedule,
		updateSchedule,
		type Schedule,
		type ScheduleFormValues,
		type SchedulesState
	} from '$lib/schedules/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import ScheduleFormDialog from './ScheduleFormDialog.svelte';

	const api = createSchedulesApi();
	const schedulesState = $state<SchedulesState>(createSchedulesState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Schedule | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Schedule | null>(null);

	onMount(() => {
		void loadSchedules(schedulesState, api);
	});

	function openCreate(): void {
		schedulesState.error = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(schedule: Schedule): void {
		schedulesState.error = null;
		formTarget = schedule;
		formMode = 'edit';
		formOpen = true;
	}

	async function submitSchedule(values: ScheduleFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createSchedule(schedulesState, api, values)
				: formTarget
					? await updateSchedule(schedulesState, api, formTarget.id, values)
					: null;
		return saved !== null;
	}

	function requestDelete(schedule: Schedule): void {
		schedulesState.error = null;
		deleteTarget = schedule;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteSchedule(schedulesState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function toggle(schedule: Schedule): Promise<void> {
		await toggleSchedule(schedulesState, api, schedule);
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Schedules</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Trigger procedures on a standard five-field cron. Each schedule carries its own timezone and
				overlap policy; changes hot-reload into the running scheduler.
			</p>
		</div>
		<Button onclick={openCreate} disabled={schedulesState.procedures.length === 0}>Create schedule</Button>
	</div>

	{#if schedulesState.error}
		<Alert variant="error" title="Schedule operation failed">{schedulesState.error}</Alert>
	{/if}
	{#if schedulesState.notice}
		<Alert variant="success" title="Done">{schedulesState.notice}</Alert>
	{/if}
	{#if !schedulesState.loading && schedulesState.procedures.length === 0}
		<Alert variant="info" title="No procedures available">
			Create a procedure on the <a class="font-medium underline underline-offset-2" href="/procedures">Procedures page</a>
			before adding a schedule.
		</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<h2 class="text-sm font-semibold">Cron triggers</h2>
			<div class="flex items-center gap-2">
				<Badge variant="muted">{schedulesState.schedules.length} schedule{schedulesState.schedules.length === 1 ? '' : 's'}</Badge>
				<Button variant="outline" size="sm" onclick={() => loadSchedules(schedulesState, api)} disabled={schedulesState.loading}>
					{schedulesState.loading ? 'Refreshing…' : 'Refresh'}
				</Button>
			</div>
		</div>

		{#if schedulesState.loading && schedulesState.schedules.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">Loading schedules…</p>
		{:else if schedulesState.schedules.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">
				No schedules yet. Create one to run a procedure automatically.
			</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[58rem] text-left text-sm">
					<caption class="sr-only">Procedure schedules</caption>
					<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="py-2 pr-3 font-medium">Name</th>
							<th scope="col" class="py-2 pr-3 font-medium">Procedure</th>
							<th scope="col" class="py-2 pr-3 font-medium">Cron</th>
							<th scope="col" class="py-2 pr-3 font-medium">Timezone</th>
							<th scope="col" class="py-2 pr-3 font-medium">Overlap</th>
							<th scope="col" class="py-2 pr-3 font-medium">Next run</th>
							<th scope="col" class="py-2 pr-3 font-medium">Enabled</th>
							<th scope="col" class="py-2 text-right font-medium">Actions</th>
						</tr>
					</thead>
					<tbody>
						{#each schedulesState.schedules as schedule (schedule.id)}
							<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
								<td class="py-3 pr-3">
									<p class="font-medium">{schedule.name}</p>
									<p class="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">{schedule.id}</p>
								</td>
								<td class="py-3 pr-3 text-xs">{procedureName(schedulesState.procedures, schedule.procedure_id)}</td>
								<td class="py-3 pr-3 font-mono text-xs">{schedule.cron_expr}</td>
								<td class="py-3 pr-3 text-xs">{schedule.timezone}</td>
								<td class="py-3 pr-3">
									<Badge variant={schedule.overlap_policy === 'queue' ? 'warning' : 'muted'}>
										{overlapPolicyLabel(schedule.overlap_policy)}
									</Badge>
								</td>
								<td class="py-3 pr-3 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
									{formatTimestamp(schedule.next_run_at)}
									{#if schedule.last_run_at}
										<p class="mt-0.5">last {formatTimestamp(schedule.last_run_at)}</p>
									{/if}
								</td>
								<td class="py-3 pr-3">
									<Badge variant={schedule.enabled ? 'success' : 'muted'}>
										{schedule.enabled ? 'enabled' : 'disabled'}
									</Badge>
								</td>
								<td class="py-3 text-right">
									<div class="flex flex-wrap justify-end gap-2">
										<Button
											variant="secondary"
											size="sm"
											onclick={() => toggle(schedule)}
											disabled={schedulesState.togglingId !== null}
										>
											{schedulesState.togglingId === schedule.id
												? 'Working…'
												: schedule.enabled
													? 'Disable'
													: 'Enable'}
										</Button>
										<Button variant="outline" size="sm" onclick={() => openEdit(schedule)}>Edit</Button>
										<Button variant="danger" size="sm" onclick={() => requestDelete(schedule)}>Delete</Button>
									</div>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	</Card>
</div>

<ScheduleFormDialog
	bind:open={formOpen}
	mode={formMode}
	schedule={formTarget}
	procedures={schedulesState.procedures}
	saving={schedulesState.mutating}
	error={schedulesState.error}
	onSubmit={submitSchedule}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete schedule"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this schedule?'}
	message="The scheduler stops this trigger immediately. Existing procedure runs are kept."
	confirmLabel="Delete schedule"
	busy={schedulesState.mutating}
	error={schedulesState.error}
	onConfirm={confirmDelete}
/>
