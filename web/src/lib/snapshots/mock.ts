/**
 * Wave 1B module-local Mock Snapshots client.
 *
 * Mirrors the frozen §2.2 contract and the final visual prototype content so
 * the UI can be built and verified while Wave 1A implements the backend.
 * Wave 2 swaps this factory for the real OpenAPI client.
 */
import {
	DEFAULT_SNAPSHOT_PAGE_LIMIT,
	SnapshotApiError,
	filterSnapshotItems,
	mapSnapshotListPage,
	resolveSnapshotMetadata,
	sortSnapshotsNewestFirst,
	totalSnapshotPages,
	type OfflineRepo,
	type SnapshotBackupOption,
	type SnapshotListItem,
	type SnapshotListPage,
	type SnapshotListQuery,
	type SnapshotRepoOption,
	type SnapshotRunLog,
	type SnapshotRunSummary,
	type SnapshotTreeNode,
	type SnapshotTreeResponse,
	type SnapshotUnlockResult,
	type SnapshotsApi
} from './flow';

const REPOSITORIES: SnapshotRepoOption[] = [
	{ id: 'repo-restic-rest', name: 'restic-rest-server', last_status: 'healthy' },
	{ id: 'repo-rclone-b2', name: 'rclone-b2-eu', last_status: 'healthy' },
	{ id: 'repo-local-usb', name: 'local-usb-vault', last_status: 'unreachable' },
	{ id: 'repo-sftp-nas', name: 'sftp-nas-mirror', last_status: 'healthy' }
];

const REPO_NAMES = new Map(REPOSITORIES.map((repo) => [repo.id, repo.name]));

const BACKUPS: SnapshotBackupOption[] = [
	{ id: 'bk-home-documents', name: 'home-documents', source_name: 'Core' },
	{ id: 'bk-project-workspaces', name: 'project-workspaces', source_name: 'Workspaces' },
	{ id: 'bk-m5-backup', name: 'm5-backup', source_name: 'm5-source' },
	{ id: 'bk-media-library', name: 'media-library', source_name: 'Media' },
	{ id: 'bk-system-configs', name: 'system-configs', source_name: 'System' }
];

const TIME_22_1756 = '2026-12-22T09:56:00Z';
const TIME_22_1734 = '2026-12-22T09:34:00Z';
const TIME_22_1600 = '2026-12-22T08:00:00Z';
const TIME_22_1400 = '2026-12-22T06:00:00Z';
const TIME_22_1100 = '2026-12-22T03:00:00Z';
const TIME_22_1004 = '2026-12-22T02:04:00Z';
const TIME_22_1000 = '2026-12-22T02:00:00Z';
const TIME_22_0600 = '2026-12-21T22:00:00Z';

function makeSnapshot(
	overrides: Partial<SnapshotListItem> & Pick<SnapshotListItem, 'id' | 'repo_id' | 'time'>
): SnapshotListItem {
	const repoName = REPO_NAMES.get(overrides.repo_id) ?? overrides.repo_name ?? '';
	return {
		short_id: overrides.id.slice(0, 8),
		repo_name: repoName,
		backup_id: '',
		backup_name: '',
		source_name: '',
		retention_summary: '',
		run_id: '',
		origin: 'drey',
		tags: [],
		files: 0,
		size_bytes: 0,
		added: 0,
		modified: 0,
		deleted: 0,
		...overrides
	};
}

const PROTOTYPE_SNAPSHOTS: SnapshotListItem[] = [
	makeSnapshot({
		id: 'a8f3c21e9b7d4f10',
		repo_id: 'repo-restic-rest',
		backup_id: 'bk-home-documents',
		backup_name: 'home-documents',
		source_name: 'Core',
		retention_summary: '7d · 4w · 2m',
		run_id: 'run-a8f3c21e',
		tags: ['docs', 'core'],
		time: TIME_22_1756,
		files: 14208,
		size_bytes: 45_965_928_448,
		added: 14,
		modified: 3,
		deleted: 1
	}),
	makeSnapshot({
		id: 'b4e91d02c5a7e811',
		repo_id: 'repo-rclone-b2',
		backup_id: 'bk-project-workspaces',
		backup_name: 'project-workspaces',
		source_name: 'Workspaces',
		retention_summary: '24h · 7d',
		run_id: 'run-b4e91d02',
		tags: ['code'],
		time: TIME_22_1734,
		files: 12410,
		size_bytes: 6_871_947_674,
		added: 24,
		modified: 67,
		deleted: 5
	}),
	makeSnapshot({
		id: 'f29e0b4c7d1a6e33',
		repo_id: 'repo-sftp-nas',
		origin: 'external',
		tags: ['cli-manual'],
		time: TIME_22_1600,
		files: 3124,
		size_bytes: 1_932_735_283,
		added: 4,
		modified: 9,
		deleted: 0
	}),
	makeSnapshot({
		id: '7b1e402a9c3d5f77',
		repo_id: 'repo-restic-rest',
		backup_id: 'bk-home-documents',
		backup_name: 'home-documents',
		source_name: 'Core',
		retention_summary: '7d · 4w · 2m',
		run_id: 'run-7b1e402a',
		tags: ['docs', 'core'],
		time: TIME_22_1400,
		files: 14195,
		size_bytes: 45_858_517_811,
		added: 9,
		modified: 5
	}),
	makeSnapshot({
		id: '8f1d4a9046b2c119',
		repo_id: 'repo-rclone-b2',
		backup_id: 'bk-m5-backup',
		backup_name: 'm5-backup',
		source_name: 'm5-source',
		retention_summary: 'Keep last 3',
		run_id: 'run-8f1d4a90',
		tags: ['m5', 'manual'],
		time: TIME_22_1100,
		files: 9412,
		size_bytes: 19_757_453_394,
		added: 11,
		modified: 2
	}),
	makeSnapshot({
		id: '9e02a5f1c8d4e007',
		repo_id: 'repo-local-usb',
		backup_id: 'bk-media-library',
		backup_name: 'media-library',
		source_name: 'Media',
		retention_summary: '7d · 4w · 6m',
		run_id: 'run-9e02a5f1',
		tags: ['media', 'raw'],
		time: TIME_22_1004,
		files: 44820,
		size_bytes: 341_678_879_539,
		added: 186,
		modified: 12,
		deleted: 2
	}),
	makeSnapshot({
		id: 'c41d7e8ab0c2d451',
		repo_id: 'repo-sftp-nas',
		backup_id: 'bk-system-configs',
		backup_name: 'system-configs',
		source_name: 'System',
		retention_summary: '14d · 3m',
		run_id: 'run-c41d7e8a',
		tags: ['infra'],
		time: TIME_22_1000,
		files: 3120,
		size_bytes: 1_932_735_283,
		added: 2,
		modified: 4
	}),
	makeSnapshot({
		id: 'd3a91c04f6e7b822',
		repo_id: 'repo-restic-rest',
		backup_id: 'bk-home-documents',
		backup_name: 'home-documents',
		source_name: 'Core',
		retention_summary: '7d · 4w · 2m',
		run_id: 'run-d3a91c04',
		tags: ['docs', 'core'],
		time: TIME_22_0600,
		files: 14186,
		size_bytes: 45_751_048_192,
		added: 22,
		modified: 11,
		deleted: 3
	}),
	makeSnapshot({
		id: '5e8b21f0a7c3d4e9',
		repo_id: 'repo-rclone-b2',
		backup_id: 'bk-project-workspaces',
		backup_name: 'project-workspaces',
		source_name: 'Workspaces',
		retention_summary: '24h · 7d',
		run_id: 'run-5e8b21f0',
		tags: ['code'],
		time: '2026-12-21T18:00:00Z',
		files: 12391,
		size_bytes: 6_764_548_096,
		added: 15,
		modified: 41,
		deleted: 2
	}),
	makeSnapshot({
		id: '3c9a2e11d2f8b640',
		repo_id: 'repo-rclone-b2',
		backup_id: 'bk-m5-backup',
		backup_name: 'm5-backup',
		source_name: 'm5-source',
		retention_summary: 'Keep last 3',
		run_id: 'run-3c9a2e11',
		tags: ['m5', 'manual'],
		time: '2026-12-21T03:00:00Z',
		files: 9401,
		size_bytes: 19_327_352_832,
		added: 8,
		modified: 4,
		deleted: 1
	}),
	makeSnapshot({
		id: '2a7f90c35b4d1e26',
		repo_id: 'repo-local-usb',
		backup_id: 'bk-media-library',
		backup_name: 'media-library',
		source_name: 'Media',
		retention_summary: '7d · 4w · 6m',
		run_id: 'run-2a7f90c3',
		tags: ['media', 'raw'],
		time: '2026-12-21T02:03:00Z',
		files: 44636,
		size_bytes: 340_140_546_048,
		added: 94,
		modified: 6
	}),
	makeSnapshot({
		id: 'e14b6d7280a9c3f4',
		repo_id: 'repo-sftp-nas',
		backup_id: 'bk-system-configs',
		backup_name: 'system-configs',
		source_name: 'System',
		retention_summary: '14d · 3m',
		run_id: 'run-e14b6d72',
		tags: ['infra'],
		time: '2026-12-21T02:00:00Z',
		files: 3118,
		size_bytes: 1_932_735_283,
		added: 1,
		modified: 3
	}),
	makeSnapshot({
		id: '1f6c8a2940d7e5b8',
		repo_id: 'repo-restic-rest',
		backup_id: 'bk-home-documents',
		backup_name: 'home-documents',
		source_name: 'Core',
		retention_summary: '7d · 4w · 2m',
		run_id: 'run-1f6c8a29',
		tags: ['docs', 'core'],
		time: '2026-12-20T10:00:00Z',
		files: 14161,
		size_bytes: 45_536_296_960,
		added: 31,
		modified: 14,
		deleted: 2
	}),
	makeSnapshot({
		id: '6d0e3b5512c8f7a3',
		repo_id: 'repo-rclone-b2',
		backup_id: 'bk-m5-backup',
		backup_name: 'm5-backup',
		source_name: 'm5-source',
		retention_summary: 'Keep last 3',
		run_id: 'run-6d0e3b55',
		tags: ['m5', 'manual'],
		time: '2026-12-20T03:00:00Z',
		files: 9394,
		size_bytes: 19_112_345_600,
		added: 5,
		modified: 1
	}),
	makeSnapshot({
		id: '4b91e7a06f2c3d58',
		repo_id: 'repo-local-usb',
		backup_id: 'bk-media-library',
		backup_name: 'media-library',
		source_name: 'Media',
		retention_summary: '7d · 4w · 6m',
		run_id: 'run-4b91e7a0',
		tags: ['media', 'raw'],
		time: '2026-12-18T02:04:00Z',
		files: 44542,
		size_bytes: 339_302_465_536,
		added: 210,
		modified: 8,
		deleted: 5
	})
];

// Additional older snapshots keep the list pagination exercisable with the
// contract's default 20-item limit while reusing the same prototype resources.
const OLDER_SNAPSHOTS: SnapshotListItem[] = Array.from({ length: 9 }, (_, index) => {
	const day = 16 - index;
	const iso = `2026-12-${String(day).padStart(2, '0')}T03:00:00Z`;
	const rotation = index % 3;
	if (rotation === 0) {
		return makeSnapshot({
			id: `o${index}1a2b3c4d5e6f70`,
			short_id: `o${index}1a2b3c4`,
			repo_id: 'repo-restic-rest',
			backup_id: 'bk-home-documents',
			backup_name: 'home-documents',
			source_name: 'Core',
			retention_summary: '7d · 4w · 2m',
			run_id: `run-older-doc-${index}`,
			tags: ['docs', 'core'],
			time: iso,
			files: 14000 + index,
			size_bytes: 45_000_000_000 - index * 52_428_800,
			added: 6 + index,
			modified: 2,
			deleted: index % 4 === 0 ? 1 : 0
		});
	}
	if (rotation === 1) {
		return makeSnapshot({
			id: `o${index}2b3c4d5e6f7a80`,
			short_id: `o${index}2b3c4d5`,
			repo_id: 'repo-rclone-b2',
			backup_id: 'bk-m5-backup',
			backup_name: 'm5-backup',
			source_name: 'm5-source',
			retention_summary: 'Keep last 3',
			run_id: `run-older-m5-${index}`,
			tags: ['m5', 'manual'],
			time: iso,
			files: 9300 + index,
			size_bytes: 18_800_000_000 - index * 41_943_040,
			added: 4 + index,
			modified: 1
		});
	}
	return makeSnapshot({
		id: `o${index}3c4d5e6f7a8b90`,
		short_id: `o${index}3c4d5e6`,
		repo_id: 'repo-sftp-nas',
		backup_id: 'bk-system-configs',
		backup_name: 'system-configs',
		source_name: 'System',
		retention_summary: '14d · 3m',
		run_id: `run-older-sys-${index}`,
		tags: ['infra'],
		time: iso,
		files: 3100 + index,
		size_bytes: 1_932_735_283,
		added: 1,
		modified: 2
	});
});

const SNAPSHOTS = sortSnapshotsNewestFirst([...PROTOTYPE_SNAPSHOTS, ...OLDER_SNAPSHOTS]);

const OFFLINE_REPOS: OfflineRepo[] = [
	{
		repo_id: 'repo-local-usb',
		repo_name: 'local-usb-vault',
		error: 'Error: repository /mnt/usb-vault is offline or not mounted'
	}
];

const MTIME = '2026-12-22T09:56:00Z';

function dir(name: string, path: string): SnapshotTreeNode {
	return { name, path, type: 'dir', mtime: MTIME };
}

function file(name: string, path: string, size: number, mtime = MTIME): SnapshotTreeNode {
	return { name, path, type: 'file', size, mtime };
}

const TREE: Record<string, SnapshotTreeNode[]> = {
	'/': [dir('etc', '/etc'), dir('mnt', '/mnt'), dir('srv', '/srv'), dir('tmp', '/tmp'), dir('var', '/var')],
	'/etc': [dir('drey', '/etc/drey')],
	'/etc/drey': [file('config.yaml', '/etc/drey/config.yaml', 4096), file('repositories.yaml', '/etc/drey/repositories.yaml', 2048)],
	'/mnt': [dir('media', '/mnt/media')],
	'/mnt/media': [dir('photos', '/mnt/media/photos'), dir('videos', '/mnt/media/videos')],
	'/mnt/media/photos': [dir('kyoto-2026', '/mnt/media/photos/kyoto-2026'), file('IMG_9021.RAW', '/mnt/media/photos/IMG_9021.RAW', 36_176_282)],
	'/mnt/media/photos/kyoto-2026': [
		file('DSC04812.ARW', '/mnt/media/photos/kyoto-2026/DSC04812.ARW', 50_540_691),
		file('DSC04819.ARW', '/mnt/media/photos/kyoto-2026/DSC04819.ARW', 54_106_522)
	],
	'/mnt/media/videos': [file('drone-4k-cut.mp4', '/mnt/media/videos/drone-4k-cut.mp4', 3_006_477_107)],
	'/srv': [dir('data', '/srv/data')],
	'/srv/data': [
		dir('docs', '/srv/data/docs'),
		dir('exports', '/srv/data/exports'),
		file('.DS_Store', '/srv/data/.DS_Store', 8192),
		file('README.md', '/srv/data/README.md', 4915),
		file('draft.tmp', '/srv/data/draft.tmp', 262_144),
		file('recovery-codes.enc', '/srv/data/recovery-codes.enc', 16_384)
	],
	'/srv/data/docs': [
		dir('finance', '/srv/data/docs/finance'),
		dir('notes', '/srv/data/docs/notes'),
		file('README.md', '/srv/data/docs/README.md', 8192),
		file('handbook.md', '/srv/data/docs/handbook.md', 32_768)
	],
	'/srv/data/docs/finance': [
		dir('invoices', '/srv/data/docs/finance/invoices'),
		file('budget-2026.xlsx', '/srv/data/docs/finance/budget-2026.xlsx', 860_160),
		file('tax-2026.pdf', '/srv/data/docs/finance/tax-2026.pdf', 2_516_582)
	],
	'/srv/data/docs/finance/invoices': [
		file('INV-2026-1201.pdf', '/srv/data/docs/finance/invoices/INV-2026-1201.pdf', 1_887_437),
		file('INV-2026-1115.pdf', '/srv/data/docs/finance/invoices/INV-2026-1115.pdf', 2_202_010),
		file('receipts-q4.csv', '/srv/data/docs/finance/invoices/receipts-q4.csv', 421_888)
	],
	'/srv/data/docs/notes': [
		file('drey-design-spec.md', '/srv/data/docs/notes/drey-design-spec.md', 24_576),
		file('homelab-runbook.md', '/srv/data/docs/notes/homelab-runbook.md', 12_288)
	],
	'/srv/data/exports': [file('db-dump-2026-12-22.sql.zst', '/srv/data/exports/db-dump-2026-12-22.sql.zst', 432_013_312)],
	'/tmp': [dir('cli-demo-src', '/tmp/cli-demo-src')],
	'/tmp/cli-demo-src': [file('demo.txt', '/tmp/cli-demo-src/demo.txt', 4096), file('cache.tmp', '/tmp/cli-demo-src/cache.tmp', 2_097_152)],
	'/var': [dir('log', '/var/log')],
	'/var/log': [file('drey.log', '/var/log/drey.log', 1_048_576)]
};

function cloneNode(node: SnapshotTreeNode): SnapshotTreeNode {
	return { ...node };
}

function buildRunLog(snapshot: SnapshotListItem): string {
	if (!snapshot.run_id) return '';
	const lines = [
		`[${snapshot.time}] Starting restic backup for "${snapshot.backup_name}"`,
		`repository:   ${snapshot.repo_name}`,
		`source:       ${snapshot.source_name || 'external'}`,
		`tags:         [${snapshot.tags.join(', ')}]`,
		`parent:       using previous snapshot (deduplication active)`,
		``,
		`Files:        ${snapshot.added} new, ${snapshot.modified} changed, ${Math.max(
			0,
			snapshot.files - snapshot.added - snapshot.modified
		)} unmodified`,
		`Data added:   ${snapshot.size_bytes} bytes logical snapshot size`,
		`snapshot ${snapshot.short_id} saved — exit status 0`
	];
	return lines.join('\n');
}

export function createMockSnapshotsApi(): SnapshotsApi {
	const resolvedOffline = new Set<string>();
	let restoreCounter = 0;

	async function listSnapshots(query: SnapshotListQuery = {}): Promise<SnapshotListPage> {
		const page = Math.max(1, Math.trunc(query.page ?? 1));
		const limit = Math.max(
			1,
			Math.min(100, Math.trunc(query.limit ?? DEFAULT_SNAPSHOT_PAGE_LIMIT))
		);
		const filtered = filterSnapshotItems(SNAPSHOTS, {
			repo_id: query.repo_id,
			backup_id: query.backup_id
		});
		const totalPages = totalSnapshotPages(filtered.length, limit);
		const current = Math.min(page, totalPages);
		const offset = (current - 1) * limit;
		const items = filtered.slice(offset, offset + limit).map((item) => ({ ...item, tags: [...item.tags] }));
		const offline = OFFLINE_REPOS.filter(
			(repo) => !query.repo_id || repo.repo_id === query.repo_id
		).map((repo) => ({ ...repo }));
		return mapSnapshotListPage({
			items,
			total: filtered.length,
			page: current,
			limit,
			offline_repos: offline
		});
	}

	const api: SnapshotsApi = {
		async listRepositories(): Promise<SnapshotRepoOption[]> {
			return REPOSITORIES.map((repo) => ({ ...repo }));
		},

		async listBackups(): Promise<SnapshotBackupOption[]> {
			return BACKUPS.map((backup) => ({ ...backup }));
		},

		listSnapshots,

		async resolveSnapshot(repoId: string, snapshotId: string) {
			return resolveSnapshotMetadata({ listSnapshots }, repoId, snapshotId);
		},

		async listSnapshotTree(
			repoId: string,
			snapshotId: string,
			path: string
		): Promise<SnapshotTreeResponse> {
			const known = SNAPSHOTS.some(
				(item) => item.repo_id === repoId && (item.id === snapshotId || item.short_id === snapshotId)
			);
			if (!known) throw new SnapshotApiError('Snapshot not found.', 404);
			const offline = OFFLINE_REPOS.find((repo) => repo.repo_id === repoId);
			if (offline && !resolvedOffline.has(repoId)) {
				resolvedOffline.add(repoId);
				throw new SnapshotApiError(offline.error, 503);
			}
			const normalized = path.trim() === '' ? '/' : path.trim().replace(/\/+$/, '') || '/';
			const nodes = TREE[normalized];
			if (!nodes) {
				if (normalized.startsWith('/')) return { path: normalized, nodes: [] };
				throw new SnapshotApiError('Invalid snapshot path.', 400);
			}
			return { path: normalized, nodes: nodes.map(cloneNode) };
		},

		async getRunLog(runId: string): Promise<SnapshotRunLog> {
			const snapshot = SNAPSHOTS.find((item) => item.run_id && item.run_id === runId);
			if (!snapshot) {
				return { run_id: runId, available: false, content: '', size_bytes: 0 };
			}
			const content = buildRunLog(snapshot);
			return {
				run_id: runId,
				available: content.trim() !== '',
				content,
				size_bytes: content.length
			};
		},

		async startRestore(
			repoId: string,
			body: { snapshot_id: string; target: string }
		): Promise<SnapshotRunSummary> {
			if (!body.snapshot_id.trim()) throw new SnapshotApiError('Choose a snapshot to restore.', 400);
			if (!body.target.trim().startsWith('/')) {
				throw new SnapshotApiError('The target path must be absolute (start with "/").', 400);
			}
			restoreCounter += 1;
			return {
				id: `run-restore-${restoreCounter}`,
				repo_id: repoId,
				status: 'running',
				operation: 'restore',
				started_at: new Date().toISOString(),
				cancelable: true
			};
		},

		async unlockRepository(_repoId: string, _removeAll = false): Promise<SnapshotUnlockResult> {
			return { status: 'ok', exit_code: 0, output: '0 stale locks removed' };
		}
	};

	return api;
}
