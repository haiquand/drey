import { beforeEach, describe, expect, it, vi } from 'vitest';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import fileTreeSource from '../src/lib/components/FileTree.svelte?raw';
import sourceFormSource from '../src/routes/sources/SourceFormDialog.svelte?raw';
import sourcesPageSource from '../src/routes/sources/+page.svelte?raw';
import {
	entryCanExpand,
	entryIsDirectory,
	entryKey,
	entryTypeLabel,
	flattenFileTree,
	normalizeTreeSelection,
	selectTreePath,
	selectionStateForPath,
	unselectTreePath,
	type FileTreeEntry
} from '../src/lib/components/file-tree';
import {
	SOURCE_DELETE_CONFLICT_MESSAGE,
	buildSourcePayload,
	createSource,
	createSourcesState,
	deleteSource,
	emptySourceForm,
	loadSources,
	normalizeSourcePaths,
	parseSourceList,
	selectedSource,
	sortSources,
	sourcePathError,
	sourceToForm,
	toUpdateSourceRequest,
	updateSource,
	type FsTreeResponse,
	type Source,
	type SourcesApi
} from '../src/lib/sources/flow';
import { SourceApiError } from '../src/lib/sources/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function source(overrides: Partial<Source> = {}): Source {
	return {
		id: 'source-1',
		name: 'personal-data',
		paths: ['/home/drey/documents', '/srv/data'],
		excludes: ['*.tmp'],
		managed_by: 'ui',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function createFakeApi(sources: Source[] = [source()]): SourcesApi {
	let counter = sources.length;
	return {
		listSources: vi.fn(async () => sources.map((item) => ({ ...item }))),
		createSource: vi.fn(async (input) =>
			source({
				id: `created-${++counter}`,
				name: input.name ?? '',
				paths: input.paths ?? [],
				excludes: input.excludes ?? [],
				managed_by: input.managed_by ?? 'ui'
			})
		),
		updateSource: vi.fn(async (id, input) =>
			source({
				id,
				name: input.name ?? 'personal-data',
				paths: input.paths ?? [],
				excludes: input.excludes ?? [],
				managed_by: input.managed_by ?? 'ui'
			})
		),
		deleteSource: vi.fn(async () => undefined),
		browseTree: vi.fn(
			async (path?: string, includeFiles?: boolean): Promise<FsTreeResponse> => ({
				path: path ?? '/',
				entries: [
					{
						name: includeFiles ? 'notes.txt' : 'docs',
						path: `${path ?? '/'}${includeFiles ? 'notes.txt' : 'docs'}`,
						is_dir: !includeFiles,
						has_children: false
					}
				],
				truncated: false
			})
		)
	};
}

describe('source validation and payload mapping', () => {
	it('builds a normalized source payload from selected paths and excludes', () => {
		const result = buildSourcePayload({
			name: '  personal-data  ',
			paths: [' /home/drey/documents ', '/srv/data', '/home/drey/documents'],
			excludes: '*.tmp\n/home/drey/.cache, *.log',
			managedBy: ' ui '
		});

		expect(result).toEqual({
			ok: true,
			payload: {
				name: 'personal-data',
				paths: ['/home/drey/documents', '/srv/data'],
				excludes: ['*.tmp', '/home/drey/.cache', '*.log'],
				managed_by: 'ui'
			}
		});
	});

	it('rejects empty names, empty paths and unsafe paths/excludes', () => {
		expect(buildSourcePayload({ ...emptySourceForm(), paths: ['/data'] })).toEqual({
			ok: false,
			error: 'Source name is required.'
		});
		expect(buildSourcePayload({ ...emptySourceForm(), name: 'docs' })).toEqual({
			ok: false,
			error: 'Add at least one source path.'
		});
		expect(buildSourcePayload({ ...emptySourceForm(), name: 'docs', paths: ['relative/path'] })).toEqual({
			ok: false,
			error: 'Source path must be absolute: relative/path'
		});
		expect(buildSourcePayload({ ...emptySourceForm(), name: 'docs', paths: ['/home/../etc'] })).toEqual({
			ok: false,
			error: 'Source path must not contain "..": /home/../etc'
		});
		expect(buildSourcePayload({ ...emptySourceForm(), name: 'docs', paths: ['/data\u0000x'] })).toEqual({
			ok: false,
			error: 'Source paths must not contain control characters.'
		});
		expect(
			buildSourcePayload({
				...emptySourceForm(),
				name: 'docs',
				paths: ['/data'],
				excludes: '/home/../cache'
			})
		).toEqual({ ok: false, error: 'Exclude pattern must not contain "..": /home/../cache' });
		expect(
			buildSourcePayload({
				...emptySourceForm(),
				name: 'docs',
				paths: ['/data'],
				excludes: 'bad\u0000pattern'
			})
		).toEqual({ ok: false, error: 'Exclude patterns must not contain control characters.' });
	});

	it('requires managed_by on edit/update but keeps it optional on create', () => {
		const form = {
			name: 'docs',
			paths: ['/data/docs'],
			excludes: '',
			managedBy: '   '
		};
		expect(buildSourcePayload(form, { requireManagedBy: true })).toEqual({
			ok: false,
			error: 'Managed by is required.'
		});
		expect(() => toUpdateSourceRequest(form)).toThrow('Managed by is required.');
		expect(buildSourcePayload(form)).toEqual({
			ok: true,
			payload: { name: 'docs', paths: ['/data/docs'], excludes: [] }
		});
		const required = buildSourcePayload(
			{ ...form, managedBy: ' ops ' },
			{ requireManagedBy: true }
		);
		expect(required).toEqual({
			ok: true,
			payload: { name: 'docs', paths: ['/data/docs'], excludes: [], managed_by: 'ops' }
		});
	});

	it('normalizes paths, validates entries and maps source forms', () => {
		expect(sourcePathError(' /data ')).toBeNull();
		expect(sourcePathError('')).toContain('absolute');
		expect(sourcePathError('data')).toContain('absolute');
		expect(sourcePathError('/data/../etc')).toContain('..');
		expect(sourcePathError('/data\u0000')).toContain('control');
		expect(normalizeSourcePaths(['/a', ' /a ', '/b', ''])).toEqual({ paths: ['/a', '/b'] });
		expect(normalizeSourcePaths([''])).toEqual({ error: 'Add at least one source path.' });
		expect(parseSourceList('*.tmp, /cache\n*.log')).toEqual(['*.tmp', '/cache', '*.log']);
		expect(sourceToForm(source())).toEqual({
			name: 'personal-data',
			paths: ['/home/drey/documents', '/srv/data'],
			excludes: '*.tmp',
			managedBy: 'ui'
		});
	});
});

describe('sources CRUD flow', () => {
	it('loads sources sorted and selects the first item', async () => {
		const api = createFakeApi([
			source({ id: 'source-2', name: 'media' }),
			source({ id: 'source-1', name: 'archive' })
		]);
		const state = createSourcesState();

		await loadSources(state, api);

		expect(state.loading).toBe(false);
		expect(state.sources.map((item) => item.name)).toEqual(['archive', 'media']);
		expect(state.selectedId).toBe('source-1');
		expect(selectedSource(state)?.name).toBe('archive');
		expect(sortSources(state.sources).map((item) => item.name)).toEqual(['archive', 'media']);
	});

	it('creates, updates, selects and deletes a source', async () => {
		const api = createFakeApi();
		const state = createSourcesState();
		await loadSources(state, api);

		const created = await createSource(state, api, {
			name: 'photos',
			paths: ['/srv/photos'],
			excludes: '*.thumb',
			managedBy: ''
		});
		expect(api.createSource).toHaveBeenCalledWith({
			name: 'photos',
			paths: ['/srv/photos'],
			excludes: ['*.thumb']
		});
		expect(created?.name).toBe('photos');
		expect(state.selectedId).toBe(created?.id);

		const updated = await updateSource(state, api, created!.id, {
			name: 'photos-v2',
			paths: ['/srv/photos'],
			excludes: '',
			managedBy: 'ops'
		});
		expect(api.updateSource).toHaveBeenCalledWith(
			created!.id,
			expect.objectContaining({ name: 'photos-v2', managed_by: 'ops' })
		);
		expect(updated?.name).toBe('photos-v2');
		expect(state.sources.find((item) => item.id === created!.id)?.name).toBe('photos-v2');

		state.selectedId = created!.id;
		const deleted = await deleteSource(state, api, created!.id);
		expect(deleted).toBe(true);
		expect(api.deleteSource).toHaveBeenCalledWith(created!.id);
		expect(state.sources.some((item) => item.id === created!.id)).toBe(false);
		expect(state.selectedId).toBe('source-1');
	});

	it('handles 409 conflict cleanly when deleting a referenced source', async () => {
		const api = createFakeApi();
		vi.mocked(api.deleteSource).mockRejectedValueOnce(
			new SourceApiError('store: conflict: source is referenced by 1 backup(s)', 409)
		);
		const state = createSourcesState();
		await loadSources(state, api);

		const deleted = await deleteSource(state, api, 'source-1');

		expect(deleted).toBe(false);
		expect(state.sources).toHaveLength(1);
		expect(state.deleteConflict).toBe(true);
		expect(state.error).toBe(SOURCE_DELETE_CONFLICT_MESSAGE);
		expect(state.error).toContain('backup');
	});

	it('rejects clearing managed_by on update without calling the API', async () => {
		const api = createFakeApi();
		const state = createSourcesState();
		await loadSources(state, api);
		const before = state.sources.map((item) => ({ ...item }));

		const updated = await updateSource(state, api, 'source-1', {
			name: 'personal-data',
			paths: ['/home/drey/documents'],
			excludes: '*.tmp',
			managedBy: ' '
		});

		expect(updated).toBeNull();
		expect(state.error).toBe('Managed by is required.');
		expect(api.updateSource).not.toHaveBeenCalled();
		expect(state.sources).toEqual(before);
	});

	it('does not call the API when validation fails', async () => {
		const api = createFakeApi();
		const state = createSourcesState();
		const created = await createSource(state, api, emptySourceForm());
		expect(created).toBeNull();
		expect(state.error).toBe('Source name is required.');
		expect(api.createSource).not.toHaveBeenCalled();
	});
});

describe('shared FileTree helpers', () => {
	it('identifies directories, labels types and flattens expanded children', () => {
		const fsEntry: FileTreeEntry = {
			name: 'docs',
			path: '/docs',
			is_dir: true,
			has_children: true
		};
		const snapshotEntry: FileTreeEntry = { name: 'notes.txt', path: '/docs/notes.txt', type: 'file' };
		expect(entryIsDirectory(fsEntry)).toBe(true);
		expect(entryIsDirectory(snapshotEntry)).toBe(false);
		expect(entryCanExpand(fsEntry)).toBe(true);
		expect(entryTypeLabel(fsEntry)).toBe('dir');
		expect(entryTypeLabel(snapshotEntry)).toBe('file');
		expect(entryKey(fsEntry)).toBe('/docs');

		const children = {
			'/docs': [{ name: 'nested', path: '/docs/nested', isDir: true, hasChildren: false }]
		};
		const rows = flattenFileTree([fsEntry, snapshotEntry], children, new Set(['/docs']));
		expect(rows.map((row) => [row.entry.path, row.depth])).toEqual([
			['/docs', 0],
			['/docs/nested', 1],
			['/docs/notes.txt', 0]
		]);
	});
});

const selectionTree: Record<string, FileTreeEntry[]> = {
	'/a': [
		{ name: 'b', path: '/a/b', isDir: true, hasChildren: true },
		{ name: 'c', path: '/a/c', isDir: true, hasChildren: true },
		{ name: 'note.txt', path: '/a/note.txt' }
	],
	'/a/b': [
		{ name: 'x', path: '/a/b/x', isDir: true, hasChildren: true },
		{ name: 'y', path: '/a/b/y' }
	],
	'/a/b/x': [
		{ name: 'deep1', path: '/a/b/x/deep1' },
		{ name: 'deep2', path: '/a/b/x/deep2' }
	],
	'/a/c': [{ name: 'z', path: '/a/c/z' }]
};

describe('Source FileTree cascading selection', () => {
	it.each([
		{
			name: 'selecting a parent stores only the parent path',
			initial: [],
			path: '/a',
			checked: true,
			expected: ['/a']
		},
		{
			name: 'selecting a parent collapses selected descendants',
			initial: ['/a/b/x/deep1', '/a/b/y', '/a/c'],
			path: '/a',
			checked: true,
			expected: ['/a']
		},
		{
			name: 'selecting a child already covered by an ancestor is a no-op',
			initial: ['/a'],
			path: '/a/b/x/deep1',
			checked: true,
			expected: ['/a']
		},
		{
			name: 'selecting a directory with all children selected collapses to that directory',
			initial: ['/a/b/x/deep1', '/a/b/x/deep2', '/a/c/z'],
			path: '/a/b/x',
			checked: true,
			expected: ['/a/b/x', '/a/c']
		},
		{
			name: 'unchecking a nested child recursively splits its selected ancestors',
			initial: ['/a'],
			path: '/a/b/x/deep1',
			checked: false,
			expected: ['/a/b/x/deep2', '/a/b/y', '/a/c', '/a/note.txt']
		},
		{
			name: 'unchecking the only child of a nested directory drops that empty split branch',
			initial: ['/a'],
			path: '/a/c/z',
			checked: false,
			expected: ['/a/b', '/a/note.txt']
		},
		{
			name: 're-checking a split child restores the fully selected ancestor',
			initial: ['/a/b/x/deep2', '/a/b/y', '/a/c', '/a/note.txt'],
			path: '/a/b/x/deep1',
			checked: true,
			expected: ['/a']
		},
		{
			name: 're-checking a dropped sibling restores the fully selected ancestor',
			initial: ['/a/b', '/a/note.txt'],
			path: '/a/c/z',
			checked: true,
			expected: ['/a']
		},
		{
			name: 'unchecking a sibling leaves the remaining siblings selected',
			initial: ['/a'],
			path: '/a/note.txt',
			checked: false,
			expected: ['/a/b', '/a/c']
		}
	])('$name', ({ initial, path, checked, expected }) => {
		const result = checked
			? selectTreePath(initial, path, selectionTree)
			: unselectTreePath(initial, path, selectionTree);
		expect(result).toEqual(expected);
		expect(normalizeTreeSelection(result, selectionTree)).toEqual(result);
	});

	it('normalizes stacked descendant paths and emits canonical paths', () => {
		expect(normalizeTreeSelection(['/a', '/a/b', '/a/b/x/deep1', '/a', '/other'])).toEqual([
			'/a',
			'/other'
		]);
		expect(normalizeTreeSelection(['/data/', '/data'])).toEqual(['/data']);
		expect(normalizeTreeSelection(['//'])).toEqual(['/']);
		expect(normalizeTreeSelection(['//a//b/', '/a/b'])).toEqual(['/a/b']);
		expect(normalizeTreeSelection(['', '/'])).toEqual(['/']);
		expect(selectTreePath([], '//a//b/', {})).toEqual(['/a/b']);
	});

	it('splits a selected root using the known root children', () => {
		const rootTree: Record<string, FileTreeEntry[]> = {
			'/': [{ name: 'a', path: '/a', isDir: true, hasChildren: true }],
			...selectionTree
		};
		expect(unselectTreePath(['/'], '/a/c/z', rootTree)).toEqual(['/a/b', '/a/note.txt']);
		expect(unselectTreePath(['/'], '/a/b/x/deep1', rootTree)).toEqual([
			'/a/b/x/deep2',
			'/a/b/y',
			'/a/c',
			'/a/note.txt'
		]);
	});

	it('preserves selected ancestors when unchecking requires unknown children', () => {
		expect(unselectTreePath(['/a'], '/a/b/x/deep1', {})).toEqual(['/a']);
		const partialTree: Record<string, FileTreeEntry[]> = {
			'/a': selectionTree['/a']
		};
		expect(unselectTreePath(['/a'], '/a/b/x/deep1', partialTree)).toEqual(['/a']);
	});

	it('never auto-collapses root children into the filesystem root', () => {
		const rootTree: Record<string, FileTreeEntry[]> = {
			'/': [
				{ name: 'data', path: '/data', isDir: true, hasChildren: true },
				{ name: 'other', path: '/other', isDir: true, hasChildren: true }
			]
		};
		expect(selectTreePath([], '/data', rootTree)).toEqual(['/data']);
		expect(selectTreePath(['/data'], '/other', rootTree)).toEqual(['/data', '/other']);
		expect(normalizeTreeSelection(['/data', '/other'], rootTree)).toEqual(['/data', '/other']);
		expect(selectTreePath(['/data', '/other'], '/data', rootTree)).toEqual(['/data', '/other']);
		expect(unselectTreePath(['/'], '/other', rootTree)).toEqual(['/data']);
	});

	it('never auto-collapses truncated directories', () => {
		expect(
			normalizeTreeSelection(['/a/b/x/deep1', '/a/b/x/deep2'], selectionTree, {
				incompletePaths: ['/a/b/x']
			})
		).toEqual(['/a/b/x/deep1', '/a/b/x/deep2']);

		const truncatedRoot = normalizeTreeSelection(
			['/a/b/x/deep1', '/a/b/x/deep2', '/a/b/y', '/a/c/z', '/a/note.txt'],
			selectionTree,
			{ incompletePaths: ['/a'] }
		);
		expect([...truncatedRoot].sort()).toEqual(['/a/b', '/a/c', '/a/note.txt']);

		// The same selection still collapses normally when the directory is complete.
		expect(
			normalizeTreeSelection(['/a/b/x/deep1', '/a/b/x/deep2'], selectionTree)
		).toEqual(['/a/b/x']);

		expect(
			selectTreePath(['/a/b/x/deep1'], '/a/b/x/deep2', selectionTree, {
				incompletePaths: ['/a/b/x']
			})
		).toEqual(['/a/b/x/deep1', '/a/b/x/deep2']);
	});

	it('does not auto-collapse a complete parent over a truncated child directory', () => {
		const result = normalizeTreeSelection(
			['/a/b/x/deep1', '/a/b/x/deep2', '/a/b/y', '/a/c/z', '/a/note.txt'],
			selectionTree,
			{ incompletePaths: ['/a/b'] }
		);
		expect([...result].sort()).toEqual(['/a/b/x', '/a/b/y', '/a/c', '/a/note.txt']);
	});

	it('conservatively preserves selected ancestors when splitting a truncated directory', () => {
		// The selected ancestor itself is truncated: unchecking a child must keep the ancestor.
		expect(
			unselectTreePath(['/a'], '/a/note.txt', selectionTree, {
				incompletePaths: ['/a']
			})
		).toEqual(['/a']);

		// A traversed intermediate directory is truncated: split must bail out and keep '/a'.
		expect(
			unselectTreePath(['/a'], '/a/b/x/deep1', selectionTree, {
				incompletePaths: ['/a/b']
			})
		).toEqual(['/a']);
		expect(
			unselectTreePath(['/a'], '/a/c/z', selectionTree, {
				incompletePaths: ['/a/c']
			})
		).toEqual(['/a']);

		// A truncated sibling that is not traversed does not block the split.
		expect(
			unselectTreePath(['/a'], '/a/c/z', selectionTree, {
				incompletePaths: ['/a/b']
			})
		).toEqual(['/a/b', '/a/note.txt']);
	});

	it('keys a non-root browse root under its actual path without auto-collapsing it', () => {
		const browseTree: Record<string, FileTreeEntry[]> = {
			'/data': [
				{ name: 'foo', path: '/data/foo', isDir: true, hasChildren: true },
				{ name: 'bar', path: '/data/bar', isDir: true, hasChildren: true }
			]
		};
		const options = { nonCollapsiblePaths: ['/data'] };
		expect(selectTreePath([], '/data/foo', browseTree, options)).toEqual(['/data/foo']);
		expect(selectTreePath(['/data/foo'], '/data/bar', browseTree, options)).toEqual([
			'/data/foo',
			'/data/bar'
		]);
		expect(normalizeTreeSelection(['/data/foo', '/data/bar'], browseTree, options)).toEqual([
			'/data/foo',
			'/data/bar'
		]);
		expect(unselectTreePath(['/data'], '/data/foo', browseTree, options)).toEqual(['/data/bar']);
		expect(unselectTreePath(['/'], '/data/foo', browseTree)).toEqual(['/']);
	});

	it.each([
		{
			name: 'parent selected checks every loaded descendant',
			selected: ['/a'],
			states: [
				['/a', true, 'checked'],
				['/a/b', true, 'checked'],
				['/a/b/x/deep1', false, 'checked'],
				['/a/note.txt', false, 'checked']
			] as const
		},
		{
			name: 'split ancestors become indeterminate while selected siblings stay checked',
			selected: ['/a/b/x/deep2', '/a/b/y', '/a/c', '/a/note.txt'],
			states: [
				['/a', true, 'indeterminate'],
				['/a/b', true, 'indeterminate'],
				['/a/b/x', true, 'indeterminate'],
				['/a/b/x/deep1', false, 'unchecked'],
				['/a/b/x/deep2', false, 'checked'],
				['/a/b/y', false, 'checked'],
				['/a/c', true, 'checked'],
				['/a/note.txt', false, 'checked']
			] as const
		},
		{
			name: 'empty selection leaves every row unchecked',
			selected: [],
			states: [
				['/a', true, 'unchecked'],
				['/a/b/x/deep1', false, 'unchecked']
			] as const
		},
		{
			name: 'a path selected through its ancestor is not indeterminate',
			selected: ['/a/b'],
			states: [
				['/a', true, 'indeterminate'],
				['/a/b', true, 'checked'],
				['/a/b/x/deep1', false, 'checked'],
				['/a/c', true, 'unchecked']
			] as const
		}
	])('$name', ({ selected, states }) => {
		for (const [path, directory, expected] of states) {
			expect([path, selectionStateForPath(path, selected, directory)]).toEqual([path, expected]);
		}
	});
});

describe('sources UI source contracts', () => {
	it('keeps Sources in the six-item AppShell navigation', () => {
		expect(appShellSource).toContain("href: '/sources'");
		expect(appShellSource).toContain("labelKey: 'nav.sources'");
	});

	it('uses the shared FileTree and shadcn ui primitives for the Sources UI', () => {
		expect(sourcesPageSource).toContain('SourceFormDialog');
		expect(sourcesPageSource).toContain('createSourcesApi');
		expect(sourcesPageSource).toContain('ConfirmDialog');
		expect(sourcesPageSource).toContain('sourceState.deleteConflict');
		expect(sourcesPageSource).not.toMatch(/\/conflict\/i/);
		expect(sourcesPageSource).toContain('$lib/components/ui/button');
		expect(sourceFormSource).toContain('FileTree');
		expect(sourceFormSource).toContain('browseTree');
		expect(sourceFormSource).toContain('browseTree?.(undefined, true)');
		expect(sourceFormSource).toContain('browseTree?.(path, true)');
		expect(sourceFormSource).toContain('selectedPaths');
		expect(sourceFormSource).toContain('excludes');
		expect(sourceFormSource).toContain('untrack');
		expect(sourceFormSource).toContain("requireManagedBy: mode === 'edit'");
		expect(sourceFormSource).not.toContain('type="number"');
		expect(sourceFormSource).not.toContain('setTimeout(');
		expect(fileTreeSource).toContain('$lib/components/ui/button');
		expect(fileTreeSource).toContain('$lib/components/ui/checkbox');
		expect(fileTreeSource).toContain('flattenFileTree');
		expect(sourceFormSource).toContain('normalizeTreeSelection');
		expect(sourceFormSource).toContain('selectTreePath');
		expect(sourceFormSource).toContain('unselectTreePath');
		expect(sourceFormSource).toContain("canonicalTreePath(tree?.path || '/')");
		expect(sourceFormSource).toContain('browseRootPath');
		expect(sourceFormSource).toContain('childrenByPath = { [rootPath]: mapped }');
		expect(sourceFormSource).toContain('paths = selectTreePath(paths, pending, childrenByPath');
		expect(sourceFormSource).toContain('nonCollapsiblePaths');
		expect(sourceFormSource).toContain('incompletePaths');
		expect(sourceFormSource).toContain('truncatedPaths');
		expect(fileTreeSource).toContain('selectionStateForPath');
		expect(fileTreeSource).toContain('indeterminate');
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

describe('sources OpenAPI client', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	it('wires GET/POST/PUT/DELETE /api/v1/sources and GET /api/v1/fs/tree', async () => {
		installStorage().setItem('drey.admin.token', 'stored-token');
		const requests: { method: string; url: string; body: string; auth: string | null }[] = [];
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = new Request(input, init);
				const body = request.method === 'GET' || request.method === 'DELETE' ? '' : await request.text();
				requests.push({
					method: request.method,
					url: request.url,
					body,
					auth: request.headers.get('Authorization')
				});
				if (request.url.includes('/fs/tree')) {
					return new Response(
						JSON.stringify({
							path: '/data',
							entries: [{ name: 'docs', path: '/data/docs', is_dir: true, has_children: false }],
							truncated: false
						}),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					);
				}
				if (request.method === 'DELETE') return new Response(null, { status: 204 });
				if (request.method === 'GET') {
					return new Response(JSON.stringify({ sources: [source()] }), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				return new Response(JSON.stringify(source()), {
					status: request.method === 'POST' ? 201 : 200,
					headers: { 'content-type': 'application/json' }
				});
			})
		);

		const { createSourcesApi } = await import('../src/lib/sources/client');
		const client = createSourcesApi();
		expect(await client.listSources()).toHaveLength(1);
		await client.createSource({ name: 'docs', paths: ['/data/docs'], excludes: ['*.tmp'] });
		await client.updateSource('source-1', { name: 'docs-v2', paths: ['/data/docs'] });
		await client.deleteSource('source-1');
		const tree = await client.browseTree('/data', true);

		expect(tree.path).toBe('/data');
		expect(tree.entries?.[0]?.name).toBe('docs');
		expect(requests.map((item) => `${item.method} ${item.url}`)).toEqual([
			'GET http://localhost/api/v1/sources',
			'POST http://localhost/api/v1/sources',
			'PUT http://localhost/api/v1/sources/source-1',
			'DELETE http://localhost/api/v1/sources/source-1',
			'GET http://localhost/api/v1/fs/tree?path=%2Fdata&include_files=true'
		]);
		expect(requests.every((item) => item.auth === 'Bearer stored-token')).toBe(true);
		expect(JSON.parse(requests[1].body)).toEqual({
			name: 'docs',
			paths: ['/data/docs'],
			excludes: ['*.tmp']
		});
		expect(JSON.parse(requests[2].body)).toEqual({ name: 'docs-v2', paths: ['/data/docs'] });
	});

	it('surfaces 409 conflicts with the HTTP status attached', async () => {
		installStorage().setItem('drey.admin.token', 'stored-token');
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(
						JSON.stringify({ title: 'Conflict', detail: 'source is referenced by 1 backup(s)' }),
						{
							status: 409,
							headers: { 'content-type': 'application/problem+json' }
						}
					)
			)
		);

		const { createSourcesApi } = await import('../src/lib/sources/client');
		const flow = await import('../src/lib/sources/flow');
		const error = await createSourcesApi()
			.deleteSource('source-1')
			.catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(flow.SourceApiError);
		expect((error as SourceApiError).status).toBe(409);
		expect((error as SourceApiError).message).toBe('source is referenced by 1 backup(s)');
	});
});
