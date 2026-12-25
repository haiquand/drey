<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import BanIcon from '@lucide/svelte/icons/ban';
	import BotIcon from '@lucide/svelte/icons/bot';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import HistoryIcon from '@lucide/svelte/icons/history';
	import LockIcon from '@lucide/svelte/icons/lock';
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as Alert from '$lib/components/ui/alert';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import { Switch } from '$lib/components/ui/switch';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import BackupStatusBadge from '$lib/components/backups/BackupStatusBadge.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import { createAgentsApi } from '$lib/agents/client';
	import {
		agentDeleteBlockInfo,
		agentPlatform,
		agentStatusMeta,
		agentTokenMask,
		boundBackupDisplayStatus,
		createAgentsState,
		deleteAgent,
		deleteGrant,
		grantableRepositories,
		hasMissingSourcePaths,
		isAgentDeleteBlocked,
		isAgentUpdateAvailable,
		loadAgentDetail,
		revokeAgent,
		saveGrant,
		type AgentDetail,
		type AgentsState,
		type AgentBoundBackup,
		type AgentBoundSource
	} from '$lib/agents/flow';
	import type { Repository } from '$lib/backups/flow';
	import { cn } from '$lib/utils';
	import AgentStatusPill from '../AgentStatusPill.svelte';
	import DeleteAgentDialog from '../DeleteAgentDialog.svelte';
	import RevokeAgentDialog from '../RevokeAgentDialog.svelte';

	const api = createAgentsApi();
	const agentsState = $state<AgentsState>(createAgentsState());
	const agentId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let loadedKey = '';
	let loadSeq = 0;
	let now = $state(Date.now());

	let revokeOpen = $state(false);
	let revokeBusy = $state(false);
	let revokeError = $state<string | null>(null);

	let deleteOpen = $state(false);
	let deleteBusy = $state(false);
	let deleteError = $state<string | null>(null);
	let deleteConflict = $state(false);

	let grantBusyId = $state<string | null>(null);

	const detail = $derived<AgentDetail | null>(agentsState.details[agentId] ?? null);
	const status = $derived(
		detail
			? agentStatusMeta(detail)
			: {
					kind: 'offline' as const,
					label: 'Offline' as const,
					labelKey: 'agents.status.offline' as const,
					tone: 'muted' as const
				}
	);
	const revoked = $derived(Boolean(detail?.revoked_at));
	const grantable = $derived(grantableRepositories(agentsState.repositories));
	const agentGrants = $derived(agentsState.grants.filter((grant) => grant.agent_id === agentId));
	const grantedRepoIds = $derived(new Set(agentGrants.map((grant) => grant.repo_id)));
	const blockInfo = $derived(agentDeleteBlockInfo(detail));
	const deleteBlocked = $derived(isAgentDeleteBlocked(detail));

	$effect(() => {
		if (!agentId || agentId === loadedKey) return;
		loadedKey = agentId;
		void load();
	});

	onMount(() => {
		void runtimeState.ensureLoaded();
		if (!loadedKey) {
			loadedKey = agentId;
			void load();
		}
		const timer = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => clearInterval(timer);
	});

	async function load(): Promise<void> {
		const seq = ++loadSeq;
		const currentId = agentId;
		if (!currentId) {
			loading = false;
			return;
		}
		loading = true;
		await loadAgentDetail(agentsState, api, currentId);
		if (seq !== loadSeq || currentId !== agentId) return;
		loading = false;
	}

	function openRevoke(): void {
		if (!detail) return;
		revokeError = null;
		revokeOpen = true;
	}

	async function confirmRevoke(): Promise<void> {
		if (!detail || revokeBusy) return;
		revokeBusy = true;
		revokeError = null;
		const name = detail.name;
		const ok = await revokeAgent(agentsState, api, detail.id);
		if (ok) {
			revokeOpen = false;
			toast.success(i18n.t('agents.revoke.toast', { name }));
		} else {
			revokeError = agentsState.error ?? i18n.t('agents.revoke.failed');
			toast.error(i18n.t('agents.revoke.failed'));
		}
		revokeBusy = false;
	}

	function openDelete(): void {
		if (!detail || deleteBlocked) return;
		deleteError = null;
		deleteConflict = false;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!detail || deleteBusy) return;
		deleteBusy = true;
		deleteError = null;
		deleteConflict = false;
		const name = detail.name;
		const result = await deleteAgent(agentsState, api, detail.id);
		if (result.ok) {
			deleteOpen = false;
			toast.success(i18n.t('agents.delete.toast', { name }));
			await goto('/agents');
		} else {
			deleteError = result.error ?? i18n.t('agents.errorTitle');
			deleteConflict = result.conflict;
		}
		deleteBusy = false;
	}

	async function toggleGrant(repo: Repository, next: boolean): Promise<void> {
		if (!detail || revoked || grantBusyId) return;
		grantBusyId = repo.id;
		const granted = grantedRepoIds.has(repo.id);
		let ok = false;
		if (granted) {
			ok = await deleteGrant(agentsState, api, detail.id, repo.id);
			if (ok) toast.success(i18n.t('agents.auth.revokedToast', { name: repo.name }));
		} else if (next) {
			const saved = await saveGrant(agentsState, api, detail.id, repo.id);
			ok = saved !== null;
			if (ok) toast.success(i18n.t('agents.auth.grantedToast', { name: repo.name }));
		}
		if (!ok) {
			toast.error(agentsState.grantsError ?? i18n.t('agents.auth.errorTitle'));
		}
		grantBusyId = null;
	}

	function deleteBlockedMessage(): string {
		const separator = i18n.locale === 'zh-CN' ? '；' : '; ';
		const parts: string[] = [];
		if (blockInfo.sourceCount > 0) {
			parts.push(
				i18n.t('agents.deleteBlocked.sourcePart', {
					count: blockInfo.sourceCount,
					names: blockInfo.sourceNames.join(', ')
				})
			);
		}
		if (blockInfo.backupCount > 0) {
			parts.push(
				i18n.t('agents.deleteBlocked.backupPart', {
					count: blockInfo.backupCount,
					names: blockInfo.backupNames.join(', ')
				})
			);
		}
		return i18n.t('agents.deleteBlocked', { parts: parts.join(separator) });
	}

	function pathCountLabel(source: AgentBoundSource): string {
		const count = source.path_count ?? 0;
		return i18n.t(
			count === 1 ? 'agents.bound.pathCountOne' : 'agents.bound.pathCountMany',
			{ n: count }
		);
	}

	function backendLabel(repo: Repository): string {
		return (repo.type ?? '').toLowerCase() === 'rest'
			? i18n.t('repositories.backend.rest')
			: i18n.t('repositories.backend.local');
	}

	function lastSeenLabel(detailValue: AgentDetail): string {
		if (!detailValue.last_seen_at) return i18n.t('agents.lastSeen.never');
		return preferences.formatTimestamp(detailValue.last_seen_at, { now: new Date(now) });
	}

	function lastSeenTooltip(detailValue: AgentDetail): string {
		if (!detailValue.last_seen_at) return '';
		return preferences.formatTooltip(detailValue.last_seen_at);
	}

	function osArch(detailValue: AgentDetail): string {
		return agentPlatform(detailValue) || '—';
	}

	function boundBackupStatus(backup: AgentBoundBackup) {
		return boundBackupDisplayStatus(backup.last_status);
	}
</script>

{#if loading && !detail}
	<div class="space-y-5">
		<Skeleton class="h-4 w-44 rounded-full" />
		<Skeleton class="h-8 w-64 rounded-full" />
		<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
			{#each Array(2) as _, index (index)}
				<Skeleton class="h-36 w-full rounded-2xl" />
			{/each}
		</div>
		<Skeleton class="h-48 w-full rounded-2xl" />
	</div>
{:else if agentsState.detailNotFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('agents.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('agents.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button href="/agents" variant="outline">
			{i18n.t('agents.detail.backToList')}
		</Button>
	</div>
{:else if agentsState.detailError || !detail}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('agents.detail.loadErrorTitle')}</Alert.Title>
			<Alert.Description>
				{agentsState.detailError ?? i18n.t('agents.loadError')}
			</Alert.Description>
		</Alert.Root>
		<Button href="/agents" variant="outline">
			{i18n.t('agents.detail.backToList')}
		</Button>
	</div>
{:else}
	<div class="space-y-5">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/agents" class="text-xs">
						{i18n.t('agents.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium text-foreground">
						{detail.name}
					</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
			<div class="flex flex-wrap items-center gap-2.5">
				<h1 class="text-2xl font-semibold tracking-tight">{detail.name}</h1>
				<AgentStatusPill agent={detail} />
				<span
					class="inline-flex items-center rounded-full border border-border bg-muted px-2.5 py-1 font-mono text-[11px] tabular-nums text-muted-foreground"
				>
					{agentTokenMask(detail)}
				</span>
			</div>

			<div class="flex flex-wrap items-center gap-2 self-start sm:self-center">
				{#if !revoked}
					<Button
						variant="outline"
						class="border-rose-300 bg-card text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:border-rose-800 dark:text-rose-400 dark:hover:bg-rose-950/40"
						onclick={openRevoke}
					>
						<BanIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('agents.detail.revoke')}
					</Button>
				{/if}

				{#if deleteBlocked}
					<Tooltip.Root>
						<Tooltip.Trigger>
							{#snippet child({ props })}
								<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
								<span {...props} class="inline-flex" tabindex="0" aria-label={deleteBlockedMessage()}>
									<Button
										variant="outline"
										class="cursor-not-allowed bg-muted text-muted-foreground opacity-70"
										disabled
									>
										<LockIcon class="size-3.5" aria-hidden="true" />
										{i18n.t('agents.detail.delete')}
									</Button>
								</span>
							{/snippet}
						</Tooltip.Trigger>
						<Tooltip.Content>{deleteBlockedMessage()}</Tooltip.Content>
					</Tooltip.Root>
				{:else}
					<Button
						variant="outline"
						class="border-rose-200 bg-rose-50 text-rose-700 hover:bg-rose-100 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300"
						onclick={openDelete}
					>
						<Trash2Icon class="size-3.5" aria-hidden="true" />
						{i18n.t('agents.detail.delete')}
					</Button>
				{/if}
			</div>
		</div>

		{#if revoked}
			<div
				class="flex items-start gap-2.5 rounded-2xl border border-border bg-muted/60 px-5 py-4"
			>
				<BanIcon class="mt-px size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
				<div>
					<p class="text-xs font-semibold">{i18n.t('agents.detail.revokedBannerTitle')}</p>
					<p class="mt-1 text-xs leading-relaxed text-muted-foreground">
						{i18n.t('agents.detail.revokedBannerDescription')}
					</p>
				</div>
			</div>
		{/if}

		<Card.Root>
			<Card.Header>
				<Card.Title class="flex items-center gap-2 text-sm font-semibold">
					<BotIcon class="size-4 text-muted-foreground" aria-hidden="true" />
					{i18n.t('agents.node.title')}
				</Card.Title>
			</Card.Header>
			<Card.Content class="space-y-5">
				{#if status.kind === 'waiting'}
					<div
						class="flex items-start gap-2.5 rounded-2xl border border-border bg-muted/50 px-4 py-3 text-xs text-muted-foreground"
					>
						<ClockIcon class="mt-px size-4 shrink-0" aria-hidden="true" />
						<span>{i18n.t('agents.node.waitingBanner')}</span>
					</div>
				{/if}
				<div class="grid grid-cols-1 gap-x-6 gap-y-5 sm:grid-cols-2 lg:grid-cols-3">
					<div>
						<div class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
							{i18n.t('agents.node.hostname')}
						</div>
						<div class="mt-1.5 font-mono text-[13px] font-medium">
							{#if detail.hostname}
								{detail.hostname}
							{:else}
								<span class="text-muted-foreground">—</span>
							{/if}
						</div>
					</div>
					<div>
						<div class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
							{i18n.t('agents.node.osArch')}
						</div>
						<div class="mt-1.5 font-mono text-[13px] font-medium">
							{osArch(detail)}
						</div>
					</div>
					<div>
						<div class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
							{i18n.t('agents.node.version')}
						</div>
						<div class="mt-1.5 flex flex-wrap items-center gap-2 font-mono text-[13px] font-medium">
							{#if detail.version}
								<span>{detail.version}</span>
								{#if isAgentUpdateAvailable(detail.version, runtimeState.serverVersion)}
									<span
										data-testid="agent-update-pill"
										title={i18n.t('agents.version.mismatchTooltip', {
											agentVersion: detail.version.trim(),
											serverVersion: runtimeState.serverVersion
										})}
										class="inline-flex items-center whitespace-nowrap rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 font-sans text-[10px] font-medium text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/50 dark:text-amber-300"
									>
										{i18n.t('agents.version.updateAvailable')}
									</span>
								{/if}
							{:else}
								<span class="text-muted-foreground">—</span>
							{/if}
						</div>
					</div>
					<div>
						<div class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
							{i18n.t('agents.node.lastSeen')}
						</div>
						<div
							class="mt-1.5 text-sm font-medium tabular-nums"
							title={lastSeenTooltip(detail)}
						>
							{lastSeenLabel(detail)}
						</div>
					</div>
					<div>
						<div class="text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
							{i18n.t('agents.node.createdAt')}
						</div>
						<div
							class="mt-1.5 text-sm font-medium tabular-nums"
							title={preferences.formatTooltip(detail.created_at)}
						>
							{preferences.formatTimestamp(detail.created_at, { now: new Date(now) })}
						</div>
					</div>
				</div>
			</Card.Content>
		</Card.Root>

		<Card.Root>
			<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
				<div class="flex flex-wrap items-center gap-2">
					<Card.Title class="flex items-center gap-2 text-sm font-semibold">
						<ShieldCheckIcon class="size-4 text-muted-foreground" aria-hidden="true" />
						{i18n.t('agents.auth.title')}
					</Card.Title>
					<span
						class="inline-flex items-center rounded-full bg-muted px-2.5 py-0.5 text-[11px] font-medium tabular-nums text-muted-foreground"
					>
						{i18n.t('agents.auth.grantedCount', { n: grantedRepoIds.size })}
					</span>
				</div>
				{#if revoked}
					<span
						class="inline-flex items-center gap-1.5 rounded-full border border-border px-2.5 py-0.5 text-[11px] font-medium text-muted-foreground"
					>
						<LockIcon class="size-3" aria-hidden="true" />
						{i18n.t('agents.auth.readOnly')}
					</span>
				{/if}
			</Card.Header>
			<Card.Content class="space-y-4">
				<div
					class="flex items-start gap-2.5 rounded-2xl border border-border bg-muted/50 px-4 py-3 text-xs leading-relaxed text-muted-foreground"
				>
					<ShieldCheckIcon
						class="mt-px size-4 shrink-0 text-emerald-600 dark:text-emerald-400"
						aria-hidden="true"
					/>
					<span>
						<span class="font-semibold text-foreground">append_only</span> ·{' '}
						{i18n.t('agents.auth.trustDescription')}
					</span>
				</div>

				{#if agentsState.grantsError}
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('agents.auth.errorTitle')}</Alert.Title>
						<Alert.Description>{agentsState.grantsError}</Alert.Description>
					</Alert.Root>
				{/if}

				{#if agentsState.grantsLoading}
					<div class="space-y-3 py-2">
						{#each Array(2) as _, index (index)}
							<div class="flex items-center justify-between gap-4">
								<div class="space-y-2">
									<Skeleton class="h-4 w-40 rounded-full" />
									<Skeleton class="h-3 w-64 rounded-full" />
								</div>
								<Skeleton class="h-5 w-9 rounded-full" />
							</div>
						{/each}
					</div>
				{:else if grantable.length === 0}
					<p class="py-4 text-xs text-muted-foreground">
						{i18n.t('agents.auth.noRepositories')}
					</p>
				{:else}
					<div class={cn('divide-y divide-border/80', revoked && 'opacity-70')}>
						{#each grantable as repo (repo.id)}
							{@const granted = grantedRepoIds.has(repo.id)}
							<div class="flex items-center justify-between gap-4 py-3.5">
								<div class="min-w-0">
									<div class="flex flex-wrap items-center gap-2">
										<span class="truncate text-sm font-medium">{repo.name}</span>
										<span
											class="inline-flex items-center rounded-full border border-border bg-muted px-2 py-0.5 font-mono text-[10px] text-muted-foreground"
										>
											append_only
										</span>
									</div>
									<div class="mt-1 truncate font-mono text-[11px] text-muted-foreground">
										{backendLabel(repo)} · {repo.location}
									</div>
								</div>
								<Switch
									checked={granted}
									disabled={revoked || Boolean(grantBusyId) || agentsState.grantMutating}
									aria-label={i18n.t('agents.auth.switchAria', { name: repo.name })}
									onCheckedChange={(checked) => void toggleGrant(repo, Boolean(checked))}
								/>
							</div>
						{/each}
					</div>
				{/if}

				<p class="text-[11px] text-muted-foreground">{i18n.t('agents.auth.footerHint')}</p>
			</Card.Content>
		</Card.Root>

		<Card.Root>
			<Card.Header class="flex flex-row items-center gap-2">
				<Card.Title class="flex items-center gap-2 text-sm font-semibold">
					<FolderIcon class="size-4 text-muted-foreground" aria-hidden="true" />
					{i18n.t('agents.bound.title')}
				</Card.Title>
				{#if blockInfo.total > 0}
					<span
						class="inline-flex items-center rounded-full bg-muted px-2.5 py-0.5 text-[11px] font-medium tabular-nums text-muted-foreground"
					>
						{blockInfo.total}
					</span>
				{/if}
			</Card.Header>
			<Card.Content>
				{#if blockInfo.total === 0}
					<div class="flex flex-col items-center py-8 text-center">
						<span
							class="mb-3 flex size-10 items-center justify-center rounded-full bg-muted text-muted-foreground"
						>
							<BotIcon class="size-4" aria-hidden="true" />
						</span>
						<p class="text-sm font-medium">{i18n.t('agents.bound.emptyTitle')}</p>
						<p class="mt-1 max-w-sm text-[11px] leading-relaxed text-muted-foreground">
							{i18n.t('agents.bound.emptyDescription')}
						</p>
					</div>
				{:else}
					<div class="space-y-4">
						<div>
							<div
								class="px-3 pb-1.5 text-[11px] font-medium uppercase tracking-wider text-muted-foreground"
							>
								{i18n.t('agents.bound.sources')} · {detail.bound_sources.length}
							</div>
							{#if detail.bound_sources.length === 0}
								<div class="px-3 py-1 text-xs text-muted-foreground">
									{i18n.t('agents.bound.noSources')}
								</div>
							{:else}
								<div class="space-y-1">
									{#each detail.bound_sources as source (source.id)}
										<a
											href={`/sources/${encodeURIComponent(source.id)}`}
											class="flex items-center justify-between gap-3 rounded-full px-3 py-2.5 text-left transition-colors hover:bg-muted/70"
										>
											<span class="flex min-w-0 items-center gap-2.5">
												<FolderIcon
													class="size-4 shrink-0 text-muted-foreground"
													aria-hidden="true"
												/>
												<span class="min-w-0">
													<span class="block truncate text-sm font-medium">{source.name}</span>
													{#if hasMissingSourcePaths(source)}
														<span class="mt-0.5 block text-[11px] text-muted-foreground">
															{i18n.t('agents.bound.missingPathsHint')}
														</span>
													{/if}
												</span>
											</span>
											<span class="flex shrink-0 items-center gap-2">
												<span
													class="inline-flex items-center whitespace-nowrap rounded-full border border-border bg-muted/70 px-2 py-0.5 font-mono text-[11px] text-muted-foreground"
												>
													{pathCountLabel(source)}
												</span>
												<ArrowUpRightIcon
													class="size-3.5 text-muted-foreground"
													aria-hidden="true"
												/>
											</span>
										</a>
									{/each}
								</div>
							{/if}
						</div>

						<div>
							<div
								class="px-3 pb-1.5 text-[11px] font-medium uppercase tracking-wider text-muted-foreground"
							>
								{i18n.t('agents.bound.backups')} · {detail.bound_backups.length}
							</div>
							{#if detail.bound_backups.length === 0}
								<div class="px-3 py-1 text-xs text-muted-foreground">
									{i18n.t('agents.bound.noBackups')}
								</div>
							{:else}
								<div class="space-y-1">
									{#each detail.bound_backups as backup (backup.id)}
										<a
											href={`/backups/${encodeURIComponent(backup.id)}`}
											class="flex items-center justify-between gap-3 rounded-full px-3 py-2.5 text-left transition-colors hover:bg-muted/70"
										>
											<span class="flex min-w-0 items-center gap-2.5">
												<HistoryIcon
													class="size-4 shrink-0 text-muted-foreground"
													aria-hidden="true"
												/>
												<span class="truncate text-sm font-medium">{backup.name}</span>
											</span>
											<span class="flex shrink-0 items-center gap-2">
												<BackupStatusBadge status={boundBackupStatus(backup)} />
												<ArrowUpRightIcon
													class="size-3.5 text-muted-foreground"
													aria-hidden="true"
												/>
											</span>
										</a>
									{/each}
								</div>
							{/if}
						</div>
					</div>
				{/if}
			</Card.Content>
		</Card.Root>
	</div>

	<RevokeAgentDialog
		bind:open={revokeOpen}
		agentName={detail.name}
		busy={revokeBusy}
		error={revokeError}
		onConfirm={confirmRevoke}
	/>

	<DeleteAgentDialog
		bind:open={deleteOpen}
		agentName={detail.name}
		busy={deleteBusy}
		error={deleteError}
		conflict={deleteConflict}
		onConfirm={confirmDelete}
	/>
{/if}
