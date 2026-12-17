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

export type Source = components['schemas']['SourceResponse'];
export type FsTreeEntry = components['schemas']['FsTreeEntry'];
export type FsTreeResponse = components['schemas']['FsTreeResponse'];
export type CreateSourceRequest = components['schemas']['CreateSourceRequest'];
export type UpdateSourceRequest = components['schemas']['UpdateSourceRequest'];

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

export class SourceApiError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'SourceApiError';
		this.status = status;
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
	managed_by?: string;
}

export type SourceValidation =
	| { ok: true; payload: SourcePayload }
	| { ok: false; error: string };

export interface BuildSourcePayloadOptions {
	requireManagedBy?: boolean;
}

export interface SourcesApi {
	listSources(): Promise<Source[]>;
	createSource(input: CreateSourceRequest): Promise<Source>;
	updateSource(id: string, input: UpdateSourceRequest): Promise<Source>;
	deleteSource(id: string): Promise<void>;
	browseTree(path?: string, includeFiles?: boolean): Promise<FsTreeResponse>;
}

export interface SourcesState {
	loading: boolean;
	error: string | null;
	sources: Source[];
	selectedId: string | null;
	mutating: boolean;
	deleteConflict: boolean;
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

/** Splits newline/comma separated textarea input into trimmed entries. */
export function parseSourceList(raw: string): string[] {
	return raw
		.split(/[\n,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
}

function hasParentSegment(value: string): boolean {
	return value.split(/[\\/]/).includes('..');
}

/** Mirrors the backend source path validation rules. */
export function sourcePathError(raw: string): string | null {
	const path = raw.trim();
	if (!path) return 'Enter an absolute path.';
	if (CONTROL_CHARS.test(path)) return 'Source paths must not contain control characters.';
	if (!path.startsWith('/')) return `Source path must be absolute: ${path}`;
	if (hasParentSegment(path)) return `Source path must not contain "..": ${path}`;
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
		has_children: entry.has_children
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
