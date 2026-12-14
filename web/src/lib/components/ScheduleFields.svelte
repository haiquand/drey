<script lang="ts">
	import Input from './Input.svelte';
	import type { ScheduleFormValues } from '$lib/schedule';

	interface Props {
		schedule: ScheduleFormValues;
		idPrefix?: string;
		/** Backup schedules are mandatory: enabled by default and cron required. */
		required?: boolean;
		/** Job forms keep the optional Enabled checkbox; backups hide it. */
		showEnabled?: boolean;
		onTimezoneInput?: () => void;
	}
	let {
		schedule = $bindable(),
		idPrefix = 'schedule',
		required = false,
		showEnabled = true,
		onTimezoneInput
	}: Props = $props();
</script>

<fieldset class="rounded-xl border border-slate-200 p-4 dark:border-slate-800">
	<legend class="px-1 text-sm font-medium">Cron schedule</legend>
	<p class="text-xs text-slate-500 dark:text-slate-400">
		{#if required}
			A cron schedule is required for backups. Provide a five-field cron expression; times are evaluated
			in the selected IANA timezone.
		{:else}
			Enable the schedule and provide a five-field cron expression. Times are evaluated in the selected
			IANA timezone.
		{/if}
	</p>
	{#if showEnabled}
		<label class="mt-3 flex items-center gap-2 text-sm">
			<input
				type="checkbox"
				bind:checked={schedule.enabled}
				class="h-4 w-4 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
			/>
			Enabled{#if required}<span class="text-xs text-slate-500 dark:text-slate-400"> (required)</span>{/if}
		</label>
	{/if}
	<div class="mt-3 grid gap-3 sm:grid-cols-2">
		<div class="space-y-1">
			<label class="text-xs font-medium" for={`${idPrefix}-cron`}>
				Cron expression{#if required}<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>{/if}
			</label>
			<Input
				id={`${idPrefix}-cron`}
				bind:value={schedule.cronExpr}
				placeholder="0 2 * * *"
				autocomplete="off"
				spellcheck={false}
				required={required}
			/>
		</div>
		<div class="space-y-1">
			<label class="text-xs font-medium" for={`${idPrefix}-timezone`}>
				Timezone{#if required}<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>{/if}
			</label>
			<Input
				id={`${idPrefix}-timezone`}
				bind:value={schedule.timezone}
				placeholder="UTC"
				autocomplete="off"
				spellcheck={false}
				required={required}
				oninput={() => onTimezoneInput?.()}
			/>
		</div>
		<div class="space-y-1 sm:col-span-2">
			<label class="text-xs font-medium" for={`${idPrefix}-overlap`}>Overlap policy</label>
			<select
				id={`${idPrefix}-overlap`}
				bind:value={schedule.overlapPolicy}
				class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
			>
				<option value="skip">skip — ignore a tick while the previous run is active</option>
				<option value="queue">queue — run once after the active run finishes</option>
			</select>
		</div>
	</div>
</fieldset>
