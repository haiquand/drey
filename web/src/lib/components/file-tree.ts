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

export type TreeSelectionState = 'checked' | 'indeterminate' | 'unchecked';

export interface TreeSelectionOptions {
	/** Paths that must never be created by auto-collapsing child selections. */
	nonCollapsiblePaths?: Iterable<string>;
	/**
	 * Directories whose child listing is incomplete/truncated. They are never
	 * auto-collapsed, and splitting a selected ancestor through them is refused
	 * so unseen children are not silently dropped.
	 */
	incompletePaths?: Iterable<string>;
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

export function canonicalTreePath(path: string): string {
	if (!path) return path;
	let canonical = path.replace(/\/+/g, '/');
	if (canonical.length > 1 && canonical.endsWith('/')) {
		canonical = canonical.replace(/\/+$/, '') || '/';
	}
	return canonical;
}

/** True when `path` is `ancestor` itself or lives below it. */
export function isPathInside(path: string, ancestor: string): boolean {
	const child = canonicalTreePath(path);
	const parent = canonicalTreePath(ancestor);
	if (child === parent) return true;
	if (parent === '/') return child.startsWith('/');
	return child.startsWith(`${parent}/`);
}

/** True when `path` lives strictly below `ancestor`. */
export function isPathStrictlyInside(path: string, ancestor: string): boolean {
	return canonicalTreePath(path) !== canonicalTreePath(ancestor) && isPathInside(path, ancestor);
}

/**
 * Resolves a path's selection state relative to the normalized selection list.
 * A selected ancestor covers the whole subtree; a selected descendant makes an
 * otherwise unselected directory indeterminate.
 */
export function selectionStateForPath(
	path: string,
	selectedPaths: readonly string[],
	directory = true
): TreeSelectionState {
	if (selectedPaths.some((selected) => isPathInside(path, selected))) return 'checked';
	if (directory && selectedPaths.some((selected) => isPathStrictlyInside(selected, path))) {
		return 'indeterminate';
	}
	return 'unchecked';
}

export function isTreePathChecked(path: string, selectedPaths: readonly string[]): boolean {
	return selectedPaths.some((selected) => isPathInside(path, selected));
}

function uniqueCanonicalPaths(paths: readonly string[]): string[] {
	const seen = new Set<string>();
	const unique: string[] = [];
	for (const path of paths) {
		if (!path) continue;
		const canonical = canonicalTreePath(path);
		if (!canonical || seen.has(canonical)) continue;
		seen.add(canonical);
		unique.push(canonical);
	}
	return unique;
}

function pruneCoveredPaths(paths: readonly string[]): string[] {
	const unique = uniqueCanonicalPaths(paths);
	return unique.filter(
		(path) =>
			!unique.some(
				(other) =>
					canonicalTreePath(other) !== canonicalTreePath(path) && isPathInside(path, other)
			)
	);
}

function incompletePathSet(options: TreeSelectionOptions): Set<string> {
	const incomplete = new Set<string>();
	for (const path of options.incompletePaths ?? []) {
		if (!path) continue;
		incomplete.add(canonicalTreePath(path));
	}
	return incomplete;
}

function entryFullySelected(
	entry: FileTreeEntry,
	selected: readonly string[],
	childrenByPath: Record<string, FileTreeEntry[]>,
	incomplete: ReadonlySet<string>
): boolean {
	const path = entryKey(entry);
	if (isTreePathChecked(path, selected)) return true;
	if (!entryIsDirectory(entry)) return false;
	if (incomplete.has(canonicalTreePath(path))) return false;
	const children = childrenByPath[path];
	if (!children || children.length === 0) return false;
	return children.every((child) =>
		entryFullySelected(child, selected, childrenByPath, incomplete)
	);
}

/**
 * Canonicalizes a source selection:
 * - descendants covered by a selected ancestor are dropped;
 * - a directory whose complete loaded child list is selected collapses back to
 *   the directory path, recursively from the deepest level up.
 */
export function normalizeTreeSelection(
	selectedPaths: readonly string[],
	childrenByPath: Record<string, FileTreeEntry[]> = {},
	options: TreeSelectionOptions = {}
): string[] {
	let selected = pruneCoveredPaths(selectedPaths);
	const directories = Object.keys(childrenByPath).sort(
		(left, right) => right.split('/').length - left.split('/').length
	);
	const nonCollapsible = new Set<string>(['/']);
	for (const path of options.nonCollapsiblePaths ?? []) {
		nonCollapsible.add(canonicalTreePath(path));
	}
	const incomplete = incompletePathSet(options);

	let changed = true;
	while (changed) {
		changed = false;
		for (const directory of directories) {
			const canonicalDirectory = canonicalTreePath(directory);
			if (nonCollapsible.has(canonicalDirectory) || incomplete.has(canonicalDirectory)) continue;
			if (isTreePathChecked(directory, selected)) continue;
			const children = childrenByPath[directory] ?? [];
			if (children.length === 0) continue;
			if (
				!children.every((child) =>
					entryFullySelected(child, selected, childrenByPath, incomplete)
				)
			) {
				continue;
			}
			selected = pruneCoveredPaths([
				...selected.filter((path) => !isPathStrictlyInside(path, directory)),
				directory
			]);
			changed = true;
		}
	}
	return pruneCoveredPaths(selected);
}

/**
 * Checks a tree node. Selecting a directory stores only that directory path and
 * drops any stacked descendants; selecting a child already covered by an
 * ancestor leaves the normalized selection unchanged.
 */
export function selectTreePath(
	selectedPaths: readonly string[],
	path: string,
	childrenByPath: Record<string, FileTreeEntry[]> = {},
	options: TreeSelectionOptions = {}
): string[] {
	const normalized = normalizeTreeSelection(selectedPaths, childrenByPath, options);
	if (isTreePathChecked(path, normalized)) return normalized;
	const remaining = normalized.filter((selected) => !isPathStrictlyInside(selected, path));
	return normalizeTreeSelection([...remaining, path], childrenByPath, options);
}

function splitSelectedDirectory(
	directory: string,
	excludedPath: string,
	childrenByPath: Record<string, FileTreeEntry[]>,
	incomplete: ReadonlySet<string>
): string[] | null {
	if (incomplete.has(canonicalTreePath(directory))) return null;
	const children = childrenByPath[directory];
	if (!children || children.length === 0) return null;
	const remaining: string[] = [];
	for (const child of children) {
		const childPath = entryKey(child);
		if (isPathInside(childPath, excludedPath)) continue;
		if (isPathStrictlyInside(excludedPath, childPath)) {
			const nested = splitSelectedDirectory(childPath, excludedPath, childrenByPath, incomplete);
			if (nested === null) return null;
			remaining.push(...nested);
		} else {
			remaining.push(childPath);
		}
	}
	return remaining;
}

/**
 * Unchecks a tree node. If a selected ancestor covered the node, the ancestor
 * is recursively split into all remaining checked sibling paths, leaving
 * ancestors indeterminate until every sibling is checked again.
 */
export function unselectTreePath(
	selectedPaths: readonly string[],
	path: string,
	childrenByPath: Record<string, FileTreeEntry[]> = {},
	options: TreeSelectionOptions = {}
): string[] {
	const normalized = normalizeTreeSelection(selectedPaths, childrenByPath, options);
	const incomplete = incompletePathSet(options);
	const next: string[] = [];
	for (const selected of normalized) {
		if (isPathInside(selected, path)) continue;
		if (isPathStrictlyInside(path, selected)) {
			const split = splitSelectedDirectory(selected, path, childrenByPath, incomplete);
			if (split === null) {
				next.push(selected);
			} else {
				next.push(...split);
			}
		} else {
			next.push(selected);
		}
	}
	return normalizeTreeSelection(next, childrenByPath, options);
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
