/**
 * Authenticated single-file download for the snapshot browser.
 *
 * The download endpoint is protected by the admin bearer token, so a plain
 * `<a href>` would fail: it cannot attach the `Authorization` header. Instead we
 * fetch the file with the header, turn the body into a Blob, hand a temporary
 * object URL to an `<a download>` element and always revoke that URL again.
 */

import { downloadFilename } from './paths';

export interface SnapshotFileTarget {
	repoID: string;
	snapID: string;
	path: string;
	/** When true the backend streams a directory as a zip archive. */
	archive?: boolean;
}

export interface DownloadDeps {
	fetch: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
	createObjectURL: (blob: Blob) => string;
	revokeObjectURL: (url: string) => void;
	triggerDownload: (url: string, filename: string) => void;
	baseUrl?: string;
}

export interface DownloadedFile {
	filename: string;
	size: number;
}

export class SnapshotDownloadError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'SnapshotDownloadError';
		this.status = status;
	}
}

/** Builds the download URL, encoding every path segment and the query path. */
export function buildSnapshotFileUrl(target: SnapshotFileTarget, baseUrl = ''): string {
	const base = baseUrl.replace(/\/+$/, '');
	const repo = encodeURIComponent(target.repoID);
	const snapshot = encodeURIComponent(target.snapID);
	const query = new URLSearchParams({ path: target.path });
	if (target.archive) query.set('archive', 'zip');
	return `${base}/api/v1/repos/${repo}/snapshots/${snapshot}/file?${query.toString()}`;
}

/** Extracts a Huma problem `detail`/`title` from an error body. */
export function problemDetail(body: string): string {
	try {
		const doc = JSON.parse(body) as { detail?: unknown; title?: unknown };
		if (doc && typeof doc.detail === 'string' && doc.detail) return doc.detail;
		if (doc && typeof doc.title === 'string' && doc.title) return doc.title;
	} catch {
		// Body was not JSON: fall through to a generic message.
	}
	return '';
}

async function downloadErrorMessage(response: Response): Promise<string> {
	let detail = '';
	try {
		detail = problemDetail(await response.text());
	} catch {
		detail = '';
	}
	if (detail) return detail;
	if (response.status === 401) return 'Your admin token is no longer valid. Sign in again.';
	if (response.status === 400) return 'The control plane rejected the file path.';
	if (response.status === 404) return 'That snapshot or file no longer exists.';
	if (response.status >= 500) return `The control plane returned HTTP ${response.status}.`;
	return `Download failed with HTTP ${response.status}.`;
}

/**
 * Downloads one file from a snapshot using an authenticated fetch request.
 * Every dependency is injected so the flow stays testable outside a browser.
 */
export async function downloadSnapshotFile(
	target: SnapshotFileTarget,
	token: string | null,
	deps: DownloadDeps
): Promise<DownloadedFile> {
	const url = buildSnapshotFileUrl(target, deps.baseUrl);
	const headers: Record<string, string> = {
		Accept: target.archive ? 'application/zip' : 'application/octet-stream'
	};
	const trimmed = token?.trim();
	if (trimmed) headers.Authorization = `Bearer ${trimmed}`;
	let response: Response;
	try {
		response = await deps.fetch(url, {
			headers,
			credentials: 'include',
			cache: 'no-store'
		});
	} catch {
		throw new SnapshotDownloadError(
			'Cannot reach the control plane. Check the connection and try again.'
		);
	}

	if (!response.ok) {
		throw new SnapshotDownloadError(await downloadErrorMessage(response), response.status);
	}

	const blob = await response.blob();
	let filename = downloadFilename(target.path, response.headers.get('content-disposition'));
	if (target.archive && !filename.toLowerCase().endsWith('.zip')) filename = `${filename}.zip`;
	const objectUrl = deps.createObjectURL(blob);
	try {
		deps.triggerDownload(objectUrl, filename);
	} finally {
		deps.revokeObjectURL(objectUrl);
	}
	return { filename, size: blob.size };
}

/** Creates the `<a download>` click used by the real browser download flow. */
export function triggerAnchorDownload(url: string, filename: string): void {
	if (typeof document === 'undefined') return;
	const anchor = document.createElement('a');
	anchor.href = url;
	anchor.download = filename;
	anchor.rel = 'noopener';
	anchor.style.display = 'none';
	document.body.appendChild(anchor);
	anchor.click();
	anchor.remove();
}
