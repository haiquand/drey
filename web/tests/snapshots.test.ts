import { beforeEach, describe, expect, it, vi } from 'vitest';
import restoreDialogSource from '../src/routes/snapshots/RestoreDialog.svelte?raw';
import snapshotsPageSource from '../src/routes/snapshots/+page.svelte?raw';
import fileTreeSource from '../src/lib/components/FileTree.svelte?raw';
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
	compactSnapshotTree,
	unaryChildDirectory,
	type CompactFolderNode
} from '../src/lib/snapshots/compact';
import {
	apiErrorMessage,
	planRestore,
	restoreTargetError,
	restoreFeedback,
	sortSnapshotsNewestFirst,
	unlockFeedback
} from '../src/lib/snapshots/actions';

const FILE = '/home/drey/docs/notes.txt';
const TARGET = { repoID: 'repo 1', snapID: 'abc123', path: FILE };

function snapshotNode(name: string, path: string, type: 'dir' | 'file' = 'dir'): CompactFolderNode {
	return { name, path, type };
}

interface CompactCase {
	name: string;
	nodes: CompactFolderNode[];
	children: Record<string, CompactFolderNode[]>;
	expectedNames: string[];
	expectedPaths: string[];
	childKeys: string[];
}

describe('snapshot compact folders', () => {
	const compactCases: CompactCase[] = [
		{
			name: 'compacts a single-subdirectory chain with no files',
			nodes: [snapshotNode('home', '/home')],
			children: {
				'/home': [snapshotNode('dhq', '/home/dhq')],
				'/home/dhq': [snapshotNode('source', '/home/dhq/source')],
				'/home/dhq/source': [snapshotNode('notes.txt', '/home/dhq/source/notes.txt', 'file')]
			},
			expectedNames: ['home/dhq/source'],
			expectedPaths: ['/home/dhq/source'],
			childKeys: ['/home/dhq/source']
		},
		{
			name: 'stops compacting when a directory branches into two subdirectories',
			nodes: [snapshotNode('home', '/home')],
			children: {
				'/home': [snapshotNode('dhq', '/home/dhq')],
				'/home/dhq': [
					snapshotNode('docs', '/home/dhq/docs'),
					snapshotNode('photos', '/home/dhq/photos')
				]
			},
			expectedNames: ['home/dhq'],
			expectedPaths: ['/home/dhq'],
			childKeys: ['/home/dhq']
		},
		{
			name: 'does not compact a directory with one subdirectory and one file',
			nodes: [snapshotNode('home', '/home')],
			children: {
				'/home': [
					snapshotNode('dhq', '/home/dhq'),
					snapshotNode('readme.txt', '/home/readme.txt', 'file')
				]
			},
			expectedNames: ['home'],
			expectedPaths: ['/home'],
			childKeys: ['/home']
		},
		{
			name: 'does not compact a directory containing only files',
			nodes: [snapshotNode('home', '/home')],
			children: {
				'/home': [snapshotNode('notes.txt', '/home/notes.txt', 'file')]
			},
			expectedNames: ['home'],
			expectedPaths: ['/home'],
			childKeys: ['/home']
		},
		{
			name: 'leaves an empty leaf directory unchanged',
			nodes: [snapshotNode('empty', '/empty')],
			children: { '/empty': [] },
			expectedNames: ['empty'],
			expectedPaths: ['/empty'],
			childKeys: ['/empty']
		},
		{
			name: 'leaves root files and directories mixed without compacting the root itself',
			nodes: [
				snapshotNode('home', '/home'),
				snapshotNode('etc', '/etc'),
				snapshotNode('root.txt', '/root.txt', 'file')
			],
			children: {
				'/home': [snapshotNode('dhq', '/home/dhq')],
				'/home/dhq': [snapshotNode('notes.txt', '/home/dhq/notes.txt', 'file')],
				'/etc': [snapshotNode('hosts', '/etc/hosts', 'file')]
			},
			expectedNames: ['home/dhq', 'etc', 'root.txt'],
			expectedPaths: ['/home/dhq', '/etc', '/root.txt'],
			childKeys: ['/home/dhq', '/etc']
		},
		{
			name: 'compacts a parent through a branch point and keeps nested children expandable',
			nodes: [snapshotNode('home', '/home')],
			children: {
				'/home': [snapshotNode('dhq', '/home/dhq')],
				'/home/dhq': [
					snapshotNode('docs', '/home/dhq/docs'),
					snapshotNode('photos', '/home/dhq/photos')
				]
			},
			expectedNames: ['home/dhq'],
			expectedPaths: ['/home/dhq'],
			childKeys: ['/home/dhq']
		}
	];

	it.each(compactCases)('$name', ({ nodes, children, expectedNames, expectedPaths, childKeys }) => {
		const compacted = compactSnapshotTree(nodes, children);
		expect(compacted.nodes.map((node) => node.name)).toEqual(expectedNames);
		expect(compacted.nodes.map((node) => node.path)).toEqual(expectedPaths);
		expect(Object.keys(compacted.children).sort()).toEqual([...childKeys].sort());
	});

	it('resolves only single-subdirectory folders as unary chains', () => {
		expect(unaryChildDirectory(undefined)).toBeNull();
		expect(unaryChildDirectory([])).toBeNull();
		expect(unaryChildDirectory([snapshotNode('only.txt', '/only.txt', 'file')])).toBeNull();
		expect(
		unaryChildDirectory([
			snapshotNode('a', '/a'),
			snapshotNode('b', '/b')
		])
	).toBeNull();
		expect(unaryChildDirectory([snapshotNode('a', '/a')])?.path).toBe('/a');
	});

	it('does not mutate input nodes or children', () => {
		const nodes = [snapshotNode('home', '/home')];
		const children = {
			'/home': [snapshotNode('dhq', '/home/dhq')],
			'/home/dhq': [snapshotNode('notes.txt', '/home/dhq/notes.txt', 'file')]
		};
		const snapshot = JSON.stringify({ nodes, children });
		const compacted = compactSnapshotTree(nodes, children);
		expect(JSON.stringify({ nodes, children })).toBe(snapshot);
		expect(compacted.nodes[0]).not.toBe(nodes[0]);
	});
});

describe('snapshot path helpers', () => {
	it('normalizes separators, duplicate slashes and trailing slashes', () => {
		expect(normalizeSnapshotPath('  /home//drey/docs/  ')).toBe('/home/drey/docs');
		expect(normalizeSnapshotPath('home\\drey\\docs')).toBe('home/drey/docs');
		expect(normalizeSnapshotPath('/home/./drey')).toBe('/home/drey');
		expect(normalizeSnapshotPath('')).toBe('/');
		expect(normalizeSnapshotPath(null)).toBe('/');
	});

	it('refuses traversal and control characters', () => {
		expect(() => normalizeSnapshotPath('../etc/passwd')).toThrow(SnapshotPathError);
		expect(() => normalizeSnapshotPath('/home/../etc')).toThrow(SnapshotPathError);
		expect(() => normalizeSnapshotPath('/home/\u0000x')).toThrow(SnapshotPathError);
		expect(() => normalizeSnapshotPath('/home/\u0001x')).toThrow(SnapshotPathError);
	});

	it('builds clickable breadcrumbs from the snapshot root', () => {
		expect(snapshotBreadcrumbs('/')).toEqual([{ label: 'Snapshot root', path: '/' }]);
		expect(snapshotBreadcrumbs('/home/drey/docs')).toEqual([
			{ label: 'Snapshot root', path: '/' },
			{ label: 'home', path: '/home' },
			{ label: 'drey', path: '/home/drey' },
			{ label: 'docs', path: '/home/drey/docs' }
		]);
		expect(snapshotBreadcrumbs('home/drey').map((crumb) => crumb.path)).toEqual([
			'/',
			'home',
			'home/drey'
		]);
	});

	it('joins and walks paths without escaping the root', () => {
		expect(joinSnapshotPath('/', 'home')).toBe('/home');
		expect(joinSnapshotPath('/home', 'drey')).toBe('/home/drey');
		expect(joinSnapshotPath('/home/', '/drey/')).toBe('/home/drey');
		expect(parentSnapshotPath('/home/drey/docs')).toBe('/home/drey');
		expect(parentSnapshotPath('/home')).toBe('/');
		expect(parentSnapshotPath('/')).toBe('/');
	});

	it('filters the self-directory restic echoes when listing a directory', () => {
		const nodes = [
			{ name: 'docs', type: 'dir', path: '/home/drey/docs' },
			{ name: 'notes.txt', type: 'file', path: '/home/drey/docs/notes.txt' },
			{ name: 'images', type: 'dir', path: '/home/drey/docs/images' }
		];
		expect(filterTreeNodes(nodes, '/home/drey/docs').map((node) => node.name)).toEqual([
			'notes.txt',
			'images'
		]);
		expect(filterTreeNodes(nodes, '/home/drey/docs/')).toHaveLength(2);
		expect(filterTreeNodes(nodes, '/home/drey')).toHaveLength(3);
		expect(filterTreeNodes([{ name: 'root', type: 'snapshot', path: '/' }], '/')).toEqual([]);
		expect(filterTreeNodes(nodes, '/home/../etc')).toHaveLength(3);
	});

	it('identifies directories and derives safe download filenames', () => {
		expect(isDirectoryNode({ type: 'dir' })).toBe(true);
		expect(isDirectoryNode({ type: 'snapshot' })).toBe(true);
		expect(isDirectoryNode({ type: 'file' })).toBe(false);
		expect(filenameFromPath('/home/drey/docs/notes.txt')).toBe('notes.txt');
		expect(filenameFromPath('/home/drey/docs/"evil".txt')).toBe('evil.txt');
		expect(filenameFromPath('/home/drey/docs/')).toBe('download');
		expect(downloadFilename(FILE, 'attachment; filename="server-name.bin"')).toBe('server-name.bin');
		expect(downloadFilename(FILE, 'attachment; filename="a/b.txt"')).toBe('b.txt');
		expect(downloadFilename(FILE, null)).toBe('notes.txt');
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
	const fetchMock = vi.fn(async () =>
		typeof response === 'function' ? response() : response
	);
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
			'https://drey.example/api/v1/repos/repo%201/snapshots/abc123/file?path=%2Fhome%2Fdrey%2Fdocs%2Fnotes.txt'
		);
		expect(buildSnapshotFileUrl(TARGET)).toBe(
			'/api/v1/repos/repo%201/snapshots/abc123/file?path=%2Fhome%2Fdrey%2Fdocs%2Fnotes.txt'
		);
	});

	it('requests directory archives with archive=zip and a zip filename', async () => {
		expect(buildSnapshotFileUrl({ ...TARGET, path: '/home/drey/docs', archive: true })).toBe(
			'/api/v1/repos/repo%201/snapshots/abc123/file?path=%2Fhome%2Fdrey%2Fdocs&archive=zip'
		);
		const harness = downloadDeps(
			new Response('zip-bytes', {
				status: 200,
				headers: { 'content-disposition': 'attachment; filename="docs.zip"' }
			})
		);
		const result = await downloadSnapshotFile(
			{ ...TARGET, path: '/home/drey/docs', archive: true },
			'secret-token',
			harness.deps
		);
		const [, init] = harness.fetchMock.mock.calls[0];
		expect(init?.headers).toMatchObject({ Accept: 'application/zip' });
		expect(result.filename).toBe('docs.zip');
	});

	it('sorts snapshots newest first and identifies the latest item', () => {
		const sorted = sortSnapshotsNewestFirst([
			{ id: 'old', time: '2026-01-01T00:00:00Z', is_latest: false } as never,
			{ id: 'new', time: '2026-03-01T00:00:00Z', is_latest: true } as never,
			{ id: 'middle', time: '2026-02-01T00:00:00Z', is_latest: false } as never
		]);
		expect(sorted.map((snapshot) => snapshot.id)).toEqual(['new', 'middle', 'old']);
	});

	it('fetches with the bearer token, streams a blob and revokes the object URL', async () => {
		const harness = downloadDeps(
			new Response('hello world', {
				status: 200,
				headers: { 'content-disposition': 'attachment; filename="notes.txt"' }
			})
		);
		const result = await downloadSnapshotFile(TARGET, 'secret-token', harness.deps);

		expect(harness.fetchMock).toHaveBeenCalledOnce();
		const [url, init] = harness.fetchMock.mock.calls[0];
		expect(url).toBe(
			'https://drey.example/api/v1/repos/repo%201/snapshots/abc123/file?path=%2Fhome%2Fdrey%2Fdocs%2Fnotes.txt'
		);
		expect(init?.headers).toMatchObject({ Authorization: 'Bearer secret-token' });
		expect(result).toEqual({ filename: 'notes.txt', size: 11 });

		expect(harness.createObjectURL).toHaveBeenCalledOnce();
		expect(harness.createObjectURL.mock.calls[0][0]).toBeInstanceOf(Blob);
		expect(harness.triggerDownload).toHaveBeenCalledWith('blob:snapshot-file', 'notes.txt');
		expect(harness.revokeObjectURL).toHaveBeenCalledWith('blob:snapshot-file');
	});

	it('uses the cookie session when no legacy bearer token is stored', async () => {
		const harness = downloadDeps(new Response('cookie-session-bytes', { status: 200 }));
		const result = await downloadSnapshotFile(TARGET, null, harness.deps);
		expect(harness.fetchMock).toHaveBeenCalledOnce();
		const [, init] = harness.fetchMock.mock.calls[0];
		expect(init?.credentials).toBe('include');
		expect(init?.headers).not.toHaveProperty('Authorization');
		expect(result.size).toBe(20);
	});

	it('surfaces problem details and never creates an object URL on failure', async () => {
		const harness = downloadDeps(
			new Response(JSON.stringify({ title: 'Not Found', detail: 'file not found in snapshot' }), {
				status: 404,
				headers: { 'content-type': 'application/problem+json' }
			})
		);
		const error = await downloadSnapshotFile(TARGET, 'secret-token', harness.deps).catch(
			(caught: unknown) => caught
		);
		expect(error).toBeInstanceOf(SnapshotDownloadError);
		expect((error as SnapshotDownloadError).message).toBe('file not found in snapshot');
		expect((error as SnapshotDownloadError).status).toBe(404);
		expect(harness.createObjectURL).not.toHaveBeenCalled();
		expect(harness.revokeObjectURL).not.toHaveBeenCalled();
	});

	it('reports network failures with an actionable message', async () => {
		const harness = downloadDeps(async () => {
			throw new Error('offline');
		});
		await expect(downloadSnapshotFile(TARGET, 'secret-token', harness.deps)).rejects.toThrow(
			'Cannot reach the control plane'
		);
	});

	it('parses problem details defensively', () => {
		expect(problemDetail('{"detail":"boom"}')).toBe('boom');
		expect(problemDetail('{"title":"Bad Request"}')).toBe('Bad Request');
		expect(problemDetail('<html>nope</html>')).toBe('');
		expect(problemDetail('')).toBe('');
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
			triggerAnchorDownload('blob:xyz', 'notes.txt');
		} finally {
			vi.unstubAllGlobals();
		}
		expect(anchor.href).toBe('blob:xyz');
		expect(anchor.download).toBe('notes.txt');
		expect(body.appendChild).toHaveBeenCalledWith(anchor);
		expect(click).toHaveBeenCalledOnce();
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
		expect(planning.plan.summary).toBe('Entire snapshot → /');
	});

	it('rejects missing snapshots, relative targets and traversal', () => {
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
});

describe('restore dialog UX', () => {
	it('offers no per-path selection and states the entire snapshot is restored', () => {
		expect(restoreDialogSource).not.toContain('restore-includes');
		expect(restoreDialogSource).not.toMatch(/include paths/i);
		expect(restoreDialogSource).toMatch(/entire snapshot/i);
		expect(restoreDialogSource).toMatch(/no per-path\s+selection/i);
	});

	it('wires the shared FileTree explorer through the self-directory filter', () => {
		expect(snapshotsPageSource).toContain('filterTreeNodes(tree.nodes');
		expect(snapshotsPageSource).toContain('FileTree');
		expect(snapshotsPageSource).not.toContain('components/SnapshotTree');
		expect(snapshotsPageSource).toContain('toggleDirectory');
		expect(snapshotsPageSource).toContain('showType');
		expect(snapshotsPageSource).toContain('showModified');
		expect(fileTreeSource).toContain('Download .zip');
		expect(fileTreeSource).toContain('onDownload');
		expect(snapshotsPageSource).toContain('compactSnapshotTree');
		expect(snapshotsPageSource).toContain('unaryChildDirectory');
		expect(snapshotsPageSource).toContain('childrenByPath = { ...childrenByPath, ...newEntries }');
	});
});

class MemoryStorage {
	private values = new Map<string, string>();
	getItem(key: string): string | null {
		return this.values.get(key) ?? null;
	}
	setItem(key: string, value: string): void {
		this.values.set(key, value);
	}
	removeItem(key: string): void {
		this.values.delete(key);
	}
	clear(): void {
		this.values.clear();
	}
}

function installStorage(): MemoryStorage {
	const storage = new MemoryStorage();
	Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true });
	return storage;
}

const runFixture = {
	id: 'run-1',
	repo_id: 'repo-1',
	operation: 'restore',
	status: 'running',
	summary: {},
	started_at: '2026-01-02T03:04:05Z',
	cancelable: true
};

describe('restore and unlock control-plane actions', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	it('POSTs a typed restore request with the bearer token', async () => {
		installStorage().setItem('drey.admin.token', 'stored-token');
		let captured: { url: string; method: string; auth: string | null; body: string } | undefined;
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = new Request(input, init);
				captured = {
					url: request.url,
					method: request.method,
					auth: request.headers.get('Authorization'),
					body: await request.text()
				};
				return new Response(JSON.stringify(runFixture), {
					status: 202,
					headers: { 'content-type': 'application/json' }
				});
			})
		);

		const { startRestore, restoreFeedback } = await import('../src/lib/snapshots/actions');
		const run = await startRestore('repo-1', { snapshot_id: 'abc123', target: '/var/restore' });

		expect(run.id).toBe('run-1');
		expect(captured).toEqual({
			url: 'http://localhost/api/v1/repos/repo-1/restore',
			method: 'POST',
			auth: 'Bearer stored-token',
			body: JSON.stringify({ snapshot_id: 'abc123', target: '/var/restore' })
		});
		expect(restoreFeedback(run)).toContain('run-1');
	});

	it('POSTs unlock with the remove_all flag and reports the result', async () => {
		installStorage().setItem('drey.admin.token', 'stored-token');
		let body = '';
		let url = '';
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = new Request(input, init);
				url = request.url;
				body = await request.text();
				return new Response(
					JSON.stringify({ status: 'ok', exit_code: 0, output: 'removed 2 locks' }),
					{ status: 200, headers: { 'content-type': 'application/json' } }
				);
			})
		);

		const { unlockRepository, unlockFeedback } = await import('../src/lib/snapshots/actions');
		const result = await unlockRepository('repo-1', true);

		expect(url).toBe('http://localhost/api/v1/repos/repo-1/unlock');
		expect(JSON.parse(body)).toEqual({ remove_all: true });
		expect(result).toEqual({ status: 'ok', exit_code: 0, output: 'removed 2 locks' });
		expect(unlockFeedback(result)).toContain('removed 2 locks');
		expect(unlockFeedback({ status: 'ok', exit_code: 0 })).not.toContain('undefined');
	});

	it('surfaces API problem details for failed actions', async () => {
		installStorage().setItem('drey.admin.token', 'stored-token');
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(JSON.stringify({ title: 'Bad Request', detail: 'target must be absolute' }), {
						status: 400,
						headers: { 'content-type': 'application/problem+json' }
					})
			)
		);

		const { startRestore, actionErrorMessage, SnapshotActionError } = await import(
			'../src/lib/snapshots/actions'
		);
		const error = await startRestore('repo-1', { snapshot_id: 'abc', target: '/var' }).catch(
			(caught: unknown) => caught
		);
		expect(error).toBeInstanceOf(SnapshotActionError);
		expect(actionErrorMessage(error)).toBe('target must be absolute');
		expect(actionErrorMessage(new Error('boom'))).toContain('Cannot reach the control plane');
	});

	it('lists snapshots and trees through the typed client', async () => {
		installStorage().setItem('drey.admin.token', 'stored-token');
		const requested: string[] = [];
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = new Request(input, init);
				requested.push(request.url);
				if (request.url.includes('/tree')) {
					return new Response(
						JSON.stringify({ snapshot_id: 'abc123', path: '/home', nodes: [] }),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					);
				}
				return new Response(
					JSON.stringify({
						count: 1,
						snapshots: [{ id: 'abc123', short_id: 'abc12345', time: '2026-01-02T03:04:05Z' }]
					}),
					{ status: 200, headers: { 'content-type': 'application/json' } }
				);
			})
		);

		const { listSnapshots, listSnapshotTree } = await import('../src/lib/snapshots/actions');
		const snapshots = await listSnapshots('repo-1');
		const tree = await listSnapshotTree('repo-1', 'abc123', '/home');

		expect(snapshots).toHaveLength(1);
		expect(tree.path).toBe('/home');
		expect(tree.nodes).toEqual([]);
		expect(requested).toEqual([
			'http://localhost/api/v1/repos/repo-1/snapshots',
			'http://localhost/api/v1/repos/repo-1/snapshots/abc123/tree?path=%2Fhome'
		]);
	});

	it('maps status codes when no problem body is available', () => {
		expect(apiErrorMessage(undefined, 401)).toContain('no longer valid');
		expect(apiErrorMessage(undefined, 503)).toContain('HTTP 503');
		expect(apiErrorMessage(undefined, 418)).toBe('Request failed with HTTP 418.');
	});
});
