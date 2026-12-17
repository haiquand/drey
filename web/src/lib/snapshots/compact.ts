/**
 * VS Code style compact folders for the lazy snapshot tree.
 *
 * A directory is compacted with its child when it contains exactly one
 * subdirectory and no files. Rendering merges the chain into a single row such
 * as `home/dhq/source`, keeping the final directory path for expand/open and
 * download actions.
 */

import { joinSnapshotPath } from './paths';

export interface CompactFolderNode {
	name: string;
	path: string;
	type?: string;
	isDir?: boolean;
	is_dir?: boolean;
	[key: string]: unknown;
}

export interface CompactedTree<T> {
	nodes: T[];
	children: Record<string, T[]>;
}

export function isCompactDirectory(node: CompactFolderNode): boolean {
	if (node.type === 'dir' || node.type === 'snapshot') return true;
	return node.isDir === true || node.is_dir === true;
}

/** Returns the only child directory when a folder has one subdir and no files. */
export function unaryChildDirectory<T extends CompactFolderNode>(
	children: readonly T[] | undefined
): T | null {
	if (!children || children.length !== 1) return null;
	return isCompactDirectory(children[0]) ? children[0] : null;
}

function compactNodePath<T extends CompactFolderNode>(node: T, parentPath?: string): string {
	if (node.path) return node.path;
	return parentPath ? joinSnapshotPath(parentPath, node.name) : node.name;
}

/**
 * Compacts all loaded unary directory chains reachable from `nodes`. The
 * returned `children` map is keyed by the final compacted directory paths so
 * expanding a merged row resolves its real children.
 */
export function compactSnapshotTree<T extends CompactFolderNode>(
	nodes: readonly T[],
	childrenByPath: Record<string, T[]>
): CompactedTree<T> {
	const compactedChildren: Record<string, T[]> = {};

	function compactEntry(node: T, parentPath?: string): T {
		const initialPath = compactNodePath(node, parentPath);
		if (!isCompactDirectory(node)) {
			return initialPath === node.path ? node : { ...node, path: initialPath };
		}

		let current = node;
		let currentPath = initialPath;
		let mergedName = node.name;
		const visited = new Set<string>([currentPath]);
		let children = childrenByPath[currentPath];
		let next = unaryChildDirectory(children);

		while (next) {
			const nextPath = compactNodePath(next, currentPath);
			if (visited.has(nextPath)) break;
			visited.add(nextPath);
			mergedName = `${mergedName}/${next.name}`;
			current = next;
			currentPath = nextPath;
			children = childrenByPath[currentPath];
			next = unaryChildDirectory(children);
		}

		const merged = {
			...current,
			name: mergedName,
			path: currentPath
		} as T;

		const finalChildren = childrenByPath[currentPath];
		if (finalChildren !== undefined) {
			compactedChildren[currentPath] = finalChildren.map((child) =>
				compactEntry(child, currentPath)
			);
		}
		return merged;
	}

	return {
		nodes: nodes.map((node) => compactEntry(node)),
		children: compactedChildren
	};
}
