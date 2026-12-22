<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import EntityYamlDialog from '$lib/components/EntityYamlDialog.svelte';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import { api } from '$lib/api/client';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import { createRepositoriesApi } from '$lib/repositories/client';
	import {
		MASKED_PASSWORD,
		createRepositoriesState,
		createRepository,
		createToken,
		deleteRepository,
		loadRepositories,
		revokeToken,
		selectedRepository,
		selectRepository,
		updateRepository,
		type RepoToken,
		type Repository,
		type RepositoryFormValues,
		type RepositoriesState,
		type RepositoryOrigin,
		type ValidateRepositoryPathResponse
	} from '$lib/repositories/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import RepositoryFormDialog from './RepositoryFormDialog.svelte';
	import TokenCreateDialog from './TokenCreateDialog.svelte';
	import TokenPanel from './TokenPanel.svelte';
	import TokenRevealDialog from './TokenRevealDialog.svelte';

	const client = createRepositoriesApi();
	const syncClient = createSyncsApi();
	let repoState = $state<RepositoriesState>(createRepositoriesState());
	const selected = $derived(selectedRepository(repoState));

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Repository | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Repository | null>(null);
	let tokenCreateOpen = $state(false);
	let revokeOpen = $state(false);
	let revokeTarget = $state<RepoToken | null>(null);
	let revealOpen = $state(false);
	let revealPlaintext = $state<string | null>(null);
	let revealTokenName = $state('Agent token');
	let defaultRepoDir = $state('');
	let yamlDialogOpen = $state(false);
	let yamlDialogMode = $state<'view' | 'edit' | 'import'>('import');
	let yamlTarget = $state<Repository | null>(null);
	let detachOpen = $state(false);
	let detachTarget = $state<Repository | null>(null);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);

	const dateFormatter = new Intl.DateTimeFormat(undefined, {
		dateStyle: 'medium',
		timeStyle: 'short'
	});

	onMount(async () => {
		await Promise.all([loadRepositories(repoState, client), loadDefaultRepoDir()]);
	});

	async function loadDefaultRepoDir(): Promise<void> {
		try {
			const { data, error, response } = await api.GET('/api/v1/state');
			if (error || !response.ok || !data) return;
			defaultRepoDir = data.default_repo_dir ?? '';
		} catch {
			defaultRepoDir = '';
		}
	}

	async function validateRepositoryPath(
		location: string,
		origin: RepositoryOrigin
	): Promise<ValidateRepositoryPathResponse> {
		const { data, error, response } = await api.POST('/api/v1/repos/validate-path', {
			body: { path: location, origin, type: 'local' }
		});
		if (error || !response.ok || !data) {
			const problem = error as { detail?: string; title?: string } | undefined;
			throw new Error(problem?.detail || problem?.title || `Path validation failed with HTTP ${response.status}.`);
		}
		return data;
	}

	$effect(() => {
		if (!revealOpen && revealPlaintext !== null) {
			revealPlaintext = null;
			revealTokenName = 'Agent token';
		}
	});

	function formatDate(value: string): string {
		const date = new Date(value);
		return Number.isNaN(date.getTime()) ? value : dateFormatter.format(date);
	}

	function originVariant(origin: string): 'success' | 'warning' {
		return origin === 'attach' ? 'warning' : 'success';
	}

	function openCreate(): void {
		repoState.error = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(): void {
		if (!selected) return;
		repoState.error = null;
		formTarget = selected;
		formMode = 'edit';
		formOpen = true;
	}

	function openImportYaml(): void {
		repoState.error = null;
		yamlTarget = null;
		yamlDialogMode = 'import';
		yamlDialogOpen = true;
	}

	function openYamlDialog(repository: Repository, mode: 'view' | 'edit'): void {
		repoState.error = null;
		yamlTarget = repository;
		yamlDialogMode = mode;
		yamlDialogOpen = true;
	}

	async function refreshAfterYaml(): Promise<void> {
		await loadRepositories(repoState, client);
	}

	function requestDelete(): void {
		if (!selected) return;
		repoState.error = null;
		deleteTarget = selected;
		deleteOpen = true;
	}

	async function submitRepository(values: RepositoryFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createRepository(repoState, client, values)
				: await updateRepository(repoState, client, values);
		return saved !== null;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteRepository(repoState, client, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function handleSelect(id: string): Promise<void> {
		repoState.error = null;
		await selectRepository(repoState, client, id);
	}

	function requestDetach(repository: Repository): void {
		detachError = null;
		detachTarget = repository;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!detachTarget) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachRepository(detachTarget.id);
			detachTarget = null;
			detachOpen = false;
			await loadRepositories(repoState, client);
		} catch (error) {
			detachError = describeSyncError(error);
		} finally {
			detachBusy = false;
		}
	}

	function openTokenCreate(): void {
		repoState.tokensError = null;
		tokenCreateOpen = true;
	}

	async function submitToken(input: { name: string; appendOnly: boolean }): Promise<boolean> {
		const created = await createToken(repoState, client, input);
		if (!created) return false;
		revealTokenName = created.token.name;
		revealPlaintext = created.plaintext;
		revealOpen = true;
		return true;
	}

	function requestRevoke(token: RepoToken): void {
		repoState.tokensError = null;
		revokeTarget = token;
		revokeOpen = true;
	}

	async function confirmRevoke(): Promise<void> {
		if (!revokeTarget) return;
		const revoked = await revokeToken(repoState, client, revokeTarget.id);
		if (revoked) {
			revokeTarget = null;
			revokeOpen = false;
		}
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Repositories</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Initialize new restic repositories or attach existing ones, then issue repository-scoped Agent
				tokens. Passwords are always masked after creation.
			</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button variant="outline" onclick={openImportYaml}>Import YAML</Button>
			<Button onclick={openCreate}>Add repository</Button>
		</div>
	</div>

	{#if repoState.error}
		<Alert variant="error" title="Repository operation failed">{repoState.error}</Alert>
	{/if}

	<div class="grid items-start gap-6 lg:grid-cols-[minmax(0,22rem)_minmax(0,1fr)]">
		<Card class="overflow-hidden">
			<div class="flex items-center justify-between gap-3 border-b border-slate-200 p-5 dark:border-slate-800">
				<div>
					<h2 class="text-base font-semibold">All repositories</h2>
					<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
						{repoState.repositories.length} registered
					</p>
				</div>
				<Badge variant="muted">{repoState.repositories.length}</Badge>
			</div>

			{#if repoState.loading}
				<p class="p-5 text-sm text-slate-500 dark:text-slate-400">Loading repositories…</p>
			{:else if repoState.repositories.length === 0}
				<div class="m-5 rounded-xl border border-dashed border-slate-300 p-6 text-center dark:border-slate-700">
					<p class="text-sm font-medium">No repositories yet</p>
					<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
						Add your first repository with init or attach.
					</p>
					<Button size="sm" class="mt-4" onclick={openCreate}>Add repository</Button>
				</div>
			{:else}
				<ul class="divide-y divide-slate-200 dark:divide-slate-800">
					{#each repoState.repositories as repository (repository.id)}
						<li class="flex items-start gap-2">
							<button
								type="button"
								class="min-w-0 flex-1 cursor-pointer p-4 text-left transition hover:bg-slate-50 dark:hover:bg-slate-800/60 {repoState.selectedId ===
								repository.id
									? 'bg-indigo-50/70 dark:bg-indigo-500/10'
									: ''}"
								aria-current={repoState.selectedId === repository.id ? 'true' : undefined}
								onclick={() => handleSelect(repository.id)}
							>
								<span class="flex flex-wrap items-center justify-between gap-2">
									<span class="truncate text-sm font-semibold">{repository.name}</span>
									<span class="flex gap-1">
										<Badge variant={repository.type === 'rest' ? 'default' : 'muted'}>
											{repository.type}
										</Badge>
										<Badge variant={originVariant(repository.origin)}>{repository.origin}</Badge>
									</span>
								</span>
								<span class="mt-1 block truncate font-mono text-xs text-slate-500 dark:text-slate-400">
									{repository.id}
								</span>
								<span class="mt-1 block truncate font-mono text-xs text-slate-500 dark:text-slate-400">
									{repository.location}
								</span>
								<span class="mt-1 flex flex-wrap items-center gap-1 text-xs text-slate-500 dark:text-slate-400">
									Managed by {repository.managed_by}
									<ManagedByBadge managedBy={repository.managed_by} />
								</span>
							</button>
							<div class="flex shrink-0 flex-col items-end gap-2 p-2">
								<CopyButton value={repository.id} label="Copy ID" />
								<div class="flex flex-col gap-1">
									<Button
										variant="outline"
										size="sm"
										onclick={() => openYamlDialog(repository, 'view')}
									>
										View YAML
									</Button>
									<Button
										variant="outline"
										size="sm"
										disabled={isGitManaged(repository.managed_by)}
										title={isGitManaged(repository.managed_by)
											? gitManagedTitle(repository.managed_by)
											: 'Edit repository YAML'}
										onclick={() => openYamlDialog(repository, 'edit')}
									>
										Edit YAML
									</Button>
									{#if isGitManaged(repository.managed_by)}
										<Button
											variant="secondary"
											size="sm"
											onclick={() => requestDetach(repository)}
										>
											Detach to UI
										</Button>
									{/if}
								</div>
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</Card>

		<div class="space-y-6">
			{#if selected}
				<Card class="p-6">
					<div class="flex flex-wrap items-start justify-between gap-3">
						<div>
							<h2 class="text-xl font-semibold">{selected.name}</h2>
							<div class="mt-2 flex flex-wrap gap-2">
								<Badge variant="muted">{selected.type}</Badge>
								<Badge variant={originVariant(selected.origin)}>{selected.origin}</Badge>
								<Badge variant="default">{selected.managed_by}</Badge>
								<ManagedByBadge managedBy={selected.managed_by} />
							</div>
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
									: 'Edit repository'}
								onclick={openEdit}
							>
								Edit
							</Button>
							<Button
								variant="danger"
								size="sm"
								disabled={isGitManaged(selected.managed_by)}
								title={isGitManaged(selected.managed_by)
									? gitManagedTitle(selected.managed_by)
									: 'Delete repository'}
								onclick={requestDelete}
							>
								Delete
							</Button>
						</div>
					</div>

					<dl class="mt-6 grid gap-4 sm:grid-cols-2">
						<div class="sm:col-span-2">
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Repository ID
							</dt>
							<dd class="mt-1 flex flex-wrap items-center gap-2">
								<span class="break-all font-mono text-xs">{selected.id}</span>
								<CopyButton value={selected.id} label="Copy ID" />
							</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Location
							</dt>
							<dd class="mt-1 break-all font-mono text-sm">{selected.location}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Origin
							</dt>
							<dd class="mt-1 text-sm">
								{selected.origin === 'init' ? 'Created by Drey (init)' : 'Adopted existing repository (attach)'}
							</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Password
							</dt>
							<dd class="mt-1 font-mono text-sm">
								{MASKED_PASSWORD}
								<span class="ml-2 font-sans text-xs text-slate-500 dark:text-slate-400">always masked</span>
							</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Managed by
							</dt>
							<dd class="mt-1 flex flex-wrap items-center gap-2 text-sm">
								{selected.managed_by}
								<ManagedByBadge managedBy={selected.managed_by} />
							</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Created
							</dt>
							<dd class="mt-1 text-sm">{formatDate(selected.created_at)}</dd>
						</div>
						<div>
							<dt class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
								Updated
							</dt>
							<dd class="mt-1 text-sm">{formatDate(selected.updated_at)}</dd>
						</div>
					</dl>
				</Card>

				<TokenPanel
					tokens={repoState.tokens}
					loading={repoState.tokensLoading}
					error={repoState.tokensError}
					busy={repoState.tokenMutating}
					onCreate={openTokenCreate}
					onRevoke={requestRevoke}
				/>
			{:else}
				<Card class="p-10 text-center">
					<p class="text-sm font-medium">Select a repository</p>
					<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
						Choose a repository from the list to inspect its configuration and Agent tokens.
					</p>
				</Card>
			{/if}
		</div>
	</div>
</div>

<RepositoryFormDialog
	bind:open={formOpen}
	mode={formMode}
	repository={formTarget}
	defaultRepoDir={defaultRepoDir}
	saving={repoState.mutating}
	error={repoState.error}
	onSubmit={submitRepository}
	onValidatePath={validateRepositoryPath}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete repository"
	description={deleteTarget ? `Remove ${deleteTarget.name} from Drey?` : 'Remove this repository from Drey?'}
	message="This deletes the Drey repository record. The restic repository and its snapshots are not deleted from disk."
	confirmLabel="Delete repository"
	busy={repoState.mutating}
	error={repoState.error}
	onConfirm={confirmDelete}
/>

<TokenCreateDialog
	bind:open={tokenCreateOpen}
	creating={repoState.tokenMutating}
	error={repoState.tokensError}
	onCreate={submitToken}
/>

<TokenRevealDialog bind:open={revealOpen} tokenName={revealTokenName} plaintext={revealPlaintext} />

<EntityYamlDialog
	bind:open={yamlDialogOpen}
	mode={yamlDialogMode}
	kind="repos"
	entityId={yamlTarget?.id ?? null}
	entityName={yamlTarget?.name ?? null}
	onSaved={refreshAfterYaml}
/>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="repository"
	entityName={detachTarget?.name ?? ''}
	managedBy={detachTarget?.managed_by ?? ''}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
/>

<ConfirmDialog
	bind:open={revokeOpen}
	title="Revoke Agent token"
	description={revokeTarget ? `Revoke ${revokeTarget.name}?` : 'Revoke this token?'}
	message="Any Agent using this token loses access immediately. The token cannot be un-revoked; create a new token instead."
	confirmLabel="Revoke token"
	busy={repoState.tokenMutating}
	error={repoState.tokensError}
	onConfirm={confirmRevoke}
/>
