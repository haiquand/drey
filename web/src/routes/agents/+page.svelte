<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import BotIcon from '@lucide/svelte/icons/bot';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import { createAgentsApi } from '$lib/agents/client';
	import {
		agentDeleteBlockInfo,
		agentPlatform,
		agentTokenMask,
		createAgent,
		createAgentsState,
		deleteAgent,
		hasAgentHostInfo,
		isAgentDeleteBlocked,
		isAgentUpdateAvailable,
		loadAgents,
		type Agent,
		type AgentsState,
		type AgentTokenCreation
	} from '$lib/agents/flow';
	import { cn } from '$lib/utils';
	import AgentStatusPill from './AgentStatusPill.svelte';
	import CreateAgentDialog from './CreateAgentDialog.svelte';
	import DeleteAgentDialog from './DeleteAgentDialog.svelte';

	const api = createAgentsApi();
	const agentsState = $state<AgentsState>(createAgentsState());
	const serverOrigin = typeof window !== 'undefined' ? window.location.origin : '';

	let createOpen = $state(false);
	let deleteOpen = $state(false);
	let deleteTarget = $state<Agent | null>(null);
	let deleteBusy = $state(false);
	let deleteError = $state<string | null>(null);
	let deleteConflict = $state(false);
	let now = $state(Date.now());

	onMount(() => {
		void runtimeState.ensureLoaded();
		void loadAgents(agentsState, api);
		const timer = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => clearInterval(timer);
	});

	function openCreate(): void {
		agentsState.error = null;
		createOpen = true;
	}

	async function submitAgentCreate(name: string): Promise<AgentTokenCreation | null> {
		agentsState.error = null;
		const created = await createAgent(agentsState, api, name);
		if (created) {
			toast.success(
				i18n.t('agents.register.registeredToast', { name: created.agent.name })
			);
		}
		return created;
	}

	function openDetail(agent: Agent): void {
		void goto(`/agents/${encodeURIComponent(agent.id)}`);
	}

	function openDelete(agent: Agent): void {
		agentsState.error = null;
		deleteError = null;
		deleteConflict = false;
		deleteTarget = agent;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!deleteTarget || deleteBusy) return;
		deleteBusy = true;
		deleteError = null;
		deleteConflict = false;
		const target = deleteTarget;
		const result = await deleteAgent(agentsState, api, target.id);
		if (result.ok) {
			toast.success(i18n.t('agents.delete.toast', { name: target.name }));
			deleteOpen = false;
			deleteTarget = null;
		} else {
			deleteError = result.error ?? i18n.t('agents.errorTitle');
			deleteConflict = result.conflict;
		}
		deleteBusy = false;
	}

	function deleteBlockedMessage(agent: Agent): string {
		const info = agentDeleteBlockInfo(agentsState.details[agent.id]);
		const separator = i18n.locale === 'zh-CN' ? '；' : '; ';
		const parts: string[] = [];
		if (info.sourceCount > 0) {
			parts.push(
				i18n.t('agents.deleteBlocked.sourcePart', {
					count: info.sourceCount,
					names: info.sourceNames.join(', ')
				})
			);
		}
		if (info.backupCount > 0) {
			parts.push(
				i18n.t('agents.deleteBlocked.backupPart', {
					count: info.backupCount,
					names: info.backupNames.join(', ')
				})
			);
		}
		return i18n.t('agents.deleteBlocked', { parts: parts.join(separator) });
	}

	function lastSeenLabel(agent: Agent): string {
		if (!agent.last_seen_at) return i18n.t('agents.lastSeen.never');
		return preferences.formatTimestamp(agent.last_seen_at, { now: new Date(now) });
	}

	function lastSeenTooltip(agent: Agent): string {
		if (!agent.last_seen_at) return '';
		return preferences.formatTooltip(agent.last_seen_at);
	}

	function nodeSecondary(agent: Agent): string {
		const platform = agentPlatform(agent);
		return [platform, agent.version.trim()].filter((part) => part !== '').join(' · ');
	}
</script>

<div class="space-y-5">
	<div class="flex flex-col justify-between gap-3 sm:flex-row sm:items-center">
		<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('agents.title')}</h1>
		<Button class="self-start sm:self-auto" onclick={openCreate}>
			<PlusIcon class="size-3.5" aria-hidden="true" />
			{i18n.t('agents.register')}
		</Button>
	</div>

	{#if agentsState.error && !deleteOpen}
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('agents.errorTitle')}</Alert.Title>
			<Alert.Description>{agentsState.error}</Alert.Description>
		</Alert.Root>
	{/if}

	{#if agentsState.loading && agentsState.agents.length === 0}
		<div class="space-y-3 rounded-2xl border border-border bg-card p-6">
			{#each Array(4) as _, index (index)}
				<div class="flex items-center justify-between gap-4">
					<div class="space-y-2">
						<Skeleton class="h-4 w-44 rounded-full" />
						<Skeleton class="h-3 w-28 rounded-full" />
					</div>
					<Skeleton class="h-6 w-24 rounded-full" />
				</div>
			{/each}
		</div>
	{:else if agentsState.agents.length === 0}
		<div
			class="flex flex-col items-center rounded-2xl border border-border bg-card px-6 py-14 text-center shadow-xs"
		>
			<span
				class="mb-4 flex size-12 items-center justify-center rounded-full bg-muted text-muted-foreground"
			>
				<BotIcon class="size-5" aria-hidden="true" />
			</span>
			<p class="text-sm font-semibold">{i18n.t('agents.empty.title')}</p>
			<p class="mt-1.5 max-w-sm text-xs leading-relaxed text-muted-foreground">
				{i18n.t('agents.empty.description')}
			</p>
			<Button class="mt-5" size="sm" onclick={openCreate}>
				<PlusIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('agents.register')}
			</Button>
		</div>
	{:else}
		<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
			<div class="overflow-x-auto">
				<Table.Root class="min-w-[760px]">
					<Table.Caption class="sr-only">{i18n.t('agents.title')}</Table.Caption>
					<Table.Header>
						<Table.Row
							class="border-b border-border bg-muted/40 text-[11px] uppercase tracking-wider text-muted-foreground hover:bg-transparent"
						>
							<Table.Head class="h-auto py-3.5 pr-4 pl-6 font-medium">
								{i18n.t('agents.col.agent')}
							</Table.Head>
							<Table.Head class="h-auto px-4 py-3.5 font-medium">
								{i18n.t('agents.col.node')}
							</Table.Head>
							<Table.Head class="h-auto px-4 py-3.5 font-medium">
								{i18n.t('agents.col.granted')}
							</Table.Head>
							<Table.Head class="h-auto px-4 py-3.5 font-medium">
								{i18n.t('agents.col.lastSeen')}
							</Table.Head>
							<Table.Head class="h-auto py-3.5 pr-6 pl-4 text-right font-medium">
								<span class="sr-only">{i18n.t('agents.deleteAria')}</span>
							</Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body>
						{#each agentsState.agents as agent (agent.id)}
							{@const revoked = Boolean(agent.revoked_at)}
							{@const blocked = isAgentDeleteBlocked(agentsState.details[agent.id])}
							<Table.Row
								class="cursor-pointer align-top transition-colors hover:bg-muted/40"
								onclick={() => openDetail(agent)}
							>
								<Table.Cell class="py-4 pr-4 pl-6">
									<div class={cn(revoked && 'opacity-60')}>
										<div class="flex flex-wrap items-center gap-2.5">
											<a
												href={`/agents/${encodeURIComponent(agent.id)}`}
												class="rounded-full text-sm font-medium hover:underline focus-visible:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
												onclick={(event) => event.stopPropagation()}
											>
												{agent.name}
											</a>
											<AgentStatusPill {agent} />
										</div>
										<div class="mt-1 font-mono text-[11px] tabular-nums text-muted-foreground">
											{agentTokenMask(agent)}
										</div>
									</div>
								</Table.Cell>
								<Table.Cell class="px-4 py-4">
									{@const updateAvailable = isAgentUpdateAvailable(
										agent.version,
										runtimeState.serverVersion
									)}
									<div class={cn(revoked && 'opacity-60')}>
										{#if hasAgentHostInfo(agent)}
											<div class="text-sm">{agent.hostname || '—'}</div>
											<div class="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-muted-foreground">
												<span>{nodeSecondary(agent) || i18n.t('agents.node.notReported')}</span>
												{#if updateAvailable}
													<span
														data-testid="agent-update-pill"
														title={i18n.t('agents.version.mismatchTooltip', {
															agentVersion: agent.version.trim(),
															serverVersion: runtimeState.serverVersion
														})}
														class="inline-flex items-center whitespace-nowrap rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 font-sans text-[10px] font-medium text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/50 dark:text-amber-300"
													>
														{i18n.t('agents.version.updateAvailable')}
													</span>
												{/if}
											</div>
										{:else}
											<div class="text-sm text-muted-foreground">
												{i18n.t('agents.node.notReported')}
											</div>
										{/if}
									</div>
								</Table.Cell>
								<Table.Cell class="px-4 py-4">
									<span class={cn('text-sm tabular-nums', revoked && 'opacity-60')}>
										{agent.granted_repo_count}
									</span>
								</Table.Cell>
								<Table.Cell class="px-4 py-4">
									<span
										class={cn('text-sm tabular-nums', revoked && 'opacity-60')}
										title={lastSeenTooltip(agent)}
									>
										{lastSeenLabel(agent)}
									</span>
								</Table.Cell>
								<Table.Cell
									class="py-4 pr-6 pl-4 text-right"
									onclick={(event) => event.stopPropagation()}
								>
									{#if revoked}
										{#if blocked}
											<Tooltip.Root>
												<Tooltip.Trigger>
													{#snippet child({ props })}
														<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
														<span
															{...props}
															class="inline-flex"
															tabindex="0"
															aria-label={deleteBlockedMessage(agent)}
														>
															<Button
																variant="outline"
																size="icon-sm"
																disabled
																aria-label={i18n.t('agents.deleteAria')}
															>
																<Trash2Icon class="size-3.5" aria-hidden="true" />
															</Button>
														</span>
													{/snippet}
												</Tooltip.Trigger>
												<Tooltip.Content>{deleteBlockedMessage(agent)}</Tooltip.Content>
											</Tooltip.Root>
										{:else}
											<Button
												variant="outline"
												size="icon-sm"
												class="border-rose-200 bg-card text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:border-rose-900/70 dark:hover:bg-rose-950/40"
												aria-label={i18n.t('agents.deleteAria')}
												title={i18n.t('agents.detail.delete')}
												onclick={() => openDelete(agent)}
											>
												<Trash2Icon class="size-3.5" aria-hidden="true" />
											</Button>
										{/if}
									{/if}
								</Table.Cell>
							</Table.Row>
						{/each}
					</Table.Body>
				</Table.Root>
			</div>
		</div>
	{/if}
</div>

<CreateAgentDialog
	bind:open={createOpen}
	agents={agentsState.agents}
	creating={agentsState.mutating}
	error={agentsState.error}
	{serverOrigin}
	onCreate={submitAgentCreate}
/>

<DeleteAgentDialog
	bind:open={deleteOpen}
	agentName={deleteTarget?.name ?? ''}
	busy={deleteBusy}
	error={deleteError}
	conflict={deleteConflict}
	onConfirm={confirmDelete}
/>
