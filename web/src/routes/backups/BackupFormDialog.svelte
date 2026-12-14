<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import ScheduleFields from '$lib/components/ScheduleFields.svelte';
	import {
		emptyBackupForm,
		backupToForm,
		type Backup,
		type BackupFormValues,
		type Repository,
		type RetentionFieldValue,
		type RetentionFields
	} from '$lib/backups/flow';
	import { resolveDefaultTimezone, type ScheduleFormValues } from '$lib/schedule';

	type RetentionInputFields = { [Key in keyof RetentionFields]: string };

	function inputText(value: RetentionFieldValue): string {
		if (typeof value === 'number') return Number.isFinite(value) ? String(value) : '';
		return typeof value === 'string' ? value : '';
	}

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		backup?: Backup | null;
		repositories: Repository[];
		defaultTimezone?: string;
		saving?: boolean;
		error?: string | null;
		onSubmit: (values: BackupFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		backup = null,
		repositories,
		defaultTimezone = 'UTC',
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
		enabled: true,
		cronExpr: '',
		timezone: 'UTC',
		overlapPolicy: 'skip'
	});
	let lastLoadedKey = '';
	let timezoneManuallyEdited = $state(false);

	// Full resets happen only when the dialog opens or the edited target/mode
	// changes. Async repository/defaultTimezone updates must never wipe edits.
	$effect(() => {
		const key = open ? `${mode}:${backup?.id ?? 'new'}` : '';
		if (!open) {
			lastLoadedKey = '';
			return;
		}
		if (key === lastLoadedKey) return;
		lastLoadedKey = key;
		const values = untrack(() =>
			backup
				? backupToForm(backup, defaultTimezone)
				: emptyBackupForm(repositories[0]?.id ?? '', defaultTimezone)
		);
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
		schedule = { ...values.schedule, enabled: true };
		timezoneManuallyEdited = false;
	});

	// Backfill only the timezone if the async default arrives while the create
	// form is open and the user has not edited the timezone field.
	$effect(() => {
		const resolved = resolveDefaultTimezone(defaultTimezone);
		if (!open || mode !== 'create' || timezoneManuallyEdited) return;
		if (untrack(() => schedule.timezone) === resolved) return;
		schedule = { ...untrack(() => schedule), timezone: resolved };
	});

	// Backfill only repoId if repositories arrive after the dialog was opened.
	$effect(() => {
		const firstRepoId = repositories[0]?.id ?? '';
		if (!open || mode !== 'create' || !firstRepoId) return;
		if (untrack(() => repoId) === '') {
			repoId = firstRepoId;
		}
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
			schedule: { ...schedule, enabled: true }
		});
		if (saved) open = false;
	}
</script>

<Dialog
	bind:open
	title={mode === 'create' ? 'Create backup' : 'Edit backup'}
	description="Choose a repository and describe the sources, exclusions, tags and retention policy."
>
	<form class="space-y-4" onsubmit={submit}>
		<div class="grid gap-4 sm:grid-cols-2">
			<div class="space-y-2">
				<label class="text-sm font-medium" for="backup-name">
					Backup name<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<Input
					id="backup-name"
					name="backup-name"
					bind:value={name}
					placeholder="e.g. nightly-home"
					autocomplete="off"
					required
				/>
			</div>
			<div class="space-y-2">
				<label class="text-sm font-medium" for="backup-repo">
					Repository<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<select
					id="backup-repo"
					name="backup-repo"
					bind:value={repoId}
					class="h-10 w-full rounded-lg border border-slate-300 bg-white px-3 text-sm text-slate-900 shadow-sm outline-none transition focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 disabled:cursor-not-allowed disabled:bg-slate-100 disabled:text-slate-500 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100 dark:disabled:bg-slate-800/60"
					disabled={repositories.length === 0}
					required
				>
					{#each repositories as repository (repository.id)}
						<option value={repository.id}>{repository.name}</option>
					{/each}
				</select>
				{#if repositories.length === 0}
					<Alert variant="info" title="No repositories available">
						Register a repository on the Repositories page before creating a backup.
					</Alert>
				{/if}
			</div>
		</div>

		<div class="grid gap-4 sm:grid-cols-2">
			<div class="space-y-2">
				<label class="text-sm font-medium" for="backup-sources">
					Sources<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<textarea
					id="backup-sources"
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
				<label class="text-sm font-medium" for="backup-excludes">Excludes</label>
				<textarea
					id="backup-excludes"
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
			<label class="text-sm font-medium" for="backup-tags">Tags</label>
			<Input
				id="backup-tags"
				name="backup-tags"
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

		<ScheduleFields
			idPrefix="backup-schedule"
			bind:schedule
			required
			showEnabled={false}
			onTimezoneInput={() => (timezoneManuallyEdited = true)}
		/>

		{#if error}<Alert variant="error" title="Backup not saved">{error}</Alert>{/if}

		<div class="flex justify-end">
			<Button type="submit" disabled={saving || repositories.length === 0 || !repoId.trim()}>
				{saving ? 'Saving…' : mode === 'create' ? 'Create backup' : 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
