<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import EntityYamlDialog from '$lib/components/EntityYamlDialog.svelte';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import { createHooksApi } from '$lib/hooks/client';
	import { preferences } from '$lib/preferences.svelte';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import {
		createHook,
		createHooksState,
		deleteHook,
		hookMethod,
		hookURL,
		loadHooks,
		testHook,
		testHookConfig,
		updateHook,
		type Hook,
		type HookFormValues,
		type HooksState
	} from '$lib/hooks/flow';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import HookFormDialog from './HookFormDialog.svelte';

	const api = createHooksApi();
	const syncClient = createSyncsApi();
	const hooksState = $state<HooksState>(createHooksState());

	let formOpen = $state(false);
	let formMode = $state<'create' | 'edit'>('create');
	let formTarget = $state<Hook | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Hook | null>(null);
	let yamlDialogOpen = $state(false);
	let yamlDialogMode = $state<'view' | 'edit' | 'import'>('import');
	let yamlTarget = $state<Hook | null>(null);
	let detachOpen = $state(false);
	let detachTarget = $state<Hook | null>(null);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);

	onMount(() => {
		void loadHooks(hooksState, api);
	});

	function openCreate(): void {
		hooksState.error = null;
		hooksState.notice = null;
		hooksState.testResult = null;
		formTarget = null;
		formMode = 'create';
		formOpen = true;
	}

	function openEdit(hook: Hook): void {
		hooksState.error = null;
		hooksState.notice = null;
		hooksState.testResult = null;
		formTarget = hook;
		formMode = 'edit';
		formOpen = true;
	}

	async function submitHook(values: HookFormValues): Promise<boolean> {
		const saved =
			formMode === 'create'
				? await createHook(hooksState, api, values)
				: formTarget
					? await updateHook(hooksState, api, formTarget.id, values)
					: null;
		return saved !== null;
	}

	function openImportYaml(): void {
		hooksState.error = null;
		hooksState.notice = null;
		yamlTarget = null;
		yamlDialogMode = 'import';
		yamlDialogOpen = true;
	}

	function openYamlDialog(hook: Hook, mode: 'view' | 'edit'): void {
		hooksState.error = null;
		hooksState.notice = null;
		yamlTarget = hook;
		yamlDialogMode = mode;
		yamlDialogOpen = true;
	}

	async function refreshAfterYaml(): Promise<void> {
		await loadHooks(hooksState, api);
	}

	function requestDelete(hook: Hook): void {
		hooksState.error = null;
		deleteTarget = hook;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteHook(hooksState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}

	function requestDetach(hook: Hook): void {
		detachError = null;
		detachTarget = hook;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!detachTarget) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachHook(detachTarget.id);
			detachTarget = null;
			detachOpen = false;
			await loadHooks(hooksState, api);
		} catch (error) {
			detachError = describeSyncError(error);
		} finally {
			detachBusy = false;
		}
	}

	async function runTest(hook: Hook): Promise<void> {
		await testHook(hooksState, api, hook.id);
	}

	async function testFromDialog(values: HookFormValues): Promise<boolean> {
		if (formMode === 'create' || !formTarget) {
			return testHookConfig(hooksState, api, values);
		}
		return testHook(hooksState, api, formTarget.id);
	}

	function testedHookName(): string {
		if (!hooksState.testResult) return '';
		if (hooksState.testResult.label) return hooksState.testResult.label;
		return hooksState.hooks.find((hook) => hook.id === hooksState.testResult?.hookId)?.name ?? hooksState.testResult.hookId;
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Hooks</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Deliver generic HTTP notifications at job lifecycle boundaries. Secrets are sealed at rest
				and never returned by the API.
			</p>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button variant="outline" onclick={openImportYaml}>Import YAML</Button>
			<Button onclick={openCreate}>Create hook</Button>
		</div>
	</div>

	{#if hooksState.error}
		<Alert variant="error" title="Hook operation failed">{hooksState.error}</Alert>
	{/if}
	{#if hooksState.notice}
		<Alert variant="success" title="Done">{hooksState.notice}</Alert>
	{/if}
	{#if hooksState.testResult}
		<Alert variant="success" title="Hook test succeeded">
			{testedHookName()} returned HTTP {hooksState.testResult.statusCode} in {hooksState.testResult.durationMs} ms.
		</Alert>
	{/if}

	<Card class="p-6">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<h2 class="text-sm font-semibold">HTTP hooks</h2>
			<div class="flex items-center gap-2">
				<Badge variant="muted">{hooksState.hooks.length} hook{hooksState.hooks.length === 1 ? '' : 's'}</Badge>
				<Button variant="outline" size="sm" onclick={() => loadHooks(hooksState, api)} disabled={hooksState.loading}>
					{hooksState.loading ? 'Refreshing…' : 'Refresh'}
				</Button>
			</div>
		</div>

		{#if hooksState.loading && hooksState.hooks.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">Loading hooks…</p>
		{:else if hooksState.hooks.length === 0}
			<p class="mt-6 text-sm text-slate-500 dark:text-slate-400">
				No hooks yet. Create one to notify an external system when jobs start, succeed or fail.
			</p>
		{:else}
			<div class="mt-4 overflow-x-auto">
				<table class="w-full min-w-[52rem] text-left text-sm">
					<caption class="sr-only">Generic HTTP hooks</caption>
					<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
						<tr class="border-b border-slate-200 dark:border-slate-800">
							<th scope="col" class="py-2 pr-3 font-medium">Name</th>
							<th scope="col" class="py-2 pr-3 font-medium">Request</th>
							<th scope="col" class="py-2 pr-3 font-medium">Secret</th>
							<th scope="col" class="py-2 pr-3 font-medium">Enabled</th>
							<th scope="col" class="py-2 pr-3 font-medium">Updated</th>
							<th scope="col" class="py-2 text-right font-medium">Actions</th>
						</tr>
					</thead>
					<tbody>
						{#each hooksState.hooks as hook (hook.id)}
							<tr class="border-b border-slate-100 align-top last:border-0 dark:border-slate-800/60">
								<td class="py-3 pr-3">
									<p class="font-medium">{hook.name}</p>
									<p class="mt-0.5 font-mono text-xs text-slate-500 dark:text-slate-400">{hook.id}</p>
									<div class="mt-1"><ManagedByBadge managedBy={hook.managed_by} /></div>
								</td>
								<td class="py-3 pr-3">
									<div class="flex flex-wrap items-center gap-2">
										<Badge variant="default">{hookMethod(hook)}</Badge>
										<span class="break-all font-mono text-xs text-slate-600 dark:text-slate-300">{hookURL(hook)}</span>
									</div>
								</td>
								<td class="py-3 pr-3">
									<Badge variant={hook.has_secret ? 'success' : 'muted'}>
										{hook.has_secret ? 'configured' : 'none'}
									</Badge>
								</td>
								<td class="py-3 pr-3">
									<Badge variant={hook.enabled ? 'success' : 'muted'}>
										{hook.enabled ? 'enabled' : 'disabled'}
									</Badge>
								</td>
								<td class="py-3 pr-3 whitespace-nowrap text-xs text-slate-500 dark:text-slate-400">
									{preferences.formatTimestamp(hook.updated_at)}
								</td>
								<td class="py-3 text-right">
									<div class="flex flex-wrap justify-end gap-2">
										<Button
											variant="secondary"
											size="sm"
											onclick={() => runTest(hook)}
											disabled={hooksState.testingId !== null || !hook.enabled}
											title={hook.enabled ? 'Send a test request' : 'Enable the hook to test it'}
										>
											{hooksState.testingId === hook.id ? 'Testing…' : 'Test'}
										</Button>
										<Button variant="outline" size="sm" onclick={() => openYamlDialog(hook, 'view')}>
											View YAML
										</Button>
										<Button
											variant="outline"
											size="sm"
											disabled={isGitManaged(hook.managed_by)}
											title={isGitManaged(hook.managed_by)
												? gitManagedTitle(hook.managed_by)
												: 'Edit hook YAML'}
											onclick={() => openYamlDialog(hook, 'edit')}
										>
											Edit YAML
										</Button>
										{#if isGitManaged(hook.managed_by)}
											<Button variant="secondary" size="sm" onclick={() => requestDetach(hook)}>
												Detach to UI
											</Button>
										{/if}
										<Button
											variant="outline"
											size="sm"
											disabled={isGitManaged(hook.managed_by)}
											title={isGitManaged(hook.managed_by)
												? gitManagedTitle(hook.managed_by)
												: 'Edit hook'}
											onclick={() => openEdit(hook)}
										>
											Edit
										</Button>
										<Button
											variant="danger"
											size="sm"
											disabled={isGitManaged(hook.managed_by)}
											title={isGitManaged(hook.managed_by)
												? gitManagedTitle(hook.managed_by)
												: 'Delete hook'}
											onclick={() => requestDelete(hook)}
										>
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

<HookFormDialog
	bind:open={formOpen}
	mode={formMode}
	hook={formTarget}
	saving={hooksState.mutating}
	testing={hooksState.testingId !== null}
	error={hooksState.error}
	testResult={hooksState.testResult}
	onSubmit={submitHook}
	onTest={testFromDialog}
/>

<EntityYamlDialog
	bind:open={yamlDialogOpen}
	mode={yamlDialogMode}
	kind="hooks"
	entityId={yamlTarget?.id ?? null}
	entityName={yamlTarget?.name ?? null}
	onSaved={refreshAfterYaml}
/>

<DetachConfirmDialog
	bind:open={detachOpen}
	entityKind="hook"
	entityName={detachTarget?.name ?? ''}
	managedBy={detachTarget?.managed_by ?? ''}
	busy={detachBusy}
	error={detachError}
	onConfirm={confirmDetach}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete hook"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this hook?'}
	message="The hook and its sealed secret are removed. Jobs referencing it simply stop dispatching it."
	confirmLabel="Delete hook"
	busy={hooksState.mutating}
	error={hooksState.error}
	onConfirm={confirmDelete}
/>
