import { beforeEach, describe, expect, it, vi } from 'vitest';
import appShellSource from '../src/lib/components/AppShell.svelte?raw';
import fileTreeSource from '../src/lib/components/FileTree.svelte?raw';
import sourceTreeSource from '../src/routes/sources/SourceTree.svelte?raw';
import sourceEditorSource from '../src/routes/sources/SourceEditor.svelte?raw';
import sourceDetailSource from '../src/routes/sources/[id]/+page.svelte?raw';
import sourceDeleteDialogSource from '../src/routes/sources/DeleteSourceDialog.svelte?raw';
import sourcesPageSource from '../src/routes/sources/+page.svelte?raw';
import {
	canonicalTreePath,
	entryCanExpand,
	entryIsDirectory,
	entryKey,
	entryTypeLabel,
	flattenFileTree,
	isPathInside,
	isTreePathChecked,
	normalizeTreeSelection,
	selectTreePath,
	selectionStateForPath,
	unselectTreePath,
	type FileTreeEntry
} from '../src/lib/components/file-tree';
import {
	LOCAL_HOST_VALUE,
	SOURCE_DELETE_CONFLICT_MESSAGE,
	addPresetExclude,
	agentHostAvailability,
	agentIdToHostValue,
	buildSourcePayload,
	canLocatePath,
	canonicalTreePath as flowCanonicalTreePath,
	cloneSourceDraft,
	createSource,
	createSourcesState,
	deleteSource,
	describeError,
	emptySourceDraft,
	emptySourceForm,
	excludesToText,
	hostValueToAgentId,
	isBrowseRootForbiddenError,
	isConflictError,
	isPathMissing,
	isSourceDraftDirty,
	loadSources,
	normalizeDefaultSourceDir,
	normalizeSourcePaths,
	parseConflictBackupNames,
	resolveAgentName,
	resolveConflictBackupRefs,
	resolveLocalInitialBrowseRequest,
	parseExcludeLines,
	parseSourceList,
	previewToggleAction,
	selectableAgentsForSource,
	selectedSource,
	sortSources,
	sourceDraftToPayload,
	sourcePathError,
	sourcePathErrorCode,
	sourcePathSummary,
	sourceToCanonicalYaml,
	sourceToDraft,
	sourceToForm,
	sourceTreeErrorKind,
	loadTreeAncestorsWithinRoot,
	treeAncestorPaths,
	treeAncestorPathsWithinRoot,
	treeNavigationState,
	treeParentPath,
	treeSelectionOptions,
	validateSourceDraft,
	validateSourceName,
	yamlCopyBlockReason,
	type FsTreeResponse,
	type Source,
	type SourceBackupRef,
	type SourcesApi
} from '../src/lib/sources/flow';
import { SourceApiError } from '../src/lib/sources/flow';
import { createSourcesApi } from '../src/lib/sources/client';
import { createMockSourcesApi } from '../src/lib/sources/mock';

const CREATED_AT = '2026-01-02T03:04:05Z';

function source(overrides: Partial<Source> = {}): Source {
	return {
		id: 'source-1',
		name: 'personal-data',
		paths: ['/srv/data/docs', '/srv/backup'],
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
		getSource: vi.fn(async (id) =>
			source({ ...sources.find((item) => item.id === id), missing_paths: ['/srv/missing'] })
		),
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
						has_children: false,
						...(includeFiles ? { size: 1024 } : {})
					}
				],
				truncated: false
			})
		),
		browseAgentTree: vi.fn(
			async (_agentId: string, path?: string, includeFiles?: boolean): Promise<FsTreeResponse> => ({
				path: path ?? '/',
				entries: [
					{
						name: includeFiles ? 'remote.txt' : 'data',
						path: `${path ?? '/'}${includeFiles ? 'remote.txt' : 'data'}`,
						is_dir: !includeFiles,
						has_children: false,
						...(includeFiles ? { size: 512 } : {})
					}
				],
				truncated: false
			})
		),
		getDefaultSourceDir: vi.fn(async () => '/'),
		listBackups: vi.fn(async (): Promise<SourceBackupRef[]> => [
			{ id: 'bk-1', name: 'home-documents', source_id: 'source-1', status: 'success' }
		])
	};
}

describe('source validation and payload mapping', () => {
	it('builds a normalized source payload from selected paths and excludes', () => {
		const result = buildSourcePayload({
			name: '  personal-data  ',
			paths: [' /srv/data ', '/srv/backup', '/srv/data'],
			excludes: '*.tmp\n/srv/data/.cache, *.log',
			managedBy: ' ui '
		});
		expect(result).toEqual({
			ok: true,
			payload: {
				name: 'personal-data',
				paths: ['/srv/data', '/srv/backup'],
				excludes: ['*.tmp', '/srv/data/.cache', '*.log'],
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
		expect(
			buildSourcePayload({ ...emptySourceForm(), name: 'docs', paths: ['relative/path'] })
		).toEqual({ ok: false, error: 'Source path must be absolute: relative/path' });
		expect(
			buildSourcePayload({ ...emptySourceForm(), name: 'docs', paths: ['/srv/../etc'] })
		).toEqual({ ok: false, error: 'Source path must not contain "..": /srv/../etc' });
		expect(
			buildSourcePayload({ ...emptySourceForm(), name: 'docs', paths: ['/data\u0000x'] })
		).toEqual({ ok: false, error: 'Source paths must not contain control characters.' });
		expect(
			buildSourcePayload({
				...emptySourceForm(),
				name: 'docs',
				paths: ['/data'],
				excludes: '/srv/../cache'
			})
		).toEqual({ ok: false, error: 'Exclude pattern must not contain "..": /srv/../cache' });
	});

	it('normalizes paths, validates entries and maps forms/drafts', () => {
		expect(sourcePathError(' /data ')).toBeNull();
		expect(sourcePathError('')).toContain('absolute');
		expect(sourcePathError('data')).toContain('absolute');
		expect(sourcePathError('/data/../etc')).toContain('..');
		expect(sourcePathError('/data\u0000')).toContain('control');
		expect(normalizeSourcePaths(['/a', ' /a ', '/b', ''])).toEqual({ paths: ['/a', '/b'] });
		expect(normalizeSourcePaths([''])).toEqual({ error: 'Add at least one source path.' });
		expect(parseSourceList('*.tmp, /cache\n*.log')).toEqual(['*.tmp', '/cache', '*.log']);
		expect(parseExcludeLines('*.tmp\n\n .git/ \n')).toEqual(['*.tmp', '.git/']);
		expect(excludesToText(['a', 'b'])).toBe('a\nb');
		expect(addPresetExclude(['a'], 'b')).toEqual(['a', 'b']);
		expect(addPresetExclude(['a', 'b'], 'a')).toEqual(['b']);
		expect(sourceToForm(source())).toEqual({
			name: 'personal-data',
			paths: ['/srv/data/docs', '/srv/backup'],
			excludes: '*.tmp',
			managedBy: 'ui'
		});
		expect(sourceToDraft(source())).toEqual({
			name: 'personal-data',
			paths: ['/srv/data/docs', '/srv/backup'],
			excludes: ['*.tmp']
		});
		expect(cloneSourceDraft(emptySourceDraft())).toEqual(emptySourceDraft());
		expect(sourceDraftToPayload(sourceToDraft(source()))).toEqual({
			name: 'personal-data',
			paths: ['/srv/data/docs', '/srv/backup'],
			excludes: ['*.tmp']
		});
	});
});

describe('source draft validation, YAML and conflict parsing', () => {
	it('validates names, paths and exclude patterns for drafts', () => {
		const existing = [{ id: 'src-1', name: 'Core' }];
		expect(validateSourceName('', existing)).toBe('required');
		expect(validateSourceName('core', existing)).toBe('duplicate');
		expect(validateSourceName('core', existing, 'src-1')).toBeNull();
		expect(validateSourceDraft(emptySourceDraft(), existing).hint).toBe('nameRequired');
		expect(
			validateSourceDraft({ name: 'Core', paths: ['/srv/data'], excludes: [] }, existing).hint
		).toBe('nameDuplicate');
		expect(
			validateSourceDraft({ name: 'Fresh', paths: [], excludes: [] }, existing).hint
		).toBe('needPath');
		expect(
			validateSourceDraft(
				{ name: 'Fresh', paths: ['relative'], excludes: [] },
				existing
			).pathsError
		).toContain('absolute');
		expect(
			validateSourceDraft(
				{ name: 'Fresh', paths: ['/srv/data'], excludes: ['../bad'] },
				existing
			).excludesError
		).toContain('..');
		expect(
			validateSourceDraft(
				{ name: 'Fresh', paths: ['/srv/data'], excludes: ['*.tmp'] },
				existing
			)
		).toMatchObject({ valid: true, hint: 'ready' });

		expect(sourcePathErrorCode('')).toBe('required');
		expect(sourcePathErrorCode('/srv/\u0000')).toBe('control');
		expect(sourcePathErrorCode('relative')).toBe('absolute');
		expect(sourcePathErrorCode('/srv/../etc')).toBe('parent');
		expect(sourcePathErrorCode('/srv/data')).toBeNull();

		expect(
			validateSourceDraft({ name: 'Fresh', paths: [], excludes: [] }, existing)
		).toMatchObject({ valid: false, hint: 'needPath', pathsErrorCode: 'required' });
		expect(
			validateSourceDraft({ name: 'Fresh', paths: ['relative'], excludes: [] }, existing)
		).toMatchObject({
			valid: false,
			hint: 'invalidPaths',
			pathsErrorCode: 'absolute',
			pathsErrorPath: 'relative'
		});
		expect(
			validateSourceDraft({ name: 'Fresh', paths: ['/srv/data'], excludes: ['../bad'] }, existing)
		).toMatchObject({
			valid: false,
			hint: 'invalidExcludes',
			excludesErrorCode: 'parent',
			excludesErrorPattern: '../bad'
		});
		expect(
			validateSourceDraft(
				{ name: 'Fresh', paths: ['/srv/data'], excludes: ['bad\u0000pattern'] },
				existing
			)
		).toMatchObject({ valid: false, hint: 'invalidExcludes', excludesErrorCode: 'control' });
	});

	it('generates read-only canonical Sources YAML preview', () => {
		const yaml = sourceToCanonicalYaml({
			name: 'Core',
			paths: ['/srv/data/docs', '/etc/drey'],
			excludes: ['.DS_Store', 'node_modules/', '*.tmp']
		});
		expect(yaml).toContain('version: 1');
		expect(yaml).toContain('sources:');
		expect(yaml).toContain('- name: Core');
		expect(yaml).toContain('- /srv/data/docs');
		expect(yaml).toContain("- '.DS_Store'");
		expect(yaml).toContain('- node_modules/');
		expect(yaml).toContain("- '*.tmp'");
		const empty = sourceToCanonicalYaml({ name: '', paths: [], excludes: [] });
		expect(empty).toContain('name: untitled-source');
		expect(empty).toContain('paths: []');
	});

	it('parses backup names from 409 conflict details', () => {
		expect(
			parseConflictBackupNames('Source is still referenced by backups: home-documents, media-library')
		).toEqual(['home-documents', 'media-library']);
		expect(
			parseConflictBackupNames(
				'store: conflict: source "Core" is referenced by backups: home-documents, media-library'
			)
		).toEqual(['home-documents', 'media-library']);
		expect(
			parseConflictBackupNames(
				'store: conflict: source "Core" is referenced by backups: home-documents, home-documents, media-library'
			)
		).toEqual(['home-documents', 'media-library']);
		expect(
			parseConflictBackupNames(
				'store: conflict: source "Core" is referenced by backups: home-documents'
			)
		).toEqual(['home-documents']);
		expect(
			parseConflictBackupNames(
				'store: source "Core" is referenced by backups: store: "home-documents", \'media-library\''
			)
		).toEqual(['home-documents', 'media-library']);
		expect(parseConflictBackupNames('conflict [alpha, beta]')).toEqual(['alpha', 'beta']);
		expect(parseConflictBackupNames('')).toEqual([]);
		expect(parseConflictBackupNames('referenced by 2 backup(s)')).toEqual([]);
	});

	it('resolves 409 backup names to real backup ids and leaves unknown names non-linkable', () => {
		const backups: SourceBackupRef[] = [
			{ id: 'bkp-uuid-1', name: 'home-documents', source_id: 'source-1', status: 'success' },
			{ id: 'bkp-uuid-2', name: 'media-library', source_id: 'source-2' }
		];
		expect(resolveConflictBackupRefs(['home-documents', 'media-library'], backups, 'source-1')).toEqual([
			{
				id: 'bkp-uuid-1',
				name: 'home-documents',
				source_id: 'source-1',
				status: 'success'
			},
			{ id: 'bkp-uuid-2', name: 'media-library', source_id: 'source-2' }
		]);
		expect(resolveConflictBackupRefs(['home-documents', 'ghost-backup'], backups, 'source-1')).toEqual([
			{
				id: 'bkp-uuid-1',
				name: 'home-documents',
				source_id: 'source-1',
				status: 'success'
			},
			{ id: '', name: 'ghost-backup', source_id: 'source-1' }
		]);
		expect(resolveConflictBackupRefs([], backups)).toEqual([]);
	});

	it('detects missing paths and builds locate ancestor chains', () => {
		expect(isPathMissing('/srv/data/docs', ['/srv/data/docs'])).toBe(true);
		expect(isPathMissing('/srv/data/docs/', ['/srv/data/docs'])).toBe(true);
		expect(isPathMissing('/srv/data', ['/srv/missing'])).toBe(false);
		expect(isPathMissing('/srv/data', undefined)).toBe(false);
		expect(treeAncestorPaths('/srv/data/docs')).toEqual(['/srv', '/srv/data']);
		expect(treeAncestorPaths('/')).toEqual([]);
		expect(treeAncestorPathsWithinRoot('/srv/data/docs', '/srv')).toEqual(['/srv/data']);
		expect(treeAncestorPathsWithinRoot('/srv/data/docs', '/tmp/root')).toEqual([]);
		expect(treeAncestorPathsWithinRoot('/tmp/root/a/file.txt', '/tmp/root')).toEqual([
			'/tmp/root/a'
		]);
		expect(treeParentPath('/srv/data/docs')).toBe('/srv/data');
		expect(treeParentPath('/srv')).toBe('/');
		expect(treeParentPath('/')).toBeNull();
		expect(canLocatePath('/srv/data', [])).toBe(true);
		expect(canLocatePath('/srv/missing', ['/srv/missing'])).toBe(false);
		expect(flowCanonicalTreePath('/srv/data/')).toBe('/srv/data');
	});

	it('locates tree ancestors within the browse root and skips forbidden 403 ancestors', async () => {
		const requested: string[] = [];
		const result = await loadTreeAncestorsWithinRoot(
			'/tmp/root/a/b/file.txt',
			'/tmp/root',
			async (path) => {
				requested.push(path);
				if (path === '/tmp/root/a') {
					throw new SourceApiError('403 forbidden', 403);
				}
				return {
					path,
					entries: [
						{ name: 'file.txt', path: `${path}/file.txt`, is_dir: false, has_children: false }
					],
					truncated: false
				};
			}
		);
		expect(requested).toEqual(['/tmp/root/a', '/tmp/root/a/b']);
		expect(result.expandedPaths).toEqual(['/tmp/root/a/b']);
		expect(result.childrenByPath['/tmp/root/a']).toBeUndefined();
		expect(result.childrenByPath['/tmp/root/a/b']).toHaveLength(1);

		const isolated = await loadTreeAncestorsWithinRoot('/tmp/other/a/b', '/tmp/root', async (path) => {
			requested.push(path);
			return { path, entries: [], truncated: false };
		});
		expect(isolated.expandedPaths).toEqual([]);
		expect(requested).not.toContain('/tmp');
	});

	it('computes path summaries and sorts sources', () => {
		expect(sourcePathSummary(source())).toBe('2 paths');
		expect(sourcePathSummary(source({ paths: ['/a'] }))).toBe('1 path');
		expect(sortSources([source({ id: '2', name: 'zeta' }), source({ id: '1', name: 'alpha' })])).toEqual([
			source({ id: '1', name: 'alpha' }),
			source({ id: '2', name: 'zeta' })
		]);
		expect(treeSelectionOptions('/srv', new Set(['/srv/data']))).toEqual({
			nonCollapsiblePaths: ['/srv'],
			incompletePaths: ['/srv/data']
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
	});

	it('creates, updates and deletes a source', async () => {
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

		const updated = await updateSourceSourceHelper(api, state, created!.id);
		expect(updated).toBe(true);

		const deleted = await deleteSource(state, api, created!.id);
		expect(deleted).toBe(true);
		expect(api.deleteSource).toHaveBeenCalledWith(created!.id);
		expect(state.sources.some((item) => item.id === created!.id)).toBe(false);
	});

	it('handles 409 conflict cleanly when deleting a referenced source', async () => {
		const api = createFakeApi();
		vi.mocked(api.deleteSource).mockRejectedValueOnce(
			new SourceApiError(
				'store: conflict: source "personal-data" is referenced by backups: home-documents',
				409
			)
		);
		const state = createSourcesState();
		await loadSources(state, api);
		const deleted = await deleteSource(state, api, 'source-1');
		expect(deleted).toBe(false);
		expect(state.sources).toHaveLength(1);
		expect(state.deleteConflict).toBe(true);
		expect(state.error).toBe(SOURCE_DELETE_CONFLICT_MESSAGE);
		expect(isConflictError(new SourceApiError('conflict', 409))).toBe(true);
		expect(isConflictError(new Error('plain failure'))).toBe(false);
		expect(describeError('raw')).toBe('raw');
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

async function updateSourceSourceHelper(
	api: SourcesApi,
	state: ReturnType<typeof createSourcesState>,
	id: string
): Promise<boolean> {
	const updated = await api.updateSource(id, {
		name: 'photos-v2',
		paths: ['/srv/photos'],
		excludes: []
	});
	state.sources = state.sources.map((item) => (item.id === id ? updated : item));
	return state.sources.some((item) => item.id === id && item.name === 'photos-v2');
}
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

describe('source preview lazy loading (#169)', () => {
	it('decides collapse, cache-hit expand and lazy load actions', () => {
		expect(previewToggleAction('/srv/data', new Set(['/srv/data']), {})).toBe('collapse');
		expect(previewToggleAction('/srv/data', new Set(), { '/srv/data': [] })).toBe('expand');
		expect(previewToggleAction('/srv/data', new Set(), {})).toBe('load');
	});

	it('clears stale tree loading state in collapse and cache-hit branches', () => {
		const body = sourceDetailSource.slice(
			sourceDetailSource.indexOf('async function togglePreview'),
			sourceDetailSource.indexOf('async function copyYaml')
		);
		expect(body).toContain('previewToggleAction');
		expect(body).toContain("if (action === 'collapse')");
		expect(body).toContain("if (action === 'expand')");
		const collapseBranch = body.slice(
			body.indexOf("if (action === 'collapse')"),
			body.indexOf("if (action === 'expand')")
		);
		expect(collapseBranch).toContain('treeLoadingPath = null;');
		const expandBranch = body.slice(body.indexOf("if (action === 'expand')"));
		expect(expandBranch).toContain('treeLoadingPath = null;');
		expect(sourceDetailSource).toContain('treeLoadingPath = null;');
	});
});

describe('sources UI source contracts', () => {
	it('keeps Sources in the six-item AppShell navigation', () => {
		expect(appShellSource).toContain("href: '/sources'");
		expect(appShellSource).toContain("labelKey: 'nav.sources'");
	});

	it('renders the prototype 4-column list Source/Paths/Excludes/Used By without dual-track YAML import', () => {
		expect(sourcesPageSource).toContain('createSourcesApi');
		expect(sourcesPageSource).toContain('sources.list.colSource');
		expect(sourcesPageSource).toContain('sources.list.colPaths');
		expect(sourcesPageSource).toContain('sources.list.colExcludes');
		expect(sourcesPageSource).toContain('sources.list.colUsedBy');
		expect(sourcesPageSource).not.toContain('sources.list.colActions');
		expect(sourcesPageSource).toContain('{backup.name}');
		expect(sourcesPageSource).toContain('sources.badge.yaml');
		expect(sourcesPageSource).not.toContain(['EntityYaml', 'Dialog'].join(''));
		expect(sourcesPageSource).not.toContain('Import YAML');
		expect(sourcesPageSource).not.toContain('View YAML');
		expect(sourcesPageSource).not.toContain('Edit YAML');
		expect(sourcesPageSource).toContain('/sources/${encodeURIComponent(source.id)}');
		expect(sourcesPageSource).not.toContain('SourceFormDialog');
		expect(sourcesPageSource).not.toContain('{source.id}');
	});

	it('renders the read-only detail page with missing path badges, preview, used-by protection and YAML', () => {
		expect(sourceDetailSource).toContain('createSourcesApi');
		expect(sourceDetailSource).toContain('sources.detail.previewTitle');
		expect(sourceDetailSource).toContain('SourceTree');
		expect(sourceDetailSource).toContain('isPathMissing');
		expect(sourceDetailSource).toContain('sources.missing.badge');
		expect(sourceDetailSource).toContain('sources.missing.tooltip');
		expect(sourceDetailSource).toContain('sources.detail.usedByDeleteTooltip');
		expect(sourceDetailSource).toContain('sources.detail.usedByNotice');
		expect(sourceDetailSource).toContain('DeleteSourceDialog');
		expect(sourceDetailSource).not.toContain('DetachConfirmDialog');
		expect(sourceDetailSource).not.toContain('sources.detail.detach');
		expect(sourceDetailSource).toContain('gitManagedTitle');
		expect(sourceDetailSource).not.toContain(['EntityYaml', 'Dialog'].join(''));
		expect(sourceDetailSource).not.toContain('mode={yamlMode}');
		expect(sourceDetailSource).toContain('sourceToCanonicalYaml');
		expect(sourceDetailSource).toContain('sources.config.gitopsBanner');
		expect(sourceDetailSource).toContain('copyYaml');
		expect(sourceDetailSource).toContain('sources.detail.yamlTitle');
		expect(sourceDetailSource).toContain('sources.detail.copyYaml');
		expect(sourceDetailSource).toContain('/config');
		expect(sourceDetailSource).toContain('copyTextToClipboard');
		expect(sourceDetailSource).toContain('loadSeq');
		expect(sourceDetailSource).toContain('{#snippet child({ props })}');
		expect(sourceDetailSource).not.toContain('navigator.clipboard');
		expect(sourceDetailSource).not.toContain('>{source.id}<');
		expect(sourceDetailSource).not.toContain('#{source.id}');
	});

	it('renders the New/Config editor with tri-state lazy tree, locate, presets, YAML and guard', () => {
		expect(sourceEditorSource).toContain('createSourcesApi');
		expect(sourceEditorSource).toContain('SourceTree');
		expect(sourceEditorSource).toContain('selectTreePath');
		expect(sourceEditorSource).toContain('unselectTreePath');
		expect(sourceEditorSource).toContain('loadTreeAncestorsWithinRoot');
		expect(sourceEditorSource).toContain('locateInTree');
		expect(sourceEditorSource).toContain('scrollIntoView');
		expect(sourceEditorSource).toContain('sourceToCanonicalYaml');
		expect(sourceEditorSource).toContain('sources.config.excludes.title');
		expect(sourceEditorSource).toContain("'.DS_Store'");
		expect(sourceEditorSource).toContain("'node_modules/'");
		expect(sourceEditorSource).toContain("'.git/'");
		expect(sourceEditorSource).toContain("'*.tmp'");
		expect(sourceEditorSource).toContain("'__pycache__/'");
		expect(sourceEditorSource).toContain('sources.config.selected.title');
		expect(sourceEditorSource).toContain('sources.missing.badge');
		expect(sourceEditorSource).toContain('sources.missing.tooltip');
		expect(sourceEditorSource).toContain('sources.config.yaml.copy');
		expect(sourceEditorSource).toContain('beforeNavigate');
		expect(sourceEditorSource).toContain('leaveDialogOpen');
		expect(sourceEditorSource).toContain('sources.config.unsaved.title');
		expect(sourceEditorSource).toContain('sources.config.action.create');
		expect(sourceEditorSource).toContain('sources.config.action.save');
		expect(sourceEditorSource).toContain('sources.config.action.invalidPaths');
		expect(sourceEditorSource).toContain('sources.config.action.invalidExcludes');
		expect(sourceEditorSource).toContain('validation.excludesError');
		expect(sourceEditorSource).toContain('validation.pathsError');
		expect(sourceEditorSource).toContain('pathsTouched');
		expect(sourceEditorSource).toContain('saveAttempted');
		expect(sourceEditorSource).toContain(
			"validation.pathsError && (mode === 'config' || pathsTouched || saveAttempted)"
		);
		expect(sourceEditorSource).toContain('excludeErrorText');
		expect(sourceEditorSource).toContain('pathErrorText');
		expect(sourceEditorSource).toContain('sources.errors.pathRequired');
		expect(sourceEditorSource).toContain('sources.errors.pathControl');
		expect(sourceEditorSource).toContain('sources.errors.pathAbsolute');
		expect(sourceEditorSource).toContain('sources.errors.pathParent');
		expect(sourceEditorSource).toContain('sources.errors.excludeControl');
		expect(sourceEditorSource).toContain('sources.errors.excludeParent');
		expect(sourceEditorSource).toContain('for="source-excludes"');
		expect(sourceEditorSource).toContain('id="source-excludes"');
		expect(sourceEditorSource).toContain('copyTextToClipboard');
		expect(sourceEditorSource).toContain('{#snippet child({ props })}');
		expect(sourceEditorSource).not.toContain('navigator.clipboard');
		expect(sourceEditorSource).toContain('disabled={!editable || saving}');
		expect(sourceEditorSource).toContain('DeleteSourceDialog');
		expect(sourceEditorSource).toContain('parseConflictBackupNames(message)');
		expect(sourceEditorSource).toContain('resolveConflictBackupRefs(names, currentBackups, sourceId)');
		expect(sourceEditorSource).toContain('api.listBackups()');
		expect(sourceEditorSource).not.toContain('id: name');
		expect(sourceEditorSource).toContain('{#if backup.id}');
		expect(sourceEditorSource).toContain('href={`/backups/${encodeURIComponent(backup.id)}`}');
		expect(sourceEditorSource).toContain("{backup.name}");
		expect(sourceEditorSource).toContain('xl:grid-cols-[minmax(0,1fr)_390px]');
		expect(sourceEditorSource).not.toContain('type="number"');
		expect(sourceEditorSource).not.toContain('SourceFormDialog');
	});

	it('uses shadcn primitives for the tri-state tree and required delete confirmation', () => {
		expect(sourceTreeSource).toContain('$lib/components/ui/checkbox');
		expect(sourceTreeSource).toContain('indeterminate');
		expect(sourceTreeSource).toContain('selectionStateForPath');
		expect(sourceTreeSource).toContain('data-tree-row');
		expect(sourceTreeSource).toContain('formatBytes');
		expect(sourceTreeSource).toContain("directory ? '' : formatBytes");
		expect(sourceDeleteDialogSource).toContain('AlertDialog.Root');
		expect(sourceDeleteDialogSource).toContain('typed === sourceName');
		expect(sourceDeleteDialogSource).toContain('sources.delete.confirm');
		expect(sourceDeleteDialogSource).toContain('sources.delete.description');
	});
});

describe('Mock Sources client', () => {
	it('serves list, detail missing_paths and filed sizes only on files', async () => {
		const api = createMockSourcesApi();
		const list = await api.listSources();
		expect(list.map((item) => item.name)).toEqual(
			expect.arrayContaining(['Core', 'Workspaces', 'cli-demo-source', 'Scratch'])
		);
		expect(list.find((item) => item.name === 'Core')?.missing_paths).toBeUndefined();
		const detail = await api.getSource('src-work');
		expect(detail.missing_paths).toContain('/srv/missing/legacy.tar');
		const core = await api.getSource('src-core');
		expect('missing_paths' in core).toBe(false);
		expect(core.missing_paths).toBeUndefined();

		const tree = await api.browseTree(undefined, true);
		const dir = tree.entries.find((entry) => entry.name === 'srv');
		expect(dir && 'size' in dir).toBe(false);
		const deeper = await api.browseTree('/srv/data/docs', true);
		const file = deeper.entries.find((entry) => entry.name === 'README.md');
		expect(file && typeof file.size).toBe('number');
		const dirsOnly = await api.browseTree('/srv/data', false);
		expect(dirsOnly.entries.every((entry) => entry.is_dir)).toBe(true);
		await expect(api.browseTree('/srv/missing/legacy.tar', true)).rejects.toMatchObject({ status: 404 });
	});

	it('creates, updates and enforces 409 deletion conflicts with backup names', async () => {
		const api = createMockSourcesApi();
		const created = await api.createSource({
			name: 'New source',
			paths: ['/srv/data/docs'],
			excludes: ['*.tmp']
		});
		expect(created.name).toBe('New source');
		const updated = await api.updateSource(created.id, { name: 'Renamed' });
		expect(updated.name).toBe('Renamed');

		const conflict = await api.deleteSource('src-core').catch((caught: unknown) => caught);
		expect(conflict).toBeInstanceOf(SourceApiError);
		expect((conflict as SourceApiError).status).toBe(409);
		expect((conflict as SourceApiError).message).toContain('home-documents');
		expect(parseConflictBackupNames((conflict as SourceApiError).message)).toContain('home-documents');

		await expect(api.deleteSource('src-scratch')).resolves.toBeUndefined();
		const backups = await api.listBackups();
		expect(backups.some((backup) => backup.source_id === 'src-core')).toBe(true);
	});

	it('persists agent_id and serves remote tree and default source dir in mock client', async () => {
		const api = createMockSourcesApi();
		expect(await api.getDefaultSourceDir()).toBe('/');
		const created = await api.createSource({
			name: 'remote-src',
			paths: ['/nonexistent-on-server/data'],
			excludes: [],
			agent_id: 'ag-1'
		});
		expect(created.agent_id).toBe('ag-1');
		expect(created.missing_paths).toBeUndefined();

		const remoteTree = await api.browseAgentTree('ag-1', '/srv/data', true);
		expect(remoteTree.path).toBe('/srv/data');
		expect(remoteTree.entries.length).toBeGreaterThan(0);

		const cleared = await api.updateSource(created.id, { agent_id: '' });
		expect(cleared.agent_id).toBeUndefined();
	});
});

describe('execution host selector, remote tree errors and navigation (#240)', () => {
	const agents = [
		{ id: 'ag-revoked', name: 'old-box', online: false, revoked_at: '2026-12-01T00:00:00Z' },
		{ id: 'ag-offline', name: 'pve-vm2', online: false, last_seen_at: '2026-12-20T00:00:00Z' },
		{ id: 'ag-online', name: 'pve-vm1', online: true, last_seen_at: '2026-12-25T00:00:00Z' }
	];

	it('maps host sentinel values and excludes revoked agents from dropdown options', () => {
		expect(LOCAL_HOST_VALUE).toBe('__local__');
		expect(hostValueToAgentId(LOCAL_HOST_VALUE)).toBe('');
		expect(hostValueToAgentId('')).toBe('');
		expect(hostValueToAgentId(' ag-online ')).toBe('ag-online');
		expect(agentIdToHostValue('')).toBe(LOCAL_HOST_VALUE);
		expect(agentIdToHostValue(undefined)).toBe(LOCAL_HOST_VALUE);
		expect(agentIdToHostValue('ag-online')).toBe('ag-online');

		expect(selectableAgentsForSource(agents).map((agent) => agent.id)).toEqual([
			'ag-online',
			'ag-offline'
		]);
		expect(agentHostAvailability('', agents)).toBe('local');
		expect(agentHostAvailability('ag-online', agents)).toBe('online');
		expect(agentHostAvailability('ag-offline', agents)).toBe('offline');
		expect(agentHostAvailability('ag-revoked', agents)).toBe('revoked');
		expect(agentHostAvailability('ag-missing', agents)).toBe('unknown');
		expect(resolveAgentName('ag-online', agents)).toBe('pve-vm1');
		expect(resolveAgentName('', agents)).toBe('');
		expect(resolveAgentName('ag-missing', agents)).toBe('');
	});

	it('tracks agent_id in draft, dirty checks, payload and YAML preview', () => {
		const remote = source({ agent_id: 'ag-online', paths: ['/data'] });
		const draft = sourceToDraft(remote);
		expect(draft.agent_id).toBe('ag-online');
		expect(sourceDraftToPayload(draft)).toMatchObject({ agent_id: 'ag-online' });
		expect(isSourceDraftDirty(draft, cloneSourceDraft(draft))).toBe(false);
		expect(isSourceDraftDirty({ ...draft, agent_id: '' }, draft)).toBe(true);

		const localYaml = sourceToCanonicalYaml({ name: 'local-src', paths: ['/srv/data'], excludes: [] });
		expect(localYaml).not.toContain('agent_name:');
		const remoteYaml = sourceToCanonicalYaml(
			{ name: 'remote-src', paths: ['/data'], excludes: [] },
			'pve-vm1'
		);
		expect(remoteYaml).toContain('  - name: remote-src\n    agent_name: pve-vm1\n');
	});

	it('classifies remote tree and browse-root 403 errors cleanly', () => {
		expect(sourceTreeErrorKind(new SourceApiError('agent is offline', 503, 'agent_offline'))).toBe(
			'agent_offline'
		);
		expect(sourceTreeErrorKind(new SourceApiError('agent is revoked', 409, 'agent_revoked'))).toBe(
			'agent_revoked'
		);
		expect(sourceTreeErrorKind(new SourceApiError('timed out', 504, 'agent_timeout'))).toBe(
			'agent_timeout'
		);
		expect(sourceTreeErrorKind(new SourceApiError('boom', 502, 'agent_error'))).toBe('agent_error');
		expect(sourceTreeErrorKind(new SourceApiError('outside roots', 403))).toBe('forbidden');
		expect(sourceTreeErrorKind(new SourceApiError('missing', 404))).toBe('not_found');
		expect(sourceTreeErrorKind(new Error('network down'))).toBe('generic');
		expect(isBrowseRootForbiddenError(new SourceApiError('forbidden', 403))).toBe(true);
		expect(isBrowseRootForbiddenError(new SourceApiError('not found', 404))).toBe(false);
	});

	it('computes default source dir and parent/root navigation states', () => {
		expect(normalizeDefaultSourceDir(undefined)).toBe('/');
		expect(normalizeDefaultSourceDir('  ')).toBe('/');
		expect(normalizeDefaultSourceDir('/sources/')).toBe('/sources');

		expect(treeNavigationState('/')).toEqual({
			canonical: '/',
			parentPath: null,
			canGoUp: false,
			canGoRoot: false
		});
		expect(treeNavigationState('/sources')).toEqual({
			canonical: '/sources',
			parentPath: '/',
			canGoUp: true,
			canGoRoot: true
		});
		expect(treeNavigationState('/srv/data', { parentForbidden: true })).toEqual({
			canonical: '/srv/data',
			parentPath: '/srv',
			canGoUp: false,
			canGoRoot: true
		});
		expect(treeNavigationState('/srv/data', { rootForbidden: true })).toEqual({
			canonical: '/srv/data',
			parentPath: '/srv',
			canGoUp: true,
			canGoRoot: false
		});
		expect(treeNavigationState('/srv/data', { loading: true })).toEqual({
			canonical: '/srv/data',
			parentPath: '/srv',
			canGoUp: false,
			canGoRoot: false
		});
	});

	it('wires Host selector, remote tree, navigation and localized errors in SourceEditor and detail page', () => {
		expect(sourceEditorSource).toContain('sources.config.field.host');
		expect(sourceEditorSource).toContain('sources.config.field.hostLocal');
		expect(sourceEditorSource).toContain('selectableAgentsForSource');
		expect(sourceEditorSource).toContain('browseAgentTree');
		expect(sourceEditorSource).toContain('getDefaultSourceDir');
		expect(sourceEditorSource).toContain('goParentDir');
		expect(sourceEditorSource).toContain('goRootDir');
		expect(sourceEditorSource).toContain('sources.config.host.offlineBanner');
		expect(sourceEditorSource).toContain('sources.config.host.revokedBanner');
		expect(sourceEditorSource).toContain('sources.config.host.switchedKeepPaths');
		expect(sourceEditorSource).toContain('sources.config.tree.browseRootBoundary');
		expect(sourceEditorSource).toContain('sources.config.tree.errorAgentOffline');
		expect(sourceEditorSource).toContain('sources.config.tree.errorAgentRevoked');
		expect(sourceEditorSource).toContain('sources.config.tree.errorAgentTimeout');
		expect(sourceEditorSource).toContain('sources.config.tree.errorPermissionDenied');
		expect(sourceEditorSource).toContain('agent_id: agentId');
		expect(sourceEditorSource).toContain('source-tree-current-path');
		expect(sourceEditorSource).toContain('resolveLocalInitialBrowseRequest');
		expect(sourceEditorSource).toContain('yamlCopyBlockReason');
		expect(sourceEditorSource).toContain('retryTreeAction');
		expect(sourceEditorSource).toContain('const savedDraft = cloneSourceDraft(draft)');
		expect(sourceEditorSource).toContain('initial = savedDraft');
		expect(sourceEditorSource).toContain('disabled={!editable || saving}');
		expect(sourceEditorSource).toContain('disabled={!editable || saving || treeLoading || missing}');
		expect(sourceEditorSource).toContain(
			'if (controlsDisabled || treeLoading || !canBrowseHost || !canLocatePath(path, missingPaths))'
		);
		expect(sourceEditorSource).toContain('treeLoading = false;');
		expect(sourceEditorSource).toContain('browseHostTree(targetAgentId, ancestor)');
		expect(sourceDetailSource).toContain('browseAgentTree');
		expect(sourceDetailSource).toContain('sourceTreeErrorKind');
		expect(sourceDetailSource).toContain('yamlCopyBlockReason');
		expect(sourceDetailSource).toContain('sources.config.yaml.blockedAgentsError');
		expect(sourceDetailSource).toContain('sources.badge.localHost');
	});

	it('stops locate ancestor traversal immediately when host switches mid-flight', async () => {
		let active = true;
		const requested: string[] = [];
		const result = await loadTreeAncestorsWithinRoot(
			'/a/b/c/file.txt',
			'/',
			async (ancestor) => {
				requested.push(ancestor);
				// Simulate switching hosts while first ancestor is in flight.
				active = false;
				return { path: ancestor, entries: [], truncated: false };
			},
			() => active
		);
		expect(requested).toEqual(['/a']);
		expect(result.cancelled).toBe(true);
		expect(result.expandedPaths).toEqual([]);
		expect(result.childrenByPath).toEqual({});
	});

	it('resolves local initial browse requests and retry targets without falling back to /', () => {
		expect(resolveLocalInitialBrowseRequest('/sources')).toEqual({
			requested: '/sources',
			retryPath: '/sources',
			allowFallback: true
		});
		expect(resolveLocalInitialBrowseRequest('/sources/')).toEqual({
			requested: '/sources',
			retryPath: '/sources',
			allowFallback: true
		});
		expect(resolveLocalInitialBrowseRequest('/')).toEqual({
			requested: undefined,
			retryPath: '/',
			allowFallback: false
		});
		expect(resolveLocalInitialBrowseRequest('/sources', '/srv/data')).toEqual({
			requested: '/srv/data',
			retryPath: '/srv/data',
			allowFallback: false
		});
	});

	it('blocks YAML copy when a remote source cannot resolve agent_name', () => {
		expect(yamlCopyBlockReason({ agentId: '', agentName: '', agentsLoadError: true })).toBeNull();
		expect(
			yamlCopyBlockReason({ agentId: 'ag-1', agentName: 'pve-vm1', agentsLoadError: false })
		).toBeNull();
		expect(
			yamlCopyBlockReason({ agentId: 'ag-1', agentName: '', agentsLoadError: true })
		).toBe('agents_unavailable');
		expect(
			yamlCopyBlockReason({ agentId: 'ag-1', agentName: '', agentsLoadError: false })
		).toBe('agent_unknown');
	});

	it('distinguishes local vs remote 403/503/504/502 error semantics', () => {
		expect(sourceTreeErrorKind(new SourceApiError('denied', 403), { isRemote: true })).toBe(
			'permission_denied'
		);
		expect(sourceTreeErrorKind(new SourceApiError('outside', 403), { isRemote: false })).toBe(
			'forbidden'
		);
		expect(sourceTreeErrorKind(new SourceApiError('unavailable', 503), { isRemote: false })).toBe(
			'generic'
		);
		expect(sourceTreeErrorKind(new SourceApiError('unavailable', 503), { isRemote: true })).toBe(
			'agent_offline'
		);
		expect(sourceTreeErrorKind(new SourceApiError('timeout', 504), { isRemote: false })).toBe(
			'generic'
		);
		expect(sourceTreeErrorKind(new SourceApiError('timeout', 504), { isRemote: true })).toBe(
			'agent_timeout'
		);
		expect(sourceTreeErrorKind(new SourceApiError('gateway', 502), { isRemote: false })).toBe(
			'generic'
		);
		expect(sourceTreeErrorKind(new SourceApiError('gateway', 502), { isRemote: true })).toBe(
			'agent_error'
		);
	});
});
