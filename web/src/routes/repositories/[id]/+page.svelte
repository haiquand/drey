<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import LockIcon from '@lucide/svelte/icons/lock';
	import LockOpenIcon from '@lucide/svelte/icons/lock-open';
	import ServerIcon from '@lucide/svelte/icons/server';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import WifiOffIcon from '@lucide/svelte/icons/wifi-off';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import DetachConfirmDialog from '$lib/components/DetachConfirmDialog.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { formatBytes, formatExact, formatExactTooltip, formatNumber, formatRelativeTime } from '$lib/backups/v3/format';
	import { createRepositoriesApi } from '$lib/repositories/client';
	import {
		describeError,
		normalizeRepository,
		repositoryToCanonicalYaml,
		type AgentGrantRef,
		type RepoBackupRef,
		type RepoToken,
		type Repository,
		type RepositoryRunLog
	} from '$lib/repositories/flow';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		describeError as describeSyncError,
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import DeleteRepositoryDialog from '../DeleteRepositoryDialog.svelte';
	import RepositoryTokensCard from '../RepositoryTokensCard.svelte';
	import { cn } from '$lib/utils';

	const api = createRepositoriesApi();
	const syncClient = createSyncsApi();
	const repositoryId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let notFound = $state(false);
	let error = $state<string | null>(null);
	let repository = $state<Repository | null>(null);
	let backups = $state<RepoBackupRef[]>([]);
	let log = $state<RepositoryRunLog | null>(null);
	let logLoading = $state(false);
	let now = $state(Date.now());

	let checking = $state(false);
	let unlockOpen = $state(false);
	let unlocking = $state(false);

	let detachOpen = $state(false);
	let detachBusy = $state(false);
	let detachError = $state<string | null>(null);

	let deleteOpen = $state(false);
	let deleteBusy = $state(false);
	let deleteLoadingCascade = $state(false);
	let deleteError = $state<string | null>(null);
	let cascadeTokens = $state<RepoToken[]>([]);
	let cascadeGrants = $state<AgentGrantRef[]>([]);

	const gitops = $derived(repository ? isGitManaged(repository.managed_by) : false);
	const unreachable = $derived(repository?.last_status === 'unreachable');
	const isLocal = $derived(repository?.type === 'local');

	let loadedKey = '';
	$effect(() => {
		if (!repositoryId || repositoryId === loadedKey) return;
		loadedKey = repositoryId;
		void load();
	});

	onMount(() => {
		if (!loadedKey) {
			loadedKey = repositoryId;
			void load();
		}
		const timer = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => clearInterval(timer);
	});

	async function load(): Promise<void> {
		loading = true;
		notFound = false;
		error = null;
		try {
			const [repo, backupList] = await Promise.all([
				api.getRepository(repositoryId),
				api.listBackups(repositoryId)
			]);
			repository = normalizeRepository(repo);
			backups = backupList;
			await loadLog();
		} catch (caught) {
			const status = (caught as { status?: number })?.status;
			if (status === 404 || String(caught).toLowerCase().includes('not found')) {
				notFound = true;
			} else {
				error = describeError(caught);
			}
		} finally {
			loading = false;
		}
	}

	async function loadLog(): Promise<void> {
		if (!repositoryId) return;
		logLoading = true;
		try {
			log = await api.getMaintenanceLog(repositoryId);
		} catch {
			log = null;
		} finally {
			logLoading = false;
		}
	}

	async function reloadRepository(): Promise<void> {
		repository = normalizeRepository(await api.getRepository(repositoryId));
		await loadLog();
	}

	async function runCheck(): Promise<void> {
		if (!repository || checking) return;
		checking = true;
		try {
			await api.checkRepository(repository.id, '10%');
			await reloadRepository();
			toast.success(i18n.t('repositories.toast.checked', { name: repository.name }));
		} catch (caught) {
			toast.error(describeError(caught));
		} finally {
			checking = false;
		}
	}

	async function confirmUnlock(): Promise<void> {
		if (!repository || unlocking) return;
		unlocking = true;
		try {
			await api.unlockRepository(repository.id, false);
			unlockOpen = false;
			await reloadRepository();
			toast.success(i18n.t('repositories.toast.unlocked', { name: repository.name }));
		} catch (caught) {
			toast.error(describeError(caught));
		} finally {
			unlocking = false;
		}
	}

	function requestDetach(): void {
		detachError = null;
		detachOpen = true;
	}

	async function confirmDetach(): Promise<void> {
		if (!repository) return;
		detachBusy = true;
		detachError = null;
		try {
			await syncClient.detachRepository(repository.id);
			toast.success(i18n.t('repositories.toast.detached', { name: repository.name }));
			detachOpen = false;
			await reloadRepository();
		} catch (caught) {
			detachError = describeSyncError(caught);
		} finally {
			detachBusy = false;
		}
	}

	async function openDeleteDialog(): Promise<void> {
		if (!repository || gitops) return;
		deleteError = null;
		deleteOpen = true;
		deleteLoadingCascade = true;
		try {
			const [tokens, grants] = await Promise.all([
				api.listTokens(repository.id),
				api.listGrants(repository.id)
			]);
			cascadeTokens = tokens;
			cascadeGrants = grants;
		} catch (caught) {
			deleteError = describeError(caught);
		} finally {
			deleteLoadingCascade = false;
		}
	}

	async function confirmDelete(): Promise<void> {
		if (!repository || deleteBusy) return;
		deleteBusy = true;
		deleteError = null;
		try {
			const name = repository.name;
			await api.deleteRepository(repository.id);
			deleteOpen = false;
			toast.success(i18n.t('repositories.toast.deleted', { name }));
			await goto('/repositories');
		} catch (caught) {
			deleteError = describeError(caught);
		} finally {
			deleteBusy = false;
		}
	}

	function sanitizeMessage(value: string): string {
		return value.replace(/[\u0000-\u001f\u007f]/g, ' ').trim();
	}

	function repoStatusLabel(status: Repository['last_status']): string {
		if (status === 'healthy') return i18n.t('repositories.status.healthy');
		if (status === 'unreachable') return i18n.t('repositories.status.unreachable');
		return i18n.t('repositories.status.neverChecked');
	}

	function repoStatusClasses(status: Repository['last_status']): string {
		if (status === 'healthy') {
			return 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/50 dark:text-emerald-400';
		}
		if (status === 'unreachable') {
			return 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/50 dark:text-rose-400';
		}
		return 'border-border bg-muted text-muted-foreground';
	}

	function repoStatusDot(status: Repository['last_status']): string {
		if (status === 'healthy') return 'bg-emerald-500';
		if (status === 'unreachable') return 'bg-rose-500';
		return 'bg-muted-foreground/60';
	}

	function checkedLabel(repo: Repository): string {
		if (!repo.last_checked_at) return i18n.t('repositories.status.neverChecked');
		return formatRelativeTime(repo.last_checked_at, now, i18n.locale);
	}

	async function copyYaml(): Promise<void> {
		if (!repository) return;
		const yaml = repositoryToCanonicalYaml({
			name: repository.name,
			type: repository.type === 'rest' ? 'rest' : 'local',
			location: repository.location,
			restAuthEnabled: Boolean(repository.rest_auth_enabled),
			restUsername: repository.rest_username ?? ''
		});
		try {
			await navigator.clipboard.writeText(yaml);
			toast.success(i18n.t('repositories.toast.copiedYaml'));
		} catch {
			toast.error(i18n.t('repositories.toast.copyFailed'));
		}
	}

	function logContent(): string {
		if (!log || !log.available || !log.content.trim()) return '';
		return log.content;
	}

	async function copyLog(): Promise<void> {
		const content = logContent();
		if (!content) return;
		try {
			await navigator.clipboard.writeText(content);
			toast.success(i18n.t('repositories.toast.copiedLog'));
		} catch {
			toast.error(i18n.t('repositories.toast.copyFailed'));
		}
	}
</script>

{#if loading}
	<div class="space-y-5">
		<Skeleton class="h-4 w-44 rounded-full" />
		<Skeleton class="h-8 w-64 rounded-full" />
		<div class="grid grid-cols-1 gap-4 md:grid-cols-3">
			{#each Array(3) as _, index (index)}
				<Skeleton class="h-28 w-full rounded-2xl" />
			{/each}
		</div>
		<Skeleton class="h-48 w-full rounded-2xl" />
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('repositories.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('repositories.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/repositories">
			{i18n.t('repositories.detail.backToList')}
		</Button>
	</div>
{:else if error || !repository}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('repositories.detail.errorTitle')}</Alert.Title>
			<Alert.Description>{error ?? i18n.t('repositories.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/repositories">
			{i18n.t('repositories.detail.backToList')}
		</Button>
	</div>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/repositories" class="text-xs">
						{i18n.t('repositories.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium">{repository.name}</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
			<div class="flex flex-wrap items-center gap-2.5">
				<h1 class="text-2xl font-semibold tracking-tight">{repository.name}</h1>
				<span
					class={cn(
						'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium',
						repoStatusClasses(repository.last_status)
					)}
				>
					<span class={cn('size-1.5 rounded-full', repoStatusDot(repository.last_status))}></span>
					{repoStatusLabel(repository.last_status)}
				</span>
				<Badge variant="secondary">
					{repository.type === 'rest'
						? i18n.t('repositories.backend.rest')
						: i18n.t('repositories.backend.local')}
				</Badge>
				<Badge variant="outline">
					{repository.origin === 'attach'
						? i18n.t('repositories.origin.attach')
						: i18n.t('repositories.origin.init')}
				</Badge>
				{#if gitops}
					<Badge variant="secondary" title={gitManagedTitle(repository.managed_by)}>
						<LockIcon class="size-3" aria-hidden="true" />
						{i18n.t('repositories.badge.yaml')}
					</Badge>
				{/if}
			</div>

			<!-- Header Layout A -->
			<div class="flex flex-wrap items-center gap-2 self-start sm:self-center">
				<Tooltip.Root>
					<Tooltip.Trigger>
						{#snippet child({ props })}
							<Button {...props} size="sm" disabled={checking || unlocking} onclick={() => void runCheck()}>
								{#if checking}
									<Loader2Icon class="size-3.5 animate-spin" aria-hidden="true" />
								{:else}
									<CheckIcon class="size-3.5" aria-hidden="true" />
								{/if}
								{checking
									? i18n.t('repositories.detail.checking')
									: i18n.t('repositories.detail.check')}
							</Button>
						{/snippet}
					</Tooltip.Trigger>
					<Tooltip.Content>{i18n.t('repositories.detail.checkTooltip')}</Tooltip.Content>
				</Tooltip.Root>

				<Button
					variant="outline"
					size="sm"
					disabled={checking || unlocking}
					onclick={() => (unlockOpen = true)}
				>
					{#if unlocking}
						<Loader2Icon class="size-3.5 animate-spin" aria-hidden="true" />
					{:else}
						<LockOpenIcon class="size-3.5" aria-hidden="true" />
					{/if}
					{unlocking
						? i18n.t('repositories.detail.unlocking')
						: i18n.t('repositories.detail.unlock')}
				</Button>

				<Button variant="outline" size="sm" href={`/repositories/${encodeURIComponent(repository.id)}/config`}>
					<SlidersHorizontalIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('repositories.detail.config')}
				</Button>

				{#if repository.managed_by !== 'ui'}
					<Button variant="secondary" size="sm" onclick={requestDetach}>
						{i18n.t('repositories.detail.detach')}
					</Button>
				{/if}

				{#if !gitops}
					<Button
						variant="destructive"
						size="sm"
						class="rounded-full"
						onclick={() => void openDeleteDialog()}
					>
						<Trash2Icon class="size-3.5" aria-hidden="true" />
						{i18n.t('repositories.detail.delete')}
					</Button>
				{/if}
			</div>
		</div>

		{#if unreachable}
			<div
				class="space-y-1 rounded-2xl border border-rose-200 border-l-[3px] border-l-rose-500 bg-rose-50/90 px-5 py-4 text-xs dark:border-rose-900/60 dark:bg-rose-950/35"
			>
				<div class="flex items-center gap-2 font-semibold text-rose-800 dark:text-rose-300">
					<WifiOffIcon class="size-4 shrink-0" aria-hidden="true" />
					{i18n.t('repositories.detail.unreachableBannerTitle')}
				</div>
				<div class="font-mono text-rose-700 dark:text-rose-400">
					{sanitizeMessage(repository.last_error ?? '') || i18n.t('repositories.detail.unknownError')}
					{#if repository.last_checked_at}
						· {formatExact(repository.last_checked_at, i18n.locale)}
					{/if}
				</div>
			</div>
		{/if}

		<!-- Summary strip -->
		<div class="grid grid-cols-1 gap-4 md:grid-cols-3">
			<div class="flex flex-col justify-between gap-2 rounded-2xl border border-border bg-card p-5">
				<div>
					<div class="text-xs text-muted-foreground">
						{i18n.t('repositories.detail.usedStorage')}
					</div>
					<div class="mt-1.5 font-mono text-2xl font-semibold tabular-nums">
						{formatBytes(repository.used_bytes ?? 0, i18n.locale)}
					</div>
				</div>
				<div class="flex items-center justify-between gap-2 pt-1 text-xs">
					<span class="text-muted-foreground tabular-nums">
						{i18n.t('repositories.list.snapshotsUnit', {
							n: formatNumber(repository.snapshot_count ?? 0, i18n.locale)
						})}
					</span>
					<a href="/snapshots" class="inline-flex items-center gap-1 font-medium hover:underline">
						{i18n.t('repositories.detail.viewSnapshots')}
						<ArrowUpRightIcon class="size-3.5" aria-hidden="true" />
					</a>
				</div>
			</div>

			<div class="flex flex-col justify-between gap-2 rounded-2xl border border-border bg-card p-5">
				<div>
					<div class="text-xs text-muted-foreground">
						{i18n.t('repositories.detail.lastStatus')}
					</div>
					<div class="mt-2 flex flex-wrap items-center gap-2">
						<span
							class={cn(
								'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[11px] font-medium',
								repoStatusClasses(repository.last_status)
							)}
						>
							<span class={cn('size-1.5 rounded-full', repoStatusDot(repository.last_status))}></span>
							{repoStatusLabel(repository.last_status)}
						</span>
						<span class="font-mono text-xs tabular-nums text-muted-foreground">
							{checkedLabel(repository)}
						</span>
					</div>
				</div>
				<div class="pt-1 text-[11px] text-muted-foreground">
					{i18n.t('repositories.detail.cachedHint')}
				</div>
			</div>

			<div class="flex flex-col justify-between gap-2 rounded-2xl border border-border bg-card p-5">
				<div>
					<div class="text-xs text-muted-foreground">
						{i18n.t('repositories.detail.linkedBackups')}
					</div>
					<div class="mt-1.5 text-2xl font-semibold tabular-nums">{backups.length}</div>
				</div>
				<div class="truncate pt-1 text-xs text-muted-foreground">
					{backups.length > 0
						? backups.map((backup) => backup.name).join(', ')
						: i18n.t('repositories.detail.usedByEmpty')}
				</div>
			</div>
		</div>

		<!-- Connection Overview -->
		<Card.Root>
			<Card.Header class="flex flex-row items-center justify-between gap-2">
				<Card.Title class="text-sm">{i18n.t('repositories.detail.connectionTitle')}</Card.Title>
				<Button variant="outline" size="sm" onclick={() => void copyYaml()}>
					<CopyIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('repositories.detail.copyYaml')}
				</Button>
			</Card.Header>
			<Card.Content>
				<div class="grid grid-cols-1 gap-4 text-xs sm:grid-cols-2">
					<div>
						<div class="mb-1.5 text-muted-foreground">
							{i18n.t('repositories.detail.backend')}
						</div>
						<span
							class="inline-flex items-center gap-1.5 rounded-full border border-border bg-muted/60 px-2.5 py-1 font-medium"
						>
							{#if repository.type === 'rest'}
								<ServerIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
								{i18n.t('repositories.backend.rest')}
							{:else}
								<HardDriveIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
								{i18n.t('repositories.backend.local')}
							{/if}
						</span>
					</div>
					<div>
						<div class="mb-1.5 text-muted-foreground">
							{i18n.t('repositories.detail.location')}
						</div>
						<div class="break-all font-mono">{repository.location}</div>
					</div>
					<div>
						<div class="mb-1.5 text-muted-foreground">
							{i18n.t('repositories.detail.password')}
						</div>
						<div class="font-mono text-muted-foreground">
							{i18n.t('repositories.detail.passwordConfigured')}
						</div>
					</div>
					{#if repository.type === 'rest'}
						<div>
							<div class="mb-1.5 text-muted-foreground">
								{i18n.t('repositories.detail.restAuth')}
							</div>
							<div class="font-mono">
								{repository.rest_auth_enabled
									? `${repository.rest_username} · ••••••••`
									: i18n.t('repositories.detail.restAuthNone')}
							</div>
						</div>
					{/if}
				</div>
			</Card.Content>
		</Card.Root>

		<!-- Maintenance Log -->
		<Card.Root>
			<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
				<div class="flex flex-wrap items-center gap-2.5">
					<Card.Title class="text-sm">{i18n.t('repositories.detail.maintenanceTitle')}</Card.Title>
					{#if repository.last_checked_at}
						<span class="text-xs tabular-nums text-muted-foreground">
							{i18n.t('repositories.detail.lastUpdated', {
								time: checkedLabel(repository)
							})}
						</span>
					{/if}
				</div>
				{#if logContent()}
					<Button variant="outline" size="sm" onclick={() => void copyLog()}>
						<CopyIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('repositories.detail.copyLog')}
					</Button>
				{/if}
			</Card.Header>
			<Card.Content>
				{#if logLoading}
					<div class="space-y-2">
						<Skeleton class="h-3 w-2/3 rounded-full" />
						<Skeleton class="h-3 w-1/2 rounded-full" />
					</div>
				{:else if !logContent()}
					<p class="text-xs text-muted-foreground">
						{i18n.t('repositories.detail.noMaintenanceLog')}
					</p>
				{:else}
					<div
						class="max-h-[220px] space-y-1 overflow-auto rounded-2xl bg-zinc-950 p-4 font-mono text-[11px] leading-relaxed text-zinc-200"
					>
						{#each logContent().split('\n') as line (line)}
							<div
								class={cn(
									'whitespace-pre',
									line.includes('[ERR ]')
										? 'text-rose-400'
										: line.includes('[DONE]')
											? 'text-emerald-400'
											: 'text-zinc-300'
								)}
							>
								{line}
							</div>
						{/each}
					</div>
				{/if}
			</Card.Content>
		</Card.Root>

		<!-- Used By -->
		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('repositories.detail.usedByTitle')}</Card.Title>
			</Card.Header>
			<Card.Content>
				{#if backups.length === 0}
					<p class="text-xs text-muted-foreground">{i18n.t('repositories.detail.usedByEmpty')}</p>
				{:else}
					<div class="flex flex-wrap gap-2">
						{#each backups as backup (backup.id)}
							<a
								href={`/backups/${encodeURIComponent(backup.id)}`}
								class="inline-flex items-center gap-2 rounded-full border border-border bg-muted/30 px-3.5 py-1.5 text-xs font-medium transition-colors hover:bg-muted"
							>
								<span
									class="size-2 rounded-full bg-emerald-500"
									aria-hidden="true"
								></span>
								<span>{backup.name}</span>
								{#if backup.status}
									<span class="text-[11px] text-muted-foreground">{backup.status}</span>
								{/if}
								<ArrowUpRightIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
							</a>
						{/each}
					</div>
				{/if}
			</Card.Content>
		</Card.Root>

		{#if isLocal}
			<RepositoryTokensCard {repository} {api} />
		{/if}
	</div>

	<AlertDialog.Root bind:open={unlockOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>
					{i18n.t('repositories.unlock.title', { name: repository.name })}
				</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('repositories.unlock.description')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" disabled={unlocking}>
					{i18n.t('common.cancel')}
				</AlertDialog.Cancel>
				<Button disabled={unlocking} onclick={() => void confirmUnlock()}>
					{unlocking
						? i18n.t('repositories.detail.unlocking')
						: i18n.t('repositories.unlock.confirm')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>

	<DetachConfirmDialog
		bind:open={detachOpen}
		entityKind="repository"
		entityName={repository.name}
		managedBy={repository.managed_by}
		busy={detachBusy}
		error={detachError}
		onConfirm={confirmDetach}
	/>

	<DeleteRepositoryDialog
		bind:open={deleteOpen}
		repositoryName={repository.name}
		tokens={cascadeTokens}
		grants={cascadeGrants}
		loadingCascade={deleteLoadingCascade}
		linkedBackups={backups.map((backup) => backup.name)}
		busy={deleteBusy}
		error={deleteError}
		onConfirm={confirmDelete}
	/>
{/if}
