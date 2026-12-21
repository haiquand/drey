<script lang="ts">
	import { onMount } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Card from '$lib/components/Card.svelte';
	import CopyButton from '$lib/components/CopyButton.svelte';
	import { createAgentsApi } from '$lib/agents/client';
	import {
		agentHostSummary,
		agentStatusMeta,
		createAgent,
		createAgentsState,
		deleteAgent,
		deleteGrant,
		loadAgents,
		loadGrants,
		revokeAgent,
		saveGrant,
		type Agent,
		type AgentsState,
		type AgentTokenCreation,
		type GrantPermission
	} from '$lib/agents/flow';
	import AgentGrantsDialog from './AgentGrantsDialog.svelte';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import CreateAgentDialog from './CreateAgentDialog.svelte';

	const api = createAgentsApi();
	const agentsState = $state<AgentsState>(createAgentsState());
	const serverOrigin = typeof window !== 'undefined' ? window.location.origin : '';

	let createOpen = $state(false);
	let grantsOpen = $state(false);
	let grantsTarget = $state<Agent | null>(null);
	let revokeOpen = $state(false);
	let revokeTarget = $state<Agent | null>(null);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Agent | null>(null);

	const dateFormatter = new Intl.DateTimeFormat(undefined, {
		dateStyle: 'medium',
		timeStyle: 'short'
	});

	onMount(() => {
		void loadAgents(agentsState, api);
	});

	function formatDate(value: string | undefined): string {
		if (!value) return 'Never';
		const date = new Date(value);
		return Number.isNaN(date.getTime()) ? value : dateFormatter.format(date);
	}

	function openCreate(): void {
		agentsState.error = null;
		createOpen = true;
	}

	async function submitAgentCreate(name: string): Promise<AgentTokenCreation | null> {
		agentsState.error = null;
		return createAgent(agentsState, api, name);
	}

	async function openGrants(agent: Agent): Promise<void> {
		agentsState.error = null;
		agentsState.grantsError = null;
		grantsTarget = agent;
		grantsOpen = true;
		await loadGrants(agentsState, api, agent.id);
	}

	async function submitGrant(
		agentId: string,
		repoId: string,
		permission: GrantPermission
	): Promise<boolean> {
		const saved = await saveGrant(agentsState, api, agentId, repoId, permission);
		return saved !== null;
	}

	async function removeGrant(agentId: string, repoId: string): Promise<boolean> {
		return deleteGrant(agentsState, api, agentId, repoId);
	}

	function requestRevoke(agent: Agent): void {
		agentsState.error = null;
		revokeTarget = agent;
		revokeOpen = true;
	}

	async function confirmRevoke(): Promise<void> {
		if (!revokeTarget) return;
		const revoked = await revokeAgent(agentsState, api, revokeTarget.id);
		if (revoked) {
			revokeTarget = null;
			revokeOpen = false;
		}
	}

	function requestDelete(agent: Agent): void {
		agentsState.error = null;
		deleteTarget = agent;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget) return;
		const deleted = await deleteAgent(agentsState, api, deleteTarget.id);
		if (deleted) {
			deleteTarget = null;
			deleteOpen = false;
		}
	}
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">Agents</h1>
			<p class="mt-2 max-w-2xl text-sm text-slate-500 dark:text-slate-400">
				Manage remote execution nodes, their one-time connection tokens, and repository-level
				grants. Remote backups are rejected unless the Agent is online and explicitly granted.
			</p>
		</div>
		<Button onclick={openCreate}>Create Agent</Button>
	</div>

	{#if agentsState.error}
		<Alert variant="error" title="Agent operation failed">{agentsState.error}</Alert>
	{/if}

	<Card class="overflow-hidden">
		<div class="flex items-center justify-between gap-3 border-b border-slate-200 p-5 dark:border-slate-800">
			<div>
				<h2 class="text-base font-semibold">Registered agents</h2>
				<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
					{agentsState.agents.length} registered · {agentsState.agents.filter((agent) => agent.online).length}
					online
				</p>
			</div>
			<Badge variant="muted">{agentsState.agents.length}</Badge>
		</div>

		{#if agentsState.loading}
			<p class="p-6 text-sm text-slate-500 dark:text-slate-400">Loading agents…</p>
		{:else if agentsState.agents.length === 0}
			<div class="m-5 rounded-xl border border-dashed border-slate-300 p-8 text-center dark:border-slate-700">
				<p class="text-sm font-medium">No agents registered</p>
				<p class="mt-1 text-sm text-slate-500 dark:text-slate-400">
					Create an Agent to run backups from another machine.
				</p>
				<Button size="sm" class="mt-4" onclick={openCreate}>Create Agent</Button>
			</div>
		{:else}
			<div class="overflow-x-auto">
				<table class="w-full min-w-[60rem] border-collapse text-left text-sm">
					<thead class="border-b border-slate-200 text-xs uppercase tracking-wide text-slate-500 dark:border-slate-800 dark:text-slate-400">
						<tr>
							<th class="px-5 py-3 font-medium">Name</th>
							<th class="px-5 py-3 font-medium">Status</th>
							<th class="px-5 py-3 font-medium">Host</th>
							<th class="px-5 py-3 font-medium">Last seen</th>
							<th class="px-5 py-3 font-medium">Granted repos</th>
							<th class="px-5 py-3 text-right font-medium">Actions</th>
						</tr>
					</thead>
					<tbody class="divide-y divide-slate-200 dark:divide-slate-800">
						{#each agentsState.agents as agent (agent.id)}
							{@const status = agentStatusMeta(agent)}
							<tr>
								<td class="px-5 py-4 align-top">
									<p class="font-medium">{agent.name}</p>
									<div class="mt-1 flex items-center gap-1">
										<span class="font-mono text-xs text-slate-500 dark:text-slate-400">
											{agent.id}
										</span>
										<CopyButton value={agent.id} label="Copy ID" />
									</div>
									<p class="mt-1 font-mono text-xs text-slate-500 dark:text-slate-400">
										{agent.masked}
									</p>
								</td>
								<td class="px-5 py-4 align-top">
									<Badge variant={status.variant}>{status.label}</Badge>
									{#if agent.revoked_at}
										<p class="mt-1 text-xs text-slate-500 dark:text-slate-400">
											Revoked {formatDate(agent.revoked_at)}
										</p>
									{/if}
								</td>
								<td class="px-5 py-4 align-top text-xs text-slate-600 dark:text-slate-300">
									{agentHostSummary(agent)}
								</td>
								<td class="px-5 py-4 align-top text-xs text-slate-600 dark:text-slate-300">
									{formatDate(agent.last_seen_at)}
								</td>
								<td class="px-5 py-4 align-top">
									<Badge variant={agent.granted_repo_count > 0 ? 'default' : 'muted'}>
										{agent.granted_repo_count}
									</Badge>
								</td>
								<td class="px-5 py-4 align-top">
									<div class="flex flex-wrap justify-end gap-2">
										<Button variant="outline" size="sm" onclick={() => openGrants(agent)}>
											Grants
										</Button>
										<Button
											variant="outline"
											size="sm"
											disabled={Boolean(agent.revoked_at)}
											onclick={() => requestRevoke(agent)}
										>
											Revoke
										</Button>
										<Button variant="danger" size="sm" onclick={() => requestDelete(agent)}>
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

<CreateAgentDialog
	bind:open={createOpen}
	creating={agentsState.mutating}
	error={agentsState.error}
	{serverOrigin}
	onCreate={submitAgentCreate}
/>

<AgentGrantsDialog
	bind:open={grantsOpen}
	agent={grantsTarget}
	repositories={agentsState.repositories}
	grants={agentsState.grants}
	loading={agentsState.grantsLoading}
	mutating={agentsState.grantMutating}
	error={agentsState.grantsError}
	onSave={submitGrant}
	onDelete={removeGrant}
/>

<ConfirmDialog
	bind:open={revokeOpen}
	title="Revoke Agent"
	description={revokeTarget ? `Revoke ${revokeTarget.name}?` : 'Revoke this Agent?'}
	message="The Agent is disconnected immediately and its token can no longer be used. Grants are preserved but the Agent cannot run until a new Agent is created."
	confirmLabel="Revoke Agent"
	busy={agentsState.mutating}
	error={agentsState.error}
	onConfirm={confirmRevoke}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title="Delete Agent"
	description={deleteTarget ? `Delete ${deleteTarget.name}?` : 'Delete this Agent?'}
	message="Deleting an Agent also removes its repository grants. Agents still bound to a backup cannot be deleted."
	confirmLabel="Delete Agent"
	busy={agentsState.mutating}
	error={agentsState.error}
	onConfirm={confirmDelete}
/>
