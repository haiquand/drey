<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Checkbox } from '$lib/components/ui/checkbox';
	import { formatBytes, formatSnapshotTime } from '$lib/snapshots/paths';
	import {
		entryCanExpand,
		entryIsDirectory,
		entryKey,
		entryTypeLabel,
		flattenFileTree,
		selectionStateForPath,
		type FileTreeEntry,
		type TreeSelectionState
	} from './file-tree';

	interface Props {
		nodes: FileTreeEntry[];
		children?: Record<string, FileTreeEntry[]>;
		expanded?: Set<string>;
		loadingPath?: string | null;
		downloading?: string | null;
		selectionMode?: boolean;
		selectedPaths?: string[];
		showType?: boolean;
		showSize?: boolean;
		showModified?: boolean;
		showPath?: boolean;
		onToggle?: (entry: FileTreeEntry) => void;
		onOpen?: (entry: FileTreeEntry) => void;
		onDownload?: (entry: FileTreeEntry) => void;
		onSelect?: (entry: FileTreeEntry, selected: boolean) => void;
		emptyMessage?: string;
		caption?: string;
	}

	let {
		nodes,
		children = {},
		expanded = new Set<string>(),
		loadingPath = null,
		downloading = null,
		selectionMode = false,
		selectedPaths = [],
		showType = false,
		showSize = false,
		showModified = false,
		showPath = false,
		onToggle,
		onOpen,
		onDownload,
		onSelect,
		emptyMessage = 'This directory is empty.',
		caption = 'Expandable file tree'
	}: Props = $props();

	const rows = $derived(flattenFileTree(nodes, children, expanded));

	function rowSelectionState(path: string, directory: boolean): TreeSelectionState {
		if (!selectionMode) return 'unchecked';
		return selectionStateForPath(path, selectedPaths, directory);
	}
</script>

{#if rows.length === 0}
	<p class="p-4 text-sm text-slate-500 dark:text-slate-400">{emptyMessage}</p>
{:else}
	<div class="overflow-x-auto">
		<table class="w-full min-w-[32rem] text-left text-sm">
			<caption class="sr-only">{caption}</caption>
			<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
				<tr class="border-b border-slate-200 dark:border-slate-800">
					<th scope="col" class="py-2 pr-3 font-medium">Name</th>
					{#if showPath}
						<th scope="col" class="py-2 pr-3 font-medium">Path</th>
					{/if}
					{#if showType}
						<th scope="col" class="py-2 pr-3 font-medium">Type</th>
					{/if}
					{#if showSize}
						<th scope="col" class="py-2 pr-3 font-medium">Size</th>
					{/if}
					{#if showModified}
						<th scope="col" class="py-2 pr-3 font-medium">Modified</th>
					{/if}
					{#if onOpen || onDownload}
						<th scope="col" class="py-2 text-right font-medium">Actions</th>
					{/if}
				</tr>
			</thead>
			<tbody>
				{#each rows as row (entryKey(row.entry))}
					{@const entry = row.entry}
					{@const path = entryKey(entry)}
					{@const directory = entryIsDirectory(entry)}
					{@const expandable = entryCanExpand(entry) && Boolean(onToggle)}
					{@const isExpanded = expanded.has(path)}
					{@const selectionState = rowSelectionState(path, directory)}
					{@const selected = selectionState === 'checked'}
					{@const indeterminate = selectionState === 'indeterminate'}
					{@const isLoading = loadingPath === path}
					<tr class="border-b border-slate-100 last:border-0 dark:border-slate-800/60">
						<td class="py-2 pr-3">
							<div class="flex items-center gap-1.5" style={`padding-left: ${row.depth * 1.25}rem`}>
								{#if expandable}
									<Button
										variant="ghost"
										size="icon-xs"
										aria-label={isExpanded ? `Collapse ${entry.name}` : `Expand ${entry.name}`}
										aria-expanded={isExpanded}
										onclick={() => onToggle?.(entry)}
									>
										{#if isLoading}
											<span class="text-[10px]" aria-hidden="true">…</span>
										{:else if isExpanded}
											<ChevronDownIcon />
										{:else}
											<ChevronRightIcon />
										{/if}
									</Button>
								{:else}
									<span class="inline-block h-6 w-6" aria-hidden="true"></span>
								{/if}
								{#if selectionMode && onSelect}
									<Checkbox
										checked={selected}
										{indeterminate}
										aria-label={`Select ${entry.name}`}
										onCheckedChange={(value) =>
											onSelect(entry, indeterminate ? true : value === true)}
									/>
								{/if}
								{#if directory}
									{#if onOpen}
										<Button
											variant="link"
											size="sm"
											class="h-auto p-0 font-medium"
											onclick={() => onOpen(entry)}
										>
											{entry.name}
										</Button>
									{:else}
										<span class="flex items-center gap-1.5 font-medium">
											{#if isExpanded}
												<FolderOpenIcon class="size-4 text-indigo-500" />
											{:else}
												<FolderIcon class="size-4 text-indigo-500" />
											{/if}
											{entry.name}
										</span>
									{/if}
								{:else}
									<span class="flex items-center gap-1.5 font-mono text-xs">
										<FileIcon class="size-4 text-slate-400" />
										{entry.name}
									</span>
								{/if}
								{#if selectionMode && selected}
									<CheckIcon class="size-3.5 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
								{/if}
							</div>
						</td>
						{#if showPath}
							<td class="break-all py-2 pr-3 font-mono text-xs text-slate-500 dark:text-slate-400">
								{entry.path}
							</td>
						{/if}
						{#if showType}
							<td class="py-2 pr-3"><Badge variant="secondary">{entryTypeLabel(entry)}</Badge></td>
						{/if}
						{#if showSize}
							<td class="py-2 pr-3 text-slate-500 dark:text-slate-400">
								{directory ? '—' : formatBytes(entry.size)}
							</td>
						{/if}
						{#if showModified}
							<td class="py-2 pr-3 whitespace-nowrap text-slate-500 dark:text-slate-400">
								{formatSnapshotTime(entry.mtime)}
							</td>
						{/if}
						{#if onOpen || onDownload}
							<td class="py-2 text-right">
								<div class="flex flex-wrap justify-end gap-2">
									{#if directory && onOpen}
										<Button variant="ghost" size="sm" onclick={() => onOpen(entry)}>Open</Button>
									{/if}
									{#if onDownload}
										<Button
											variant="outline"
											size="sm"
											onclick={() => onDownload(entry)}
											disabled={downloading !== null}
										>
											<DownloadIcon class="size-3.5" />
											{downloading === path
												? 'Downloading…'
												: directory
													? 'Download .zip'
													: 'Download'}
										</Button>
									{/if}
								</div>
							</td>
						{/if}
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
{/if}
