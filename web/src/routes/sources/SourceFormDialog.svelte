<script lang="ts">
	import { untrack } from 'svelte';
	import CheckIcon from '@lucide/svelte/icons/check';
	import XIcon from '@lucide/svelte/icons/x';
	import FileTree from '$lib/components/FileTree.svelte';
	import { canonicalTreePath, entryKey, type FileTreeEntry } from '$lib/components/file-tree';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Textarea } from '$lib/components/ui/textarea';
	import {
		buildSourcePayload,
		describeError,
		emptySourceForm,
		normalizeTreeSelection,
		selectTreePath,
		sourcePathError,
		sourceToForm,
		unselectTreePath,
		type FsTreeResponse,
		type Source,
		type SourceFormValues
	} from '$lib/sources/flow';

	interface Props {
		open?: boolean;
		mode: 'create' | 'edit';
		source?: Source | null;
		saving?: boolean;
		error?: string | null;
		browseTree?: (path?: string, includeFiles?: boolean) => Promise<FsTreeResponse>;
		onSubmit: (values: SourceFormValues) => Promise<boolean>;
	}

	let {
		open = $bindable(false),
		mode,
		source = null,
		saving = false,
		error = null,
		browseTree,
		onSubmit
	}: Props = $props();

	let name = $state('');
	let selectedPaths = $state<string[]>([]);
	let manualPath = $state('');
	let excludes = $state('');
	let managedBy = $state('');
	let localError = $state<string | null>(null);
	let lastLoadedKey = '';

	let rootNodes = $state<FileTreeEntry[]>([]);
	let browseRootPath = $state('/');
	let childrenByPath = $state<Record<string, FileTreeEntry[]>>({});
	let expandedPaths = $state<Set<string>>(new Set());
	let loadingRoot = $state(false);
	let loadingPath = $state<string | null>(null);
	let treeError = $state<string | null>(null);
	let treeTruncated = $state(false);
	let truncatedPaths = $state<Set<string>>(new Set());
	let rootRequestSeq = 0;

	function treeSelectionOptions() {
		return {
			nonCollapsiblePaths: [browseRootPath],
			incompletePaths: truncatedPaths
		};
	}

	$effect(() => {
		const key = open ? `${mode}:${source?.id ?? 'new'}` : '';
		if (!open) {
			lastLoadedKey = '';
			rootRequestSeq += 1;
			return;
		}
		if (key === lastLoadedKey) return;
		lastLoadedKey = key;
		const values = untrack(() => (source ? sourceToForm(source) : emptySourceForm()));
		name = values.name;
		manualPath = '';
		excludes = values.excludes;
		managedBy = values.managedBy;
		localError = null;
		rootNodes = [];
		browseRootPath = '/';
		childrenByPath = {};
		expandedPaths = new Set();
		treeError = null;
		treeTruncated = false;
		truncatedPaths = new Set();
		selectedPaths = normalizeTreeSelection(values.paths, childrenByPath, treeSelectionOptions());
		untrack(() => {
			void loadRoot();
		});
	});

	async function loadRoot(): Promise<void> {
		const requestSeq = ++rootRequestSeq;
		loadingRoot = true;
		treeError = null;
		try {
			const tree = await browseTree?.(undefined, true);
			if (requestSeq !== rootRequestSeq) return;
			const rootPath = canonicalTreePath(tree?.path || '/');
			const mapped = (tree?.entries ?? []).map(toEntry);
			const truncated = tree?.truncated ?? false;
			rootNodes = mapped;
			browseRootPath = rootPath;
			treeTruncated = truncated;
			truncatedPaths = new Set(truncated ? [rootPath] : []);
			childrenByPath = { [rootPath]: mapped };
			expandedPaths = new Set();
		} catch (caught) {
			if (requestSeq !== rootRequestSeq) return;
			rootNodes = [];
			treeError = describeError(caught);
		} finally {
			if (requestSeq === rootRequestSeq) loadingRoot = false;
		}
	}

	function toEntry(entry: {
		name: string;
		path: string;
		is_dir: boolean;
		has_children: boolean;
	}): FileTreeEntry {
		return {
			name: entry.name,
			path: entry.path,
			isDir: entry.is_dir,
			hasChildren: entry.has_children
		};
	}

	async function toggleDirectory(entry: FileTreeEntry): Promise<void> {
		const path = entry.path || entry.name;
		if (expandedPaths.has(path)) {
			const next = new Set(expandedPaths);
			next.delete(path);
			expandedPaths = next;
			return;
		}
		if (childrenByPath[path]) {
			expandedPaths = new Set([...expandedPaths, path]);
			return;
		}
		loadingPath = path;
		treeError = null;
		try {
			const tree = await browseTree?.(path, true);
			childrenByPath = {
				...childrenByPath,
				[path]: (tree?.entries ?? []).map(toEntry)
			};
			const canonicalPath = canonicalTreePath(path);
			const nextTruncated = new Set(truncatedPaths);
			if (tree?.truncated) {
				nextTruncated.add(canonicalPath);
			} else {
				nextTruncated.delete(canonicalPath);
			}
			truncatedPaths = nextTruncated;
			treeTruncated = nextTruncated.size > 0;
			expandedPaths = new Set([...expandedPaths, path]);
		} catch (caught) {
			treeError = describeError(caught);
		} finally {
			loadingPath = null;
		}
	}

	function toggleSelected(entry: FileTreeEntry, selected: boolean): void {
		const path = entryKey(entry);
		const options = treeSelectionOptions();
		selectedPaths = selected
			? selectTreePath(selectedPaths, path, childrenByPath, options)
			: unselectTreePath(selectedPaths, path, childrenByPath, options);
		localError = null;
	}

	function removePath(path: string): void {
		selectedPaths = unselectTreePath(
			selectedPaths,
			path,
			childrenByPath,
			treeSelectionOptions()
		);
		localError = null;
	}

	function addManualPath(): void {
		const candidate = manualPath.trim();
		if (!candidate) return;
		const validationError = sourcePathError(candidate);
		if (validationError) {
			localError = validationError;
			return;
		}
		selectedPaths = selectTreePath(
			selectedPaths,
			candidate,
			childrenByPath,
			treeSelectionOptions()
		);
		manualPath = '';
		localError = null;
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		let paths = [...selectedPaths];
		const pending = manualPath.trim();
		if (pending) {
			const validationError = sourcePathError(pending);
			if (validationError) {
				localError = validationError;
				return;
			}
			paths = selectTreePath(paths, pending, childrenByPath, treeSelectionOptions());
		}
		const candidate: SourceFormValues = { name, paths, excludes, managedBy };
		const validation = buildSourcePayload(candidate, { requireManagedBy: mode === 'edit' });
		if (!validation.ok) {
			localError = validation.error;
			return;
		}
		localError = null;
		const saved = await onSubmit(candidate);
		if (saved) open = false;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-4xl">
		<Dialog.Header>
			<Dialog.Title>{mode === 'create' ? 'Create source' : 'Edit source'}</Dialog.Title>
			<Dialog.Description>
				Name a reusable group of source paths and pick directories from the server tree. Backups bind
				to a source instead of storing raw paths.
			</Dialog.Description>
		</Dialog.Header>

		<form class="space-y-5" onsubmit={submit}>
			<div class="space-y-2">
				<Label for="source-name">
					Source name<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
				</Label>
				<Input
					id="source-name"
					name="source-name"
					bind:value={name}
					placeholder="e.g. personal-data"
					autocomplete="off"
					required
				/>
			</div>

			<div class="space-y-3">
				<div class="flex flex-wrap items-center justify-between gap-2">
					<Label>
						Selected paths<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
					</Label>
					<Badge variant="secondary">{selectedPaths.length} selected</Badge>
				</div>
				{#if selectedPaths.length === 0}
					<p class="text-xs text-slate-500 dark:text-slate-400">
						Select directories or files from the tree below, or add an absolute path manually.
					</p>
				{:else}
					<ul class="flex flex-wrap gap-2" aria-label="Selected source paths">
						{#each selectedPaths as path (path)}
							<li>
								<span class="inline-flex items-center gap-1 rounded-full border border-slate-200 bg-slate-50 py-1 pr-1 pl-3 font-mono text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200">
									{path}
									<Button
										variant="ghost"
										size="icon-xs"
										aria-label={`Remove ${path}`}
										onclick={() => removePath(path)}
									>
										<XIcon />
									</Button>
								</span>
							</li>
						{/each}
					</ul>
				{/if}

				<div class="flex flex-wrap items-end gap-2">
					<div class="min-w-64 flex-1 space-y-2">
						<Label for="source-manual-path">Add path manually</Label>
						<Input
							id="source-manual-path"
							name="source-manual-path"
							bind:value={manualPath}
							placeholder="/home/drey/documents"
							autocomplete="off"
							spellcheck={false}
							onkeydown={(event) => {
								if (event.key === 'Enter') {
									event.preventDefault();
									addManualPath();
								}
							}}
						/>
					</div>
					<Button variant="outline" onclick={addManualPath} disabled={!manualPath.trim()}>
						<CheckIcon class="size-4" />
						Add path
					</Button>
				</div>

				<div class="rounded-xl border border-slate-200 dark:border-slate-800">
					<div class="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 px-4 py-3 dark:border-slate-800">
						<div>
							<p class="text-sm font-medium">Server directory tree</p>
							<p class="text-xs text-slate-500 dark:text-slate-400">
								Loaded lazily from /api/v1/fs/tree. Expand a folder, then tick paths to include.
							</p>
						</div>
						<Button
							variant="ghost"
							size="sm"
							onclick={() => void loadRoot()}
							disabled={loadingRoot || !browseTree}
						>
							{loadingRoot ? 'Loading…' : 'Refresh tree'}
						</Button>
					</div>
					{#if treeError}
						<div class="p-4">
							<Alert.Root variant="destructive">
								<Alert.Title>Directory tree unavailable</Alert.Title>
								<Alert.Description>{treeError}</Alert.Description>
							</Alert.Root>
						</div>
					{:else if !browseTree}
						<p class="p-4 text-sm text-slate-500 dark:text-slate-400">
							Directory browsing is unavailable in this context.
						</p>
					{:else if loadingRoot}
						<p class="p-4 text-sm text-slate-500 dark:text-slate-400">Loading server tree…</p>
					{:else}
						<FileTree
							nodes={rootNodes}
							children={childrenByPath}
							expanded={expandedPaths}
							loadingPath={loadingPath}
							selectionMode
							selectedPaths={selectedPaths}
							showPath
							caption="Server directories available as source paths"
							emptyMessage="No directories were returned for the browse root."
							onToggle={toggleDirectory}
							onSelect={toggleSelected}
						/>
						{#if treeTruncated}
							<p class="border-t border-slate-200 px-4 py-2 text-xs text-amber-700 dark:border-slate-800 dark:text-amber-300">
								Some listings were truncated by the server. Use manual path entry for deeper folders.
							</p>
						{/if}
					{/if}
				</div>
			</div>

			<div class="grid gap-4 sm:grid-cols-2">
				<div class="space-y-2">
					<Label for="source-excludes">Excludes</Label>
					<Textarea
						id="source-excludes"
						name="source-excludes"
						bind:value={excludes}
						rows={4}
						spellcheck={false}
						placeholder="*.tmp&#10;/home/drey/.cache"
					/>
					<p class="text-xs text-slate-500 dark:text-slate-400">
						One restic exclude pattern per line. Bound backups inherit these excludes.
					</p>
				</div>
				<div class="space-y-2">
					<Label for="source-managed-by">Managed by</Label>
					<Input
						id="source-managed-by"
						name="source-managed-by"
						bind:value={managedBy}
						placeholder="ui (default)"
						autocomplete="off"
					/>
				</div>
			</div>

			{#if localError || error}
				<Alert.Root variant="destructive">
					<Alert.Title>Source not saved</Alert.Title>
					<Alert.Description>{localError ?? error}</Alert.Description>
				</Alert.Root>
			{/if}

			<Dialog.Footer>
				<Button type="button" variant="outline" onclick={() => (open = false)}>Cancel</Button>
				<Button type="submit" disabled={saving || !name.trim()}>
					{saving ? 'Saving…' : mode === 'create' ? 'Create source' : 'Save changes'}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
