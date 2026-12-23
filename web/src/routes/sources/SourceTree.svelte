<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import FileTextIcon from '@lucide/svelte/icons/file-text';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import { Checkbox } from '$lib/components/ui/checkbox';
	import { formatBytes } from '$lib/backups/v3/format';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		canonicalTreePath,
		entryCanExpand,
		entryIsDirectory,
		entryKey,
		selectionStateForPath,
		type FileTreeEntry,
		type TreeSelectionState
	} from '$lib/components/file-tree';
	import { cn } from '$lib/utils';

	interface Props {
		nodes: FileTreeEntry[];
		children?: Record<string, FileTreeEntry[]>;
		expanded?: Set<string>;
		loadingPath?: string | null;
		selectedPaths?: string[];
		selectable?: boolean;
		highlightedPath?: string | null;
		onToggle?: (entry: FileTreeEntry) => void;
		onSelect?: (entry: FileTreeEntry, path: string, checked: boolean) => void;
	}

	let {
		nodes,
		children = {},
		expanded = new Set<string>(),
		loadingPath = null,
		selectedPaths = [],
		selectable = true,
		highlightedPath = null,
		onToggle,
		onSelect
	}: Props = $props();

	interface Row {
		entry: FileTreeEntry;
		depth: number;
	}

	function flatten(entries: FileTreeEntry[], depth = 0, rows: Row[] = []): Row[] {
		for (const entry of entries) {
			rows.push({ entry, depth });
			const path = canonicalTreePath(entryKey(entry));
			if (entryIsDirectory(entry) && expanded.has(path)) {
				flatten(children[path] ?? children[entryKey(entry)] ?? [], depth + 1, rows);
			}
		}
		return rows;
	}

	const rows = $derived(flatten(nodes));

	function stateFor(path: string, directory: boolean): TreeSelectionState {
		if (!selectable) return 'unchecked';
		return selectionStateForPath(path, selectedPaths, directory);
	}

	function handleSelect(entry: FileTreeEntry, path: string, checked: boolean): void {
		onSelect?.(entry, path, checked);
	}
</script>

<div class="space-y-0.5">
	{#if rows.length === 0}
		<p class="px-4 py-6 text-center text-xs text-muted-foreground">
			{i18n.t('sources.config.tree.empty')}
		</p>
	{:else}
		{#each rows as row (canonicalTreePath(entryKey(row.entry)))}
			{@const entry = row.entry}
			{@const path = canonicalTreePath(entryKey(entry))}
			{@const directory = entryIsDirectory(entry)}
			{@const expandable = entryCanExpand(entry) && Boolean(onToggle)}
			{@const isExpanded = expanded.has(path)}
			{@const isLoading = loadingPath === path}
			{@const state = stateFor(path, directory)}
			{@const dotName = entry.name.startsWith('.')}
			<div
				data-tree-row={path}
				class={cn(
					'flex items-center justify-between gap-2 rounded-xl py-1.5 pr-3 text-xs transition-colors hover:bg-muted/60',
					directory && 'cursor-pointer',
					highlightedPath === path && 'source-locate-flash ring-1 ring-emerald-500/60'
				)}
				style={`padding-left: ${row.depth * 20 + 8}px`}
			>
				<div class="flex min-w-0 items-center gap-2">
					{#if directory && onToggle}
						<button
							type="button"
							class="flex size-5 shrink-0 items-center justify-center rounded-full text-muted-foreground hover:bg-muted"
							aria-label={isExpanded
								? i18n.t('sources.config.tree.collapse')
								: i18n.t('sources.config.tree.expand')}
							aria-expanded={isExpanded}
							onclick={(event) => {
								event.stopPropagation();
								onToggle(entry);
							}}
						>
							{#if isLoading}
								<Loader2Icon class="size-3.5 animate-spin" aria-hidden="true" />
							{:else}
								<ChevronRightIcon
									class={cn('size-3.5 transition-transform', isExpanded && 'rotate-90')}
									aria-hidden="true"
								/>
							{/if}
						</button>
					{:else}
						<span class="size-5 shrink-0" aria-hidden="true"></span>
					{/if}

					{#if selectable}
						<Checkbox
							checked={state === 'checked'}
							indeterminate={state === 'indeterminate'}
							aria-label={i18n.t('sources.config.tree.select', { name: entry.name })}
							onCheckedChange={() => handleSelect(entry, path, state !== 'checked')}
						/>
					{/if}

					<button
						type="button"
						class="flex min-w-0 items-center gap-1.5 text-left"
						onclick={() => {
							if (directory && onToggle) onToggle(entry);
							else if (selectable) handleSelect(entry, path, state !== 'checked');
						}}
					>
						{#if directory}
							<FolderIcon
								class={cn('size-4 shrink-0', dotName ? 'text-muted-foreground' : 'text-foreground')}
								aria-hidden="true"
							/>
						{:else}
							<FileTextIcon class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
						{/if}
						<span
							class={cn(
								'truncate font-mono',
								dotName
									? 'text-muted-foreground'
									: directory
										? 'font-medium text-foreground'
										: 'text-muted-foreground'
							)}
						>
							{entry.name}{directory ? '/' : ''}
						</span>
					</button>
				</div>
				<span class="shrink-0 font-mono text-[11px] tabular-nums text-muted-foreground">
					{directory ? '' : formatBytes(entry.size, i18n.locale)}
				</span>
			</div>
		{/each}
	{/if}
</div>

<style>
	.source-locate-flash {
		animation: sourceLocateFlash 1.4s ease-out;
	}

	@keyframes sourceLocateFlash {
		0% {
			background-color: rgba(16, 185, 129, 0.28);
		}
		100% {
			background-color: transparent;
		}
	}
</style>
