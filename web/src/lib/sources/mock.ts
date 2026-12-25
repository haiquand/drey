/**
 * Wave 1B module-local Mock Sources client.
 * Mirrors the frozen §2.2 contract (including `missing_paths`, `size` on files
 * and 409 delete conflicts) and the Sources Polish V3 prototype content.
 */
import {
	SourceApiError,
	type CreateSourceRequest,
	type FsTreeEntry,
	type FsTreeResponse,
	type Source,
	type SourceBackupRef,
	type SourcesApi,
	type UpdateSourceRequest
} from './flow';

const NOW = '2026-12-22T09:30:00Z';

interface VfsEntry {
	name: string;
	path: string;
	is_dir: boolean;
	size?: number;
}

const VFS: VfsEntry[] = [
	{ name: 'etc', path: '/etc', is_dir: true },
	{ name: 'drey', path: '/etc/drey', is_dir: true },
	{ name: 'config.yaml', path: '/etc/drey/config.yaml', is_dir: false, size: 4096 },
	{ name: 'repositories.yaml', path: '/etc/drey/repositories.yaml', is_dir: false, size: 2048 },
	{ name: 'mnt', path: '/mnt', is_dir: true },
	{ name: 'media', path: '/mnt/media', is_dir: true },
	{ name: 'photos', path: '/mnt/media/photos', is_dir: true },
	{ name: 'IMG_9021.RAW', path: '/mnt/media/photos/IMG_9021.RAW', is_dir: false, size: 36_176_282 },
	{ name: 'videos', path: '/mnt/media/videos', is_dir: true },
	{ name: 'clip.mp4', path: '/mnt/media/videos/clip.mp4', is_dir: false, size: 1_073_741_824 },
	{ name: 'srv', path: '/srv', is_dir: true },
	{ name: 'data', path: '/srv/data', is_dir: true },
	{ name: 'docs', path: '/srv/data/docs', is_dir: true },
	{ name: '.DS_Store', path: '/srv/data/docs/.DS_Store', is_dir: false, size: 8192 },
	{ name: 'finance', path: '/srv/data/docs/finance', is_dir: true },
	{ name: 'budget-2026.xlsx', path: '/srv/data/docs/finance/budget-2026.xlsx', is_dir: false, size: 860_160 },
	{ name: 'notes', path: '/srv/data/docs/notes', is_dir: true },
	{ name: 'meeting.md', path: '/srv/data/docs/notes/meeting.md', is_dir: false, size: 18_432 },
	{ name: 'README.md', path: '/srv/data/docs/README.md', is_dir: false, size: 8192 },
	{ name: 'draft.tmp', path: '/srv/data/docs/draft.tmp', is_dir: false, size: 262_144 },
	{ name: 'exports', path: '/srv/data/exports', is_dir: true },
	{ name: 'db-dump.sql.zst', path: '/srv/data/exports/db-dump.sql.zst', is_dir: false, size: 432_013_312 },
	{ name: 'tmp', path: '/tmp', is_dir: true },
	{ name: 'cli-demo-src', path: '/tmp/cli-demo-src', is_dir: true },
	{ name: 'demo.txt', path: '/tmp/cli-demo-src/demo.txt', is_dir: false, size: 4096 },
	{ name: 'cache.tmp', path: '/tmp/cli-demo-src/cache.tmp', is_dir: false, size: 2_097_152 },
	{ name: 'var', path: '/var', is_dir: true },
	{ name: 'log', path: '/var/log', is_dir: true },
	{ name: 'drey.log', path: '/var/log/drey.log', is_dir: false, size: 1_048_576 }
];

const VFS_BY_PATH = new Map(VFS.map((entry) => [entry.path, entry]));

function parentOf(path: string): string {
	if (path === '/') return '';
	const index = path.lastIndexOf('/');
	if (index <= 0) return '/';
	return path.slice(0, index);
}

function childrenOf(path: string, includeFiles: boolean): FsTreeEntry[] {
	const normalized = path.trim() === '' ? '/' : path.trim().replace(/\/+$/, '') || '/';
	const entries: FsTreeEntry[] = [];
	for (const entry of VFS) {
		if (parentOf(entry.path) !== normalized) continue;
		if (!includeFiles && !entry.is_dir) continue;
		const hasChildren = entry.is_dir && VFS.some((candidate) => parentOf(candidate.path) === entry.path);
		entries.push({
			name: entry.name,
			path: entry.path,
			is_dir: entry.is_dir,
			has_children: hasChildren,
			...(entry.is_dir ? {} : { size: entry.size ?? 0 })
		});
	}
	return entries.sort((left, right) => {
		if (left.is_dir !== right.is_dir) return left.is_dir ? -1 : 1;
		return left.name.localeCompare(right.name);
	});
}

function missingPaths(paths: string[]): string[] {
	return paths.filter((path) => !VFS_BY_PATH.has(path));
}

function cloneSource(source: Source, detail = false): Source {
	const paths = [...source.paths];
	const agentId = (source.agent_id ?? '').trim();
	const missing = agentId ? [] : missingPaths(paths);
	const clone: Source = {
		...source,
		paths,
		excludes: [...source.excludes],
		...(agentId ? { agent_id: agentId } : {})
	};
	if (!agentId) delete clone.agent_id;
	delete clone.missing_paths;
	if (detail && missing.length > 0) clone.missing_paths = missing;
	return clone;
}

const INITIAL_SOURCES: Source[] = [
	{
		id: 'src-core',
		name: 'Core',
		managed_by: 'ui',
		paths: ['/srv/data/docs', '/etc/drey'],
		excludes: ['.DS_Store', '*.tmp', 'node_modules/'],
		created_at: NOW,
		updated_at: NOW
	},
	{
		id: 'src-work',
		name: 'Workspaces',
		managed_by: 'ui',
		paths: ['/srv/data/docs', '/srv/missing/legacy.tar'],
		excludes: ['node_modules/', '.git/', '__pycache__/', '*.log', 'dist/'],
		created_at: NOW,
		updated_at: NOW
	},
	{
		id: 'src-cli',
		name: 'cli-demo-source',
		managed_by: 'git:infra',
		paths: ['/tmp/cli-demo-src'],
		excludes: ['*.tmp'],
		created_at: NOW,
		updated_at: NOW
	},
	{
		id: 'src-scratch',
		name: 'Scratch',
		managed_by: 'ui',
		paths: ['/srv/data/docs/notes'],
		excludes: [],
		created_at: NOW,
		updated_at: NOW
	}
];

const BACKUPS: SourceBackupRef[] = [
	{ id: 'bk-home-documents', name: 'home-documents', status: 'success', source_id: 'src-core', repo_name: 'restic-rest-server' },
	{ id: 'bk-offsite-sync', name: 'offsite-sync', status: 'success', source_id: 'src-core', repo_name: 'rclone-b2-eu' },
	{ id: 'bk-project-workspaces', name: 'project-workspaces', status: 'warning', source_id: 'src-work', repo_name: 'rclone-b2-eu' },
	{ id: 'bk-m5-backup', name: 'm5-backup', status: 'success', source_id: 'src-cli', repo_name: 'm5-managed-repo' }
];

export function createMockSourcesApi(): SourcesApi {
	let sources = INITIAL_SOURCES.map((source) => cloneSource(source));
	let counter = sources.length;

	function find(id: string): Source {
		const source = sources.find((item) => item.id === id);
		if (!source) throw new SourceApiError('Source not found.', 404);
		return source;
	}

	return {
		async listSources(): Promise<Source[]> {
			return sources.map((source) => cloneSource(source, false));
		},

		async getSource(id: string): Promise<Source> {
			return cloneSource(find(id), true);
		},

		async createSource(input: CreateSourceRequest): Promise<Source> {
			counter += 1;
			const agentId = (input.agent_id ?? '').trim();
			const created: Source = {
				id: `src-created-${counter}`,
				name: input.name ?? '',
				managed_by: input.managed_by ?? 'ui',
				paths: [...(input.paths ?? [])],
				excludes: [...(input.excludes ?? [])],
				...(agentId ? { agent_id: agentId } : {}),
				created_at: NEW_DATE(),
				updated_at: NEW_DATE()
			};
			sources = [...sources, created];
			return cloneSource(created, true);
		},

		async updateSource(id: string, input: UpdateSourceRequest): Promise<Source> {
			const existing = find(id);
			const nextAgentId =
				input.agent_id !== undefined ? input.agent_id.trim() : (existing.agent_id ?? '').trim();
			const updated: Source = {
				...existing,
				name: input.name ?? existing.name,
				paths: input.paths ? [...input.paths] : existing.paths,
				excludes: input.excludes ? [...input.excludes] : existing.excludes,
				managed_by: input.managed_by ?? existing.managed_by,
				...(nextAgentId ? { agent_id: nextAgentId } : {}),
				updated_at: NEW_DATE()
			};
			if (!nextAgentId) delete updated.agent_id;
			sources = sources.map((item) => (item.id === id ? updated : item));
			// Keep local mock backup display names in sync with source renames.
			return cloneSource(updated, true);
		},

		async deleteSource(id: string): Promise<void> {
			find(id);
			const referencing = BACKUPS.filter((backup) => backup.source_id === id);
			if (referencing.length > 0) {
				throw new SourceApiError(
					`Source is still referenced by backups: ${referencing.map((backup) => backup.name).join(', ')}`,
					409
				);
			}
			sources = sources.filter((source) => source.id !== id);
		},

		async browseTree(path?: string, includeFiles = false): Promise<FsTreeResponse> {
			const normalized = path?.trim() ? path.trim().replace(/\/+$/, '') || '/' : '/';
			const node = VFS_BY_PATH.get(normalized);
			if (normalized !== '/' && (!node || !node.is_dir)) {
				throw new SourceApiError(`Path not found on Server host: ${normalized}`, 404);
			}
			return {
				path: normalized,
				entries: childrenOf(normalized, includeFiles),
				truncated: false
			};
		},

		async browseAgentTree(
			agentId: string,
			path?: string,
			includeFiles = false
		): Promise<FsTreeResponse> {
			const normalized = path?.trim() ? path.trim().replace(/\/+$/, '') || '/' : '/';
			const node = VFS_BY_PATH.get(normalized);
			if (normalized !== '/' && (!node || !node.is_dir)) {
				throw new SourceApiError(`Path not found on Agent ${agentId}: ${normalized}`, 404);
			}
			return {
				path: normalized,
				entries: childrenOf(normalized, includeFiles),
				truncated: false
			};
		},

		async getDefaultSourceDir(): Promise<string> {
			return '/';
		},

		async listBackups(): Promise<SourceBackupRef[]> {
			return BACKUPS.map((backup) => ({ ...backup }));
		}
	};
}

function NEW_DATE(): string {
	return new Date().toISOString();
}
