<script lang="ts">
	import { onMount } from 'svelte';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import EntityYamlDialog from '$lib/components/EntityYamlDialog.svelte';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { createSourcesApi } from '$lib/sources/client';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import {
		createSource,
		createSourcesState,
		deleteSource,
		loadSources,
		selectedSource,
		sourcePathSummary,
		updateSource,
		type Source,
		type SourceFormValues,
		type SourcesState
	} from '$lib/sources/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import SourceFormDialog from './SourceFormDialog.svelte';

	const client = createSourcesApi();
	const syncClient = createSyncsApi();
	const sourceState = $state<SourcesState>(createSourcesState());
	const selected = $derived(selectedSource(sourceState));

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Source | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Source | null>(null);
	let yamlDialogOpen = $state(false);
	let yamlDialogMode = $state<'view' | 'edit' | 'import'>('import');
	let yamlTarget = $state<Source | null>(null);
	let detachOpen = $state(false);
	let detachTarget = $state<Source | null>(null);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);

	onMount(() => {
		void loadSources(sourceState, client);
	});

	function openCreate(): void {
		sourceState.error = null;
		sourceState.deleteConflict = false;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(source: Source): void {
		sourceState.error = null;
		sourceState.deleteConflict = false;
		formTarget = source;
		formMode = 'edit';
		formOpen = true;
	}

	function openImportYaml(): void {
		sourceState.error = null;
		yamlTarget = null;
		yamlDialogMode = 'import';
		yamlDialogOpen = true;
	}

	function openYamlDialog(source: Source, mode: 'view' | 'edit'): void {
		sourceState.error = null;
		yamlTarget = source;
		yamlDialogMode = mode;
		yamlDialogOpen = true;
	}

	async function refreshAfterYaml(): Promise<void> {
		await loadSources(sourceState, client);
	}

	function requestDelete(source: Source): void {
		sourceState.error = null;
		sourceState.deleteConflict = false;
		deleteTarget = source;
		deleteOpen = true;
	}

	async function submitSource(values: SourceFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createSource(sourceState, client, values)
				: formTarget
					? await updateSource(sourceState, client, formTarget.id, values)
					: null;
		return saved !== null;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteSource(sourceState, client, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	function selectSource(id: string): void {
		sourceState.selectedId = id;
		sourceState.error = null;
		sourceState.deleteConflict = false;
	}

	function requestDetach(source: Source): void {
		detachError = null;
		detachTarget = source;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!detachTarget) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachSource(detachTarget.id);
			detachTarget = null;
			detachOpen = false;
			await loadSources(sourceState, client);
		} catch (error) {
			detachError = describeSyncError(error);
		} finally {
			detachBusy = false;
		}
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Sources</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Group multiple server directories into a reusable named source. Backups bind to a source so
				path and exclude changes stay in one place.
			</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button variant="outline" onclick={openImportYaml}>Import YAML</Button>
			<Button onclick={openCreate}>Add source</Button>
		</div>
	</div>

	{#if sourceState.error}
		<Alert.Root variant={sourceState.deleteConflict ? 'default' : 'destructive'}>
			<Alert.Title>
				{sourceState.deleteConflict ? 'Source deletion blocked' : 'Source operation failed'}
			</Alert.Title>
			<Alert.Description>{sourceState.error}</Alert.Description>
		</Alert.Root>
	{/if}

	<div class="grid items-start gap-6 lg:grid-cols-[minmax(0,22rem)_minmax(0,1fr)]">
		<Card.Root class="overflow-hidden">
			<Card.Header class="border-b border-slate-200 p-5 dark:border-slate-800">
				<div class="flex items-center justify-between gap-3">
					<div>
						<Card.Title class="text-base font-semibold">All sources</Card.Title>
						<Card.Description class="mt-1 text-xs">
							{sourceState.sources.length} defined
						</Card.Description>
					</div>
					<Badge variant="secondary">{sourceState.sources.length}</Badge>
				</div>
			</Card.Header>

			{#if sourceState.loading}
				<p class="p-5 text-sm text-slate-500 dark:text-slate-400">Loading sources…</p>
			{:else if sourceState.sources.length === 0}
				<div class="m-5 rounded-xl border border-dashed border-slate-300 p-6 text-center dark:border-slate-700">
					<p class="text-sm font-medium">No sources yet</p>
					<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
						Create a source to pick directories and exclusions once for all backups.
					</p>
					<Button size="sm" class="mt-4" onclick={openCreate}>Add source</Button>
				</div>
			{:else}
				<ul class="divide-y divide-slate-200 dark:divide-slate-800">
					{#each sourceState.sources as source (source.id)}
						<li class="flex items-start gap-2">
							<button
								type="button"
								class="w-full flex-1 cursor-pointer p-4 text-left transition hover:bg-slate-50 dark:hover:bg-slate-800/60 {sourceState.selectedId ===
								source.id
									? 'bg-indigo-50/70 dark:bg-indigo-500/10'
									: ''}"
								aria-current={sourceState.selectedId === source.id ? 'true' : undefined}
								onclick={() => selectSource(source.id)}
							>
								<div class="flex flex-wrap items-center justify-between gap-2">
									<span class="truncate text-sm font-semibold">{source.name}</span>
									<Badge variant="secondary">{sourcePathSummary(source)}</Badge>
								</div>
								<p class="mt-1 truncate text-xs text-slate-500 dark:text-slate-400">
									{(source.paths ?? [])[0] ?? 'No paths configured'}
								</p>
								<p class="mt-1 flex flex-wrap items-center gap-1 text-xs text-slate-500 dark:text-slate-400">
									managed by {source.managed_by}
									<ManagedByBadge managedBy={source.managed_by} />
								</p>
							</button>
							<div class="flex shrink-0 flex-col gap-1 p-2">
								<Button
									variant="outline"
									size="sm"
									onclick={() => openYamlDialog(source, 'view')}
								>
									View YAML
								</Button>
								<Button
									variant="outline"
									size="sm"
									disabled={isGitManaged(source.managed_by)}
									title={isGitManaged(source.managed_by)
										? gitManagedTitle(source.managed_by)
										: 'Edit source YAML'}
									onclick={() => openYamlDialog(source, 'edit')}
								>
									Edit YAML
								</Button>
								{#if isGitManaged(source.managed_by)}
									<Button
										variant="secondary"
										size="sm"
										onclick={() => requestDetach(source)}
									>
										Detach to UI
									</Button>
								{/if}
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</Card.Root>

		<div class="space-y-6">
			{#if selected}
				<Card.Root>
					<Card.Header class="border-b border-slate-200 p-5 dark:border-slate-800">
						<div class="flex flex-wrap items-start justify-between gap-3">
							<div class="min-w-0">
								<Card.Title class="truncate text-lg font-semibold">{selected.name}</Card.Title>
								<Card.Description class="mt-1 flex flex-wrap items-center gap-2 text-xs">
									<span class="font-mono">{selected.id}</span>
									<CopyButton value={selected.id} label="Copy ID" />
								</Card.Description>
							</div>
							<div class="flex flex-wrap gap-2">
								{#if isGitManaged(selected.managed_by)}
									<Button variant="secondary" size="sm" onclick={() => requestDetach(selected)}>
										Detach to UI
									</Button>
								{/if}
								<Button
									variant="outline"
									size="sm"
									disabled={isGitManaged(selected.managed_by)}
									title={isGitManaged(selected.managed_by)
										? gitManagedTitle(selected.managed_by)
										: 'Edit source'}
									onclick={() => openEdit(selected)}
								>
									Edit
								</Button>
								<Button
									variant="destructive"
									size="sm"
									disabled={isGitManaged(selected.managed_by)}
									title={isGitManaged(selected.managed_by)
										? gitManagedTitle(selected.managed_by)
										: 'Delete source'}
									onclick={() => requestDelete(selected)}
								>
									Delete
								</Button>
							</div>
						</div>
					</Card.Header>
					<Card.Content class="space-y-5 p-5">
						<div>
							<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Paths ({(selected.paths ?? []).length})
							</p>
							{#if (selected.paths ?? []).length > 0}
								<ul class="mt-2 space-y-1">
									{#each selected.paths ?? [] as path (path)}
										<li class="break-all font-mono text-xs text-slate-700 dark:text-slate-300">
											{path}
										</li>
									{/each}
								</ul>
							{:else}
								<p class="mt-2 text-xs text-slate-500 dark:text-slate-400">No paths configured</p>
							{/if}
						</div>
						<div>
							<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Excludes
							</p>
							{#if (selected.excludes ?? []).length > 0}
								<ul class="mt-2 space-y-1">
									{#each selected.excludes ?? [] as exclude (exclude)}
										<li class="break-all font-mono text-xs text-slate-700 dark:text-slate-300">
											{exclude}
										</li>
									{/each}
								</ul>
							{:else}
								<p class="mt-2 text-xs text-slate-500 dark:text-slate-400">No exclusions</p>
							{/if}
						</div>
						<div class="flex flex-wrap gap-2 text-xs text-slate-500 dark:text-slate-400">
							<Badge variant="secondary">managed by {selected.managed_by}</Badge>
							<ManagedByBadge managedBy={selected.managed_by} />
							<span>Updated {selected.updated_at}</span>
						</div>
					</Card.Content>
				</Card.Root>
			{:else if !sourceState.loading}
				<Card.Root class="p-10 text-center">
					<p class="text-sm font-medium">Select a source</p>
					<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
						Choose a source from the list to inspect its paths and exclusions.
					</p>
				</Card.Root>
			{/if}
		</div>
	</div>
</div>

<SourceFormDialog
	bind:open={formOpen}
	mode={formMode}
	source={formTarget}
	saving={sourceState.mutating}
	error={sourceState.error}
	browseTree={client.browseTree}
	onSubmit={submitSource}
/>

<EntityYamlDialog
	bind:open={yamlDialogOpen}
	mode={yamlDialogMode}
	kind="sources"
	entityId={yamlTarget?.id ?? null}
	entityName={yamlTarget?.name ?? null}
	onSaved={refreshAfterYaml}
/>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="source"
	entityName={detachTarget?.name ?? ''}
	managedBy={detachTarget?.managed_by ?? ''}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete source"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this source?'}
	message="The source definition is removed from Drey. Backups that still reference it will block deletion."
	confirmLabel="Delete source"
	busy={sourceState.mutating}
	error={sourceState.error}
	onConfirm={confirmDelete}
/>
