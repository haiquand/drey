<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import ScheduleFields from '$lib/components/ScheduleFields.svelte';
	import {
		emptyPlanForm,
		planToForm,
		type Plan,
		type PlanFormValues,
		type Repository,
		type RetentionFieldValue,
		type RetentionFields
	} from '$lib/plans/flow';
	import type { ScheduleFormValues } from '$lib/schedule';

	type RetentionInputFields = { [Key in keyof RetentionFields]: string };

	function inputText(value: RetentionFieldValue): string {
		if (typeof value === 'number') return Number.isFinite(value) ? String(value) : '';
		return typeof value === 'string' ? value : '';
	}

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		plan?: Plan | null;
		repositories: Repository[];
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: PlanFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		plan = null,
		repositories,
		saving = false,
		error = null,
		onSubmit
	}: Props = $props();

	let name = $state('');
	let repoId = $state('');
	let sources = $state('');
	let excludes = $state('');
	let tags = $state('');
	let retention = $state<RetentionInputFields>({
		keepLast: '',
		keepDaily: '',
		keepWeekly: '',
		keepMonthly: '',
		keepYearly: ''
	});
	let schedule = $state<ScheduleFormValues>({
		enabled: false,
		cronExpr: '',
		timezone: 'UTC',
		overlapPolicy: 'skip'
	});

	$effect(() => {
		if (!open) return;
		const values = plan ? planToForm(plan) : emptyPlanForm(repositories[0]?.id ?? '');
		name = values.name;
		repoId = values.repoId;
		sources = values.sources;
		excludes = values.excludes;
		tags = values.tags;
		retention = {
			keepLast: inputText(values.retention.keepLast),
			keepDaily: inputText(values.retention.keepDaily),
			keepWeekly: inputText(values.retention.keepWeekly),
			keepMonthly: inputText(values.retention.keepMonthly),
			keepYearly: inputText(values.retention.keepYearly)
		};
		schedule = { ...values.schedule };
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit({
			name,
			repoId,
			sources,
			excludes,
			tags,
			retention: { ...retention },
			schedule: { ...schedule }
		});
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'create' ? 'Create backup plan' : 'Edit backup plan'}
	description="Choose a repository and describe the sources, exclusions, tags and retention policy."
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="grid gap-4 sm:grid-cols-2">
			<div class="space-y-2">
				<label class="text-sm font-medium" for="plan-name">Plan name</label>
				<Input
					id="plan-name"
					name="plan-name"
					bind:value={name}
					placeholder="e.g. nightly-home"
					autocomplete="off"
					required
				/>
			</div>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="plan-repo">Repository</label>
				<select
					id="plan-repo"
					name="plan-repo"
					bind:value={repoId}
					class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
					required
				>
					<option value="" disabled>Select a repository</option>
					{#each repositories as repository (repository.id)}
						<option value={repository.id}>{repository.name}</option>
					{/each}
				</select>
			</div>
		</div>

		<div class="grid gap-4 sm:grid-cols-2">
			<div class="space-y-2">
				<label class="text-sm font-medium" for="plan-sources">Sources</label>
				<textarea
					id="plan-sources"
					bind:value={sources}
					rows="4"
					spellcheck={false}
					placeholder="/home/drey/documents&#10;/srv/data"
					class="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-xs text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
					required
				></textarea>
				<p class="text-xs text-slate-500 dark:text-slate-400">One absolute path per line.</p>
			</div>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="plan-excludes">Excludes</label>
				<textarea
					id="plan-excludes"
					bind:value={excludes}
					rows="4"
					spellcheck={false}
					placeholder="*.tmp&#10;/home/drey/.cache"
					class="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-xs text-slate-900 shadow-sm outline-none transition placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:placeholder:text-slate-500"
				></textarea>
				<p class="text-xs text-slate-500 dark:text-slate-400">One restic glob pattern per line.</p>
			</div>
		</div>

		<div class="space-y-2">
			<label class="text-sm font-medium" for="plan-tags">Tags</label>
			<Input
				id="plan-tags"
				name="plan-tags"
				bind:value={tags}
				placeholder="nightly, home, offsite"
				autocomplete="off"
			/>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				Comma or newline separated. Tags are attached to restic snapshots.
			</p>
		</div>

		<fieldset class="rounded-xl border border-slate-200 p-4 dark:border-slate-800">
			<legend class="px-1 text-sm font-medium">Retention policy</legend>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				Leave a field blank to omit it. Values are stored as keep_last, keep_daily, and so on.
			</p>
			<div class="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-5">
				<div class="space-y-1">
					<label class="text-xs font-medium" for="keep-last">Keep last</label>
					<Input
						id="keep-last"
						type="text"
						inputmode="numeric"
						bind:value={retention.keepLast}
						placeholder="7" />
				</div>
				<div class="space-y-1">
					<label class="text-xs font-medium" for="keep-daily">Daily</label>
					<Input
						id="keep-daily"
						type="text"
						inputmode="numeric"
						bind:value={retention.keepDaily}
						placeholder="14" />
				</div>
				<div class="space-y-1">
					<label class="text-xs font-medium" for="keep-weekly">Weekly</label>
					<Input
						id="keep-weekly"
						type="text"
						inputmode="numeric"
						bind:value={retention.keepWeekly}
						placeholder="8" />
				</div>
				<div class="space-y-1">
					<label class="text-xs font-medium" for="keep-monthly">Monthly</label>
					<Input
						id="keep-monthly"
						type="text"
						inputmode="numeric"
						bind:value={retention.keepMonthly}
						placeholder="6" />
				</div>
				<div class="space-y-1">
					<label class="text-xs font-medium" for="keep-yearly">Yearly</label>
					<Input
						id="keep-yearly"
						type="text"
						inputmode="numeric"
						bind:value={retention.keepYearly}
						placeholder="3" />
				</div>
			</div>
		</fieldset>

		<ScheduleFields idPrefix="plan-schedule" bind:schedule />

		{#if error}<Alert variant="error" title="Plan not saved">{error}</Alert>{/if}

		<div class="flex justify-end">
			<Button type="submit" disabled={saving || repositories.length === 0}>
				{saving ? 'Saving…' : mode === 'create' ? 'Create plan' : 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
