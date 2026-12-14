<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import { api as apiClient } from '$lib/api/client';
	import { createBackupsApi } from '$lib/backups/client';
	import {
		createBackup,
		createBackupsState,
		deleteBackup,
		loadBackups,
		repositoryName,
		retentionSummary,
		runBackup,
		updateBackup,
		type Backup,
		type BackupFormValues,
		type BackupsState
	} from '$lib/backups/flow';
	import { resolveDefaultTimezone, scheduleSummary } from '$lib/schedule';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import BackupFormDialog from './BackupFormDialog.svelte';

	const api = createBackupsApi();
	const backupsState = $state<BackupsState>(createBackupsState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Backup | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Backup | null>(null);
	let defaultTimezone = $state(resolveDefaultTimezone(undefined));

	onMount(() => {
		void Promise.all([loadBackups(backupsState, api), loadDefaultTimezone()]);
	});

	async function loadDefaultTimezone(): Promise<void> {
		try {
			const { data, error, response } = await apiClient.GET('/api/v1/state');
			if (error || !response.ok || !data) return;
			defaultTimezone = resolveDefaultTimezone(data.default_timezone);
		} catch {
			defaultTimezone = resolveDefaultTimezone(undefined);
		}
	}

	function openCreate(): void {
		backupsState.error = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(backup: Backup): void {
		backupsState.error = null;
		formTarget = backup;
		formMode = 'edit';
		formOpen = true;
	}

	function requestDelete(backup: Backup): void {
		backupsState.error = null;
		deleteTarget = backup;
		deleteOpen = true;
	}

	async function submitBackup(values: BackupFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createBackup(backupsState, api, values)
				: formTarget
					? await updateBackup(backupsState, api, formTarget.id, values)
					: null;
		return saved !== null;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteBackup(backupsState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function runNow(backup: Backup): Promise<void> {
		const run = await runBackup(backupsState, api, backup.id);
		if (run) {
			await goto(`/runs?run=${encodeURIComponent(run.id)}`);
		}
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Backups</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Define what to back up, where it goes, and how long snapshots are retained. Run any backup on
				demand and follow it live.
			</p>
		</div>
		<Button onclick={openCreate} disabled={backupsState.repositories.length === 0}>
			Create backup
		</Button>
	</div>

	{#if backupsState.error}
		<Alert variant="error" title="Backup operation failed">{backupsState.error}</Alert>
	{/if}
	{#if !backupsState.loading && backupsState.repositories.length === 0}
		<Alert variant="info" title="No repositories available">
			Register a repository on the Repositories page before creating a backup.
		</Alert>
	{/if}

	{#if backupsState.loading}
		<Card class="p-6 text-sm text-slate-500 dark:text-slate-400">Loading backups…</Card>
	{:else if backupsState.backups.length === 0}
		<Card class="p-10 text-center">
			<p class="text-sm font-medium">No backups yet</p>
			<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
				Create a backup to schedule consistent backups with restic.
			</p>
			<Button class="mt-4" size="sm" onclick={openCreate} disabled={backupsState.repositories.length === 0}>
				Create backup
			</Button>
		</Card>
	{:else}
		<div class="space-y-4">
			{#each backupsState.backups as backup (backup.id)}
				<Card class="p-5 md:p-6">
					<div class="flex flex-wrap items-start justify-between gap-4">
						<div class="min-w-0">
							<div class="flex flex-wrap items-center gap-2">
								<h2 class="truncate text-lg font-semibold">{backup.name}</h2>
								<Badge variant="muted">{repositoryName(backupsState.repositories, backup.repo_id)}</Badge>
								<Badge variant="default">{backup.sources?.length ?? 0} source{(backup.sources?.length ?? 0) === 1 ? '' : 's'}</Badge>
							</div>
							<div class="mt-2 flex flex-wrap items-center gap-2 text-xs text-slate-500 dark:text-slate-400">
								<span>Retention: {retentionSummary(backup.retention)}</span>
								<span aria-hidden="true">·</span>
								<span>Schedule: {scheduleSummary(backup.schedule)}</span>
							</div>
							<div class="mt-2 flex items-center gap-1">
								<span class="font-mono text-xs text-slate-500 dark:text-slate-400">ID: {backup.id}</span>
								<CopyButton value={backup.id} label="Copy ID" />
							</div>
						</div>
						<div class="flex flex-wrap gap-2">
							<Button
								size="sm"
								onclick={() => runNow(backup)}
								disabled={backupsState.runningBackupId !== null}
							>
								{backupsState.runningBackupId === backup.id ? 'Starting…' : 'Run backup'}
							</Button>
							<Button variant="outline" size="sm" onclick={() => openEdit(backup)}>Edit</Button>
							<Button variant="danger" size="sm" onclick={() => requestDelete(backup)}>Delete</Button>
						</div>
					</div>

					<div class="mt-5 grid gap-4 lg:grid-cols-3">
						<div>
							<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Sources
							</p>
							{#if backup.sources && backup.sources.length > 0}
								<ul class="mt-2 space-y-1">
									{#each backup.sources as source (source)}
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
							{#if backup.excludes && backup.excludes.length > 0}
								<ul class="mt-2 space-y-1">
									{#each backup.excludes as exclude (exclude)}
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
							{#if backup.tags && backup.tags.length > 0}
								<div class="mt-2 flex flex-wrap gap-1.5">
									{#each backup.tags as tag (tag)}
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

<BackupFormDialog
	bind:open={formOpen}
	mode={formMode}
	backup={formTarget}
	repositories={backupsState.repositories}
	defaultTimezone={defaultTimezone}
	saving={backupsState.mutating}
	error={backupsState.error}
	onSubmit={submitBackup}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete backup"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this backup?'}
	message="The backup is removed from Drey. Existing snapshots and run history are kept."
	confirmLabel="Delete backup"
	busy={backupsState.mutating}
	error={backupsState.error}
	onConfirm={confirmDelete}
/>
