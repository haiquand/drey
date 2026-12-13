/**
 * Path and presentation helpers for the snapshot browser.
 *
 * The backend rejects control characters and parent-directory segments for both
 * tree traversal and file downloads, so the UI normalizes and validates every
 * path before it becomes part of a request.
 */

export interface Breadcrumb {
	label: string;
	path: string;
}

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

export class SnapshotPathError extends Error {
	constructor(message = 'Invalid snapshot path.') {
		super(message);
		this.name = 'SnapshotPathError';
	}
}

/** Canonicalizes a snapshot path: forward slashes, no duplicate or trailing separators. */
export function normalizeSnapshotPath(raw: string | null | undefined): string {
	const input = (raw ?? '').trim().replace(/\\/g, '/');
	if (CONTROL_CHARS.test(input)) throw new SnapshotPathError();
	const absolute = input.startsWith('/');
	const segments = input.split('/').filter((segment) => segment !== '' && segment !== '.');
	if (segments.includes('..')) throw new SnapshotPathError();
	if (segments.length === 0) return '/';
	const joined = segments.join('/');
	return absolute ? `/${joined}` : joined;
}

/** Joins a directory path with a child name, keeping absolute paths absolute. */
export function joinSnapshotPath(base: string, name: string): string {
	const parent = normalizeSnapshotPath(base);
	const child = normalizeSnapshotPath(name);
	if (child === '/') return parent;
	const trimmedChild = child.replace(/^\//, '');
	if (parent === '/') return `/${trimmedChild}`;
	return `${parent}/${trimmedChild}`;
}

/** Returns the parent of a snapshot path; the root is its own parent. */
export function parentSnapshotPath(path: string): string {
	const normalized = normalizeSnapshotPath(path);
	if (normalized === '/') return '/';
	const index = normalized.lastIndexOf('/');
	if (index <= 0) return '/';
	return normalized.slice(0, index);
}

/** Builds clickable breadcrumbs from the snapshot root down to `path`. */
export function snapshotBreadcrumbs(path: string): Breadcrumb[] {
	const normalized = normalizeSnapshotPath(path);
	const crumbs: Breadcrumb[] = [{ label: 'Snapshot root', path: '/' }];
	if (normalized === '/') return crumbs;
	const absolute = normalized.startsWith('/');
	let current = '';
	for (const segment of normalized.split('/').filter(Boolean)) {
		current = current ? `${current}/${segment}` : absolute ? `/${segment}` : segment;
		crumbs.push({ label: segment, path: current });
	}
	return crumbs;
}

/** restic reports directories as `dir` and the tree root as `snapshot`. */
export function isDirectoryNode(node: { type: string }): boolean {
	return node.type === 'dir' || node.type === 'snapshot';
}

function normalizeOrSelf(path: string): string {
	try {
		return normalizeSnapshotPath(path);
	} catch {
		return path;
	}
}

/**
 * `restic ls <dir>` echoes the listed directory as its first node. Drop that
 * self-directory so drilling into a folder does not render a link back to the
 * folder we are already in.
 */
export function filterTreeNodes<T extends { path: string }>(nodes: T[], currentPath: string): T[] {
	const current = normalizeOrSelf(currentPath);
	return nodes.filter((node) => normalizeOrSelf(node.path) !== current);
}

const UNSAFE_FILENAME_CHARS = /["\\/\u0000-\u001f\u007f]/g;

/** Derives a safe download filename from a snapshot path (mirrors the backend). */
export function filenameFromPath(path: string, fallback = 'download'): string {
	const normalized = (path ?? '').replace(/\\/g, '/');
	const base = normalized.slice(normalized.lastIndexOf('/') + 1);
	const name = base.replace(UNSAFE_FILENAME_CHARS, '').trim();
	if (!name || name === '.' || name === '..') return fallback;
	return name;
}

/** Prefers the server-provided attachment filename, then the requested path. */
export function downloadFilename(path: string, contentDisposition?: string | null): string {
	if (contentDisposition) {
		const match = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(contentDisposition);
		const raw = match?.[1]?.trim() ?? '';
		if (raw) {
			let decoded = raw;
			try {
				decoded = decodeURIComponent(raw);
			} catch {
				decoded = raw;
			}
			return filenameFromPath(decoded, filenameFromPath(path));
		}
	}
	return filenameFromPath(path);
}

/** Short display id: restic snapshot ids are long hex strings. */
export function shortSnapshotId(snapshot: { id: string; short_id?: string }): string {
	if (snapshot.short_id) return snapshot.short_id;
	return snapshot.id.length > 12 ? snapshot.id.slice(0, 8) : snapshot.id;
}

export function formatBytes(size?: number | null): string {
	if (size === undefined || size === null || Number.isNaN(size)) return '—';
	if (size < 1024) return `${size} B`;
	const units = ['KiB', 'MiB', 'GiB', 'TiB'];
	let value = size / 1024;
	let unit = 0;
	while (value >= 1024 && unit < units.length - 1) {
		value /= 1024;
		unit += 1;
	}
	return `${value.toFixed(value >= 10 ? 0 : 1)} ${units[unit]}`;
}

export function formatSnapshotTime(value?: string | null): string {
	if (!value) return '—';
	const date = new Date(value);
	if (Number.isNaN(date.getTime())) return value;
	return date.toLocaleString(undefined, {
		year: 'numeric',
		month: 'short',
		day: '2-digit',
		hour: '2-digit',
		minute: '2-digit'
	});
}
