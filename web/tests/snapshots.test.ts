import { describe, expect, it, vi } from 'vitest';
// @ts-expect-error node builtins are available in the vitest runtime
import { existsSync } from 'node:fs';
// @ts-expect-error node builtins are available in the vitest runtime
import { fileURLToPath } from 'node:url';
import restoreDialogSource from '../src/routes/snapshots/RestoreDialog.svelte?raw';
import snapshotsPageSource from '../src/routes/snapshots/+page.svelte?raw';
import snapshotDetailSource from '../src/routes/snapshots/[repoId]/[snapId]/+page.svelte?raw';
import {
	downloadFilename,
	filenameFromPath,
	filterTreeNodes,
	formatBytes,
	formatSnapshotTime,
	isDirectoryNode,
	joinSnapshotPath,
	normalizeSnapshotPath,
	parentSnapshotPath,
	shortSnapshotId,
	SnapshotPathError,
	snapshotBreadcrumbs
} from '../src/lib/snapshots/paths';
import {
	buildSnapshotFileUrl,
	downloadSnapshotFile,
	problemDetail,
	SnapshotDownloadError,
	triggerAnchorDownload,
	type DownloadDeps
} from '../src/lib/snapshots/download';
import {
	apiErrorMessage,
	beginSnapshotDownload,
	clampSnapshotPage,
	describeError,
	filterSnapshotItems,
	finishSnapshotDownload,
	formatSnapshotChangeCounts,
	isExternalSnapshot,
	isSnapshotTreeDirectory,
	mapSnapshotListItem,
	mapSnapshotListPage,
	planRestore,
	restoreErrorFeedback,
	SnapshotApiError,
	resolveSnapshotMetadata,
	resolveSnapshotRunLogMessage,
	restoreFeedback,
	restorePlanErrorCode,
	sanitizeRestoreDetail,
	restoreTargetError,
	restoreTargetErrorCode,
	snapshotBackupConfigHref,
	snapshotMappingLabel,
	snapshotPageSummary,
	snapshotRetentionVisible,
	sortSnapshotTreeNodes,
	sortSnapshotsNewestFirst,
	totalSnapshotPages,
	unlockFeedback,
	type SnapshotListItem,
	type SnapshotsApi
} from '../src/lib/snapshots/flow';
import { createSnapshotsApi } from '../src/lib/snapshots/client';
import { createMockSnapshotsApi } from '../src/lib/snapshots/mock';

const FILE = '/srv/data/docs/README.md';
const TARGET = { repoID: 'repo 1', snapID: 'abc123', path: FILE };

function snapshotItem(overrides: Partial<SnapshotListItem> = {}): SnapshotListItem {
	return {
		id: 'a8f3c21e9b7d4f10',
		short_id: 'a8f3c21e',
		repo_id: 'repo-restic-rest',
		repo_name: 'restic-rest-server',
		backup_id: 'bk-home-documents',
		backup_name: 'home-documents',
		source_name: 'Core',
		retention_summary: '7d · 4w · 2m',
		run_id: 'run-a8f3c21e',
		origin: 'drey',
		tags: ['docs'],
		time: '2026-12-22T09:56:00Z',
		files: 14208,
		size_bytes: 45_965_928_448,
		added: 14,
		modified: 3,
		deleted: 1,
		...overrides
	};
}

describe('compact folders removal', () => {
	it('deletes compact.ts and all imports/usages', () => {
		const compactPath = fileURLToPath(new URL('../src/lib/snapshots/compact.ts', import.meta.url));
		expect(existsSync(compactPath)).toBe(false);
		expect(snapshotsPageSource).not.toContain('compactSnapshotTree');
		expect(snapshotDetailSource).not.toContain('compactSnapshotTree');
		expect(snapshotsPageSource).not.toContain('/snapshots/compact');
	});
});

describe('snapshot path helpers', () => {
	it('normalizes separators, duplicate slashes and trailing slashes', () => {
		expect(normalizeSnapshotPath('  /srv//data/docs/  ')).toBe('/srv/data/docs');
		expect(normalizeSnapshotPath('srv\\data\\docs')).toBe('srv/data/docs');
		expect(normalizeSnapshotPath('/srv/./data')).toBe('/srv/data');
		expect(normalizeSnapshotPath('')).toBe('/');
		expect(normalizeSnapshotPath(null)).toBe('/');
	});

	it('refuses traversal and control characters', () => {
		expect(() => normalizeSnapshotPath('../etc/passwd')).toThrow(SnapshotPathError);
		expect(() => normalizeSnapshotPath('/srv/../etc')).toThrow(SnapshotPathError);
		expect(() => normalizeSnapshotPath('/srv/\u0000x')).toThrow(SnapshotPathError);
	});

	it('builds clickable breadcrumbs from the snapshot root', () => {
		expect(snapshotBreadcrumbs('/')).toEqual([{ label: 'Snapshot root', path: '/' }]);
		expect(snapshotBreadcrumbs('/srv/data/docs')).toEqual([
			{ label: 'Snapshot root', path: '/' },
			{ label: 'srv', path: '/srv' },
			{ label: 'data', path: '/srv/data' },
			{ label: 'docs', path: '/srv/data/docs' }
		]);
	});

	it('joins and walks paths without escaping the root', () => {
		expect(joinSnapshotPath('/', 'srv')).toBe('/srv');
		expect(joinSnapshotPath('/srv', 'data')).toBe('/srv/data');
		expect(joinSnapshotPath('/srv/', '/data/')).toBe('/srv/data');
		expect(parentSnapshotPath('/srv/data/docs')).toBe('/srv/data');
		expect(parentSnapshotPath('/srv')).toBe('/');
		expect(parentSnapshotPath('/')).toBe('/');
	});

	it('filters the self-directory restic echoes and identifies directories', () => {
		const nodes = [
			{ name: 'docs', type: 'dir', path: '/srv/data/docs' },
			{ name: 'notes.txt', type: 'file', path: '/srv/data/docs/notes.txt' },
			{ name: 'images', type: 'dir', path: '/srv/data/docs/images' }
		];
		expect(filterTreeNodes(nodes, '/srv/data/docs').map((node) => node.name)).toEqual([
			'notes.txt',
			'images'
		]);
		expect(filterTreeNodes(nodes, '/srv/data/docs/')).toHaveLength(2);
		expect(filterTreeNodes([{ name: 'root', type: 'snapshot', path: '/' }], '/')).toEqual([]);
		expect(isDirectoryNode({ type: 'dir' })).toBe(true);
		expect(isDirectoryNode({ type: 'snapshot' })).toBe(true);
		expect(isDirectoryNode({ type: 'file' })).toBe(false);
	});

	it('derives safe download filenames', () => {
		expect(filenameFromPath('/srv/data/docs/notes.txt')).toBe('notes.txt');
		expect(filenameFromPath('/srv/data/docs/"evil".txt')).toBe('evil.txt');
		expect(filenameFromPath('/srv/data/docs/')).toBe('download');
		expect(downloadFilename(FILE, 'attachment; filename="server-name.bin"')).toBe('server-name.bin');
		expect(downloadFilename(FILE, 'attachment; filename="a/b.txt"')).toBe('b.txt');
		expect(downloadFilename(FILE, null)).toBe('README.md');
	});

	it('formats sizes, timestamps and short ids', () => {
		expect(formatBytes(512)).toBe('512 B');
		expect(formatBytes(2048)).toBe('2.0 KiB');
		expect(formatBytes(undefined)).toBe('—');
		expect(formatSnapshotTime(null)).toBe('—');
		expect(formatSnapshotTime('not-a-date')).toBe('not-a-date');
		expect(formatSnapshotTime('2026-01-02T03:04:05Z')).not.toBe('—');
		expect(shortSnapshotId({ id: 'abcdef1234567890', short_id: 'abcdef12' })).toBe('abcdef12');
		expect(shortSnapshotId({ id: 'abcdef1234567890' })).toBe('abcdef12');
	});
});

function downloadDeps(response: Response | (() => Promise<Response>)): {
	deps: DownloadDeps;
	fetchMock: ReturnType<typeof vi.fn>;
	createObjectURL: ReturnType<typeof vi.fn>;
	revokeObjectURL: ReturnType<typeof vi.fn>;
	triggerDownload: ReturnType<typeof vi.fn>;
} {
	const fetchMock = vi.fn(async () => (typeof response === 'function' ? response() : response));
	const createObjectURL = vi.fn(() => 'blob:snapshot-file');
	const revokeObjectURL = vi.fn();
	const triggerDownload = vi.fn();
	return {
		deps: {
			fetch: fetchMock,
			createObjectURL,
			revokeObjectURL,
			triggerDownload,
			baseUrl: 'https://drey.example/'
		},
		fetchMock,
		createObjectURL,
		revokeObjectURL,
		triggerDownload
	};
}

describe('authenticated snapshot file download', () => {
	it('encodes repository, snapshot and path into the download URL', () => {
		expect(buildSnapshotFileUrl(TARGET, 'https://drey.example/')).toBe(
			'https://drey.example/api/v1/repos/repo%201/snapshots/abc123/file?path=%2Fsrv%2Fdata%2Fdocs%2FREADME.md'
		);
		expect(buildSnapshotFileUrl({ ...TARGET, archive: true })).toBe(
			'/api/v1/repos/repo%201/snapshots/abc123/file?path=%2Fsrv%2Fdata%2Fdocs%2FREADME.md&archive=zip'
		);
	});

	it('requests directory archives with archive=zip and a zip filename', async () => {
		const harness = downloadDeps(
			new Response('zip-bytes', {
				status: 200,
				headers: { 'content-disposition': 'attachment; filename="docs.zip"' }
			})
		);
		const result = await downloadSnapshotFile(
			{ ...TARGET, path: '/srv/data/docs', archive: true },
			harness.deps
		);
		const [, init] = harness.fetchMock.mock.calls[0];
		expect(init?.headers).toMatchObject({ Accept: 'application/zip' });
		expect(result.filename).toBe('docs.zip');
	});

	it('fetches with cookie credentials, streams a blob and revokes the object URL', async () => {
		const harness = downloadDeps(
			new Response('hello world', {
				status: 200,
				headers: { 'content-disposition': 'attachment; filename="README.md"' }
			})
		);
		const result = await downloadSnapshotFile(TARGET, harness.deps);
		const [url, init] = harness.fetchMock.mock.calls[0];
		expect(url).toContain('/api/v1/repos/repo%201/snapshots/abc123/file?path=');
		expect(init?.credentials).toBe('include');
		expect(init?.headers).not.toHaveProperty('Authorization');
		expect(result).toEqual({ filename: 'README.md', size: 11 });
		expect(harness.createObjectURL).toHaveBeenCalledOnce();
		expect(harness.triggerDownload).toHaveBeenCalledWith('blob:snapshot-file', 'README.md');
		expect(harness.revokeObjectURL).toHaveBeenCalledWith('blob:snapshot-file');
	});

	it('surfaces problem details and never creates an object URL on failure', async () => {
		const harness = downloadDeps(
			new Response(JSON.stringify({ title: 'Not Found', detail: 'file not found in snapshot' }), {
				status: 404,
				headers: { 'content-type': 'application/problem+json' }
			})
		);
		const error = await downloadSnapshotFile(TARGET, harness.deps).catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(SnapshotDownloadError);
		expect((error as SnapshotDownloadError).message).toBe('file not found in snapshot');
		expect((error as SnapshotDownloadError).status).toBe(404);
		expect(harness.createObjectURL).not.toHaveBeenCalled();
	});

	it('maps 429 rate limiting to a friendly message', async () => {
		const harness = downloadDeps(new Response('', { status: 429 }));
		const error = await downloadSnapshotFile(TARGET, harness.deps).catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(SnapshotDownloadError);
		expect((error as SnapshotDownloadError).status).toBe(429);
		expect((error as Error).message).toMatch(/too many downloads/i);
	});

	it('reports network failures with an actionable message', async () => {
		const harness = downloadDeps(async () => {
			throw new Error('offline');
		});
		await expect(downloadSnapshotFile(TARGET, harness.deps)).rejects.toThrow(
			'Cannot reach the control plane'
		);
	});

	it('parses problem details defensively', () => {
		expect(problemDetail('{"detail":"boom"}')).toBe('boom');
		expect(problemDetail('{"title":"Bad Request"}')).toBe('Bad Request');
		expect(problemDetail('<html>nope</html>')).toBe('');
	});

	it('clicks a hidden anchor with the download attribute', () => {
		const click = vi.fn();
		const anchor = {
			href: '',
			download: '',
			rel: '',
			style: {} as CSSStyleDeclaration,
			click,
			remove: vi.fn()
		};
		const body = { appendChild: vi.fn() };
		vi.stubGlobal('document', { createElement: () => anchor, body });
		try {
			triggerAnchorDownload('blob:xyz', 'README.md');
		} finally {
			vi.unstubAllGlobals();
		}
		expect(anchor.download).toBe('README.md');
		expect(click).toHaveBeenCalledOnce();
	});
});

describe('snapshots contract mapping, pagination and resolution', () => {
	it('maps list items defensively with defaults for missing optional fields', () => {
		const mapped = mapSnapshotListItem({ id: 'abc12345' });
		expect(mapped).toMatchObject({
			id: 'abc12345',
			short_id: 'abc12345',
			repo_id: '',
			backup_id: '',
			origin: 'drey',
			tags: [],
			files: 0,
			size_bytes: 0,
			added: 0,
			modified: 0,
			deleted: 0
		});
		expect(mapSnapshotListItem({ id: 'x', origin: 'external', tags: ['cli'] }).origin).toBe(
			'external'
		);
	});

	it('maps pages including offline repos', () => {
		const page = mapSnapshotListPage({
			items: [{ id: 'a', repo_id: 'r', time: '2026-01-01T00:00:00Z' }],
			total: 30,
			page: 2,
			limit: 20,
			offline_repos: [{ repo_id: 'r2', repo_name: 'offline', error: 'not mounted' }]
		});
		expect(page.items).toHaveLength(1);
		expect(page.total).toBe(30);
		expect(page.page).toBe(2);
		expect(page.offline_repos[0].error).toBe('not mounted');
	});

	it('computes pagination summary and clamps page bounds', () => {
		expect(totalSnapshotPages(24, 20)).toBe(2);
		expect(totalSnapshotPages(0, 20)).toBe(1);
		expect(clampSnapshotPage(5, 2)).toBe(2);
		expect(snapshotPageSummary(1, 20, 24)).toEqual({
			page: 1,
			totalPages: 2,
			hasPrev: false,
			hasNext: true
		});
		expect(snapshotPageSummary(2, 20, 24)).toEqual({
			page: 2,
			totalPages: 2,
			hasPrev: true,
			hasNext: false
		});
	});

	it('filters, sorts, labels mapping, retention and backup links', () => {
		const items = [
			snapshotItem({ id: 'old', time: '2026-12-01T00:00:00Z' }),
			snapshotItem({ id: 'new', time: '2026-12-22T00:00:00Z', repo_id: 'r2' }),
			snapshotItem({ id: 'mid', time: '2026-12-10T00:00:00Z', backup_id: 'bk2' })
		];
		expect(filterSnapshotItems(items, { repo_id: 'r2' }).map((item) => item.id)).toEqual(['new']);
		expect(filterSnapshotItems(items, { backup_id: 'bk2' }).map((item) => item.id)).toEqual(['mid']);
		expect(sortSnapshotsNewestFirst(items).map((item) => item.id)).toEqual(['new', 'mid', 'old']);
		expect(snapshotMappingLabel(snapshotItem(), 'External CLI')).toBe('Core → restic-rest-server');
		expect(
			snapshotMappingLabel(snapshotItem({ origin: 'external', source_name: '' }), 'External CLI')
		).toBe('External CLI');
		expect(isExternalSnapshot(snapshotItem({ origin: 'external' }))).toBe(true);
		expect(snapshotRetentionVisible(snapshotItem())).toBe(true);
		expect(snapshotRetentionVisible(snapshotItem({ origin: 'external' }))).toBe(false);
		expect(snapshotBackupConfigHref(snapshotItem())).toBe('/backups/bk-home-documents/config');
		expect(snapshotBackupConfigHref(snapshotItem({ backup_id: '' }))).toBeNull();
		expect(formatSnapshotChangeCounts({ added: 2, modified: -1, deleted: 3 })).toEqual({
			added: 2,
			modified: 0,
			deleted: 3
		});
	});

	it('sorts snapshot tree directories first and identifies directory nodes', () => {
		const sorted = sortSnapshotTreeNodes([
			{ name: 'z-file', path: '/z', type: 'file', size: 1 },
			{ name: 'b-dir', path: '/b', type: 'dir' },
			{ name: 'a-file', path: '/a', type: 'file', size: 2 },
			{ name: 'a-dir', path: '/a-dir', type: 'snapshot' }
		]);
		expect(sorted.map((node) => node.name)).toEqual(['a-dir', 'b-dir', 'a-file', 'z-file']);
		expect(isSnapshotTreeDirectory({ type: 'dir' })).toBe(true);
		expect(isSnapshotTreeDirectory({ type: 'file' })).toBe(false);
	});

	it('tracks per-row download spinner state and blocks double-clicks', () => {
		let state = { active: null as string | null };
		const first = beginSnapshotDownload(state, '/a');
		expect(first.started).toBe(true);
		state = first.state;
		expect(state.active).toBe('/a');
		const second = beginSnapshotDownload(state, '/b');
		expect(second.started).toBe(false);
		expect(second.state.active).toBe('/a');
		state = finishSnapshotDownload(state, '/other');
		expect(state.active).toBe('/a');
		state = finishSnapshotDownload(state, '/a');
		expect(state.active).toBeNull();
	});

	it('pages through list responses until the snapshot id is found', async () => {
		const calls: { page?: number; limit?: number }[] = [];
		const api: Pick<SnapshotsApi, 'listSnapshots'> = {
			listSnapshots: vi.fn(async (query) => {
				calls.push({ page: query.page, limit: query.limit });
				if (query.page === 1) {
					return {
						items: [snapshotItem({ id: 'other' })],
						total: 2,
						page: 1,
						limit: 1,
						offline_repos: []
					};
				}
				return {
					items: [snapshotItem({ id: 'target' })],
					total: 2,
					page: 2,
					limit: 1,
					offline_repos: []
				};
			})
		};
		const found = await resolveSnapshotMetadata(api, 'repo-restic-rest', 'target', 1);
		expect(found?.snapshot.id).toBe('target');
		expect(calls).toEqual([
			{ page: 1, limit: 1 },
			{ page: 2, limit: 1 }
		]);
		expect(await resolveSnapshotMetadata(api, 'repo-restic-rest', 'missing', 1)).toBeNull();
	});

	it('returns offline diagnostics while resolving metadata', async () => {
		const api: Pick<SnapshotsApi, 'listSnapshots'> = {
			listSnapshots: vi.fn(async () => ({
				items: [snapshotItem({ id: 'target', repo_id: 'repo-offline' })],
				total: 1,
				page: 1,
				limit: 100,
				offline_repos: [{ repo_id: 'repo-offline', repo_name: 'offline', error: 'not mounted' }]
			}))
		};
		const found = await resolveSnapshotMetadata(api, 'repo-offline', 'target');
		expect(found?.offlineError).toBe('not mounted');
	});

	it('maps log availability and errors', () => {
		expect(resolveSnapshotRunLogMessage(null)).toBeNull();
		expect(
			resolveSnapshotRunLogMessage({ run_id: 'r', available: false, content: '', size_bytes: 0 })
		).toBeNull();
		expect(
			resolveSnapshotRunLogMessage({ run_id: 'r', available: true, content: 'line', size_bytes: 4 })
		).toBe('line');
		expect(describeError(new Error('boom'))).toBe('boom');
		expect(apiErrorMessage({ detail: 'bad' }, 400)).toBe('bad');
		expect(apiErrorMessage(undefined, 500)).toContain('HTTP 500');
	});
});

describe('restore planning', () => {
	it('builds a whole-snapshot restore payload with only the API fields', () => {
		const planning = planRestore({ snapshotId: ' abc123 ', target: '/var/restore/' });
		expect(planning.ok).toBe(true);
		if (!planning.ok) return;
		expect(planning.plan.payload).toEqual({ snapshot_id: 'abc123', target: '/var/restore' });
		expect(Object.keys(planning.plan.payload)).toEqual(['snapshot_id', 'target']);
		expect(planning.plan.summary).toBe('Entire snapshot → /var/restore');
	});

	it('keeps the filesystem root as a valid target', () => {
		const planning = planRestore({ snapshotId: 'abc123', target: '/' });
		expect(planning.ok).toBe(true);
		if (!planning.ok) return;
		expect(planning.plan.payload.target).toBe('/');
	});

	it('rejects missing snapshots, relative targets, traversal and control chars', () => {
		expect(planRestore({ snapshotId: '', target: '/var' })).toEqual({
			ok: false,
			error: 'Choose a snapshot to restore.'
		});
		expect(restoreTargetError('')).toContain('absolute');
		expect(restoreTargetError('var/restore')).toContain('absolute');
		expect(restoreTargetError('/var/../etc')).toContain('..');
		expect(restoreTargetError('/var/\u0000etc')).toContain('control');
		expect(restoreTargetError('/var/restore')).toBeNull();
	});

	it('exposes error codes for localized restore validation', () => {
		expect(restorePlanErrorCode({ snapshotId: '', target: '/var' })).toBe('noSnapshot');
		expect(restorePlanErrorCode({ snapshotId: 'abc', target: '' })).toBe('targetRequired');
		expect(restorePlanErrorCode({ snapshotId: 'abc', target: 'var/x' })).toBe('targetAbsolute');
		expect(restorePlanErrorCode({ snapshotId: 'abc', target: '/var/../etc' })).toBe('targetParent');
		expect(restorePlanErrorCode({ snapshotId: 'abc', target: '/var/\u0000x' })).toBe('targetControl');
		expect(restorePlanErrorCode({ snapshotId: 'abc', target: '/var/restore' })).toBeNull();
		expect(restoreTargetErrorCode('/var/restore')).toBeNull();
	});

	it('formats restore and unlock feedback', () => {
		expect(restoreFeedback({ id: 'run-1', status: 'completed' })).toContain('run-1');
		expect(unlockFeedback({ status: 'ok', exit_code: 0, output: 'removed 2 locks' })).toContain(
			'removed 2 locks'
		);
		expect(unlockFeedback({ status: 'ok', exit_code: 0 })).not.toContain('undefined');
	});
});

describe('restore error feedback (#169)', () => {
	const translate = (key: string, params?: Record<string, string | number>) => {
		const templates: Record<string, string> = {
			'snapshots.restore.failed': 'Could not start the restore task.',
			'snapshots.restore.errors.sessionExpired': 'session expired',
			'snapshots.restore.errors.notFound': 'not found',
			'snapshots.restore.errors.serverError': 'server error HTTP {status}',
			'snapshots.restore.errors.conflict': 'conflict',
			'snapshots.restore.errors.rateLimited': 'rate limited',
			'snapshots.restore.errors.forbidden': 'forbidden',
			'snapshots.restore.errors.unavailable': 'unavailable'
		};
		let value = templates[key] ?? key;
		if (params) {
			for (const [name, replacement] of Object.entries(params)) {
				value = value.replace(`{${name}}`, String(replacement));
			}
		}
		return value;
	};

	it('maps known statuses to localized messages and preserves sanitized server detail otherwise', () => {
		expect(restoreErrorFeedback(new SnapshotApiError('x', 401), translate as never)).toBe(
			'session expired'
		);
		expect(restoreErrorFeedback(new SnapshotApiError('x', 404), translate as never)).toBe(
			'not found'
		);
		expect(restoreErrorFeedback(new SnapshotApiError('x', 500), translate as never)).toBe(
			'server error HTTP 500'
		);
		const badRequest = restoreErrorFeedback(
			new SnapshotApiError('target\n must be absolute\u0000', 400),
			translate as never
		);
		expect(badRequest).toBe('Could not start the restore task.: target must be absolute');
		const plain = restoreErrorFeedback(new Error('disk full'), translate as never);
		expect(plain).toContain('disk full');
	});

	it('sanitizes and truncates detail strings', () => {
		expect(sanitizeRestoreDetail('  a\n\tb  ')).toBe('a b');
		const truncated = sanitizeRestoreDetail('x'.repeat(300));
		expect(truncated.length).toBeLessThanOrEqual(240);
		expect(truncated.endsWith('…')).toBe(true);
		expect(restoreDialogSource).toContain('restoreErrorFeedback');
	});
});

describe('Mock Snapshots client', () => {
	it('serves the frozen list contract, filters, pagination and offline repos', async () => {
		const api = createMockSnapshotsApi();
		const repos = await api.listRepositories();
		expect(repos.map((repo) => repo.name)).toContain('restic-rest-server');
		const backups = await api.listBackups();
		expect(backups.map((backup) => backup.name)).toContain('home-documents');

		const first = await api.listSnapshots({ page: 1 });
		expect(first.total).toBeGreaterThan(20);
		expect(first.items).toHaveLength(20);
		expect(first.limit).toBe(20);
		expect(first.offline_repos.map((repo) => repo.repo_name)).toContain('local-usb-vault');
		const second = await api.listSnapshots({ page: 2 });
		expect(second.page).toBe(2);
		expect(second.items.length).toBe(first.total - 20);

		const external = await api.listSnapshots({ repo_id: 'repo-sftp-nas' });
		expect(external.items.some((item) => item.origin === 'external')).toBe(true);

		const byBackup = await api.listSnapshots({ backup_id: 'bk-m5-backup' });
		expect(byBackup.items.every((item) => item.backup_id === 'bk-m5-backup')).toBe(true);
	});

	it('resolves metadata, lazily lists single-level trees and recovers offline repos', async () => {
		const api = createMockSnapshotsApi();
		const resolved = await api.resolveSnapshot('repo-restic-rest', 'a8f3c21e9b7d4f10');
		expect(resolved?.snapshot.short_id).toBe('a8f3c21e');

		const tree = await api.listSnapshotTree('repo-restic-rest', 'a8f3c21e9b7d4f10', '/srv/data');
		const dir = tree.nodes.find((node) => node.name === 'docs');
		const file = tree.nodes.find((node) => node.name === 'README.md');
		expect(dir?.type).toBe('dir');
		expect(dir && 'size' in dir).toBe(false);
		expect(file?.type).toBe('file');
		expect(typeof file?.size).toBe('number');

		const offlineResolved = await api.resolveSnapshot('repo-local-usb', '9e02a5f1c8d4e007');
		expect(offlineResolved?.offlineError).toContain('offline');
		await expect(
			api.listSnapshotTree('repo-local-usb', '9e02a5f1c8d4e007', '/')
		).rejects.toThrow(/offline/);
		const recovered = await api.listSnapshotTree('repo-local-usb', '9e02a5f1c8d4e007', '/');
		expect(recovered.nodes.length).toBeGreaterThan(0);
	});

	it('serves run logs, restore runs and unlock results', async () => {
		const api = createMockSnapshotsApi();
		const log = await api.getRunLog('run-a8f3c21e');
		expect(log.available).toBe(true);
		expect(log.content).toContain('Starting restic backup');
		const missing = await api.getRunLog('run-missing');
		expect(missing.available).toBe(false);

		const run = await api.startRestore('repo-restic-rest', {
			snapshot_id: 'a8f3c21e9b7d4f10',
			target: '/tmp/restore-snapshot'
		});
		expect(run.status).toBe('running');
		await expect(
			api.startRestore('repo-restic-rest', { snapshot_id: 'x', target: 'relative' })
		).rejects.toThrow(/absolute/);
		expect((await api.unlockRepository('repo-restic-rest')).exit_code).toBe(0);
	});

	it('exposes the default factory swap point', () => {
		const api = createSnapshotsApi();
		expect(typeof api.listSnapshots).toBe('function');
		expect(typeof api.resolveSnapshot).toBe('function');
		expect(typeof api.listSnapshotTree).toBe('function');
	});
});

describe('Snapshots UI source contracts', () => {
	it('renders the list with repo pills, backup filter, 5 columns, pagination and offline banners', () => {
		expect(snapshotsPageSource).toContain('createSnapshotsApi');
		expect(snapshotsPageSource).toContain('snapshots.list.allRepos');
		expect(snapshotsPageSource).toContain('snapshots.list.allBackups');
		expect(snapshotsPageSource).toContain('snapshots.list.colSnapshot');
		expect(snapshotsPageSource).toContain('snapshots.list.colFiles');
		expect(snapshotsPageSource).toContain('snapshots.list.colSize');
		expect(snapshotsPageSource).toContain('snapshots.list.colChanges');
		expect(snapshotsPageSource).toContain('snapshots.list.colCreated');
		expect(snapshotsPageSource).toContain('offline_repos');
		expect(snapshotsPageSource).toContain('snapshots.list.pageSummary');
		expect(snapshotsPageSource).toContain('snapshots.list.externalBadge');
		expect(snapshotsPageSource).toContain('snapshots.list.externalMapping');
		expect(snapshotsPageSource).toContain('Skeleton');
		expect(snapshotsPageSource).toContain('initialized');
		expect(snapshotsPageSource).toContain('if (seq !== requestSeq) return;');
		expect(snapshotsPageSource).toContain('disabled={!initialized}');
		expect(snapshotsPageSource).not.toContain('{snapshot.repo_id}');
		expect(snapshotsPageSource).not.toContain('{snapshot.id}');
	});

	it('renders the detail header, read-only retention, restore, tabs and safe file table', () => {
		expect(snapshotDetailSource).toContain('snapshots.detail.breadcrumb');
		expect(snapshotDetailSource).toContain('snapshots.detail.retentionLabel');
		expect(snapshotDetailSource).toContain('snapshots.detail.retentionTooltip');
		expect(snapshotDetailSource).toContain('RestoreDialog');
		expect(snapshotDetailSource).toContain('restoreDisabled');
		expect(snapshotDetailSource).not.toContain('SnapshotActionError');
		expect(snapshotDetailSource).not.toMatch(/delete snapshot/i);
		expect(snapshotDetailSource).not.toContain('deleteSnapshot');
		expect(snapshotDetailSource).toContain('isExternalSnapshot');
		expect(snapshotDetailSource).toContain('showTabs');
		expect(snapshotDetailSource).toContain('snapshots.detail.tabFiles');
		expect(snapshotDetailSource).toContain('snapshots.detail.tabLog');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.offlineTitle');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.retry');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.colName');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.parent');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.downloadZip');
		expect(snapshotDetailSource).toContain("directory ? '—'");
		expect(snapshotDetailSource).toContain('beginSnapshotDownload');
		expect(snapshotDetailSource).toContain('finishSnapshotDownload');
		expect(snapshotDetailSource).toContain('Loader2Icon');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.toastFailed');
		expect(snapshotDetailSource).toContain('snapshots.detail.log.title');
		expect(snapshotDetailSource).toContain('snapshots.detail.log.copy');
		expect(snapshotDetailSource).toContain('resolveSnapshotRunLogMessage');
		expect(snapshotDetailSource).toContain('snapshots.detail.log.unavailable');
		expect(snapshotDetailSource).toContain('replaceState');
		expect(snapshotDetailSource).toContain('snapshotRequestSeq');
		expect(snapshotDetailSource).toContain('copyTextToClipboard');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.tooManyDownloads');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.fileNotFound');
		expect(snapshotDetailSource).toContain('snapshots.detail.files.networkError');
		expect(snapshotDetailSource).toContain('{#snippet child({ props })}');
		expect(snapshotDetailSource).not.toContain('navigator.clipboard');
		expect(snapshotDetailSource).not.toContain('{snapshot.id}');
		expect(snapshotDetailSource).not.toContain('>{repoId}<');
	});

	it('implements the restore dialog with localized path validation and no per-path selection payload', () => {
		expect(restoreDialogSource).toContain('planRestore');
		expect(restoreDialogSource).toContain('restorePlanErrorCode');
		expect(restoreDialogSource).toContain('restoreTargetErrorCode');
		expect(restoreDialogSource).toContain('snapshots.restore.errors.targetRequired');
		expect(restoreDialogSource).toContain('snapshots.restore.errors.targetAbsolute');
		expect(restoreDialogSource).toContain('snapshots.restore.errors.targetParent');
		expect(restoreDialogSource).toContain('snapshots.restore.errors.targetControl');
		expect(restoreDialogSource).toContain('snapshots.restore.scopeFull');
		expect(restoreDialogSource).toContain('snapshots.restore.scopeHint');
		expect(restoreDialogSource).toContain('startRestore');
		expect(restoreDialogSource).not.toContain('restore-includes');
		expect(restoreDialogSource).not.toMatch(/include paths/i);
	});
});
