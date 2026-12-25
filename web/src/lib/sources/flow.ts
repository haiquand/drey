import type { components } from '$lib/api/schema';

export {
	canonicalTreePath,
	isPathInside,
	isTreePathChecked,
	normalizeTreeSelection,
	selectTreePath,
	selectionStateForPath,
	unselectTreePath,
	type TreeSelectionOptions,
	type TreeSelectionState
} from '$lib/components/file-tree';

import {
	canonicalTreePath,
	isPathInside,
	type TreeSelectionOptions
} from '$lib/components/file-tree';

type SchemaSource = components['schemas']['SourceResponse'];

export interface Source extends Omit<SchemaSource, 'paths' | 'excludes'> {
	paths: string[];
	excludes: string[];
	missing_paths?: string[];
}

export interface FsTreeEntry {
	name: string;
	path: string;
	is_dir: boolean;
	has_children: boolean;
	/** Only present for regular files (contract §2.2). */
	size?: number;
}

export interface FsTreeResponse {
	path: string;
	entries: FsTreeEntry[];
	truncated: boolean;
}

export type CreateSourceRequest = components['schemas']['CreateSourceRequest'];
export type UpdateSourceRequest = components['schemas']['UpdateSourceRequest'];

export interface SourceBackupRef {
	id: string;
	name: string;
	status?: string;
	source_id: string;
	repo_name?: string;
}

export interface SourcesApi {
	listSources(): Promise<Source[]>;
	getSource(id: string): Promise<Source>;
	createSource(input: CreateSourceRequest): Promise<Source>;
	updateSource(id: string, input: UpdateSourceRequest): Promise<Source>;
	deleteSource(id: string): Promise<void>;
	browseTree(path?: string, includeFiles?: boolean): Promise<FsTreeResponse>;
	browseAgentTree(agentId: string, path?: string, includeFiles?: boolean): Promise<FsTreeResponse>;
	getDefaultSourceDir(): Promise<string>;
	listBackups(): Promise<SourceBackupRef[]>;
}

export const LOCAL_HOST_VALUE = '__local__';

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

export class SourceApiError extends Error {
	readonly status: number;
	readonly code: string;

	constructor(message: string, status = 0, code = '') {
		super(message);
		this.name = 'SourceApiError';
		this.status = status;
		this.code = code;
	}
}

export const SOURCE_DELETE_CONFLICT_MESSAGE =
	'This source is still referenced by a backup and cannot be deleted. Update or delete the backup first.';

export interface SourceFormValues {
	name: string;
	paths: string[];
	excludes: string;
	managedBy: string;
}

export interface SourcePayload {
	name: string;
	paths: string[];
	excludes: string[];
	agent_id?: string;
	managed_by?: string;
}

export type SourceValidation =
	| { ok: true; payload: SourcePayload }
	| { ok: false; error: string };

export interface BuildSourcePayloadOptions {
	requireManagedBy?: boolean;
}

export interface SourcesState {
	loading: boolean;
	error: string | null;
	sources: Source[];
	selectedId: string | null;
	mutating: boolean;
	deleteConflict: boolean;
}

export interface SourceDraft {
	name: string;
	paths: string[];
	excludes: string[];
	agent_id?: string;
}

export function createSourcesState(): SourcesState {
	return {
		loading: false,
		error: null,
		sources: [],
		selectedId: null,
		mutating: false,
		deleteConflict: false
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

export function emptySourceForm(): SourceFormValues {
	return {
		name: '',
		paths: [],
		excludes: '',
		managedBy: ''
	};
}

export function sourceToForm(source: Source): SourceFormValues {
	return {
		name: source.name,
		paths: [...(source.paths ?? [])],
		excludes: (source.excludes ?? []).join('\n'),
		managedBy: source.managed_by ?? ''
	};
}

export function emptySourceDraft(): SourceDraft {
	return { name: '', paths: [], excludes: [] };
}

export function sourceToDraft(
	source: Pick<Source, 'name' | 'paths' | 'excludes' | 'agent_id'>
): SourceDraft {
	const agentId = (source.agent_id ?? '').trim();
	return {
		name: source.name,
		paths: [...(source.paths ?? [])],
		excludes: [...(source.excludes ?? [])],
		...(agentId ? { agent_id: agentId } : {})
	};
}

export function cloneSourceDraft(draft: SourceDraft): SourceDraft {
	const agentId = (draft.agent_id ?? '').trim();
	return {
		name: draft.name,
		paths: [...draft.paths],
		excludes: [...draft.excludes],
		...(agentId ? { agent_id: agentId } : {})
	};
}

export function isSourceDraftDirty(draft: SourceDraft, initial: SourceDraft): boolean {
	if (draft.name !== initial.name) return true;
	if ((draft.agent_id ?? '').trim() !== (initial.agent_id ?? '').trim()) return true;
	if (draft.paths.length !== initial.paths.length) return true;
	if (draft.paths.some((path, index) => path !== initial.paths[index])) return true;
	if (draft.excludes.length !== initial.excludes.length) return true;
	return draft.excludes.some((pattern, index) => pattern !== initial.excludes[index]);
}

/** Splits newline/comma separated textarea input into trimmed entries. */
export function parseSourceList(raw: string): string[] {
	return raw
		.split(/[\n,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
}

export function parseExcludeLines(raw: string): string[] {
	return raw
		.split(/\r?\n/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
}

export function excludesToText(excludes: readonly string[]): string {
	return excludes.join('\n');
}

export function addPresetExclude(excludes: readonly string[], preset: string): string[] {
	return excludes.includes(preset) ? excludes.filter((entry) => entry !== preset) : [...excludes, preset];
}

function hasParentSegment(value: string): boolean {
	return value.split(/[\\/]/).includes('..');
}

export type SourcePathErrorCode = 'required' | 'control' | 'absolute' | 'parent';

export function sourcePathErrorCode(raw: string): SourcePathErrorCode | null {
	const path = raw.trim();
	if (!path) return 'required';
	if (CONTROL_CHARS.test(path)) return 'control';
	if (!path.startsWith('/')) return 'absolute';
	if (hasParentSegment(path)) return 'parent';
	return null;
}

/** Mirrors the backend source path validation rules. */
export function sourcePathError(raw: string): string | null {
	const path = raw.trim();
	const code = sourcePathErrorCode(path);
	if (code === 'required') return 'Enter an absolute path.';
	if (code === 'control') return 'Source paths must not contain control characters.';
	if (code === 'absolute') return `Source path must be absolute: ${path}`;
	if (code === 'parent') return `Source path must not contain "..": ${path}`;
	return null;
}

/** Trims, validates and de-duplicates selected source paths. */
export function normalizeSourcePaths(paths: string[]): { paths?: string[]; error?: string } {
	const normalized: string[] = [];
	for (const raw of paths) {
		const path = raw.trim();
		if (!path) continue;
		const error = sourcePathError(path);
		if (error) return { error };
		if (!normalized.includes(path)) normalized.push(path);
	}
	if (normalized.length === 0) return { error: 'Add at least one source path.' };
	return { paths: normalized };
}

export function buildSourcePayload(
	form: SourceFormValues,
	options: BuildSourcePayloadOptions = {}
): SourceValidation {
	const name = form.name.trim();
	if (!name) return { ok: false, error: 'Source name is required.' };

	const pathResult = normalizeSourcePaths(form.paths);
	if (pathResult.error || !pathResult.paths) {
		return { ok: false, error: pathResult.error ?? 'Add at least one source path.' };
	}

	const excludes = parseSourceList(form.excludes);
	for (const exclude of excludes) {
		if (CONTROL_CHARS.test(exclude)) {
			return { ok: false, error: 'Exclude patterns must not contain control characters.' };
		}
		if (hasParentSegment(exclude)) {
			return { ok: false, error: `Exclude pattern must not contain "..": ${exclude}` };
		}
	}

	const managedBy = form.managedBy.trim();
	if (options.requireManagedBy && !managedBy) {
		return { ok: false, error: 'Managed by is required.' };
	}
	return {
		ok: true,
		payload: {
			name,
			paths: pathResult.paths,
			excludes,
			...(managedBy ? { managed_by: managedBy } : {})
		}
	};
}

export function toCreateSourceRequest(form: SourceFormValues): CreateSourceRequest {
	const validation = buildSourcePayload(form);
	if (!validation.ok) throw new Error(validation.error);
	return validation.payload;
}

export function toUpdateSourceRequest(form: SourceFormValues): UpdateSourceRequest {
	const validation = buildSourcePayload(form, { requireManagedBy: true });
	if (!validation.ok) throw new Error(validation.error);
	return validation.payload;
}

export function sourceDraftToPayload(draft: SourceDraft): SourcePayload {
	const agentId = (draft.agent_id ?? '').trim();
	const payload: SourcePayload = {
		name: draft.name.trim(),
		paths: [...draft.paths],
		excludes: [...draft.excludes],
		...(agentId ? { agent_id: agentId } : {})
	};
	return payload;
}

export type SourceNameCode = 'required' | 'duplicate' | null;

export function validateSourceName(
	name: string,
	sources: readonly Pick<Source, 'id' | 'name'>[],
	selfId?: string | null
): SourceNameCode {
	const trimmed = name.trim();
	if (!trimmed) return 'required';
	const duplicate = sources.some(
		(source) => source.id !== selfId && source.name.trim().toLowerCase() === trimmed.toLowerCase()
	);
	return duplicate ? 'duplicate' : null;
}

export type SourceDraftHint =
	| 'nameRequired'
	| 'nameDuplicate'
	| 'needPath'
	| 'invalidPaths'
	| 'invalidExcludes'
	| 'ready';

export interface SourceDraftValidation {
	nameCode: SourceNameCode;
	pathsError: string | null;
	pathsErrorCode: SourcePathErrorCode | null;
	pathsErrorPath: string | null;
	excludesError: string | null;
	excludesErrorCode: SourcePathErrorCode | null;
	excludesErrorPattern: string | null;
	valid: boolean;
	hint: SourceDraftHint;
}

export function validateSourceDraft(
	draft: SourceDraft,
	sources: readonly Pick<Source, 'id' | 'name'>[],
	selfId?: string | null
): SourceDraftValidation {
	const nameCode = validateSourceName(draft.name, sources, selfId);
	const nonEmptyPaths = draft.paths.map((path) => path.trim()).filter((path) => path.length > 0);
	let pathsError: string | null = null;
	let pathsErrorCode: SourcePathErrorCode | null = null;
	let pathsErrorPath: string | null = null;
	if (nonEmptyPaths.length === 0) {
		pathsError = 'Add at least one source path.';
		pathsErrorCode = 'required';
	} else {
		for (const path of nonEmptyPaths) {
			const code = sourcePathErrorCode(path);
			if (code) {
				pathsErrorCode = code;
				pathsErrorPath = path;
				pathsError = sourcePathError(path) ?? 'Invalid source path.';
				break;
			}
		}
	}

	let excludesError: string | null = null;
	let excludesErrorCode: SourcePathErrorCode | null = null;
	let excludesErrorPattern: string | null = null;
	for (const pattern of draft.excludes) {
		const trimmed = pattern.trim();
		if (!trimmed) continue;
		if (CONTROL_CHARS.test(trimmed)) {
			excludesErrorCode = 'control';
			excludesErrorPattern = trimmed;
			excludesError = 'Exclude patterns must not contain control characters.';
			break;
		}
		if (hasParentSegment(trimmed)) {
			excludesErrorCode = 'parent';
			excludesErrorPattern = trimmed;
			excludesError = `Exclude pattern must not contain "..": ${trimmed}`;
			break;
		}
	}

	let hint: SourceDraftHint = 'ready';
	if (nameCode === 'required') hint = 'nameRequired';
	else if (nameCode === 'duplicate') hint = 'nameDuplicate';
	else if (pathsErrorCode === 'required') hint = 'needPath';
	else if (pathsError) hint = 'invalidPaths';
	else if (excludesError) hint = 'invalidExcludes';
	const valid = nameCode === null && !pathsError && !excludesError;
	return {
		nameCode,
		pathsError,
		pathsErrorCode,
		pathsErrorPath,
		excludesError,
		excludesErrorCode,
		excludesErrorPattern,
		valid,
		hint
	};
}

function formatYamlPattern(pattern: string): string {
	if (/^[*?#[\]{}!:,&|>'"%@`]|^\./.test(pattern) || pattern.includes(', ')) {
		return `'${pattern.replace(/'/g, "''")}'`;
	}
	return pattern;
}

function formatYamlPlain(value: string): string {
	const trimmed = value.trim();
	if (!trimmed) return "''";
	if (/^[A-Za-z0-9_./-]+$/.test(trimmed) && !trimmed.startsWith('.')) return trimmed;
	return `'${trimmed.replace(/'/g, "''")}'`;
}

/** Client-side canonical Sources YAML preview (read-only, never editable). */
export function sourceToCanonicalYaml(
	source: Pick<Source, 'name' | 'paths' | 'excludes'>,
	agentName?: string
): string {
	const name = source.name.trim() || 'untitled-source';
	const lines = ['version: 1', 'sources:', `  - name: ${formatYamlPlain(name)}`];
	const trimmedAgent = (agentName ?? '').trim();
	if (trimmedAgent) {
		lines.push(`    agent_name: ${formatYamlPlain(trimmedAgent)}`);
	}
	const paths = (source.paths ?? []).map((path) => path.trim()).filter(Boolean);
	if (paths.length === 0) {
		lines.push('    paths: []');
	} else {
		lines.push('    paths:');
		for (const path of paths) lines.push(`      - ${formatYamlPlain(path)}`);
	}
	const excludes = (source.excludes ?? []).map((item) => item.trim()).filter(Boolean);
	if (excludes.length > 0) {
		lines.push('    excludes:');
		for (const pattern of excludes) lines.push(`      - ${formatYamlPattern(pattern)}`);
	}
	return `${lines.join('\n')}\n`;
}

/** Extracts backup names from a 409 conflict detail/message emitted by the API. */
export function parseConflictBackupNames(message: string): string[] {
	const trimmed = String(message ?? '').trim();
	if (!trimmed) return [];
	const lower = trimmed.toLowerCase();
	const marker = 'referenced by backups:';
	const markerIndex = lower.lastIndexOf(marker);
	let source = '';
	if (markerIndex >= 0) {
		source = trimmed.slice(markerIndex + marker.length);
	} else {
		const phraseIndex = lower.lastIndexOf('referenced by backups');
		if (phraseIndex >= 0) {
			source = trimmed.slice(phraseIndex + 'referenced by backups'.length).replace(/^\s*[:：]\s*/, '');
		} else {
			const bracket = /\[([^\]]+)\]/.exec(trimmed);
			if (bracket) {
				source = bracket[1];
			} else {
				const colonIndex = Math.max(trimmed.lastIndexOf(':'), trimmed.lastIndexOf('：'));
				source = colonIndex >= 0 ? trimmed.slice(colonIndex + 1) : '';
			}
		}
	}
	source = source.replace(/^\s*(?:store|conflict)\s*[:：]\s*/i, '').trim();
	const names: string[] = [];
	for (const raw of source.split(/[,;]+/)) {
		const entry = raw
			.trim()
			.replace(/^(?:store|conflict)\s*[:：]\s*/i, '')
			.replace(/^["'`]+|["'`]+$/g, '')
			.trim();
		if (!entry || /^\d+$/.test(entry) || /^referenced by/i.test(entry)) continue;
		if (!names.includes(entry)) names.push(entry);
	}
	return names;
}

/**
 * Maps parsed 409 conflict backup names onto real backup records so chips link
 * to `/backups/[id]` with the actual primary key. Unresolved names keep an
 * empty id so the editor renders a non-link chip instead of a dead route.
 */
export function resolveConflictBackupRefs(
	names: readonly string[],
	backups: readonly SourceBackupRef[],
	sourceId = ''
): SourceBackupRef[] {
	const byName = new Map<string, SourceBackupRef>();
	for (const backup of backups) {
		const key = (backup.name ?? '').trim();
		if (key && !byName.has(key)) byName.set(key, backup);
	}
	const resolved: SourceBackupRef[] = [];
	const seen = new Set<string>();
	for (const rawName of names) {
		const name = String(rawName ?? '').trim();
		if (!name || seen.has(name)) continue;
		seen.add(name);
		const match = byName.get(name);
		if (match && (match.id ?? '').trim()) {
			resolved.push({
				...match,
				id: match.id.trim(),
				name,
				source_id: match.source_id || sourceId
			});
		} else {
			resolved.push({ id: '', name, source_id: sourceId });
		}
	}
	return resolved;
}

export function isPathMissing(path: string, missingPaths: readonly string[] | undefined): boolean {
	if (!missingPaths || missingPaths.length === 0) return false;
	const canonical = canonicalTreePath(path);
	return missingPaths.some((missing) => canonicalTreePath(missing) === canonical);
}

/** Ancestor chains that must be expanded to locate a path in the lazy tree. */
export function treeAncestorPaths(path: string): string[] {
	const canonical = canonicalTreePath(path);
	if (!canonical || canonical === '/') return [];
	const absolute = canonical.startsWith('/');
	const segments = canonical.split('/').filter(Boolean);
	const ancestors: string[] = [];
	let current = '';
	for (let index = 0; index < segments.length - 1; index += 1) {
		current = current ? `${current}/${segments[index]}` : absolute ? `/${segments[index]}` : segments[index];
		ancestors.push(current);
	}
	return ancestors;
}

/**
 * Ancestors to expand when locating `path` under the active browse root.
 * Ancestors above `rootPath` are excluded because the backend rejects requests
 * for paths outside DREY_BROWSE_ROOTS with HTTP 403.
 */
export function treeAncestorPathsWithinRoot(
	path: string,
	rootPath: string | null | undefined
): string[] {
	const root = canonicalTreePath(rootPath || '/');
	if (!root) return treeAncestorPaths(path);
	const canonical = canonicalTreePath(path);
	if (!canonical || canonical === root) return [];
	if (!isPathInside(canonical, root)) return [];
	return treeAncestorPaths(canonical).filter(
		(ancestor) => ancestor !== root && isPathInside(ancestor, root)
	);
}

export interface TreeAncestorLoadResult {
	expandedPaths: string[];
	childrenByPath: Record<string, FsTreeEntry[]>;
	cancelled?: boolean;
}

/**
 * Loads the ancestor directories of `path` that live inside `rootPath`.
 * Individual 403/404 ancestor failures are skipped so locate can continue and
 * highlight the target row instead of aborting on the first forbidden path.
 * When `shouldContinue` returns false, iteration stops immediately and
 * `cancelled: true` is returned so callers do not merge stale results.
 */
export async function loadTreeAncestorsWithinRoot(
	path: string,
	rootPath: string | null | undefined,
	browse: (path: string) => Promise<FsTreeResponse>,
	shouldContinue?: () => boolean
): Promise<TreeAncestorLoadResult> {
	const ancestors = treeAncestorPathsWithinRoot(path, rootPath);
	const expandedPaths: string[] = [];
	const childrenByPath: Record<string, FsTreeEntry[]> = {};
	for (const ancestor of ancestors) {
		if (shouldContinue && !shouldContinue()) {
			return { expandedPaths, childrenByPath, cancelled: true };
		}
		try {
			const tree = await browse(ancestor);
			if (shouldContinue && !shouldContinue()) {
				return { expandedPaths, childrenByPath, cancelled: true };
			}
			childrenByPath[ancestor] = [...(tree.entries ?? [])];
			expandedPaths.push(ancestor);
		} catch {
			if (shouldContinue && !shouldContinue()) {
				return { expandedPaths, childrenByPath, cancelled: true };
			}
			// Forbidden/missing ancestors are skipped individually.
			continue;
		}
	}
	return { expandedPaths, childrenByPath };
}

export type PreviewToggleAction = 'collapse' | 'expand' | 'load';

/** Decides how a directory-preview click should update the lazy tree. */
export function previewToggleAction(
	path: string,
	expandedPaths: ReadonlySet<string>,
	childrenByPath: Readonly<Record<string, unknown>>
): PreviewToggleAction {
	if (expandedPaths.has(path)) return 'collapse';
	if (childrenByPath[path] !== undefined) return 'expand';
	return 'load';
}

export function treeParentPath(path: string): string | null {
	const canonical = canonicalTreePath(path);
	if (!canonical || canonical === '/' || canonical === '.') return null;
	const index = canonical.lastIndexOf('/');
	if (index <= 0) return '/';
	return canonical.slice(0, index);
}

export interface HostAgentRef {
	id: string;
	name: string;
	online: boolean;
	revoked_at?: string | null;
	last_seen_at?: string | null;
}

export type SourceHostAvailability = 'local' | 'online' | 'offline' | 'revoked' | 'unknown';

export type SourceTreeErrorKind =
	| 'agent_offline'
	| 'agent_revoked'
	| 'agent_timeout'
	| 'agent_error'
	| 'permission_denied'
	| 'forbidden'
	| 'not_found'
	| 'generic';

export type YamlCopyBlockReason = 'agents_unavailable' | 'agent_unknown' | null;

export function yamlCopyBlockReason(params: {
	agentId?: string | null;
	agentName?: string | null;
	agentsLoadError?: boolean;
}): YamlCopyBlockReason {
	const agentId = (params.agentId ?? '').trim();
	if (!agentId) return null;
	if ((params.agentName ?? '').trim()) return null;
	return params.agentsLoadError ? 'agents_unavailable' : 'agent_unknown';
}

export interface LocalInitialBrowseRequest {
	requested: string | undefined;
	retryPath: string;
	allowFallback: boolean;
}

export function resolveLocalInitialBrowseRequest(
	defaultSourceDir: string | null | undefined,
	targetPath?: string
): LocalInitialBrowseRequest {
	const normalizedDefault = normalizeDefaultSourceDir(defaultSourceDir);
	if (targetPath !== undefined) {
		const normalizedTarget = canonicalTreePath(targetPath || '/') || '/';
		return {
			requested: normalizedTarget,
			retryPath: normalizedTarget,
			allowFallback: false
		};
	}
	if (normalizedDefault !== '/') {
		return {
			requested: normalizedDefault,
			retryPath: normalizedDefault,
			allowFallback: true
		};
	}
	return {
		requested: undefined,
		retryPath: '/',
		allowFallback: false
	};
}

export function hostValueToAgentId(value: string | null | undefined): string {
	const trimmed = (value ?? '').trim();
	if (!trimmed || trimmed === LOCAL_HOST_VALUE) return '';
	return trimmed;
}

export function agentIdToHostValue(agentId: string | null | undefined): string {
	const trimmed = (agentId ?? '').trim();
	return trimmed || LOCAL_HOST_VALUE;
}

export function selectableAgentsForSource<T extends HostAgentRef>(agents: readonly T[]): T[] {
	return agents
		.filter((agent) => !agent.revoked_at)
		.sort((left, right) => left.name.localeCompare(right.name));
}

export function agentHostAvailability(
	agentId: string | null | undefined,
	agents: readonly HostAgentRef[]
): SourceHostAvailability {
	const trimmed = (agentId ?? '').trim();
	if (!trimmed) return 'local';
	const agent = agents.find((item) => item.id === trimmed);
	if (!agent) return 'unknown';
	if (agent.revoked_at) return 'revoked';
	return agent.online ? 'online' : 'offline';
}

export function resolveAgentName(
	agentId: string | null | undefined,
	agents: readonly Pick<HostAgentRef, 'id' | 'name'>[]
): string {
	const trimmed = (agentId ?? '').trim();
	if (!trimmed) return '';
	return agents.find((agent) => agent.id === trimmed)?.name ?? '';
}

export function normalizeDefaultSourceDir(raw: string | null | undefined): string {
	const trimmed = (raw ?? '').trim();
	if (!trimmed) return '/';
	return canonicalTreePath(trimmed) || '/';
}

export interface TreeNavigationState {
	canonical: string;
	parentPath: string | null;
	canGoUp: boolean;
	canGoRoot: boolean;
}

export function treeNavigationState(
	currentPath: string,
	options: { loading?: boolean; parentForbidden?: boolean; rootForbidden?: boolean } = {}
): TreeNavigationState {
	const canonical = canonicalTreePath(currentPath || '/') || '/';
	const parentPath = treeParentPath(canonical);
	const loading = Boolean(options.loading);
	return {
		canonical,
		parentPath,
		canGoUp: Boolean(parentPath) && !loading && !options.parentForbidden,
		canGoRoot: canonical !== '/' && !loading && !options.rootForbidden
	};
}

export function isBrowseRootForbiddenError(error: unknown): boolean {
	if (error instanceof SourceApiError && error.status === 403) return true;
	if (error && typeof error === 'object') {
		return (error as { status?: unknown }).status === 403;
	}
	return false;
}

export function sourceTreeErrorKind(
	error: unknown,
	options: { isRemote?: boolean } = {}
): SourceTreeErrorKind {
	const isRemote = Boolean(options.isRemote);
	const code =
		error instanceof SourceApiError
			? error.code
			: error && typeof error === 'object' && typeof (error as { code?: unknown }).code === 'string'
				? String((error as { code?: unknown }).code)
				: '';
	const status =
		error instanceof SourceApiError
			? error.status
			: error && typeof error === 'object' && typeof (error as { status?: unknown }).status === 'number'
				? Number((error as { status?: unknown }).status)
				: 0;
	const message = describeError(error).toLowerCase();

	if (
		code === 'agent_revoked' ||
		message.includes('agent_revoked') ||
		(status === 409 && message.includes('revoked'))
	) {
		return 'agent_revoked';
	}
	if (code === 'agent_offline' || message.includes('agent_offline') || (isRemote && status === 503)) {
		return 'agent_offline';
	}
	if (code === 'agent_timeout' || message.includes('agent_timeout') || (isRemote && status === 504)) {
		return 'agent_timeout';
	}
	if (status === 403) return isRemote ? 'permission_denied' : 'forbidden';
	if (status === 404) return 'not_found';
	if (code === 'agent_error' || message.includes('agent_error') || (isRemote && status === 502)) {
		return 'agent_error';
	}
	return 'generic';
}

export function sortSources(sources: Source[]): Source[] {
	return [...sources].sort((left, right) => left.name.localeCompare(right.name));
}

export function selectedSource(state: SourcesState): Source | undefined {
	return state.sources.find((source) => source.id === state.selectedId);
}

export function sourcePathSummary(source: Source): string {
	const count = source.paths?.length ?? 0;
	return `${count} path${count === 1 ? '' : 's'}`;
}

export function expandTreeEntry(entry: FsTreeEntry): FsTreeEntry {
	return {
		name: entry.name,
		path: entry.path,
		is_dir: entry.is_dir,
		has_children: entry.has_children,
		...(typeof entry.size === 'number' ? { size: entry.size } : {})
	};
}

export function isConflictError(error: unknown): boolean {
	if (error instanceof SourceApiError && error.status === 409) return true;
	if (error && typeof error === 'object') {
		const status = (error as { status?: unknown }).status;
		if (status === 409) return true;
	}
	const message = describeError(error);
	return /\b409\b|conflict|referenced by/i.test(message);
}

/** Whether a selected path should be offered for locate/expand in the picker. */
export function canLocatePath(path: string, missingPaths: readonly string[] = []): boolean {
	if (isPathMissing(path, missingPaths)) return false;
	return path.startsWith('/');
}

export function treeSelectionOptions(
	browseRootPath: string,
	truncatedPaths: ReadonlySet<string>
): TreeSelectionOptions {
	return {
		nonCollapsiblePaths: [browseRootPath],
		incompletePaths: [...truncatedPaths]
	};
}

export async function loadSources(state: SourcesState, api: SourcesApi): Promise<void> {
	state.loading = true;
	state.error = null;
	state.deleteConflict = false;
	try {
		const sources = sortSources(await api.listSources());
		state.sources = sources;
		if (!sources.some((source) => source.id === state.selectedId)) {
			state.selectedId = sources[0]?.id ?? null;
		}
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createSource(
	state: SourcesState,
	api: SourcesApi,
	form: SourceFormValues
): Promise<Source | null> {
	const validation = buildSourcePayload(form);
	if (!validation.ok) {
		state.error = validation.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.deleteConflict = false;
	try {
		const created = await api.createSource(validation.payload);
		state.sources = sortSources([...state.sources, created]);
		state.selectedId = created.id;
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateSource(
	state: SourcesState,
	api: SourcesApi,
	sourceId: string,
	form: SourceFormValues
): Promise<Source | null> {
	const validation = buildSourcePayload(form, { requireManagedBy: true });
	if (!validation.ok) {
		state.error = validation.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.deleteConflict = false;
	try {
		const updated = await api.updateSource(sourceId, validation.payload);
		state.sources = sortSources(
			state.sources.map((source) => (source.id === sourceId ? updated : source))
		);
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteSource(
	state: SourcesState,
	api: SourcesApi,
	sourceId: string
): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	state.deleteConflict = false;
	try {
		await api.deleteSource(sourceId);
		state.sources = state.sources.filter((source) => source.id !== sourceId);
		if (state.selectedId === sourceId) {
			state.selectedId = state.sources[0]?.id ?? null;
		}
		return true;
	} catch (error) {
		if (isConflictError(error)) {
			state.deleteConflict = true;
			state.error = SOURCE_DELETE_CONFLICT_MESSAGE;
		} else {
			state.deleteConflict = false;
			state.error = describeError(error);
		}
		return false;
	} finally {
		state.mutating = false;
	}
}
