<script lang="ts">
	import { untrack } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import FileCodeIcon from '@lucide/svelte/icons/file-code';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import * as Alert from '$lib/components/ui/alert';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError,
		errorStatus,
		formatSyncTimestamp,
		isNotFoundError,
		isSopsError,
		lastPlanFromSync,
		planActionItems,
		planItemKey,
		requiredRepoConfirmNames,
		sanitizeSync,
		shortCommitSha,
		type ApplyGitSyncRequest,
		type AuditLog,
		type GitSync,
		type ManagedEntity,
		type SyncDeleteOutcome
	} from '$lib/syncs/flow';
	import AggregatedYamlDialog from '../AggregatedYamlDialog.svelte';
	import ApplyConfirmDialog from '../ApplyConfirmDialog.svelte';
	import CommitShaPill from '../CommitShaPill.svelte';
	import DeleteSyncDialog from '../DeleteSyncDialog.svelte';
	import ManagedResourcesCard from '../ManagedResourcesCard.svelte';
	import PlanDiffItem from '../PlanDiffItem.svelte';
	import SyncAuditHistory from '../SyncAuditHistory.svelte';
	import SyncStatusPill from '../SyncStatusPill.svelte';
	import WebhooksCard from '../WebhooksCard.svelte';

	const api = createSyncsApi();
	const syncId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let notFound = $state(false);
	let error = $state<string | null>(null);
	let sync = $state<GitSync | null>(null);
	let audits = $state<AuditLog[]>([]);
	let auditsLoading = $state(false);
	let auditsError = $state<string | null>(null);
	let repositories = $state<ManagedEntity[]>([]);
	let sources = $state<ManagedEntity[]>([]);
	let backups = $state<ManagedEntity[]>([]);
	let refreshing = $state(false);
	let applyBusy = $state(false);
	let deleting = $state(false);
	let yamlOpen = $state(false);
	let applyOpen = $state(false);
	let deleteOpen = $state(false);
	let loadedId = '';
	let loadSeq = 0;
	let auditSeq = 0;
	let polling = false;

	const plan = $derived(sync ? lastPlanFromSync(sync) : null);
	const actionItems = $derived(planActionItems(plan));
	const hasDiff = $derived(actionItems.length > 0);
	const isApplying = $derived(Boolean(sync?.applying));
	const syncedNoDiff = $derived(
		Boolean(
			sync &&
				!isApplying &&
				!plan?.has_conflicts &&
				sync.last_status !== 'pending_approval' &&
				sync.last_status !== 'failed' &&
				(!hasDiff || sync.last_status === 'succeeded' || sync.last_status === 'noop')
		)
	);
	const conflictCount = $derived(plan?.counts?.conflict ?? 0);
	const hasConflicts = $derived(Boolean(plan?.has_conflicts || conflictCount > 0));
	const unresolvedRepoWarnings = $derived(
		Boolean(plan?.has_repo_warnings && requiredRepoConfirmNames(plan).length === 0)
	);
	const canOpenApply = $derived(
		Boolean(
			plan &&
				hasDiff &&
				!hasConflicts &&
				!unresolvedRepoWarnings &&
				!isApplying &&
				!applyBusy
		)
	);

	const owner = $derived(sync ? `git:${sync.name}` : '');
	const managedRepos = $derived(
		repositories.filter((entry) => entry.managed_by === owner).map((entry) => entry.name)
	);
	const managedSources = $derived(
		sources.filter((entry) => entry.managed_by === owner).map((entry) => entry.name)
	);
	const managedBackups = $derived(
		backups.filter((entry) => entry.managed_by === owner).map((entry) => entry.name)
	);
	const scanPathsText = $derived(
		(sync?.scan_paths ?? []).filter((path) => path.trim() !== '').join(', ') || '.'
	);
	const lastUpdatedValue = $derived(sync ? sync.last_synced_at ?? sync.updated_at : null);
	const lastUpdatedText = $derived(formatSyncTimestamp(lastUpdatedValue));
	const lastUpdatedTooltip = $derived(
		lastUpdatedValue ? preferences.formatTooltip(lastUpdatedValue) : ''
	);

	$effect(() => {
		const id = syncId;
		if (id && id !== untrack(() => loadedId)) {
			loadedId = id;
			untrack(() => {
				applyOpen = false;
				deleteOpen = false;
				yamlOpen = false;
				refreshing = false;
				applyBusy = false;
				deleting = false;
			});
			void loadDetail(id);
		}
	});

	$effect(() => {
		if (!isApplying || !syncId) return;
		const timer = setInterval(() => {
			void pollDetail(syncId);
		}, 1500);
		return () => clearInterval(timer);
	});

	async function loadDetail(id: string): Promise<void> {
		const seq = ++loadSeq;
		loading = true;
		notFound = false;
		error = null;
		sync = null;
		audits = [];
		auditsError = null;
		repositories = [];
		sources = [];
		backups = [];
		const [syncResult, repoResult, sourceResult, backupResult, auditResult] =
			await Promise.allSettled([
				api.getSync(id),
				api.listRepositories(),
				api.listSources(),
				api.listBackups(),
				api.listSyncAudits(id)
			]);
		if (seq !== loadSeq) return;
		if (syncResult.status === 'rejected') {
			if (isNotFoundError(syncResult.reason)) {
				notFound = true;
				sync = null;
			} else {
				error = describeError(syncResult.reason);
			}
			loading = false;
			return;
		}
		sync = sanitizeSync(syncResult.value);
		repositories = repoResult.status === 'fulfilled' ? repoResult.value : [];
		sources = sourceResult.status === 'fulfilled' ? sourceResult.value : [];
		backups = backupResult.status === 'fulfilled' ? backupResult.value : [];
		if (auditResult.status === 'fulfilled') {
			audits = auditResult.value;
			auditsError = null;
		} else {
			audits = [];
			auditsError = describeError(auditResult.reason);
		}
		loading = false;
	}

	async function reloadSync(): Promise<GitSync | null> {
		if (!syncId) return null;
		try {
			const next = sanitizeSync(await api.getSync(syncId));
			sync = next;
			return next;
		} catch (caught) {
			if (isNotFoundError(caught)) notFound = true;
			return null;
		}
	}

	async function loadAudits(): Promise<void> {
		if (!syncId) return;
		const seq = ++auditSeq;
		auditsLoading = true;
		auditsError = null;
		try {
			const list = await api.listSyncAudits(syncId);
			if (seq !== auditSeq) return;
			audits = list;
		} catch (caught) {
			if (seq !== auditSeq) return;
			auditsError = describeError(caught);
		} finally {
			if (seq === auditSeq) auditsLoading = false;
		}
	}

	async function loadManaged(): Promise<void> {
		const [repoResult, sourceResult, backupResult] = await Promise.allSettled([
			api.listRepositories(),
			api.listSources(),
			api.listBackups()
		]);
		if (repoResult.status === 'fulfilled') repositories = repoResult.value;
		if (sourceResult.status === 'fulfilled') sources = sourceResult.value;
		if (backupResult.status === 'fulfilled') backups = backupResult.value;
	}

	async function pollDetail(id: string): Promise<void> {
		if (polling || !id) return;
		polling = true;
		try {
			const wasApplying = Boolean(sync?.applying);
			const next = sanitizeSync(await api.getSync(id));
			if (id !== syncId) return;
			sync = next;
			if (wasApplying && !next.applying) {
				void loadAudits();
				void loadManaged();
			}
		} catch (caught) {
			if (isNotFoundError(caught)) notFound = true;
		} finally {
			polling = false;
		}
	}

	async function refreshPlan(): Promise<void> {
		if (!sync || isApplying || refreshing) return;
		refreshing = true;
		error = null;
		try {
			await api.planSync(sync.id);
			const next = await api.getSync(sync.id);
			sync = sanitizeSync(next);
			void loadAudits();
			toast.success(i18n.t('gitops.list.planDone', { name: sync.name }));
		} catch (caught) {
			const message = describeError(caught);
			error = message;
			toast.error(message);
		} finally {
			refreshing = false;
		}
	}

	async function applyPlan(
		request: ApplyGitSyncRequest
	): Promise<{ ok: boolean; error?: string }> {
		if (!sync || applyBusy) {
			return { ok: false, error: i18n.t('gitops.apply.errorTitle') };
		}
		applyBusy = true;
		error = null;
		try {
			const result = await api.applySync(sync.id, request);
			const next = await api.getSync(sync.id);
			sync = sanitizeSync(next);
			await Promise.all([loadAudits(), loadManaged()]);
			toast.success(i18n.t('gitops.detail.applySuccess', { n: result.applied }));
			return { ok: true };
		} catch (caught) {
			const message = describeError(caught);
			error = message;
			toast.error(message);
			await reloadSync();
			void loadAudits();
			return { ok: false, error: message };
		} finally {
			applyBusy = false;
		}
	}

	async function toggleWebhook(enabled: boolean): Promise<boolean> {
		if (!sync || isApplying) return false;
		try {
			const updated = sanitizeSync(await api.updateSync(sync.id, { webhook_enabled: enabled }));
			sync = updated;
			toast.success(
				i18n.t(enabled ? 'gitops.webhooks.toggledOn' : 'gitops.webhooks.toggledOff')
			);
			return true;
		} catch (caught) {
			toast.error(describeError(caught));
			return false;
		}
	}

	async function rotateSecret(): Promise<{
		syncName: string;
		webhookUrl: string;
		webhookSecret: string;
	} | null> {
		if (!sync) return null;
		try {
			const raw = await api.rotateWebhookSecret(sync.id);
			const webhookSecret = raw.webhook_secret ?? '';
			const next = sanitizeSync(raw);
			sync = next;
			void loadAudits();
			toast.success(i18n.t('gitops.webhooks.rotateSuccess'));
			if (!webhookSecret) return null;
			return {
				syncName: next.name,
				webhookUrl: next.webhook_url,
				webhookSecret
			};
		} catch (caught) {
			toast.error(describeError(caught));
			return null;
		}
	}

	async function deleteCurrent(): Promise<SyncDeleteOutcome> {
		if (!sync || deleting) {
			return { ok: false, conflict: false, error: i18n.t('gitops.delete.errorTitle') };
		}
		deleting = true;
		const name = sync.name;
		try {
			await api.deleteSync(sync.id);
			deleteOpen = false;
			toast.success(i18n.t('gitops.delete.success', { name }));
			await goto('/gitops');
			return { ok: true, conflict: false };
		} catch (caught) {
			const message = describeError(caught);
			const status = errorStatus(caught);
			const conflict = status === 409;
			if (conflict) {
				void loadManaged();
			}
			return { ok: false, error: message, status: status ?? undefined, conflict };
		} finally {
			deleting = false;
		}
	}
</script>

{#if loading}
	<div class="space-y-5">
		<Skeleton class="h-4 w-40 rounded-full" />
		<Skeleton class="h-8 w-64 rounded-full" />
		<Skeleton class="h-16 w-full rounded-2xl" />
		<Skeleton class="h-48 w-full rounded-2xl" />
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive" class="rounded-2xl">
			<Alert.Title>{i18n.t('gitops.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('gitops.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/gitops" class="rounded-full">
			{i18n.t('gitops.detail.backToList')}
		</Button>
	</div>
{:else if error && !sync}
	<div class="space-y-4">
		<Alert.Root variant="destructive" class="rounded-2xl">
			<Alert.Title>{i18n.t('gitops.detail.errorTitle')}</Alert.Title>
			<Alert.Description>{error}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/gitops" class="rounded-full">
			{i18n.t('gitops.detail.backToList')}
		</Button>
	</div>
{:else if sync}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/gitops" class="text-xs">
						{i18n.t('gitops.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium">{sync.name}</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-start">
			<div class="min-w-0 space-y-1.5">
				<div class="flex flex-wrap items-center gap-2.5">
					<h1 class="text-2xl font-semibold tracking-tight">{sync.name}</h1>
					<SyncStatusPill {sync} />
				</div>
				<p class="break-all font-mono text-xs text-muted-foreground">
					{sync.repo_url} · {sync.branch} · {scanPathsText}
				</p>
				{#if sync.description}
					<p class="max-w-3xl text-xs leading-relaxed text-muted-foreground">
						{sync.description}
					</p>
				{/if}
			</div>
			<div class="flex flex-wrap items-center gap-2 sm:justify-end">
				<Button
					size="sm"
					class="rounded-full"
					disabled={isApplying || refreshing}
					onclick={() => void refreshPlan()}
				>
					{#if refreshing}
						<Loader2Icon class="size-3.5 animate-spin" aria-hidden="true" />
					{:else}
						<RefreshCwIcon class="size-3.5" aria-hidden="true" />
					{/if}
					{refreshing
						? i18n.t('gitops.detail.refreshing')
						: i18n.t('gitops.detail.refresh')}
				</Button>
				<Button
					variant="outline"
					size="sm"
					class="rounded-full bg-card"
					disabled={isApplying}
					onclick={() => void goto(`/gitops/${encodeURIComponent(syncId)}/config`)}
				>
					<SlidersHorizontalIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('gitops.detail.config')}
				</Button>
				<Button
					variant="outline"
					size="sm"
					class="rounded-full border-rose-200 bg-rose-50 text-rose-700 hover:bg-rose-100 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300"
					disabled={isApplying || deleting}
					onclick={() => (deleteOpen = true)}
				>
					<Trash2Icon class="size-3.5" aria-hidden="true" />
					{i18n.t('gitops.detail.delete')}
				</Button>
			</div>
		</div>

		{#if error}
			<Alert.Root variant="destructive" class="rounded-2xl">
				<Alert.Title>{i18n.t('gitops.detail.errorTitle')}</Alert.Title>
				<Alert.Description>{error}</Alert.Description>
			</Alert.Root>
		{/if}

		<div
			class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-card px-5 py-3.5"
		>
			<CommitShaPill {sync} {plan} prefix showOutsideHint />
			<span class="inline-flex items-center gap-1.5 text-xs text-muted-foreground" title={lastUpdatedTooltip}>
				<ClockIcon class="size-3.5" aria-hidden="true" />
				<span class="tabular-nums">
					{i18n.t('gitops.detail.lastUpdated')}: {lastUpdatedText}
				</span>
			</span>
		</div>

		{#if isApplying}
			<div
				class="space-y-3 rounded-2xl border border-amber-200 border-l-[3px] border-l-amber-500 bg-amber-50/90 px-5 py-4 dark:border-amber-900/60 dark:bg-amber-950/35"
			>
				<div class="flex flex-wrap items-center justify-between gap-3">
					<div class="flex items-center gap-2 text-xs font-semibold text-amber-800 dark:text-amber-200">
						<Loader2Icon class="size-4 animate-spin" aria-hidden="true" />
						<span>
							{i18n.t('gitops.detail.applyingTitle', {
								sha: shortCommitSha(sync.applying_commit_sha || sync.last_commit_sha)
							})}
						</span>
					</div>
					{#if (sync.queued_webhooks ?? 0) > 0}
						<Badge
							variant="outline"
							class="rounded-full border-amber-300 bg-amber-100/70 text-[10px] font-semibold text-amber-800 dark:border-amber-800/60 dark:bg-amber-950/50 dark:text-amber-200"
						>
							{i18n.t('gitops.detail.applyingQueued', { n: sync.queued_webhooks ?? 0 })}
						</Badge>
					{/if}
				</div>
				<p class="text-xs leading-relaxed text-amber-700 dark:text-amber-300">
					{i18n.t('gitops.detail.applyingDescription')}
				</p>
				<div class="space-y-1.5">
					<div class="flex items-center justify-between text-[10px] font-medium uppercase tracking-wide text-amber-700 dark:text-amber-300">
						<span>{i18n.t('gitops.detail.applyingLocked')}</span>
					</div>
					<div
						role="progressbar"
						aria-label={i18n.t('gitops.detail.applyingLocked')}
						class="h-1.5 overflow-hidden rounded-full bg-amber-200/80 dark:bg-amber-900/50"
					>
						<div class="h-full w-full animate-pulse rounded-full bg-amber-500 dark:bg-amber-400"></div>
					</div>
				</div>
			</div>
		{/if}

		{#if syncedNoDiff}
			<ManagedResourcesCard
				{owner}
				repositories={managedRepos}
				sources={managedSources}
				backups={managedBackups}
			/>
		{:else}
			{#if sync.last_status === 'pending_approval'}
				<div
					class="flex items-start gap-2.5 rounded-2xl border border-amber-200 border-l-[3px] border-l-amber-500 bg-amber-50/90 px-5 py-4 text-xs dark:border-amber-900/60 dark:bg-amber-950/35"
				>
					<TriangleAlertIcon class="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
					<div>
						<p class="font-semibold text-amber-800 dark:text-amber-200">
							{i18n.t('gitops.detail.bannerPendingTitle')}
						</p>
						<p class="mt-1 leading-relaxed text-amber-700 dark:text-amber-300">
							{i18n.t('gitops.detail.bannerPendingDescription')}
						</p>
					</div>
				</div>
			{/if}

			{#if hasConflicts}
				<div
					class="flex items-start gap-2.5 rounded-2xl border border-rose-200 border-l-[3px] border-l-rose-500 bg-rose-50/90 px-5 py-4 text-xs dark:border-rose-900/60 dark:bg-rose-950/35"
				>
					<AlertCircleIcon class="mt-0.5 size-4 shrink-0 text-rose-600 dark:text-rose-400" aria-hidden="true" />
					<div>
						<p class="font-semibold text-rose-800 dark:text-rose-200">
							{i18n.t('gitops.detail.bannerConflictTitle')}
						</p>
						<p class="mt-1 leading-relaxed text-rose-700 dark:text-rose-300">
							{i18n.t('gitops.detail.bannerConflictDescription')}
						</p>
					</div>
				</div>
			{/if}

			{#if sync.last_status === 'failed'}
				<div
					class="flex flex-col gap-3 rounded-2xl border border-rose-200 border-l-[3px] border-l-rose-500 bg-rose-50/90 px-5 py-4 text-xs dark:border-rose-900/60 dark:bg-rose-950/35 sm:flex-row sm:items-start sm:justify-between"
				>
					<div class="flex items-start gap-2.5">
						<AlertCircleIcon class="mt-0.5 size-4 shrink-0 text-rose-600 dark:text-rose-400" aria-hidden="true" />
						<div>
							<p class="font-semibold text-rose-800 dark:text-rose-200">
								{i18n.t('gitops.detail.bannerFailedTitle')}
							</p>
							<p class="mt-1 break-words font-mono leading-relaxed text-rose-700 dark:text-rose-300">
								{sync.last_error || i18n.t('gitops.detail.bannerFailedFallback')}
							</p>
							{#if isSopsError(sync.last_error)}
								<p class="mt-1.5 leading-relaxed text-rose-700 dark:text-rose-300">
									{i18n.t('gitops.detail.bannerSopsHint')}
								</p>
							{/if}
						</div>
					</div>
					{#if isSopsError(sync.last_error)}
						<Button
							href="/settings?tab=credentials"
							variant="outline"
							size="sm"
							class="shrink-0 self-start rounded-full border-rose-300 bg-card text-rose-700 dark:border-rose-800/60 dark:text-rose-200"
						>
							{i18n.t('gitops.detail.goCredentials')}
						</Button>
					{/if}
				</div>
			{/if}

			{#if plan}
				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-4">
						<div>
							<h2 class="text-sm font-semibold">{i18n.t('gitops.detail.planTitle')}</h2>
							<p class="mt-0.5 font-mono text-[11px] text-muted-foreground">
								{i18n.t('gitops.detail.planGenerated', {
									time: formatSyncTimestamp(plan.generated_at)
								})}
							</p>
						</div>
						<div class="flex flex-wrap items-center gap-2">
							<Badge variant="outline" class="rounded-full tabular-nums text-[10px]">
								{i18n.t('gitops.detail.planUnchanged', { n: plan.counts?.unchanged ?? 0 })}
							</Badge>
							<Button
								type="button"
								variant="outline"
								size="sm"
								class="rounded-full bg-card"
								disabled={!plan.aggregated_yaml?.trim()}
								onclick={() => (yamlOpen = true)}
							>
								<FileCodeIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('gitops.detail.viewAggregatedYaml')}
							</Button>
						</div>
					</div>

					{#if actionItems.length > 0}
						<div>
							{#each actionItems as item, index (`${planItemKey(item)}:${index}`)}
								<PlanDiffItem {item} />
							{/each}
						</div>
					{:else}
						<p class="px-5 py-8 text-center text-xs text-muted-foreground">
							{i18n.t('gitops.detail.planEmpty')}
						</p>
					{/if}

					<div class="flex flex-wrap items-center justify-between gap-3 border-t border-border bg-muted/20 px-5 py-4">
						<div class="text-xs">
							{#if unresolvedRepoWarnings}
								<p class="font-medium text-amber-700 dark:text-amber-300">
									{i18n.t('gitops.detail.planUnresolvedWarnings')}
								</p>
							{:else if hasConflicts}
								<p class="font-medium text-rose-700 dark:text-rose-300">
									{i18n.t('gitops.detail.bannerConflictTitle')}
								</p>
							{:else}
								<p class="font-mono text-[11px] text-muted-foreground">
									{i18n.t('gitops.commit.planned', {
										sha: shortCommitSha(plan.commit_sha)
									})}
								</p>
							{/if}
						</div>
						<Button
							type="button"
							class="rounded-full"
							disabled={!canOpenApply}
							onclick={() => (applyOpen = true)}
						>
							{applyBusy
								? i18n.t('gitops.detail.applyingAction')
								: i18n.t('gitops.detail.applyPlan')}
						</Button>
					</div>
				</div>
			{:else}
				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="border-b border-border px-5 py-4">
						<h2 class="text-sm font-semibold">{i18n.t('gitops.detail.planTitle')}</h2>
					</div>
					<p class="px-5 py-8 text-center text-xs text-muted-foreground">
						{i18n.t('gitops.detail.planNoPlan')}
					</p>
				</div>
			{/if}
		{/if}

		{#key sync.id}
			<WebhooksCard
				{sync}
				disabled={isApplying || deleting}
				onToggle={toggleWebhook}
				onRotate={rotateSecret}
			/>
		{/key}

		<SyncAuditHistory {audits} loading={auditsLoading} error={auditsError} />
	</div>

	<AggregatedYamlDialog bind:open={yamlOpen} syncName={sync.name} yaml={plan?.aggregated_yaml ?? ''} />
	<ApplyConfirmDialog
		bind:open={applyOpen}
		{plan}
		syncName={sync.name}
		applying={isApplying || applyBusy}
		onApply={applyPlan}
	/>
	<DeleteSyncDialog
		bind:open={deleteOpen}
		syncName={sync.name}
		managed={{
			repositories: managedRepos,
			sources: managedSources,
			backups: managedBackups
		}}
		busy={deleting}
		onDelete={deleteCurrent}
	/>
{/if}
