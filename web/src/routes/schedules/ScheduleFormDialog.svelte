<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import {
		OVERLAP_POLICIES,
		TIMEZONE_OPTIONS,
		emptyScheduleForm,
		scheduleToForm,
		type OverlapPolicy,
		type Procedure,
		type Schedule,
		type ScheduleFormValues
	} from '$lib/schedules/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		schedule?: Schedule | null;
		procedures: Procedure[];
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: ScheduleFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		schedule = null,
		procedures,
		saving = false,
		error = null,
		onSubmit
	}: Props = $props();

	let name = $state('');
	let procedureId = $state('');
	let cronExpr = $state('0 2 * * *');
	let timezone = $state('UTC');
	let overlapPolicy = $state<OverlapPolicy>('skip');
	let enabled = $state(true);
	let lastKey = $state('');

	$effect(() => {
		const key = open ? (schedule?.id ?? 'new') : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!key) return;
		const values = schedule
			? scheduleToForm(schedule)
			: emptyScheduleForm(procedures[0]?.id ?? '');
		name = values.name;
		procedureId = values.procedureId;
		cronExpr = values.cronExpr;
		timezone = values.timezone;
		overlapPolicy = values.overlapPolicy;
		enabled = values.enabled;
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit({ name, procedureId, cronExpr, timezone, overlapPolicy, enabled });
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'create' ? 'Create schedule' : 'Edit schedule'}
	description={mode === 'create'
		? 'Run a procedure on a five-field cron in the timezone you pick.'
		: 'Changes are pushed to the running scheduler immediately.'}
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="space-y-2">
			<label class="text-sm font-medium" for="schedule-name">Name</label>
			<Input id="schedule-name" bind:value={name} placeholder="nightly-2am" autocomplete="off" required />
		</div>

		<div class="space-y-2">
			<label class="text-sm font-medium" for="schedule-procedure">Procedure</label>
			<select
				id="schedule-procedure"
				bind:value={procedureId}
				class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
				required
			>
				<option value="">Choose a procedure</option>
				{#each procedures as procedure (procedure.id)}
					<option value={procedure.id}>{procedure.name}</option>
				{/each}
			</select>
		</div>

		<div class="grid gap-4 sm:grid-cols-2">
			<div class="space-y-2">
				<label class="text-sm font-medium" for="schedule-cron">Cron expression (5 fields)</label>
				<Input
					id="schedule-cron"
					bind:value={cronExpr}
					placeholder="0 2 * * *"
					autocomplete="off"
					spellcheck={false}
					required
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">minute hour day-of-month month day-of-week</p>
			</div>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="schedule-timezone">Timezone</label>
				<Input
					id="schedule-timezone"
					bind:value={timezone}
					list="timezone-options"
					placeholder="UTC"
					autocomplete="off"
					spellcheck={false}
				/>
				<datalist id="timezone-options">
					{#each TIMEZONE_OPTIONS as zone (zone)}
						<option value={zone}></option>
					{/each}
				</datalist>
				<p class="text-xs text-slate-500 dark:text-slate-400">Any IANA zone name, e.g. Asia/Shanghai.</p>
			</div>
		</div>

		<div class="space-y-2">
			<label class="text-sm font-medium" for="schedule-overlap">Overlap policy</label>
			<select
				id="schedule-overlap"
				bind:value={overlapPolicy}
				class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
			>
				{#each OVERLAP_POLICIES as policy (policy.value)}
					<option value={policy.value}>{policy.label} — {policy.hint}</option>
				{/each}
			</select>
		</div>

		<label class="flex items-center gap-2 text-sm">
			<input
				type="checkbox"
				bind:checked={enabled}
				class="h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
			/>
			Enabled — the scheduler registers this schedule on save.
		</label>

		{#if error}<Alert variant="error" title="Schedule not saved">{error}</Alert>{/if}

		<div class="flex justify-end">
			<Button type="submit" disabled={saving}>
				{saving ? 'Saving…' : mode === 'create' ? 'Create schedule' : 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
