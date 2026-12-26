<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import CornerLeftUpIcon from '@lucide/svelte/icons/corner-left-up';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import FileTextIcon from '@lucide/svelte/icons/file-text';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import LockIcon from '@lucide/svelte/icons/lock';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import WifiOffIcon from '@lucide/svelte/icons/wifi-off';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import {
		formatBytes,
		formatNumber
	} from '$lib/backups/v3/format';
	import { createSnapshotsApi } from '$lib/snapshots/client';
	import {
		downloadSnapshotFile,
		SnapshotDownloadError,
		triggerAnchorDownload,
		type DownloadDeps
	} from '$lib/snapshots/download';
	import {
		beginSnapshotDownload,
		describeError,
		finishSnapshotDownload,
		formatSnapshotChangeCounts,
		isExternalSnapshot,
		isSnapshotTreeDirectory,
		resolveSnapshotRunLogMessage,
		snapshotBackupConfigHref,
		snapshotMappingLabel,
		snapshotRetentionVisible,
		sortSnapshotTreeNodes,
		type SnapshotListItem,
		type SnapshotRunLog,
		type SnapshotTreeNode
	} from '$lib/snapshots/flow';
	import {
		filterTreeNodes,
		joinSnapshotPath,
		parentSnapshotPath,
		snapshotBreadcrumbs
	} from '$lib/snapshots/paths';
	import RestoreDialog from '../../RestoreDialog.svelte';
	import { cn } from '$lib/utils';

	const api = createSnapshotsApi();
	const repoId = $derived(page.params.repoId ?? '');
	const snapId = $derived(page.params.snapId ?? '');

	let loading = $state(true);
	let notFound = $state(false);
	let error = $state<string | null>(null);
	let snapshot = $state<SnapshotListItem | null>(null);
	let offlineError = $state<string | null>(null);

	let activeTab = $state<'files' | 'log'>('files');
	let treePath = $state('/');
	let nodes = $state<SnapshotTreeNode[]>([]);
	let treeLoading = $state(false);
	let treeError = $state<string | null>(null);
	let treeRequestSeq = 0;

	let downloadState = $state<{ active: string | null }>({ active: null });
	let downloadError = $state<string | null>(null);

	let logLoading = $state(false);
	let logError = $state<string | null>(null);
	let logData = $state<SnapshotRunLog | null>(null);
	let logRunId = '';
	let logRequestSeq = 0;

	let restoreOpen = $state(false);
	let copiedLog = $state(false);

	let loadedKey = '';
	let snapshotRequestSeq = 0;

	const downloadDeps: DownloadDeps = {
		fetch: (input, init) => globalThis.fetch(input, init),
		createObjectURL: (blob) => URL.createObjectURL(blob),
		revokeObjectURL: (url) => URL.revokeObjectURL(url),
		triggerDownload: triggerAnchorDownload,
		baseUrl: import.meta.env?.VITE_API_BASE_URL ?? ''
	};

	const external = $derived(snapshot ? isExternalSnapshot(snapshot) : false);
	const changes = $derived(
		snapshot
			? formatSnapshotChangeCounts(snapshot)
			: { added: 0, modified: 0, deleted: 0 }
	);
	const breadcrumbs = $derived.by(() => {
		try {
			return snapshotBreadcrumbs(treePath).map((crumb, index) =>
				index === 0 ? { ...crumb, label: i18n.t('snapshots.detail.files.root') } : crumb
			);
		} catch {
			return [{ label: i18n.t('snapshots.detail.files.root'), path: '/' }];
		}
	});
	const restoreDisabled = $derived(!snapshot || treeError !== null || treeLoading);
	const sortedNodes = $derived(sortSnapshotTreeNodes(filterTreeNodes(nodes, treePath)));
	const hasParent = $derived(treePath !== '/');
	const backupConfigHref = $derived(snapshot ? snapshotBackupConfigHref(snapshot) : null);
	const retentionVisible = $derived(snapshot ? snapshotRetentionVisible(snapshot) : false);
	const gitopsOnly = $derived(runtimeState.gitopsOnly);
	const showTabs = $derived(snapshot ? !isExternalSnapshot(snapshot) : false);

	onMount(() => {
		void runtimeState.ensureLoaded();
	});

	$effect(() => {
		const key = `${repoId}:${snapId}`;
		if (!key || key === loadedKey) return;
		loadedKey = key;
		untrack(() => {
			void loadSnapshot();
		});
	});

	async function loadSnapshot(): Promise<void> {
		const seq = ++snapshotRequestSeq;
		const currentRepoId = repoId;
		const currentSnapId = snapId;
		loading = true;
		notFound = false;
		error = null;
		snapshot = null;
		offlineError = null;
		nodes = [];
		treeError = null;
		downloadError = null;
		activeTab = 'files';
		logData = null;
		logError = null;
		logRunId = '';
		treeRequestSeq += 1;
		logRequestSeq += 1;
		try {
			const resolved = await api.resolveSnapshot(currentRepoId, currentSnapId);
			if (seq !== snapshotRequestSeq || currentRepoId !== repoId || currentSnapId !== snapId) {
				return;
			}
			if (!resolved) {
				notFound = true;
				return;
			}
			snapshot = resolved.snapshot;
			offlineError = resolved.offlineError;
			const initialPath = readInitialPath();
			await loadTree(initialPath);
		} catch (caught) {
			if (seq === snapshotRequestSeq && currentRepoId === repoId && currentSnapId === snapId) {
				error = describeError(caught);
			}
		} finally {
			if (seq === snapshotRequestSeq) loading = false;
		}
	}

	function readInitialPath(): string {
		try {
			const url = new URL(page.url);
			const queryPath = url.searchParams.get('path');
			if (queryPath && queryPath.startsWith('/')) return queryPath;
		} catch {
			// Fall back to the snapshot root when the URL is unavailable.
		}
		return '/';
	}

	function updateUrlPath(path: string): void {
		if (typeof window === 'undefined') return;
		try {
			const url = new URL(window.location.href);
			if (path === '/') url.searchParams.delete('path');
			else url.searchParams.set('path', path);
			window.history.replaceState(window.history.state, '', url);
		} catch {
			// URL syncing is best-effort.
		}
	}

	async function loadTree(path: string): Promise<void> {
		if (!snapshot) return;
		const seq = ++treeRequestSeq;
		treeLoading = true;
		treeError = null;
		downloadError = null;
		try {
			const result = await api.listSnapshotTree(repoId, snapId, path);
			if (seq !== treeRequestSeq) return;
			treePath = result.path || path;
			nodes = result.nodes ?? [];
			updateUrlPath(treePath);
		} catch (caught) {
			if (seq === treeRequestSeq) {
				treeError = describeError(caught);
				nodes = [];
			}
		} finally {
			if (seq === treeRequestSeq) treeLoading = false;
		}
	}

	function navigateTo(path: string): void {
		void loadTree(path);
	}

	function openDirectory(node: SnapshotTreeNode): void {
		void loadTree(node.path || joinSnapshotPath(treePath, node.name));
	}

	function downloadErrorText(caught: unknown): string {
		if (caught instanceof SnapshotDownloadError) {
			if (caught.status === 429) return i18n.t('snapshots.detail.files.tooManyDownloads');
			if (caught.status === 404) return i18n.t('snapshots.detail.files.fileNotFound');
			if (caught.status === 400) return i18n.t('snapshots.detail.files.invalidPath');
			if (caught.status === 401) return i18n.t('snapshots.detail.files.sessionExpired');
			if (caught.status === 0) return i18n.t('snapshots.detail.files.networkError');
			if (caught.status >= 500) {
				return i18n.t('snapshots.detail.files.serverError', { status: caught.status });
			}
		}
		return i18n.t('snapshots.detail.files.toastFailed');
	}

	async function downloadNode(node: SnapshotTreeNode): Promise<void> {
		if (!snapshot) return;
		const path = node.path || joinSnapshotPath(treePath, node.name);
		const guard = beginSnapshotDownload(downloadState, path);
		if (!guard.started) return;
		downloadState = guard.state;
		downloadError = null;
		const directory = isSnapshotTreeDirectory(node);
		try {
			await downloadSnapshotFile(
				{
					repoID: repoId,
					snapID: snapshot.id,
					path,
					archive: directory
				},
				downloadDeps
			);
			toast.success(
				i18n.t(directory ? 'snapshots.detail.files.toastZip' : 'snapshots.detail.files.toastFile', {
					name: node.name
				})
			);
		} catch (caught) {
			const message = downloadErrorText(caught);
			downloadError = message;
			toast.error(message);
		} finally {
			downloadState = finishSnapshotDownload(downloadState, path);
		}
	}

	async function ensureLog(): Promise<void> {
		if (!snapshot) return;
		const runId = snapshot.run_id;
		if (!runId) {
			logData = { run_id: '', available: false, content: '', size_bytes: 0 };
			logError = null;
			return;
		}
		if (logRunId === runId && (logData !== null || logLoading)) return;
		logRunId = runId;
		const seq = ++logRequestSeq;
		logLoading = true;
		logError = null;
		logData = null;
		try {
			const result = await api.getRunLog(runId);
			if (seq !== logRequestSeq) return;
			logData = result;
		} catch (caught) {
			if (seq === logRequestSeq) logError = describeError(caught);
		} finally {
			if (seq === logRequestSeq) logLoading = false;
		}
	}

	function selectTab(tab: 'files' | 'log'): void {
		if (external) return;
		activeTab = tab;
		if (tab === 'log') void ensureLog();
	}

	async function copyLog(): Promise<void> {
		const content = resolveSnapshotRunLogMessage(logData);
		if (!content) return;
		if (await copyTextToClipboard(content)) {
			copiedLog = true;
			toast.success(i18n.t('snapshots.detail.log.copied'));
		} else {
			toast.error(i18n.t('snapshots.detail.log.copyFailed'));
		}
	}

	async function openRetention(): Promise<void> {
		if (!snapshot || gitopsOnly) return;
		if (backupConfigHref) {
			await goto(backupConfigHref);
			return;
		}
		toast.warning(i18n.t('snapshots.detail.retentionUnavailable'));
	}

	function onRestoreStarted(target: string): void {
		if (!snapshot) return;
		toast.success(
			i18n.t('snapshots.detail.restoreStarted', { id: snapshot.short_id, target })
		);
	}
</script>

{#if loading}
	<div class="space-y-5">
		<Skeleton class="h-4 w-40 rounded-full" />
		<Skeleton class="h-8 w-56 rounded-full" />
		<div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
			{#each Array(3) as _, index (index)}
				<Skeleton class="h-28 w-full rounded-2xl" />
			{/each}
		</div>
		<Skeleton class="h-64 w-full rounded-2xl" />
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive" class="border-rose-200 bg-rose-50/80 dark:border-rose-900/60 dark:bg-rose-950/30">
			<Alert.Title>{i18n.t('snapshots.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('snapshots.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/snapshots">{i18n.t('snapshots.detail.back')}</Button>
	</div>
{:else if error || !snapshot}
	<div class="space-y-4">
		<Alert.Root variant="destructive" class="border-rose-200 bg-rose-50/80 dark:border-rose-900/60 dark:bg-rose-950/30">
			<Alert.Title>{i18n.t('snapshots.detail.errorTitle')}</Alert.Title>
			<Alert.Description>{error ?? i18n.t('snapshots.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/snapshots">{i18n.t('snapshots.detail.back')}</Button>
	</div>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/snapshots" class="text-xs">
						{i18n.t('snapshots.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="font-mono text-xs font-medium">
						#{snapshot.short_id}
					</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-start">
			<div>
				<div class="flex flex-wrap items-center gap-2.5">
					<h1 class="font-mono text-2xl font-semibold tracking-tight">#{snapshot.short_id}</h1>
					{#if external}
						<Badge variant="outline">{i18n.t('snapshots.list.externalBadge')}</Badge>
					{:else}
						<Badge variant="secondary">{snapshot.backup_name}</Badge>
					{/if}
					{#each snapshot.tags as tag (tag)}
						<Badge variant="outline" class="font-mono text-[11px]">#{tag}</Badge>
					{/each}
				</div>
				<div class="mt-1.5 font-mono text-xs text-muted-foreground">
					{snapshotMappingLabel(snapshot, i18n.t('snapshots.list.externalMapping'))} · {preferences.formatTimestamp(
						snapshot.time
					)}
				</div>
			</div>

			<div class="flex flex-wrap items-center gap-2 self-start">
				{#if retentionVisible}
					{#if gitopsOnly}
						{@const lockedTip = i18n.t('snapshots.detail.retentionLockedTip')}
						<Tooltip.Root>
							<Tooltip.Trigger>
								{#snippet child({ props })}
									<span {...props} class="inline-flex" title={lockedTip}>
										<Button
											variant="outline"
											size="sm"
											class="rounded-full"
											disabled={true}
											aria-disabled="true"
											aria-label={lockedTip}
										>
											<LockIcon class="size-3.5" aria-hidden="true" />
											{i18n.t('snapshots.detail.retentionLabel')}
											<strong class="font-medium">{snapshot?.retention_summary ?? ''}</strong>
										</Button>
									</span>
								{/snippet}
							</Tooltip.Trigger>
							<Tooltip.Content>{lockedTip}</Tooltip.Content>
						</Tooltip.Root>
					{:else}
						<Tooltip.Root>
							<Tooltip.Trigger>
								{#snippet child({ props })}
									<Button
										{...props}
										variant="outline"
										size="sm"
										class="rounded-full"
										onclick={() => void openRetention()}
									>
										<ClockIcon class="size-3.5" aria-hidden="true" />
										{i18n.t('snapshots.detail.retentionLabel')}
										<strong class="font-medium">{snapshot?.retention_summary ?? ''}</strong>
									</Button>
								{/snippet}
							</Tooltip.Trigger>
							<Tooltip.Content>{i18n.t('snapshots.detail.retentionTooltip')}</Tooltip.Content>
						</Tooltip.Root>
					{/if}
				{/if}
				<Button
					variant="outline"
					size="sm"
					class="rounded-full"
					disabled={restoreDisabled}
					onclick={() => (restoreOpen = true)}
				>
					<RotateCcwIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('snapshots.detail.restore')}
				</Button>
			</div>
		</div>

		<div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
			<div class="rounded-2xl border border-border bg-card p-5">
				<div class="text-xs text-muted-foreground">{i18n.t('snapshots.detail.cardSize')}</div>
				<div class="mt-1.5 font-mono text-2xl font-semibold tabular-nums">
					{formatBytes(snapshot.size_bytes, i18n.locale)}
				</div>
			</div>
			<div class="rounded-2xl border border-border bg-card p-5">
				<div class="text-xs text-muted-foreground">{i18n.t('snapshots.detail.cardFiles')}</div>
				<div class="mt-1.5 text-2xl font-semibold tabular-nums">
					{formatNumber(snapshot.files, i18n.locale)}
					<span class="text-xs font-normal text-muted-foreground">
						{i18n.t('snapshots.detail.filesUnit')}
					</span>
				</div>
			</div>
			<div class="rounded-2xl border border-border bg-card p-5">
				<div class="text-xs text-muted-foreground">{i18n.t('snapshots.detail.cardChanges')}</div>
				<div class="mt-2 flex flex-wrap items-center gap-3 font-mono text-sm font-semibold tabular-nums">
					<span class="text-emerald-600 dark:text-emerald-400">
						+{changes.added}
						<span class="font-sans text-xs font-normal">{i18n.t('snapshots.detail.added')}</span>
					</span>
					<span class="text-amber-600 dark:text-amber-400">
						~{changes.modified}
						<span class="font-sans text-xs font-normal">{i18n.t('snapshots.detail.modified')}</span>
					</span>
					<span class="text-rose-600 dark:text-rose-400">
						-{changes.deleted}
						<span class="font-sans text-xs font-normal">{i18n.t('snapshots.detail.deleted')}</span>
					</span>
				</div>
			</div>
		</div>

		{#if showTabs}
			<div class="inline-flex items-center rounded-full border border-border bg-muted p-1">
				<button
					type="button"
					onclick={() => selectTab('files')}
					class={cn(
						'rounded-full px-4 py-1.5 text-xs font-medium transition-colors',
						activeTab === 'files'
							? 'bg-card text-foreground shadow-sm'
							: 'text-muted-foreground hover:text-foreground'
					)}
				>
					{i18n.t('snapshots.detail.tabFiles')}
				</button>
				<button
					type="button"
					onclick={() => selectTab('log')}
					class={cn(
						'rounded-full px-4 py-1.5 text-xs font-medium transition-colors',
						activeTab === 'log'
							? 'bg-card text-foreground shadow-sm'
							: 'text-muted-foreground hover:text-foreground'
					)}
				>
					{i18n.t('snapshots.detail.tabLog')}
				</button>
			</div>
		{/if}

		{#if activeTab === 'log' && showTabs}
			<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
				<div class="flex items-center justify-between gap-3 border-b border-border px-5 py-3.5">
					<h2 class="text-sm font-semibold">{i18n.t('snapshots.detail.log.title')}</h2>
					<Button
						variant="outline"
						size="sm"
						disabled={!resolveSnapshotRunLogMessage(logData)}
						onclick={() => void copyLog()}
					>
						<CopyIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('snapshots.detail.log.copy')}
					</Button>
				</div>
				{#if logLoading}
					<div class="space-y-2 p-5">
						<Skeleton class="h-3 w-2/3 rounded-full" />
						<Skeleton class="h-3 w-1/2 rounded-full" />
						<Skeleton class="h-3 w-3/4 rounded-full" />
					</div>
				{:else if logError}
					<div class="p-5">
						<Alert.Root variant="destructive">
							<Alert.Title>{i18n.t('snapshots.detail.log.errorTitle')}</Alert.Title>
							<Alert.Description>{logError}</Alert.Description>
						</Alert.Root>
					</div>
				{:else if !resolveSnapshotRunLogMessage(logData)}
					<div class="p-6 text-center text-sm text-muted-foreground">
						{logData && !logData.available
							? i18n.t('snapshots.detail.log.unavailable')
							: i18n.t('snapshots.detail.log.empty')}
					</div>
				{:else}
					<pre
						class="max-h-[420px] overflow-auto bg-zinc-950 p-5 font-mono text-xs leading-relaxed whitespace-pre-wrap text-zinc-200">{logData?.content ?? ''}</pre>
				{/if}
				<div class="flex items-center justify-between gap-3 border-t border-border px-5 py-2.5 text-[11px] text-muted-foreground">
					<span>{i18n.t('snapshots.detail.log.footer')}</span>
					{#if logData?.available}
						<span class="font-mono tabular-nums">
							{i18n.t('snapshots.detail.log.size', {
								size: formatBytes(logData.size_bytes, i18n.locale)
							})}
						</span>
					{/if}
				</div>
			</div>
		{:else}
			<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
				<div class="flex flex-col justify-between gap-2 border-b border-border px-5 py-3.5 sm:flex-row sm:items-center">
					<nav
						class="flex flex-wrap items-center gap-1 font-mono text-xs"
						aria-label={i18n.t('snapshots.detail.files.breadcrumbLabel')}
					>
						<span class="text-muted-foreground">/</span>
						{#each breadcrumbs as crumb, index (crumb.path)}
							{#if index > 0}
								<ChevronRightIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
							{/if}
							{#if index === breadcrumbs.length - 1}
								<span class="font-semibold">{crumb.label}</span>
							{:else}
								<button
									type="button"
									class="text-muted-foreground transition-colors hover:text-foreground hover:underline"
									onclick={() => navigateTo(crumb.path)}
								>
									{crumb.label}
								</button>
							{/if}
						{/each}
					</nav>
					<div class="shrink-0 text-xs tabular-nums text-muted-foreground">
						{#if treeLoading}
							<span class="inline-flex items-center gap-1.5">
								<Loader2Icon class="size-3.5 animate-spin" aria-hidden="true" />
								{i18n.t('snapshots.detail.files.loadingHint')}
							</span>
						{:else if !treeError}
							{i18n.t('snapshots.detail.files.items', { n: sortedNodes.length })}
						{/if}
					</div>
				</div>

				{#if treeError}
					<div class="p-6">
						<div
							class="flex flex-col items-start justify-between gap-4 rounded-2xl border border-l-[3px] border-rose-200 border-l-rose-500 bg-rose-50/70 p-5 dark:border-rose-900/60 dark:bg-rose-950/25 sm:flex-row sm:items-center"
						>
							<div class="flex items-start gap-3">
								<div
									class="flex size-9 shrink-0 items-center justify-center rounded-full bg-rose-100 text-rose-600 dark:bg-rose-900/50 dark:text-rose-400"
								>
									<WifiOffIcon class="size-4" aria-hidden="true" />
								</div>
								<div class="space-y-1">
									<div class="text-sm font-semibold text-rose-900 dark:text-rose-200">
										{i18n.t('snapshots.detail.files.offlineTitle')}
									</div>
									<p class="text-xs leading-relaxed text-rose-800/80 dark:text-rose-300/80">
										{i18n.t('snapshots.detail.files.offlineHint')}
									</p>
									<div
										class="mt-2 rounded-xl border border-rose-200/80 bg-rose-100/70 px-3 py-1.5 font-mono text-[11px] text-rose-800 dark:border-rose-800/60 dark:bg-rose-950/60 dark:text-rose-300"
									>
										{offlineError || treeError}
									</div>
								</div>
							</div>
							<Button
								variant="destructive"
								size="sm"
								class="shrink-0 self-start sm:self-center"
								onclick={() => navigateTo(treePath)}
							>
								<RefreshCwIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('snapshots.detail.files.retry')}
							</Button>
						</div>
					</div>
				{:else if treeLoading}
					<div class="overflow-x-auto">
						<Table.Root>
							<Table.Header>
								<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
									<Table.Head class="pl-6">{i18n.t('snapshots.detail.files.colName')}</Table.Head>
									<Table.Head class="text-right">{i18n.t('snapshots.detail.files.colSize')}</Table.Head>
									<Table.Head class="text-right">{i18n.t('snapshots.detail.files.colModified')}</Table.Head>
									<Table.Head class="pr-6 text-right">{i18n.t('snapshots.detail.files.colDownload')}</Table.Head>
								</Table.Row>
							</Table.Header>
							<Table.Body>
								{#each Array(5) as _, index (index)}
									<Table.Row>
										<Table.Cell class="pl-6">
											<div class="flex items-center gap-2.5">
												<Skeleton class="size-4 rounded-full" />
												<Skeleton class="h-4 w-44 rounded-full" />
											</div>
										</Table.Cell>
										<Table.Cell><Skeleton class="ml-auto h-4 w-14 rounded-full" /></Table.Cell>
										<Table.Cell><Skeleton class="ml-auto h-4 w-28 rounded-full" /></Table.Cell>
										<Table.Cell class="pr-6"><Skeleton class="ml-auto size-8 rounded-full" /></Table.Cell>
									</Table.Row>
								{/each}
							</Table.Body>
						</Table.Root>
					</div>
				{:else}
					{#if downloadError}
						<div class="px-5 pt-4">
							<Alert.Root variant="destructive">
								<Alert.Title>{i18n.t('snapshots.detail.files.downloadErrorTitle')}</Alert.Title>
								<Alert.Description>{downloadError}</Alert.Description>
							</Alert.Root>
						</div>
					{/if}
					<div class="overflow-x-auto">
						<Table.Root>
							<Table.Header>
								<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
									<Table.Head class="pl-6">{i18n.t('snapshots.detail.files.colName')}</Table.Head>
									<Table.Head class="text-right">{i18n.t('snapshots.detail.files.colSize')}</Table.Head>
									<Table.Head class="text-right">{i18n.t('snapshots.detail.files.colModified')}</Table.Head>
									<Table.Head class="pr-6 text-right">{i18n.t('snapshots.detail.files.colDownload')}</Table.Head>
								</Table.Row>
							</Table.Header>
							<Table.Body class="text-xs">
								{#if hasParent}
									<Table.Row
										class="cursor-pointer hover:bg-muted/40"
										onclick={() => navigateTo(parentSnapshotPath(treePath))}
									>
										<Table.Cell colspan={4} class="pl-6 font-mono font-medium text-muted-foreground">
											<span class="inline-flex items-center gap-2">
												<CornerLeftUpIcon class="size-3.5" aria-hidden="true" />
												<span>..</span>
												<span class="font-sans text-[11px] opacity-75">
													({i18n.t('snapshots.detail.files.parent')})
												</span>
											</span>
										</Table.Cell>
									</Table.Row>
								{/if}
								{#if sortedNodes.length === 0}
									<Table.Row>
										<Table.Cell colspan={4} class="py-10 text-center text-muted-foreground">
											{i18n.t('snapshots.detail.files.empty')}
										</Table.Cell>
									</Table.Row>
								{:else}
									{#each sortedNodes as node (node.path || node.name)}
										{@const directory = isSnapshotTreeDirectory(node)}
										{@const nodePath = node.path || joinSnapshotPath(treePath, node.name)}
										{@const isDownloading = downloadState.active === nodePath}
										<Table.Row
											class={cn('hover:bg-muted/40', directory && 'cursor-pointer')}
											onclick={directory ? () => openDirectory(node) : undefined}
										>
											<Table.Cell class="pl-6">
												<div class="flex min-w-0 items-center gap-2.5">
													{#if directory}
														<FolderIcon class="size-4 shrink-0" aria-hidden="true" />
													{:else}
														<FileTextIcon class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
													{/if}
													<span class={cn('truncate font-mono', directory && 'font-medium')}>
														{node.name}{directory ? '/' : ''}
													</span>
												</div>
											</Table.Cell>
											<Table.Cell class="whitespace-nowrap text-right font-mono tabular-nums text-muted-foreground">
												{directory ? '—' : formatBytes(node.size ?? 0, i18n.locale)}
											</Table.Cell>
											<Table.Cell class="whitespace-nowrap text-right font-mono tabular-nums text-muted-foreground">
												{preferences.formatTimestamp(node.mtime)}
											</Table.Cell>
											<Table.Cell class="pr-6 text-right" onclick={(event) => event.stopPropagation()}>
												<Button
													variant="outline"
													size={directory ? 'sm' : 'icon-sm'}
													aria-label={i18n.t(
														directory
															? 'snapshots.detail.files.downloadZip'
															: 'snapshots.detail.files.downloadFile',
														{ name: node.name }
													)}
													title={directory ? `${node.name}.zip` : node.name}
													disabled={downloadState.active !== null}
													onclick={() => void downloadNode(node)}
												>
													{#if isDownloading}
														<Loader2Icon class="size-3.5 animate-spin" aria-hidden="true" />
													{:else}
														<DownloadIcon class="size-3.5" aria-hidden="true" />
													{/if}
													{#if directory}<span class="font-mono text-[11px]">.zip</span>{/if}
												</Button>
											</Table.Cell>
										</Table.Row>
									{/each}
								{/if}
							</Table.Body>
						</Table.Root>
					</div>
				{/if}
			</div>
		{/if}
	</div>

	<RestoreDialog
		bind:open={restoreOpen}
		{repoId}
		{snapshot}
		{api}
		onStarted={onRestoreStarted}
	/>
{/if}
