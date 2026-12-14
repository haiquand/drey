<script lang="ts">
	import Badge from './Badge.svelte';
	import Button from './Button.svelte';
	import { formatBytes, formatSnapshotTime, isDirectoryNode } from '$lib/snapshots/paths';
	import type { TreeNode } from '$lib/snapshots/actions';

	interface Props {
		nodes: TreeNode[];
		children: Record<string, TreeNode[]>;
		expanded: Set<string>;
		loadingPath?: string | null;
		downloading?: string | null;
		onToggle: (node: TreeNode) => void;
		onOpen: (node: TreeNode) => void;
		onDownload: (node: TreeNode) => void;
	}

	let {
		nodes,
		children,
		expanded,
		loadingPath = null,
		downloading = null,
		onToggle,
		onOpen,
		onDownload
	}: Props = $props();

	interface Row {
		node: TreeNode;
		depth: number;
	}

	function flatten(list: TreeNode[], depth: number, rows: Row[]): void {
		for (const node of list) {
			rows.push({ node, depth });
			const path = node.path || node.name;
			if (isDirectoryNode(node) && expanded.has(path)) {
				flatten(children[path] ?? [], depth + 1, rows);
			}
		}
	}

	const rows = $derived.by(() => {
		const output: Row[] = [];
		flatten(nodes, 0, output);
		return output;
	});
</script>

<div class="overflow-x-auto">
	<table class="w-full min-w-[38rem] text-left text-sm">
		<caption class="sr-only">Expandable snapshot file tree</caption>
		<thead class="text-xs uppercase tracking-wide text-slate-500 dark:text-slate-400">
			<tr class="border-b border-slate-200 dark:border-slate-800">
				<th scope="col" class="py-2 pr-3 font-medium">Name</th>
				<th scope="col" class="py-2 pr-3 font-medium">Type</th>
				<th scope="col" class="py-2 pr-3 font-medium">Size</th>
				<th scope="col" class="py-2 pr-3 font-medium">Modified</th>
				<th scope="col" class="py-2 text-right font-medium">Actions</th>
			</tr>
		</thead>
		<tbody>
			{#each rows as row (row.node.path || row.node.name)}
				{@const node = row.node}
				{@const path = node.path || node.name}
				{@const directory = isDirectoryNode(node)}
				{@const isExpanded = expanded.has(path)}
				<tr class="border-b border-slate-100 last:border-0 dark:border-slate-800/60">
					<td class="py-2 pr-3">
						<div class="flex items-center gap-1" style={`padding-left: ${row.depth * 1.25}rem`}>
							{#if directory}
								<button
									type="button"
									class="flex h-6 w-6 items-center justify-center rounded text-xs text-slate-500 hover:bg-slate-100 dark:text-slate-400 dark:hover:bg-slate-800"
									aria-label={isExpanded ? `Collapse ${node.name}` : `Expand ${node.name}`}
									aria-expanded={isExpanded}
									onclick={() => onToggle(node)}
								>
									{loadingPath === path ? '…' : isExpanded ? '▾' : '▸'}
								</button>
								<button
									type="button"
									class="font-medium text-indigo-600 hover:underline dark:text-indigo-300"
									onclick={() => onOpen(node)}
								>{node.name}</button>
							{:else}
								<span class="flex items-center gap-2 font-mono text-xs"><span aria-hidden="true">·</span>{node.name}</span>
							{/if}
						</div>
					</td>
					<td class="py-2 pr-3"><Badge variant="muted">{node.type}</Badge></td>
					<td class="py-2 pr-3 text-slate-500 dark:text-slate-400">
						{directory ? '—' : formatBytes(node.size)}
					</td>
					<td class="py-2 pr-3 whitespace-nowrap text-slate-500 dark:text-slate-400">
						{formatSnapshotTime(node.mtime)}
					</td>
					<td class="py-2 text-right">
						<div class="flex flex-wrap justify-end gap-2">
							{#if directory}
								<Button variant="ghost" size="sm" onclick={() => onOpen(node)}>Open</Button>
								<Button
									variant="outline"
									size="sm"
									onclick={() => onDownload(node)}
									disabled={downloading !== null}
								>
									{downloading === path ? 'Downloading…' : 'Download .zip'}
								</Button>
							{:else}
								<Button
									variant="outline"
									size="sm"
									onclick={() => onDownload(node)}
									disabled={downloading !== null}
								>
									{downloading === path ? 'Downloading…' : 'Download'}
								</Button>
							{/if}
						</div>
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
</div>
