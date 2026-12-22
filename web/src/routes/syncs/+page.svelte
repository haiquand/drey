<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		applySync,
		createSync,
		createSyncsState,
		deleteSync,
		formatSyncTimestamp,
		lastPlanFromSync,
		loadPlatformAudits,
		loadSyncAudits,
		loadSyncs,
		planSync,
		resetSyncAudits,
		rotateWebhookSecret,
		shortCommitSha,
		syncStatusMeta,
		updateSync,
		type ApplyGitSyncRequest,
		type GitSync,
		type SyncFormSubmitResult,
		type SyncFormValues,
		type SyncsState,
		type WebhookSecretInfo
	} from '$lib/syncs/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import SyncAuditsDialog from './SyncAuditsDialog.svelte';
	import SyncFormDialog from './SyncFormDialog.svelte';
	import SyncPlanDialog from './SyncPlanDialog.svelte';
	import SyncWebhookSecretDialog from './SyncWebhookSecretDialog.svelte';

	const api = createSyncsApi();
	const syncState = $state<SyncsState>(createSyncsState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<GitSync | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<GitSync | null>(null);
	let planOpen = $state(false);
	let planTarget = $state<GitSync | null>(null);
	let auditsOpen = $state(false);
	let auditsTarget = $state<GitSync | null>(null);
	let secretDialogOpen = $state(false);
	let secretDialogMode = $state<'created' | 'rotated'>('rotated');
	let webhookSecretInfo = $state<WebhookSecretInfo | null>(null);

	onMount(() => {
		void loadSyncs(syncState, api);
	});

	$effect(() => {
		if (!secretDialogOpen) webhookSecretInfo = null;
	});

	$effect(() => {
		if (!auditsOpen) resetSyncAudits(syncState);
	});

	function openCreate(): void {
		syncState.error = null;
		syncState.notice = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(sync: GitSync): void {
		syncState.error = null;
		syncState.notice = null;
		formTarget = sync;
		formMode = 'edit';
		formOpen = true;
	}

	function openWebhookSecretDialog(
		mode: 'created' | 'rotated',
		info: WebhookSecretInfo
	): void {
		secretDialogMode = mode;
		webhookSecretInfo = info;
		secretDialogOpen = true;
	}

	async function submitSync(values: SyncFormValues): Promise<SyncFormSubmitResult> {
		if (formMode === 'create') {
			const created = await createSync(syncState, api, values);
			if (!created) return { ok: false };
			formOpen = false;
			if (created.webhookSecret) {
				openWebhookSecretDialog('created', {
					syncName: created.sync.name,
					webhookUrl: created.sync.webhook_url,
					webhookSecret: created.webhookSecret
				});
			}
			return { ok: true };
		}
		if (!formTarget) return { ok: false };
		const updated = await updateSync(syncState, api, formTarget.id, values);
		return { ok: updated !== null };
	}

	function requestDelete(sync: GitSync): void {
		syncState.error = null;
		deleteTarget = sync;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteSync(syncState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	async function runPlan(sync: GitSync): Promise<void> {
		syncState.error = null;
		syncState.notice = null;
		planTarget = sync;
		planOpen = true;
		await planSync(syncState, api, sync.id);
	}

	async function openDiffApply(sync: GitSync): Promise<void> {
		syncState.error = null;
		syncState.notice = null;
		planTarget = sync;
		planOpen = true;
		const cached = lastPlanFromSync(sync);
		if (cached) {
			syncState.plan = cached;
			syncState.planSyncId = sync.id;
			syncState.planError = null;
			syncState.planLoading = false;
			return;
		}
		await planSync(syncState, api, sync.id);
	}

	async function refreshPlan(): Promise<void> {
		if (!planTarget) return;
		await planSync(syncState, api, planTarget.id);
	}

	async function applyPlan(request: ApplyGitSyncRequest): Promise<boolean> {
		if (!planTarget) return false;
		const result = await applySync(syncState, api, planTarget.id, request);
		return result !== null;
	}

	async function openAudits(sync: GitSync): Promise<void> {
		auditsTarget = sync;
		auditsOpen = true;
		await loadSyncAudits(syncState, api, sync.id);
	}

	async function loadSelectedAudits(): Promise<void> {
		if (!auditsTarget) return;
		await loadSyncAudits(syncState, api, auditsTarget.id);
	}

	async function loadAllAudits(): Promise<void> {
		await loadPlatformAudits(syncState, api);
	}

	async function handleRotateSecret(sync: GitSync): Promise<void> {
		syncState.error = null;
		syncState.notice = null;
		const rotated = await rotateWebhookSecret(syncState, api, sync.id);
		if (!rotated) return;
		openWebhookSecretDialog('rotated', {
			syncName: rotated.sync.name,
			webhookUrl: rotated.sync.webhook_url,
			webhookSecret: rotated.webhookSecret
		});
	}

	function autoApplyLabel(sync: GitSync): string {
		if (!sync.auto_apply) return 'manual';
		return sync.auto_apply_deletes ? 'auto + deletes' : 'auto';
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">GitOps Syncs</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Pull declarative Bundle YAML from Git, review structured diffs, confirm high-risk changes and
				audit every convergence run.
			</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button
				variant="outline"
				onclick={() => loadSyncs(syncState, api)}
				disabled={syncState.loading}
			>
				{syncState.loading ? 'Refreshing…' : 'Refresh'}
			</Button>
			<Button onclick={openCreate}>Create sync</Button>
		</div>
	</div>

	{#if syncState.error}
		<Alert variant="error" title="Sync operation failed">{syncState.error}</Alert>
	{/if}
	{#if syncState.notice}
		<Alert variant="success" title="Done">{syncState.notice}</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<div>
				<h2 class="text-sm font-semibold">Configured syncs</h2>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
					Managed entities carry a <code>git:&lt;sync&gt;</code> read-only lock until detached to UI.
				</p>
			</div>
			<Badge variant="muted">
				{syncState.syncs.length} sync{syncState.syncs.length === 1 ? '' : 's'}
			</Badge>
		</div>

		{#if syncState.loading && syncState.syncs.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">Loading GitOps syncs…</p>
		{:else if syncState.syncs.length === 0}
			<div class="mt-6 rounded-xl border border-dashed border-slate-300 p-8 text-center dark:border-slate-700">
				<p class="text-sm font-medium">No GitOps syncs yet</p>
				<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
					Create a sync to connect a Git repository and preview its first plan.
				</p>
				<Button class="mt-4" size="sm" onclick={openCreate}>Create sync</Button>
			</div>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[78rem] text-left text-sm">
					<caption class="sr-only">GitOps sync sources</caption>
					<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="py-2 pr-3 font-medium">Name</th>
							<th scope="col" class="py-2 pr-3 font-medium">Repository &amp; branch</th>
							<th scope="col" class="py-2 pr-3 font-medium">Status</th>
							<th scope="col" class="py-2 pr-3 font-medium">Latest commit</th>
							<th scope="col" class="py-2 pr-3 font-medium">Last synced</th>
							<th scope="col" class="py-2 pr-3 font-medium">Auto-apply</th>
							<th scope="col" class="py-2 text-right font-medium">Actions</th>
						</tr>
					</thead>
					<tbody>
						{#each syncState.syncs as sync (sync.id)}
							{@const status = syncStatusMeta(sync.last_status)}
							<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
								<td class="py-3 pr-3">
									<p class="font-medium">{sync.name}</p>
									<p class="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">
										{sync.id}
									</p>
									<p class="mt-0.5 break-all font-mono text-[11px] text-slate-500 dark:text-slate-400">
										{sync.webhook_url}
									</p>
								</td>
								<td class="max-w-xs py-3 pr-3">
									<p class="break-all font-mono text-xs text-slate-700 dark:text-slate-300">
										{sync.repo_url}
									</p>
									<div class="mt-1 flex flex-wrap gap-1">
										<Badge variant="muted">{sync.branch}</Badge>
										{#if sync.auth_type === 'token'}
											<Badge variant={sync.has_auth_secret ? 'success' : 'warning'}>PAT</Badge>
										{/if}
									</div>
								</td>
								<td class="py-3 pr-3">
									<div class="flex flex-wrap gap-1">
										<Badge variant={status.tone}>{status.label}</Badge>
										{#if !sync.enabled}
											<Badge variant="muted">disabled</Badge>
										{/if}
									</div>
									{#if sync.last_error}
										<p
											class="mt-1 max-w-[14rem] truncate text-xs text-rose-700 dark:text-rose-300"
											title={sync.last_error}
										>
											{sync.last_error}
										</p>
									{/if}
								</td>
								<td class="py-3 pr-3">
									<span
										class="font-mono text-xs"
										title={sync.last_commit_sha || 'No commit yet'}
									>
										{shortCommitSha(sync.last_commit_sha)}
									</span>
								</td>
								<td class="whitespace-nowrap py-3 pr-3 text-xs text-slate-500 dark:text-slate-400">
									{formatSyncTimestamp(sync.last_synced_at)}
								</td>
								<td class="py-3 pr-3">
									<Badge variant={sync.auto_apply ? 'default' : 'muted'}>
										{autoApplyLabel(sync)}
									</Badge>
								</td>
								<td class="py-3 text-right">
									<div class="flex flex-wrap justify-end gap-1.5">
										<Button
											variant="secondary"
											size="sm"
											disabled={syncState.planningId !== null || syncState.applyingId !== null}
											onclick={() => void runPlan(sync)}
										>
											{syncState.planningId === sync.id ? 'Planning…' : 'Plan'}
										</Button>
										<Button
											variant="primary"
											size="sm"
											disabled={syncState.planningId !== null || syncState.applyingId !== null}
											onclick={() => void openDiffApply(sync)}
										>
											Diff/Apply
										</Button>
										<Button variant="outline" size="sm" onclick={() => openEdit(sync)}>
											Edit
										</Button>
										<Button
											variant="outline"
											size="sm"
											disabled={syncState.auditsLoading && syncState.auditsSyncId === sync.id}
											onclick={() => void openAudits(sync)}
										>
											Audits
										</Button>
										<Button
											variant="outline"
											size="sm"
											disabled={syncState.rotatingId !== null}
											onclick={() => void handleRotateSecret(sync)}
										>
											{syncState.rotatingId === sync.id ? 'Rotating…' : 'Rotate Secret'}
										</Button>
										<Button variant="danger" size="sm" onclick={() => requestDelete(sync)}>
											Delete
										</Button>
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

<SyncFormDialog
	bind:open={formOpen}
	mode={formMode}
	sync={formTarget}
	saving={syncState.mutating}
	error={syncState.error}
	onSubmit={submitSync}
/>

<SyncPlanDialog
	bind:open={planOpen}
	sync={planTarget}
	plan={syncState.plan}
	loading={syncState.planLoading}
	applying={syncState.applyingId !== null}
	error={syncState.planError}
	onRefresh={refreshPlan}
	onApply={applyPlan}
/>

<SyncAuditsDialog
	bind:open={auditsOpen}
	sync={auditsTarget}
	audits={syncState.audits}
	loading={syncState.auditsLoading}
	error={syncState.auditsError}
	scope={syncState.auditsScope}
	onLoadSync={loadSelectedAudits}
	onLoadAll={loadAllAudits}
/>

<SyncWebhookSecretDialog
	bind:open={secretDialogOpen}
	mode={secretDialogMode}
	secretInfo={webhookSecretInfo}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete GitOps sync"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this sync?'}
	message="Deleting the sync removes its configuration and local Git workspace. Entities it created keep their git:<sync> managed_by lock until you detach them to UI."
	confirmLabel="Delete sync"
	busy={syncState.mutating}
	error={syncState.error}
	onConfirm={confirmDelete}
/>
