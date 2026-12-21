<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import * as Select from '$lib/components/ui/select';
	import {
		grantPermissionLabel,
		grantRepoName,
		normalizePermission,
		type Agent,
		type AgentGrant,
		type GrantPermission
	} from '$lib/agents/flow';
	import type { Repository } from '$lib/backups/flow';

	interface Props {
		open?: boolean;
		agent: Agent | null;
		repositories: Repository[];
		grants: AgentGrant[];
		loading?: boolean;
		mutating?: boolean;
		error?: string | null;
		onSave: (agentId: string, repoId: string, permission: GrantPermission) => Promise<boolean>;
		onDelete: (agentId: string, repoId: string) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		agent,
		repositories,
		grants,
		loading = false,
		mutating = false,
		error = null,
		onSave,
		onDelete
	}: Props = $props();

	let repoId = $state('');
	let permission = $state<GrantPermission>('append_only');
	let loadedKey = '';

	const agentGrants = $derived(grants.filter((grant) => grant.agent_id === agent?.id));
	const selectedRepository = $derived(
		repositories.find((repository) => repository.id === repoId) ?? null
	);
	const selectedGrant = $derived(
		agentGrants.find((grant) => grant.repo_id === repoId) ?? null
	);

	// Reset the add-grant form only when the dialog opens for a different agent.
	// Repository/grants async updates must not wipe the user's selection.
	$effect(() => {
		const key = open ? `${agent?.id ?? ''}:${repositories[0]?.id ?? ''}` : '';
		if (key === loadedKey) return;
		loadedKey = key;
		if (!open) return;
		untrack(() => {
			repoId = repositories[0]?.id ?? '';
			permission = 'append_only';
		});
	});

	// Keep the permission select in sync with an existing grant for the chosen
	// repository so saving cannot silently downgrade full -> append_only.
	let permissionSyncKey = '';
	$effect(() => {
		if (!open || !repoId) {
			permissionSyncKey = '';
			return;
		}
		const grant = agentGrants.find((item) => item.repo_id === repoId);
		const syncKey = `${agent?.id ?? ''}:${repoId}:${grant?.permission ?? 'none'}`;
		if (syncKey === permissionSyncKey) return;
		permissionSyncKey = syncKey;
		untrack(() => {
			permission = grant ? normalizePermission(grant.permission) : 'append_only';
		});
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!agent || !repoId || mutating) return;
		await onSave(agent.id, repoId, permission);
	}

	async function removeGrant(grant: AgentGrant): Promise<void> {
		if (!agent || mutating) return;
		await onDelete(agent.id, grant.repo_id);
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-2xl"
	title={agent ? `Repository grants · ${agent.name}` : 'Repository grants'}
	description="Grant this Agent explicit access to repositories. append_only prevents snapshot deletion."
>
	<div class="space-y-5">
		{#if error}<Alert variant="error" title="Grant operation failed">{error}</Alert>{/if}

		<div>
			<h3 class="text-sm font-semibold">Current grants</h3>
			{#if loading}
				<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">Loading grants…</p>
			{:else if agentGrants.length === 0}
				<p class="mt-2 text-sm text-slate-500 dark:text-slate-400">
					No repository grants yet. Remote backups are rejected until a grant is assigned.
				</p>
			{:else}
				<ul class="mt-2 divide-y divide-slate-200 rounded-lg border border-slate-200 dark:divide-slate-800 dark:border-slate-800">
					{#each agentGrants as grant (grant.id)}
						<li class="flex flex-wrap items-center justify-between gap-3 p-3">
							<div class="min-w-0">
								<p class="truncate text-sm font-medium">
									{grantRepoName(repositories, grant.repo_id)}
								</p>
								<p class="mt-1 font-mono text-xs text-slate-500 dark:text-slate-400">
									{grant.repo_id}
								</p>
							</div>
							<div class="flex items-center gap-2">
								<Badge variant={normalizePermission(grant.permission) === 'full' ? 'warning' : 'default'}>
									{grantPermissionLabel(grant.permission)}
								</Badge>
								<Button
									variant="outline"
									size="sm"
									disabled={mutating}
									onclick={() => removeGrant(grant)}
								>
									Delete grant
								</Button>
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</div>

		<form class="space-y-4 rounded-xl border border-slate-200 p-4 dark:border-slate-800" onsubmit={submit}>
			<div>
				<h3 class="text-sm font-semibold">Add or update grant</h3>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
					Selecting an already granted repository updates its permission.
				</p>
			</div>
			<div class="grid gap-4 sm:grid-cols-2">
				<div class="space-y-2">
					<label class="text-sm font-medium" for="grant-repo">Repository</label>
					<Select.Root type="single" bind:value={repoId}>
						<Select.Trigger
							id="grant-repo"
							name="grant_repo"
							class="w-full"
							aria-label="Grant repository"
							disabled={repositories.length === 0}
						>
							<span data-slot="select-value" class={selectedRepository ? '' : 'text-muted-foreground'}>
								{selectedRepository?.name ?? 'Select a repository'}
							</span>
						</Select.Trigger>
						<Select.Content>
							{#each repositories as repository (repository.id)}
								<Select.Item value={repository.id} label={repository.name}>
									{repository.name}
								</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>
				<div class="space-y-2">
					<label class="text-sm font-medium" for="grant-permission">Permission</label>
					<Select.Root type="single" bind:value={permission}>
						<Select.Trigger
							id="grant-permission"
							name="grant_permission"
							class="w-full"
							aria-label="Grant permission"
						>
							<span data-slot="select-value">
								{permission === 'full' ? 'Full' : 'Append only'}
							</span>
						</Select.Trigger>
						<Select.Content>
							<Select.Item value="append_only" label="Append only">Append only</Select.Item>
							<Select.Item value="full" label="Full">Full</Select.Item>
						</Select.Content>
					</Select.Root>
					<p class="text-xs text-slate-500 dark:text-slate-400">
						{selectedGrant
							? `Current permission: ${grantPermissionLabel(selectedGrant.permission)}`
							: 'append_only allows backups and lock operations but forbids deletes.'}
					</p>
				</div>
			</div>
			{#if repositories.length === 0}
				<Alert variant="info" title="No repositories available">
					Register a repository before granting access.
				</Alert>
			{/if}
			<div class="flex justify-end">
				<Button type="submit" disabled={mutating || repositories.length === 0 || !repoId}>
					{mutating ? 'Saving…' : 'Save grant'}
				</Button>
			</div>
		</form>
	</div>
</Dialog>
