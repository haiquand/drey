/**
 * Shared, flattened tree model used by the lazy-loading FileTree component in
 * both the Sources picker and the Snapshots browser.
 */

export interface FileTreeEntry {
	name: string;
	path: string;
	isDir?: boolean;
	is_dir?: boolean;
	hasChildren?: boolean;
	has_children?: boolean;
	type?: string;
	size?: number;
	mtime?: string;
}

export interface FlatFileTreeRow {
	entry: FileTreeEntry;
	depth: number;
}

export function entryIsDirectory(entry: FileTreeEntry): boolean {
	if (typeof entry.isDir === 'boolean') return entry.isDir;
	if (typeof entry.is_dir === 'boolean') return entry.is_dir;
	return entry.type === 'dir' || entry.type === 'snapshot';
}

export function entryCanExpand(entry: FileTreeEntry): boolean {
	if (!entryIsDirectory(entry)) return false;
	if (typeof entry.hasChildren === 'boolean') return entry.hasChildren;
	if (typeof entry.has_children === 'boolean') return entry.has_children;
	return true;
}

export function entryTypeLabel(entry: FileTreeEntry): string {
	if (entry.type) return entry.type;
	return entryIsDirectory(entry) ? 'dir' : 'file';
}

export function entryKey(entry: FileTreeEntry): string {
	return entry.path || entry.name;
}

export function flattenFileTree(
	nodes: FileTreeEntry[],
	children: Record<string, FileTreeEntry[]>,
	expanded: Set<string>,
	depth = 0,
	rows: FlatFileTreeRow[] = []
): FlatFileTreeRow[] {
	for (const entry of nodes) {
		rows.push({ entry, depth });
		const path = entryKey(entry);
		if (entryIsDirectory(entry) && expanded.has(path)) {
			flattenFileTree(children[path] ?? [], children, expanded, depth + 1, rows);
		}
	}
	return rows;
}
