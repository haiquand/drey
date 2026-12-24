<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import CheckCircle2Icon from '@lucide/svelte/icons/check-circle-2';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import LockIcon from '@lucide/svelte/icons/lock';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { createLatestRequestGuard } from '$lib/async/latest-request';
	import { i18n } from '$lib/i18n/index.svelte';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { createSourcesApi } from '$lib/sources/client';
	import {
		addPresetExclude,
		canLocatePath,
		cloneSourceDraft,
		describeError,
		emptySourceDraft,
		excludesToText,
		isPathMissing,
		isSourceDraftDirty,
		parseConflictBackupNames,
		resolveConflictBackupRefs,
		parseExcludeLines,
		selectTreePath,
		sourcePathErrorCode,
		sourceToCanonicalYaml,
		sourceToDraft,
		loadTreeAncestorsWithinRoot,
		treeSelectionOptions,
		unselectTreePath,
		validateSourceDraft,
		type FsTreeEntry,
		type Source,
		type SourceBackupRef,
		type SourceDraft
	} from '$lib/sources/flow';
	import {
		canonicalTreePath,
		type FileTreeEntry
	} from '$lib/components/file-tree';
	import {
		gitManagedTitle,
		isGitManaged
	} from '$lib/syncs/flow';
	import { tokenizeYamlLine, yamlTokenClass } from '$lib/backups/v3/yaml';
	import DeleteSourceDialog from './DeleteSourceDialog.svelte';
	import SourceTree from './SourceTree.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		mode: 'new' | 'config';
		sourceId?: string;
	}

	let { mode, sourceId = '' }: Props = $props();

	const api = createSourcesApi();
	const EXCLUDE_PRESETS = ['.DS_Store', 'node_modules/', '.git/', '*.tmp', '__pycache__/'];
	const loadGuard = createLatestRequestGuard();

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let notFound = $state(false);
	let saving = $state(false);
	let deleting = $state(false);
	let deleteOpen = $state(false);
	let deleteError = $state<string | null>(null);

	let sources = $state<Source[]>([]);
	let source = $state<Source | null>(null);
	let usedBy = $state<SourceBackupRef[]>([]);
	let missingPaths = $state<string[]>([]);
	let draft = $state<SourceDraft>(emptySourceDraft());
	let initial = $state<SourceDraft>(emptySourceDraft());
	let excludesText = $state('');

	let rootEntries = $state<FileTreeEntry[]>([]);
	let childrenByPath = $state<Record<string, FileTreeEntry[]>>({});
	let expandedPaths = $state<Set<string>>(new Set());
	let truncatedPaths = $state<Set<string>>(new Set());
	let rootPath = $state('/');
	let treeLoading = $state(false);
	let treeLoadingPath = $state<string | null>(null);
	let treeError = $state<string | null>(null);
	let highlightedPath = $state<string | null>(null);
	let manualPath = $state('');
	let manualPathError = $state<string | null>(null);
	let localError = $state<string | null>(null);
	let pathsTouched = $state(false);
	let saveAttempted = $state(false);

	let allowLeave = false;
	let leaveDialogOpen = $state(false);
	let pendingUrl = $state<string | null>(null);

	const gitops = $derived(mode === 'config' && source ? isGitManaged(source.managed_by) : false);
	const editable = $derived(!gitops);
	const dirty = $derived(isSourceDraftDirty(draft, initial));
	const validation = $derived(
		validateSourceDraft(draft, sources, mode === 'config' ? sourceId : null)
	);
	const canSave = $derived(validation.valid && !saving && editable);
	const yamlText = $derived(sourceToCanonicalYaml(draft));
	const yamlLines = $derived(yamlText.replace(/\n$/, '').split('\n'));
	const title = $derived(
		mode === 'new'
			? i18n.t('sources.new.title')
			: i18n.t('sources.config.title', { name: source?.name ?? '' })
	);
	const hintText = $derived(
		mode === 'new'
			? validation.hint === 'nameRequired'
				? i18n.t('sources.config.action.nameRequired')
				: validation.hint === 'nameDuplicate'
					? i18n.t('sources.config.action.nameDuplicate')
					: validation.hint === 'needPath'
						? i18n.t('sources.config.action.needPath')
						: validation.hint === 'invalidPaths'
							? i18n.t('sources.config.action.invalidPaths')
							: validation.hint === 'invalidExcludes'
								? i18n.t('sources.config.action.invalidExcludes')
								: i18n.t('sources.config.action.ready')
			: i18n.t('sources.config.action.unsaved')
	);

	beforeNavigate((navigation) => {
		if (allowLeave || !dirty) return;
		if (!navigation.to) return;
		navigation.cancel();
		pendingUrl = `${navigation.to.url.pathname}${navigation.to.url.search}${navigation.to.url.hash}`;
		leaveDialogOpen = true;
	});

	onMount(() => {
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		notFound = false;
		const { token } = loadGuard.next();
		try {
			const [allSources, backups] = await Promise.all([api.listSources(), api.listBackups()]);
			if (!loadGuard.isLatest(token)) return;
			sources = allSources;
			if (mode === 'config') {
				let loaded: Source;
				try {
					loaded = await api.getSource(sourceId);
				} catch {
					if (loadGuard.isLatest(token)) notFound = true;
					return;
				}
				if (!loadGuard.isLatest(token)) return;
				source = loaded;
				draft = sourceToDraft(loaded);
				initial = cloneSourceDraft(draft);
				pathsTouched = false;
				saveAttempted = false;
				excludesText = excludesToText(draft.excludes);
				missingPaths = [...(loaded.missing_paths ?? [])];
				usedBy = backups.filter((backup) => backup.source_id === loaded.id);
			} else {
				source = null;
				draft = emptySourceDraft();
				initial = cloneSourceDraft(draft);
				pathsTouched = false;
				saveAttempted = false;
				excludesText = '';
				missingPaths = [];
				usedBy = [];
			}
			await loadRootTree();
		} catch (caught) {
			if (loadGuard.isLatest(token)) loadError = describeError(caught);
		} finally {
			if (loadGuard.isLatest(token)) loading = false;
		}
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

	async function loadRootTree(): Promise<void> {
		treeLoading = true;
		treeError = null;
		try {
			const tree = await api.browseTree(undefined, true);
			const root = canonicalTreePath(tree.path || '/');
			const mapped = (tree.entries ?? []).map(mapEntry);
			rootEntries = mapped;
			rootPath = root;
			childrenByPath = { [root]: mapped };
			expandedPaths = new Set();
			truncatedPaths = new Set(tree.truncated ? [root] : []);
		} catch (caught) {
			treeError = describeError(caught);
			rootEntries = [];
		} finally {
			treeLoading = false;
		}
	}

	async function toggleDirectory(entry: FileTreeEntry): Promise<void> {
		const path = canonicalTreePath(entry.path || entry.name);
		if (expandedPaths.has(path)) {
			const next = new Set(expandedPaths);
			next.delete(path);
			expandedPaths = next;
			return;
		}
		if (childrenByPath[path] !== undefined) {
			expandedPaths = new Set([...expandedPaths, path]);
			return;
		}
		treeLoadingPath = path;
		treeError = null;
		try {
			const tree = await api.browseTree(path, true);
			const mapped = (tree.entries ?? []).map(mapEntry);
			childrenByPath = { ...childrenByPath, [path]: mapped };
			const nextTruncated = new Set(truncatedPaths);
			if (tree.truncated) nextTruncated.add(path);
			else nextTruncated.delete(path);
			truncatedPaths = nextTruncated;
			expandedPaths = new Set([...expandedPaths, path]);
		} catch (caught) {
			treeError = describeError(caught);
		} finally {
			treeLoadingPath = null;
		}
	}

	function handleSelect(entry: FileTreeEntry, path: string, checked: boolean): void {
		if (!editable) return;
		pathsTouched = true;
		const options = treeSelectionOptions(rootPath, truncatedPaths);
		draft.paths = checked
			? selectTreePath(draft.paths, path, childrenByPath, options)
			: unselectTreePath(draft.paths, path, childrenByPath, options);
		localError = null;
	}

	function removePath(path: string): void {
		if (!editable) return;
		pathsTouched = true;
		draft.paths = unselectTreePath(
			draft.paths,
			path,
			childrenByPath,
			treeSelectionOptions(rootPath, truncatedPaths)
		);
		localError = null;
	}

	function pathErrorText(
		code: ReturnType<typeof sourcePathErrorCode>,
		path: string | null
	): string {
		if (code === 'required') return i18n.t('sources.errors.pathRequired');
		if (code === 'control') return i18n.t('sources.errors.pathControl');
		if (code === 'absolute') return i18n.t('sources.errors.pathAbsolute', { path: path ?? '' });
		if (code === 'parent') return i18n.t('sources.errors.pathParent', { path: path ?? '' });
		return '';
	}

	function excludeErrorText(
		code: ReturnType<typeof sourcePathErrorCode>,
		pattern: string | null
	): string {
		if (code === 'control') return i18n.t('sources.errors.excludeControl');
		if (code === 'parent') {
			return i18n.t('sources.errors.excludeParent', { pattern: pattern ?? '' });
		}
		return '';
	}

	function addManualPath(): void {
		if (!editable) return;
		pathsTouched = true;
		const candidate = manualPath.trim();
		if (!candidate) return;
		const code = sourcePathErrorCode(candidate);
		if (code) {
			manualPathError = pathErrorText(code, candidate);
			return;
		}
		const canonical = canonicalTreePath(candidate);
		if (draft.paths.includes(canonical)) {
			manualPathError = i18n.t('sources.config.manual.duplicate');
			return;
		}
		draft.paths = selectTreePath(
			draft.paths,
			canonical,
			childrenByPath,
			treeSelectionOptions(rootPath, truncatedPaths)
		);
		manualPath = '';
		manualPathError = null;
	}

	function updateExcludes(value: string): void {
		if (!editable) return;
		excludesText = value;
		draft.excludes = parseExcludeLines(value);
	}

	function togglePreset(pattern: string): void {
		if (!editable) return;
		draft.excludes = addPresetExclude(draft.excludes, pattern);
		excludesText = excludesToText(draft.excludes);
	}

	async function locateInTree(path: string): Promise<void> {
		if (!editable || !canLocatePath(path, missingPaths)) return;
		const canonical = canonicalTreePath(path);
		// Only request ancestors inside the active browse root; forbidden or
		// missing ancestors are skipped individually instead of aborting locate.
		const loaded = await loadTreeAncestorsWithinRoot(canonical, rootPath, (ancestor) =>
			api.browseTree(ancestor, true)
		);
		if (Object.keys(loaded.childrenByPath).length > 0) {
			const merged = { ...childrenByPath };
			for (const [ancestor, entries] of Object.entries(loaded.childrenByPath)) {
				merged[ancestor] = entries.map(mapEntry);
			}
			childrenByPath = merged;
		}
		expandedPaths = new Set([...expandedPaths, ...loaded.expandedPaths]);
		highlightedPath = canonical;
		await tick();
		const escaped =
			typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
				? CSS.escape(canonical)
				: canonical.replace(/"/g, '\\"');
		const row = document.querySelector(`[data-tree-row="${escaped}"]`);
		row?.scrollIntoView({ behavior: 'smooth', block: 'center' });
	}

	function collapseAll(): void {
		expandedPaths = new Set();
		highlightedPath = null;
	}

	function discardChanges(): void {
		draft = cloneSourceDraft(initial);
		excludesText = excludesToText(draft.excludes);
		manualPath = '';
		manualPathError = null;
		localError = null;
	}

	function requestCancel(): void {
		const target = mode === 'new' ? '/sources' : `/sources/${encodeURIComponent(sourceId)}`;
		if (dirty) {
			pendingUrl = target;
			leaveDialogOpen = true;
			return;
		}
		allowLeave = true;
		void goto(target);
	}

	function keepEditing(): void {
		leaveDialogOpen = false;
		pendingUrl = null;
	}

	function discardAndLeave(): void {
		leaveDialogOpen = false;
		allowLeave = true;
		const target = pendingUrl;
		pendingUrl = null;
		if (target) void goto(target);
	}

	async function copyYaml(): Promise<void> {
		if (await copyTextToClipboard(yamlText)) {
			toast.success(i18n.t('sources.toast.copiedYaml'));
		} else {
			toast.error(i18n.t('sources.toast.copyFailed'));
		}
	}

	async function save(): Promise<void> {
		saveAttempted = true;
		if (!canSave) return;
		saving = true;
		localError = null;
		try {
			if (mode === 'new') {
				const created = await api.createSource({
					name: draft.name.trim(),
					paths: [...draft.paths],
					excludes: [...draft.excludes]
				});
				toast.success(i18n.t('sources.toast.created', { name: created.name }));
				allowLeave = true;
				await goto(`/sources/${encodeURIComponent(created.id)}`);
			} else {
				const updated = await api.updateSource(sourceId, {
					name: draft.name.trim(),
					paths: [...draft.paths],
					excludes: [...draft.excludes],
					managed_by: source?.managed_by ?? 'ui'
				});
				source = updated;
				missingPaths = [...(updated.missing_paths ?? missingPaths)];
				initial = cloneSourceDraft(draft);
				toast.success(i18n.t('sources.toast.saved'));
			}
		} catch (caught) {
			localError = describeError(caught);
			toast.error(localError);
		} finally {
			saving = false;
		}
	}

	async function confirmDelete(): Promise<void> {
		if (!sourceId || usedBy.length > 0) return;
		deleting = true;
		deleteError = null;
		try {
			const name = source?.name ?? draft.name;
			await api.deleteSource(sourceId);
			deleteOpen = false;
			toast.success(i18n.t('sources.toast.deleted', { name }));
			allowLeave = true;
			await goto('/sources');
		} catch (caught) {
			const message = describeError(caught);
			const names = parseConflictBackupNames(message);
			if (names.length > 0) {
				let currentBackups: SourceBackupRef[] = [];
				try {
					currentBackups = await api.listBackups();
				} catch {
					currentBackups = [];
				}
				usedBy = resolveConflictBackupRefs(names, currentBackups, sourceId);
			}
			deleteError = message;
		} finally {
			deleting = false;
		}
	}

	function openDelete(): void {
		deleteError = null;
		deleteOpen = true;
	}
</script>

{#if loading}
	<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive">
			<Alert.Title>{i18n.t('sources.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('sources.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/sources">{i18n.t('sources.detail.backToList')}</Button>
	</div>
{:else if loadError}
	<Alert.Root variant="destructive">
		<Alert.Title>{i18n.t('sources.editor.loadErrorTitle')}</Alert.Title>
		<Alert.Description>{loadError}</Alert.Description>
	</Alert.Root>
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
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('sources.new.breadcrumb')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/sources/${encodeURIComponent(sourceId)}`}
							class="text-xs"
						>
							{source?.name ?? ''}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium">
							{i18n.t('sources.detail.config')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">{title}</h1>
			{#if gitops && source}
				<Badge variant="secondary" title={gitManagedTitle(source.managed_by)}>
					<LockIcon class="size-3" aria-hidden="true" />
					{i18n.t('sources.badge.yaml')}
				</Badge>
			{/if}
		</div>

		{#if gitops}
			<div
				class="flex items-start gap-2.5 rounded-2xl border border-zinc-300 border-l-[3px] border-l-zinc-400 bg-zinc-100/80 px-5 py-3.5 text-xs text-zinc-700 dark:border-zinc-700 dark:border-l-zinc-500 dark:bg-zinc-900/60 dark:text-zinc-300"
			>
				<LockIcon class="mt-0.5 size-4 shrink-0 text-zinc-500" aria-hidden="true" />
				<span>{i18n.t('sources.config.gitopsBanner')}</span>
			</div>
		{/if}

		<div class="grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_390px]">
			<div class="min-w-0 space-y-5 pb-28">
				<!-- Basics -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('sources.config.basics.title')}</Card.Title>
					</Card.Header>
					<Card.Content>
						<div class="max-w-md space-y-1.5">
							<Label for="source-name">
								{i18n.t('sources.config.field.name')}
								<span class="text-rose-500" aria-hidden="true">*</span>
							</Label>
							<Input
								id="source-name"
								bind:value={draft.name}
								placeholder={i18n.t('sources.config.field.namePlaceholder')}
								autocomplete="off"
								disabled={!editable}
								class={cn(
									'font-mono text-xs',
									editable && validation.nameCode && 'border-rose-500'
								)}
							/>
							{#if editable}
								<div
									class={cn(
										'flex items-center gap-1 px-2 text-[11px]',
										validation.nameCode
											? 'text-rose-600 dark:text-rose-400'
											: 'text-emerald-600 dark:text-emerald-400'
									)}
								>
									{#if validation.nameCode}
										<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
										<span>
											{validation.nameCode === 'required'
												? i18n.t('sources.config.validation.nameRequired')
												: i18n.t('sources.config.validation.nameDuplicate', {
														name: draft.name.trim()
													})}
										</span>
									{:else}
										<CheckCircle2Icon class="size-3.5 shrink-0" aria-hidden="true" />
										<span>{i18n.t('sources.config.validation.nameAvailable')}</span>
									{/if}
								</div>
							{/if}
						</div>
					</Card.Content>
				</Card.Root>

				<!-- Paths picker -->
				<Card.Root class="overflow-hidden">
					<Card.Header class="flex flex-row items-center justify-between gap-3">
						<Card.Title class="text-sm">{i18n.t('sources.config.tree.title')}</Card.Title>
						<Button
							type="button"
							variant="outline"
							size="xs"
							disabled={!editable}
							onclick={collapseAll}
						>
							{i18n.t('sources.config.tree.collapseAll')}
						</Button>
					</Card.Header>
					<Card.Content class="space-y-3 p-0">
						<div class="space-y-1.5 border-b border-border bg-muted/30 px-5 py-3">
							<div class="flex items-center gap-2">
								<Input
									id="source-manual-path"
									bind:value={manualPath}
									aria-label={i18n.t('sources.config.manual.label')}
									placeholder={i18n.t('sources.config.manual.placeholder')}
									autocomplete="off"
									spellcheck={false}
									disabled={!editable}
									class="font-mono text-xs"
									onkeydown={(event) => {
										if (event.key === 'Enter') {
											event.preventDefault();
											addManualPath();
										}
									}}
								/>
								<Button
									type="button"
									variant="outline"
									disabled={!editable || !manualPath.trim()}
									onclick={addManualPath}
								>
									+ {i18n.t('sources.config.manual.add')}
								</Button>
							</div>
							{#if manualPathError}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{manualPathError}</p>
							{/if}
							{#if validation.pathsError && (mode === 'config' || pathsTouched || saveAttempted)}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
									{pathErrorText(validation.pathsErrorCode, validation.pathsErrorPath) ||
										validation.pathsError}
								</p>
							{/if}
						</div>

						{#if treeError}
							<div class="p-4">
								<Alert.Root variant="destructive">
									<Alert.Title>{i18n.t('sources.config.tree.errorTitle')}</Alert.Title>
									<Alert.Description>{treeError}</Alert.Description>
								</Alert.Root>
							</div>
						{:else if treeLoading}
							<div class="space-y-2 p-4">
								{#each Array(4) as _, index (index)}
									<div class="h-4 w-2/3 animate-pulse rounded-full bg-muted"></div>
								{/each}
							</div>
						{:else}
							<div class="max-h-[440px] overflow-y-auto p-2">
								<SourceTree
									nodes={rootEntries}
									children={childrenByPath}
									expanded={expandedPaths}
									loadingPath={treeLoadingPath}
									selectedPaths={draft.paths}
									selectable={editable}
									{highlightedPath}
									onToggle={editable ? (entry) => void toggleDirectory(entry) : undefined}
									onSelect={handleSelect}
								/>
							</div>
						{/if}
						{#if truncatedPaths.size > 0}
							<p class="border-t border-border px-5 py-2 text-[11px] text-amber-700 dark:text-amber-400">
								{i18n.t('sources.config.tree.truncated')}
							</p>
						{/if}
					</Card.Content>
				</Card.Root>

				<!-- Exclude rules -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('sources.config.excludes.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-3">
						<div class="flex flex-wrap gap-1.5">
							{#each EXCLUDE_PRESETS as pattern (pattern)}
								{@const active = draft.excludes.includes(pattern)}
								<button
									type="button"
									disabled={!editable}
									onclick={() => togglePreset(pattern)}
									class={cn(
										'rounded-full border px-3 py-1 font-mono text-[11px] transition-colors disabled:cursor-not-allowed disabled:opacity-60',
										active
											? 'border-primary bg-primary text-primary-foreground'
											: 'border-border bg-card text-muted-foreground hover:bg-muted'
									)}
								>
									+ {pattern}
								</button>
							{/each}
						</div>
						<div class="space-y-1.5">
							<Label for="source-excludes" class="text-xs">
								{i18n.t('sources.config.excludes.textareaLabel')}
							</Label>
							<Textarea
								id="source-excludes"
								value={excludesText}
								oninput={(event) => updateExcludes(event.currentTarget.value)}
								placeholder={'*.tmp\n.DS_Store\nnode_modules/'}
								rows={4}
								spellcheck={false}
								disabled={!editable}
								class="min-h-24 max-h-[360px] resize-none overflow-y-auto rounded-2xl p-3.5 font-mono text-xs leading-relaxed"
							/>
						</div>
						{#if validation.excludesError}
							<p class="text-[11px] text-rose-600 dark:text-rose-400">
								{excludeErrorText(validation.excludesErrorCode, validation.excludesErrorPattern) ||
									validation.excludesError}
							</p>
						{/if}
						<p class="text-[11px] tabular-nums text-muted-foreground">
							{i18n.t('sources.config.excludes.meta', { n: draft.excludes.length })}
						</p>
					</Card.Content>
				</Card.Root>

				<!-- Danger Zone -->
				{#if mode === 'config' && !gitops}
					<div
						class="flex flex-col gap-4 rounded-2xl border border-rose-200 bg-rose-50/40 p-5 dark:border-rose-900/60 dark:bg-rose-950/20 sm:flex-row sm:items-center sm:justify-between"
					>
						<div class="space-y-1">
							<h2 class="text-sm font-semibold text-rose-700 dark:text-rose-400">
								{i18n.t('sources.config.danger.title')}
							</h2>
							<p class="text-xs text-rose-700/80 dark:text-rose-300/80">
								{usedBy.length > 0
									? i18n.t('sources.config.danger.used', { n: usedBy.length })
									: i18n.t('sources.config.danger.safe')}
							</p>
							{#if usedBy.length > 0}
								<div class="flex flex-wrap gap-1.5 pt-1">
									{#each usedBy as backup (backup.id || `unresolved:${backup.name}`)}
										{#if backup.id}
											<a
												href={`/backups/${encodeURIComponent(backup.id)}`}
												class="rounded-full border border-rose-200 bg-card px-2 py-0.5 text-[11px] text-rose-700 dark:border-rose-800 dark:text-rose-300"
											>
												{backup.name}
											</a>
										{:else}
											<span
												class="rounded-full border border-rose-200 bg-muted/50 px-2 py-0.5 text-[11px] text-rose-700 dark:border-rose-800 dark:text-rose-300"
												title={i18n.t('sources.config.danger.unresolved')}
											>
												{backup.name}
											</span>
										{/if}
									{/each}
								</div>
							{/if}
						</div>
						<Button
							type="button"
							variant="destructive"
							class="shrink-0 rounded-full bg-rose-600 text-white hover:bg-rose-700"
							disabled={usedBy.length > 0 || deleting}
							title={usedBy.length > 0
								? i18n.t('sources.config.danger.usedTip')
								: i18n.t('sources.config.danger.delete')}
							onclick={openDelete}
						>
							<Trash2Icon class="size-3.5" aria-hidden="true" />
							{i18n.t('sources.config.danger.delete')}
						</Button>
					</div>
				{/if}

				{#if localError}
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('sources.config.errorTitle')}</Alert.Title>
						<Alert.Description>{localError}</Alert.Description>
					</Alert.Root>
				{/if}

				{#if !gitops && (mode === 'new' || dirty)}
					<div class="animate-pill-up sticky bottom-6 z-30 mx-auto max-w-[560px]">
						<div
							class="flex flex-wrap items-center justify-between gap-3 rounded-full border border-border bg-white/80 px-4 py-2.5 shadow-lg backdrop-blur-xl dark:bg-zinc-900/80"
						>
							<div class="flex min-w-0 items-center gap-2 text-xs font-medium">
								<span
									class={cn(
										'size-2 shrink-0 rounded-full',
										mode === 'new'
											? canSave
												? 'bg-emerald-500'
												: 'bg-muted-foreground/50'
											: 'animate-pulse bg-amber-500'
									)}
								></span>
								<span class="truncate">{hintText}</span>
							</div>
							<div class="flex shrink-0 items-center gap-1.5">
								{#if mode === 'new'}
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={saving}
										onclick={requestCancel}
									>
										{i18n.t('common.cancel')}
									</Button>
									<Button type="button" size="sm" disabled={!canSave} onclick={() => void save()}>
										{saving ? i18n.t('sources.config.action.saving') : i18n.t('sources.config.action.create')}
									</Button>
								{:else}
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={saving}
										onclick={discardChanges}
									>
										{i18n.t('sources.config.action.discard')}
									</Button>
									<Button type="button" size="sm" disabled={!canSave} onclick={() => void save()}>
										{saving ? i18n.t('sources.config.action.saving') : i18n.t('sources.config.action.save')}
									</Button>
								{/if}
							</div>
						</div>
					</div>
				{/if}
			</div>

			<!-- Right sticky rail -->
			<div class="min-w-0 space-y-4 xl:sticky xl:top-16">
				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="border-b border-border px-4 py-3 text-xs font-semibold tabular-nums">
						{i18n.t('sources.config.selected.title', { n: draft.paths.length })}
					</div>
					<div class="max-h-[260px] divide-y divide-border overflow-y-auto">
						{#if draft.paths.length === 0}
							<p class="p-4 text-xs leading-relaxed text-muted-foreground">
								{i18n.t('sources.config.selected.empty')}
							</p>
						{:else}
							{#each draft.paths as path (path)}
								{@const missing = isPathMissing(path, missingPaths)}
								<div class="flex items-start justify-between gap-2 px-4 py-2.5 text-xs">
									<div class="min-w-0 space-y-1">
										<button
											type="button"
											class={cn(
												'break-all text-left font-mono hover:underline',
												missing && 'text-muted-foreground'
											)}
											disabled={!editable || missing}
											title={missing
												? i18n.t('sources.missing.tooltip')
												: i18n.t('sources.config.selected.locate')}
											onclick={() => void locateInTree(path)}
										>
											{path}
										</button>
										{#if missing}
											<div>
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
											</div>
										{/if}
									</div>
									{#if editable}
										<button
											type="button"
											class="flex size-6 shrink-0 items-center justify-center rounded-full text-muted-foreground hover:bg-muted"
											aria-label={i18n.t('sources.config.selected.remove', { path })}
											onclick={() => removePath(path)}
										>
											<XIcon class="size-3.5" aria-hidden="true" />
										</button>
									{/if}
								</div>
							{/each}
						{/if}
					</div>
				</div>

				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div class="flex items-center justify-between gap-2 border-b border-border bg-muted/40 px-4 py-3">
						<span class="text-xs font-semibold">{i18n.t('sources.config.yaml.title')}</span>
						<Button type="button" size="sm" class="h-7 rounded-full px-3 text-[11px]" onclick={() => void copyYaml()}>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('sources.config.yaml.copy')}
						</Button>
					</div>
					<pre
						class="max-h-[300px] overflow-auto bg-muted/20 p-4 font-mono text-xs leading-relaxed"
						aria-readonly="true"
					><code class="block min-w-max">{#each yamlLines as line, lineIndex (lineIndex)}<div>{#each tokenizeYamlLine(line) as token, tokenIndex (tokenIndex)}<span class={yamlTokenClass(token.kind)}>{token.text}</span>{/each}</div>{/each}</code></pre>
				</div>
			</div>
		</div>
	</div>

	<DeleteSourceDialog
		bind:open={deleteOpen}
		sourceName={source?.name ?? ''}
		busy={deleting}
		error={deleteError}
		onConfirm={confirmDelete}
	/>

	<AlertDialog.Root bind:open={leaveDialogOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('sources.config.unsaved.title')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('sources.config.unsaved.description')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" onclick={keepEditing}>
					{i18n.t('sources.config.unsaved.keepEditing')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
					onclick={discardAndLeave}
				>
					{i18n.t('sources.config.unsaved.discardLeave')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>
{/if}
