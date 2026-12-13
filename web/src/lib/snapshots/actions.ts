/**
 * Typed control-plane actions for the snapshot browser plus the pure planning
 * helpers used by the restore and unlock dialogs.
 */

import { api } from '$lib/api/client';
import type { components } from '$lib/api/schema';

export type Repository = components['schemas']['RepositoryResponse'];
export type Snapshot = components['schemas']['Snapshot'];
export type TreeNode = components['schemas']['TreeNode'];
export type Run = components['schemas']['RunResponse'];
export type RestoreRequest = components['schemas']['RestoreRequest'];
export type UnlockResult = components['schemas']['UnlockResponse'];

const NETWORK_ERROR = 'Cannot reach the control plane. Check the connection and try again.';
const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

export class SnapshotActionError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'SnapshotActionError';
		this.status = status;
	}
}

/** Normalizes a typed-client error into a message safe to show in the UI. */
export function apiErrorMessage(error: unknown, status = 0): string {
	if (error && typeof error === 'object') {
		const problem = error as components['schemas']['ErrorModel'];
		if (typeof problem.detail === 'string' && problem.detail) return problem.detail;
		if (typeof problem.title === 'string' && problem.title) return problem.title;
	}
	if (status === 401) return 'Your admin token is no longer valid. Sign in again.';
	if (status >= 500) return `Control plane returned HTTP ${status}. Try again.`;
	return `Request failed with HTTP ${status}.`;
}

export function actionErrorMessage(error: unknown): string {
	return error instanceof SnapshotActionError ? error.message : NETWORK_ERROR;
}

function fail(error: unknown, status: number): never {
	throw new SnapshotActionError(apiErrorMessage(error, status), status);
}

export async function listRepositories(): Promise<Repository[]> {
	const { data, error, response } = await api.GET('/api/v1/repos');
	if (!data) fail(error, response.status);
	return data.repositories ?? [];
}

export async function listSnapshots(repoID: string): Promise<Snapshot[]> {
	const { data, error, response } = await api.GET('/api/v1/repos/{repoID}/snapshots', {
		params: { path: { repoID } }
	});
	if (!data) fail(error, response.status);
	return data.snapshots ?? [];
}

export interface SnapshotTree {
	path: string;
	nodes: TreeNode[];
}

export async function listSnapshotTree(
	repoID: string,
	snapID: string,
	path: string
): Promise<SnapshotTree> {
	const { data, error, response } = await api.GET(
		'/api/v1/repos/{repoID}/snapshots/{snapId}/tree',
		{
			params: { path: { repoID, snapId: snapID }, query: { path } }
		}
	);
	if (!data) fail(error, response.status);
	return { path: data.path || path, nodes: data.nodes ?? [] };
}

export async function startRestore(repoID: string, body: RestoreRequest): Promise<Run> {
	const { data, error, response } = await api.POST('/api/v1/repos/{repoID}/restore', {
		params: { path: { repoID } },
		body
	});
	if (!data) fail(error, response.status);
	return data;
}

export async function unlockRepository(repoID: string, removeAll = false): Promise<UnlockResult> {
	const { data, error, response } = await api.POST('/api/v1/repos/{repoID}/unlock', {
		params: { path: { repoID } },
		body: { remove_all: removeAll }
	});
	if (!data) fail(error, response.status);
	return data;
}

// --- restore planning -------------------------------------------------------

export interface RestoreDraft {
	snapshotId: string;
	target: string;
	includePaths: string;
}

export interface RestorePlan {
	payload: RestoreRequest;
	includePaths: string[];
	summary: string;
}

export type RestorePlanning =
	| { ok: true; plan: RestorePlan }
	| { ok: false; error: string };

/** Splits the include-paths textarea on newlines and commas. */
export function parseIncludePaths(raw: string): string[] {
	return raw
		.split(/[\n,]+/)
		.map((entry) => entry.trim())
		.filter((entry) => entry.length > 0);
}

/** Mirrors the backend `validateLocalPath` rules for restore targets. */
export function restoreTargetError(raw: string): string | null {
	const target = raw.trim();
	if (!target) return 'Enter an absolute target path.';
	if (CONTROL_CHARS.test(target)) return 'The target path must not contain control characters.';
	if (!target.startsWith('/')) return 'The target path must be absolute (start with "/").';
	if (target.split(/[\\/]/).includes('..')) return 'The target path must not contain ".." segments.';
	return null;
}

/**
 * Validates the restore form and produces the payload accepted by
 * `POST /api/v1/repos/{repoID}/restore`. The API restores whole snapshots, so
 * include paths are validated for confirmation but are not part of the payload
 * (the request schema forbids unknown properties).
 */
export function planRestore(draft: RestoreDraft): RestorePlanning {
	const snapshotId = draft.snapshotId.trim();
	if (!snapshotId) return { ok: false, error: 'Choose a snapshot to restore.' };
	const targetError = restoreTargetError(draft.target);
	if (targetError) return { ok: false, error: targetError };

	const includePaths = parseIncludePaths(draft.includePaths);
	const invalid = includePaths.find(
		(entry) => CONTROL_CHARS.test(entry) || entry.split(/[\\/]/).includes('..')
	);
	if (invalid !== undefined) return { ok: false, error: `Invalid include path: ${invalid}` };

	const target = draft.target.trim().replace(/\/+$/, '') || '/';
	const payload: RestoreRequest = { snapshot_id: snapshotId, target };
	const scope = includePaths.length > 0 ? includePaths.join(', ') : 'all files';
	return { ok: true, plan: { payload, includePaths, summary: `${scope} → ${target}` } };
}

export function restoreFeedback(run: Run): string {
	return `Restore queued as run ${run.id} (${run.status}). Follow it on the Runs page.`;
}

export function unlockFeedback(result: UnlockResult): string {
	const output = result.output?.trim();
	const base = `Repository unlock finished with status ${result.status} (exit code ${result.exit_code}).`;
	return output ? `${base} ${output}` : base;
}
