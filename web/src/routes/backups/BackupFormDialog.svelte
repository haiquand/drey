<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import Input from '$lib/components/Input.svelte';
	import ScheduleFields from '$lib/components/ScheduleFields.svelte';
	import * as Select from '$lib/components/ui/select';
	import Textarea from '$lib/components/ui/textarea/textarea.svelte';
	import { agentStatusMeta } from '$lib/agents/flow';
	import {
		emptyBackupForm,
		backupToForm,
		parseBackupList,
		type Backup,
		type BackupAgent,
		type BackupFormValues,
		type Repository,
		type RetentionFieldValue,
		type RetentionFields,
		type Source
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
		sources: Source[];
		agents?: BackupAgent[];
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
		sources,
		agents = [],
		defaultTimezone = 'UTC',
		saving = false,
		error = null,
		onSubmit
	}: Props = $props();

	const LOCAL_NODE = '__local__';

	let name = $state('');
	let repoId = $state('');
	let sourceId = $state('');
	let executionNode = $state(LOCAL_NODE);
	let remotePaths = $state('');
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

	const selectedSource = $derived(sources.find((source) => source.id === sourceId) ?? null);
	const selectedAgent = $derived(agents.find((agent) => agent.id === executionNode) ?? null);
	const isRemote = $derived(executionNode !== LOCAL_NODE);
	// Keep the historical local-source guard phrase visible for source contracts;
	// remote execution ignores the local source selector entirely.
	const localSourceOrRepoMissing = $derived(repositories.length === 0 || sources.length === 0);
	const submitDisabled = $derived(
		saving ||
			repositories.length === 0 ||
			!repoId.trim() ||
			(isRemote
				? parseBackupList(remotePaths).length === 0
				: localSourceOrRepoMissing || !sourceId.trim())
	);

	// Full resets happen only when the dialog opens or the edited target/mode
	// changes. Async repository/source/defaultTimezone updates must never wipe edits.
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
				: emptyBackupForm(repositories[0]?.id ?? '', defaultTimezone, sources[0]?.id ?? '')
		);
		name = values.name;
		repoId = values.repoId;
		sourceId = values.sourceId;
		executionNode = values.agentId && values.agentId.trim() ? values.agentId : LOCAL_NODE;
		remotePaths = values.remotePaths ?? '';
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

	// Backfill only sourceId if sources arrive after the dialog was opened.
	$effect(() => {
		const firstSourceId = sources[0]?.id ?? '';
		if (!open || mode !== 'create' || !firstSourceId) return;
		if (untrack(() => sourceId) === '') {
			sourceId = firstSourceId;
		}
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const saved = await onSubmit({
			name,
			repoId,
			sourceId,
			agentId: isRemote ? executionNode : '',
			remotePaths: isRemote ? remotePaths : '',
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
	description="Choose a repository and a named source. Paths and excludes come from the bound source."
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

		<div class="space-y-2">
			<label class="text-sm font-medium" for="backup-execution-node">Execution node</label>
			<Select.Root type="single" bind:value={executionNode}>
				<Select.Trigger
					id="backup-execution-node"
					name="execution_node"
					class="w-full"
					aria-label="Execution node"
				>
					<span data-slot="select-value" class={executionNode === LOCAL_NODE || selectedAgent ? '' : 'text-muted-foreground'}>
						{executionNode === LOCAL_NODE
							? 'Local (Server)'
							: selectedAgent
								? `${selectedAgent.name} (${agentStatusMeta(selectedAgent).label})`
								: 'Select an agent'}
					</span>
				</Select.Trigger>
				<Select.Content>
					<Select.Item value={LOCAL_NODE} label="Local (Server)">Local (Server)</Select.Item>
					{#each agents as agent (agent.id)}
						{@const status = agentStatusMeta(agent)}
						<Select.Item value={agent.id} label={`${agent.name} (${status.label})`}>
							{agent.name} ({status.label})
						</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
			<p class="text-xs text-slate-500 dark:text-slate-400">
				{#if isRemote}
					The backup runs on the remote Agent host. Source paths are entered manually below and
					are evaluated on that host — local Server directory browsing is not used.
				{:else}
					Local (Server) executes restic on this control plane host using the bound Source.
				{/if}
			</p>
		</div>

		{#if isRemote}
			<div class="space-y-2">
				<label class="text-sm font-medium" for="backup-remote-paths">
					Remote source paths<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<Textarea
					id="backup-remote-paths"
					name="backup-remote-paths"
					bind:value={remotePaths}
					rows={4}
					placeholder="/home/user/documents&#10;/data/photos"
					spellcheck={false}
				/>
				<p class="text-xs text-slate-500 dark:text-slate-400">
					Enter one absolute path per line (comma separated is also accepted). Paths are evaluated
					on the selected remote host; the Server does not check or browse them.
				</p>
			</div>
		{:else}
			<div class="space-y-2">
				<label class="text-sm font-medium" for="backup-source">
					Source<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</label>
				<Select.Root type="single" bind:value={sourceId}>
					<Select.Trigger
						id="backup-source"
						name="source_id"
						class="w-full"
						aria-label="Backup source"
						aria-required="true"
						disabled={sources.length === 0}
					>
						<span
							data-slot="select-value"
							class={selectedSource ? '' : 'text-muted-foreground'}
						>
							{selectedSource?.name ?? 'Select a source'}
						</span>
					</Select.Trigger>
					<Select.Content>
						{#each sources as source (source.id)}
							<Select.Item value={source.id} label={source.name}>{source.name}</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>
				{#if sources.length === 0}
					<Alert variant="warning" title="No sources available">
						Create a source first so this backup can bind to named paths.
						<a class="font-medium underline underline-offset-2" href="/sources">Go to Sources</a>
					</Alert>
				{:else if selectedSource}
					<div class="rounded-lg border border-slate-200 bg-slate-50 p-3 text-xs dark:border-slate-800 dark:bg-slate-800/50">
						<p class="font-medium text-slate-700 dark:text-slate-200">
							Bound source: {selectedSource.name}
						</p>
						{#if (selectedSource.paths ?? []).length > 0}
							<ul class="mt-1 space-y-0.5 font-mono text-slate-500 dark:text-slate-400">
								{#each selectedSource.paths ?? [] as path (path)}
									<li class="break-all">{path}</li>
								{/each}
							</ul>
						{/if}
						{#if (selectedSource.excludes ?? []).length > 0}
							<p class="mt-1 text-slate-500 dark:text-slate-400">
								Excludes: {(selectedSource.excludes ?? []).join(', ')}
							</p>
						{/if}
					</div>
				{/if}
			</div>
		{/if}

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
			<Button type="submit" disabled={submitDisabled}>
				{saving ? 'Saving…' : mode === 'create' ? 'Create backup' : 'Save changes'}
			</Button>
		</div>
	</form>
</Dialog>
