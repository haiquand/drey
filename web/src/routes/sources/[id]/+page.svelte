<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import ArrowUpRightIcon from '@lucide/svelte/icons/arrow-up-right';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import LockIcon from '@lucide/svelte/icons/lock';
	import RotateCwIcon from '@lucide/svelte/icons/rotate-cw';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as Alert from '$lib/components/ui/alert';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import ManagedByBadge from '$lib/components/ManagedByBadge.svelte';
	import GitOpsOnlyBadge from '$lib/components/GitOpsOnlyBadge.svelte';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { createAgentsApi } from '$lib/agents/client';
	import type { Agent } from '$lib/agents/flow';
	import { i18n } from '$lib/i18n/index.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import { createSourcesApi } from '$lib/sources/client';
	import {
		agentHostAvailability,
		describeError,
		isPathMissing,
		previewToggleAction,
		resolveAgentName,
		sourceToCanonicalYaml,
		sourceTreeErrorKind,
		yamlCopyBlockReason,
		type FsTreeEntry,
		type Source,
		type SourceBackupRef
	} from '$lib/sources/flow';
	import { canonicalTreePath, type FileTreeEntry } from '$lib/components/file-tree';
	import { gitManagedTitle, isGitManaged } from '$lib/syncs/flow';
	import { tokenizeYamlLine, yamlTokenClass } from '$lib/backups/v3/yaml';
	import DeleteSourceDialog from '../DeleteSourceDialog.svelte';
	import SourceTree from '../SourceTree.svelte';

	const api = createSourcesApi();
	const agentsApi = createAgentsApi();
	const sourceId = $derived(page.params.id ?? '');

	let loading = $state(true);
	let notFound = $state(false);
	let error = $state<string | null>(null);
	let source = $state<Source | null>(null);
	let backups = $state<SourceBackupRef[]>([]);
	let agents = $state<Agent[]>([]);
	let agentsLoadError = $state(false);
	let agentsRetrying = $state(false);

	let previewRoots = $state<FileTreeEntry[]>([]);
	let childrenByPath = $state<Record<string, FileTreeEntry[]>>({});
	let expandedPaths = $state<Set<string>>(new Set());
	let treeLoadingPath = $state<string | null>(null);
	let treeError = $state<string | null>(null);

	let deleteOpen = $state(false);
	let deleteBusy = $state(false);
	let deleteError = $state<string | null>(null);

	const gitops = $derived(source ? isGitManaged(source.managed_by) : false);
	const gitopsOnly = $derived(runtimeState.gitopsOnly);
	const boundAgentId = $derived((source?.agent_id ?? '').trim());
	const boundAgentName = $derived(resolveAgentName(boundAgentId, agents));
	const boundHostAvailability = $derived(agentHostAvailability(boundAgentId, agents));
	const yamlBlockReason = $derived(
		yamlCopyBlockReason({
			agentId: boundAgentId,
			agentName: boundAgentName,
			agentsLoadError
		})
	);
	const usedBy = $derived.by(() => {
		const current = source;
		return current ? backups.filter((backup) => backup.source_id === current.id) : [];
	});
	const yamlText = $derived(
		source ? sourceToCanonicalYaml(source, boundAgentName || undefined) : ''
	);
	const yamlLines = $derived(yamlText.replace(/\n$/, '').split('\n'));
	const missingPaths = $derived(source?.missing_paths ?? []);

	let loadedKey = '';
	let loadSeq = 0;
	let previewSeq = 0;
	$effect(() => {
		if (!sourceId || sourceId === loadedKey) return;
		loadedKey = sourceId;
		void load();
	});

	onMount(() => {
		void runtimeState.ensureLoaded();
		// Load on initial mount as well (the effect above handles route param changes).
		if (!loadedKey) {
			loadedKey = sourceId;
			void load();
		}
	});

	async function load(): Promise<void> {
		const seq = ++loadSeq;
		const currentId = sourceId;
		loading = true;
		notFound = false;
		error = null;
		try {
			let agentsFailed = false;
			const [loadedSource, backupList, agentList] = await Promise.all([
				api.getSource(currentId),
				api.listBackups(),
				agentsApi.listAgents().catch(() => {
					agentsFailed = true;
					return [] as Agent[];
				})
			]);
			if (seq !== loadSeq || currentId !== sourceId) return;
			source = loadedSource;
			backups = backupList;
			agents = agentList;
			agentsLoadError = agentsFailed;
			preparePreview(loadedSource);
		} catch (caught) {
			if (seq !== loadSeq || currentId !== sourceId) return;
			if (String(caught).includes('not found') || (caught as { status?: number })?.status === 404) {
				notFound = true;
			} else {
				error = describeError(caught);
			}
		} finally {
			if (seq === loadSeq) loading = false;
		}
	}

	function preparePreview(loaded: Source): void {
		previewSeq += 1;
		const missing = loaded.missing_paths ?? [];
		previewRoots = loaded.paths
			.filter((path) => !isPathMissing(path, missing))
			.map((path) => {
				const canonical = canonicalTreePath(path);
				const name = canonical === '/' ? '/' : canonical.slice(canonical.lastIndexOf('/') + 1);
				return {
					name,
					path: canonical,
					isDir: true,
					hasChildren: true
				} satisfies FileTreeEntry;
			});
		childrenByPath = {};
		expandedPaths = new Set();
		treeLoadingPath = null;
		treeError = null;
	}

	function mapEntry(entry: FsTreeEntry): FileTreeEntry {
		return {
			name: entry.name,
			path: entry.path,
			isDir: entry.is_dir,
			hasChildren: entry.has_children,
			...(typeof entry.size === 'number' ? { size: entry.size } : {})
		};
	}

	async function retryLoadAgents(): Promise<void> {
		if (agentsRetrying) return;
		agentsRetrying = true;
		try {
			const agentList = await agentsApi.listAgents();
			agents = agentList;
			agentsLoadError = false;
		} catch {
			agentsLoadError = true;
		} finally {
			agentsRetrying = false;
		}
	}

	function formatTreeError(caught: unknown): string {
		const isRemote = Boolean((source?.agent_id ?? '').trim());
		const kind = sourceTreeErrorKind(caught, { isRemote });
		if (kind === 'agent_offline') return i18n.t('sources.config.tree.errorAgentOffline');
		if (kind === 'agent_revoked') return i18n.t('sources.config.tree.errorAgentRevoked');
		if (kind === 'agent_timeout') return i18n.t('sources.config.tree.errorAgentTimeout');
		if (kind === 'agent_error') return i18n.t('sources.config.tree.errorAgentGeneric');
		if (kind === 'permission_denied') return i18n.t('sources.config.tree.errorPermissionDenied');
		if (kind === 'forbidden') return i18n.t('sources.config.tree.browseRootBoundary');
		if (kind === 'not_found') return i18n.t('sources.config.tree.errorNotFound');
		return describeError(caught);
	}

	async function togglePreview(entry: FileTreeEntry): Promise<void> {
		const seq = ++previewSeq;
		const path = canonicalTreePath(entry.path || entry.name);
		const action = previewToggleAction(path, expandedPaths, childrenByPath);
		if (action === 'collapse') {
			// Invalidate any in-flight lazy load so its stale finally cannot own the spinner.
			treeLoadingPath = null;
			const next = new Set(expandedPaths);
			next.delete(path);
			expandedPaths = next;
			return;
		}
		if (action === 'expand') {
			treeLoadingPath = null;
			expandedPaths = new Set([...expandedPaths, path]);
			return;
		}
		treeLoadingPath = path;
		treeError = null;
		try {
			const agentId = (source?.agent_id ?? '').trim();
			const tree = agentId
				? await api.browseAgentTree(agentId, path, true)
				: await api.browseTree(path, true);
			if (seq !== previewSeq) return;
			childrenByPath = {
				...childrenByPath,
				[path]: (tree.entries ?? []).map(mapEntry)
			};
			expandedPaths = new Set([...expandedPaths, path]);
		} catch (caught) {
			if (seq === previewSeq) treeError = formatTreeError(caught);
		} finally {
			if (seq === previewSeq && treeLoadingPath === path) treeLoadingPath = null;
		}
	}

	async function copyYaml(): Promise<void> {
		if (yamlBlockReason !== null) return;
		if (await copyTextToClipboard(yamlText)) {
			toast.success(i18n.t('sources.toast.copiedYaml'));
		} else {
			toast.error(i18n.t('sources.toast.copyFailed'));
		}
	}

	function requestDelete(): void {
		deleteError = null;
		deleteOpen = true;
	}

	async function confirmDelete(): Promise<void> {
		if (!source || usedBy.length > 0) return;
		deleteBusy = true;
		deleteError = null;
		try {
			const name = source.name;
			await api.deleteSource(source.id);
			deleteOpen = false;
			toast.success(i18n.t('sources.toast.deleted', { name }));
			await goto('/sources');
		} catch (caught) {
			deleteError = describeError(caught);
		} finally {
			deleteBusy = false;
		}
	}
</script>

{#if loading}
	<div class="space-y-4">
		<Skeleton class="h-4 w-40 rounded-full" />
		<Skeleton class="h-8 w-56 rounded-full" />
		<Skeleton class="h-40 w-full rounded-2xl" />
		<Skeleton class="h-40 w-full rounded-2xl" />
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('sources.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('sources.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/sources">{i18n.t('sources.detail.backToList')}</Button>
	</div>
{:else if error || !source}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('sources.detail.errorTitle')}</Alert.Title>
			<Alert.Description>{error ?? i18n.t('sources.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/sources">{i18n.t('sources.detail.backToList')}</Button>
	</div>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/sources" class="text-xs">
						{i18n.t('sources.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				<Breadcrumb.Item>
					<Breadcrumb.Page class="text-xs font-medium">{source.name}</Breadcrumb.Page>
				</Breadcrumb.Item>
			</Breadcrumb.List>
		</Breadcrumb.Root>

		{#if gitops}
			<div
				class="flex items-start gap-2.5 rounded-2xl border border-zinc-300 border-l-[3px] border-l-zinc-400 bg-zinc-100/80 px-5 py-3.5 text-xs text-zinc-700 dark:border-zinc-700 dark:border-l-zinc-500 dark:bg-zinc-900/60 dark:text-zinc-300"
			>
				<LockIcon class="mt-0.5 size-4 shrink-0 text-zinc-500" aria-hidden="true" />
				<span>{i18n.t('sources.config.gitopsBanner')}</span>
			</div>
		{/if}

		<div class="flex flex-col justify-between gap-4 sm:flex-row sm:items-start">
			<div class="space-y-2">
				<div class="flex flex-wrap items-center gap-2.5">
					<h1 class="text-2xl font-semibold tracking-tight">{source.name}</h1>
					{#if gitops}
						<Badge variant="secondary" title={gitManagedTitle(source.managed_by)}>
							<LockIcon class="size-3" aria-hidden="true" />
							{i18n.t('sources.badge.yaml')}
						</Badge>
					{/if}
					{#if gitopsOnly}
						<GitOpsOnlyBadge />
					{/if}
					{#if boundAgentId}
						<Badge variant="outline" class="gap-1.5 font-mono text-[11px]">
							<span
								class={boundHostAvailability === 'online'
									? 'size-1.5 rounded-full bg-emerald-500'
									: 'size-1.5 rounded-full bg-zinc-400'}
								aria-hidden="true"
							></span>
							{boundAgentName || boundAgentId}
						</Badge>
					{:else}
						<Badge variant="outline" class="text-[11px]">
							{i18n.t('sources.badge.localHost')}
						</Badge>
					{/if}
					<ManagedByBadge managedBy={source.managed_by} />
				</div>
				{#if !gitops && usedBy.length > 0}
					<div class="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
						<span>{i18n.t('sources.detail.usedByNotice', { n: usedBy.length })}</span>
						{#each usedBy as backup (backup.id)}
							<a
								href={`/backups/${encodeURIComponent(backup.id)}`}
								class="rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
							>
								{backup.name}
							</a>
						{/each}
					</div>
				{/if}
			</div>

			<div class="flex flex-wrap items-center gap-2">
				<Button
					variant="outline"
					size="sm"
					disabled={yamlBlockReason !== null}
					onclick={() => void copyYaml()}
				>
					<CopyIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('sources.detail.copyYaml')}
				</Button>
				{#if !gitopsOnly}
					<Button variant="outline" size="sm" href={`/sources/${encodeURIComponent(source.id)}/config`}>
						<SlidersHorizontalIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('sources.detail.config')}
					</Button>
				{/if}
				{#if !gitops && !gitopsOnly}
					<Tooltip.Root>
						<Tooltip.Trigger>
							{#snippet child({ props })}
								<Button
									{...props}
									variant="destructive"
									size="sm"
									disabled={usedBy.length > 0}
									onclick={requestDelete}
								>
									{#if usedBy.length > 0}
										<LockIcon class="size-3.5" aria-hidden="true" />
									{:else}
										<Trash2Icon class="size-3.5" aria-hidden="true" />
									{/if}
									{i18n.t('sources.detail.delete')}
								</Button>
							{/snippet}
						</Tooltip.Trigger>
						{#if usedBy.length > 0}
							<Tooltip.Content>
								{i18n.t('sources.detail.usedByDeleteTooltip', { n: usedBy.length })}
							</Tooltip.Content>
						{/if}
					</Tooltip.Root>
				{/if}
			</div>
		</div>

		<!-- Paths -->
		<Card.Root>
			<Card.Header class="flex flex-row items-center justify-between">
				<Card.Title class="text-sm">{i18n.t('sources.detail.pathsTitle')}</Card.Title>
				<Badge variant="secondary" class="tabular-nums">{source.paths.length}</Badge>
			</Card.Header>
			<Card.Content>
				{#if source.paths.length === 0}
					<p class="text-xs text-muted-foreground">{i18n.t('sources.detail.noPaths')}</p>
				{:else}
					<ul class="space-y-2">
						{#each source.paths as path (path)}
							{@const missing = isPathMissing(path, missingPaths)}
							<li class="flex flex-wrap items-center gap-2 rounded-xl border border-border bg-muted/20 px-3.5 py-2">
								<span class="break-all font-mono text-xs text-foreground">{path}</span>
								{#if missing}
									<Tooltip.Root>
										<Tooltip.Trigger>
											{#snippet child({ props })}
												<span
													{...props}
													class="inline-flex rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:border-amber-800 dark:bg-amber-950/50 dark:text-amber-400"
												>
													{i18n.t('sources.missing.badge')}
												</span>
											{/snippet}
										</Tooltip.Trigger>
										<Tooltip.Content>{i18n.t('sources.missing.tooltip')}</Tooltip.Content>
									</Tooltip.Root>
								{/if}
							</li>
						{/each}
					</ul>
				{/if}
			</Card.Content>
		</Card.Root>

		<!-- Optional read-only lazy tree preview -->
		{#if previewRoots.length > 0}
			<Card.Root class="overflow-hidden">
				<Card.Header>
					<Card.Title class="text-sm">{i18n.t('sources.detail.previewTitle')}</Card.Title>
				</Card.Header>
				<Card.Content class="space-y-2 p-2">
					{#if treeError}
						<div class="p-3">
							<Alert.Root variant="destructive">
								<Alert.Title>{i18n.t('sources.config.tree.errorTitle')}</Alert.Title>
								<Alert.Description>{treeError}</Alert.Description>
							</Alert.Root>
						</div>
					{/if}
					<div class="max-h-[360px] overflow-y-auto">
						<SourceTree
							nodes={previewRoots}
							children={childrenByPath}
							expanded={expandedPaths}
							loadingPath={treeLoadingPath}
							selectable={false}
							onToggle={(entry) => void togglePreview(entry)}
						/>
					</div>
				</Card.Content>
			</Card.Root>
		{/if}

		<!-- Excludes -->
		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('sources.detail.excludesTitle')}</Card.Title>
			</Card.Header>
			<Card.Content>
				{#if source.excludes.length === 0}
					<p class="text-xs text-muted-foreground">{i18n.t('sources.detail.noExcludes')}</p>
				{:else}
					<div class="flex flex-wrap gap-1.5">
						{#each source.excludes as pattern (pattern)}
							<span
								class="rounded-full border border-border bg-muted/50 px-3 py-1 font-mono text-xs"
							>
								{pattern}
							</span>
						{/each}
					</div>
				{/if}
			</Card.Content>
		</Card.Root>

		<!-- Used by -->
		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('sources.detail.usedByTitle')}</Card.Title>
			</Card.Header>
			<Card.Content>
				{#if usedBy.length === 0}
					<p class="text-xs text-muted-foreground">{i18n.t('sources.detail.unusedEmpty')}</p>
				{:else}
					<div class="divide-y divide-border overflow-hidden rounded-2xl border border-border">
						{#each usedBy as backup (backup.id)}
							<a
								href={`/backups/${encodeURIComponent(backup.id)}`}
								class="flex items-center justify-between gap-3 px-4 py-3 transition-colors hover:bg-muted/40"
							>
								<div>
									<div class="text-sm font-medium">{backup.name}</div>
									<div class="mt-0.5 font-mono text-xs text-muted-foreground">
										{source.name} → {backup.repo_name ?? ''}
									</div>
								</div>
								<ArrowUpRightIcon class="size-4 text-muted-foreground" aria-hidden="true" />
							</a>
						{/each}
					</div>
				{/if}
			</Card.Content>
		</Card.Root>

		<!-- Read-only YAML card -->
		<Card.Root class="overflow-hidden">
			<Card.Header class="flex flex-row items-center justify-between gap-2 bg-muted/40">
				<Card.Title class="text-sm">{i18n.t('sources.detail.yamlTitle')}</Card.Title>
				<Button
					size="sm"
					class="h-7 rounded-full px-3 text-[11px]"
					disabled={yamlBlockReason !== null}
					onclick={() => void copyYaml()}
				>
					<CopyIcon class="size-3" aria-hidden="true" />
					{i18n.t('sources.detail.copyYaml')}
				</Button>
			</Card.Header>
			{#if yamlBlockReason !== null}
				<div class="border-b border-amber-200 bg-amber-50/70 px-4 py-2.5 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200" role="alert">
					<div class="flex flex-wrap items-center justify-between gap-2">
						<span>
							{yamlBlockReason === 'agents_unavailable'
								? i18n.t('sources.config.yaml.blockedAgentsError')
								: i18n.t('sources.config.yaml.blockedUnknownAgent')}
						</span>
						{#if yamlBlockReason === 'agents_unavailable'}
							<Button
								type="button"
								variant="outline"
								size="xs"
								disabled={agentsRetrying}
								onclick={() => void retryLoadAgents()}
							>
								<RotateCwIcon class="size-3" aria-hidden="true" />
								{i18n.t('sources.config.tree.retry')}
							</Button>
						{/if}
					</div>
				</div>
			{/if}
			<pre
				class="max-h-[360px] overflow-auto bg-muted/20 p-4 font-mono text-xs leading-relaxed"
				aria-readonly="true"
			><code class="block min-w-max">{#each yamlLines as line, lineIndex (lineIndex)}<div>{#each tokenizeYamlLine(line) as token, tokenIndex (tokenIndex)}<span class={yamlTokenClass(token.kind)}>{token.text}</span>{/each}</div>{/each}</code></pre>
		</Card.Root>
	</div>

	<DeleteSourceDialog
		bind:open={deleteOpen}
		sourceName={source.name}
		busy={deleteBusy}
		error={deleteError}
		onConfirm={confirmDelete}
	/>
{/if}
