import type { RunEvent } from './flow';

export interface SSEFrame {
	event?: string;
	data: string;
	id?: string;
	retry?: number;
}

/** Incremental Server-Sent Events parser, safe across arbitrary chunk boundaries. */
export class SSEParser {
	private buffer = '';

	push(chunk: string): SSEFrame[] {
		this.buffer += chunk;
		this.buffer = this.buffer.replace(/\r\n/g, '\n');
		const frames: SSEFrame[] = [];
		let boundary = this.buffer.indexOf('\n\n');
		while (boundary >= 0) {
			const raw = this.buffer.slice(0, boundary);
			this.buffer = this.buffer.slice(boundary + 2).replace(/^\n+/, '');
			const frame = parseSSEFrame(raw);
			if (frame) frames.push(frame);
			boundary = this.buffer.indexOf('\n\n');
		}
		return frames;
	}

	flush(): SSEFrame[] {
		if (!this.buffer.trim()) {
			this.buffer = '';
			return [];
		}
		const raw = this.buffer;
		this.buffer = '';
		const frame = parseSSEFrame(raw);
		return frame ? [frame] : [];
	}
}

export function parseSSEFrame(raw: string): SSEFrame | null {
	if (!raw.trim()) return null;
	const data: string[] = [];
	let event: string | undefined;
	let id: string | undefined;
	let retry: number | undefined;

	for (const line of raw.split('\n')) {
		if (!line || line.startsWith(':')) continue;
		const colon = line.indexOf(':');
		const field = colon === -1 ? line : line.slice(0, colon);
		let value = colon === -1 ? '' : line.slice(colon + 1);
		if (value.startsWith(' ')) value = value.slice(1);
		switch (field) {
			case 'event':
				event = value;
				break;
			case 'data':
				data.push(value);
				break;
			case 'id':
				id = value;
				break;
			case 'retry': {
				const parsed = Number(value);
				if (Number.isInteger(parsed) && parsed >= 0) retry = parsed;
				break;
			}
		}
	}

	if (!event && data.length === 0) return null;
	return { event, data: data.join('\n'), id, retry };
}

export function parseRunEvent(frame: SSEFrame): RunEvent | null {
	if (!frame.data) return null;
	let parsed: unknown;
	try {
		parsed = JSON.parse(frame.data);
	} catch {
		return null;
	}
	if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
	const value = parsed as Record<string, unknown>;
	const type =
		typeof value.type === 'string' && value.type
			? value.type
			: frame.event && frame.event !== 'message'
				? frame.event
				: '';
	if (!type) return null;
	return { ...value, type } as RunEvent;
}

export function runEventsUrl(runID: string, baseUrl = ''): string {
	const base = baseUrl.replace(/\/+$/, '');
	return `${base}/api/v1/runs/${encodeURIComponent(runID)}/events`;
}

export class RunStreamError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'RunStreamError';
		this.status = status;
	}
}

function problemMessage(body: string, status: number): string {
	try {
		const parsed = JSON.parse(body) as { detail?: unknown; title?: unknown };
		if (typeof parsed.detail === 'string' && parsed.detail) return parsed.detail;
		if (typeof parsed.title === 'string' && parsed.title) return parsed.title;
	} catch {
		// Not a problem+json body; fall through to the status message.
	}
	if (status === 401) return 'Your admin token is no longer valid. Sign in again.';
	return `Run event stream failed with HTTP ${status}.`;
}

export interface StreamRunEventsOptions {
	runID: string;
	token: string | null;
	fetchImpl?: typeof fetch;
	baseUrl?: string;
	signal?: AbortSignal;
	onEvent: (event: RunEvent) => void;
	onOpen?: () => void;
}

/**
 * Consume `/api/v1/runs/{id}/events` with an authenticated fetch stream.
 * EventSource cannot send the required Authorization header, so we read the
 * response body incrementally and abort the reader when the caller unmounts or
 * switches runs.
 */
export async function streamRunEvents(options: StreamRunEventsOptions): Promise<void> {
	const token = options.token?.trim();
	if (!token) {
		throw new RunStreamError('Sign in again to stream run events.');
	}
	const fetchImpl = options.fetchImpl ?? fetch;
	const url = runEventsUrl(options.runID, options.baseUrl);

	let response: Response;
	try {
		response = await fetchImpl(url, {
			method: 'GET',
			headers: {
				Accept: 'text/event-stream',
				Authorization: `Bearer ${token}`
			},
			signal: options.signal
		});
	} catch (error) {
		if (options.signal?.aborted) return;
		throw new RunStreamError('Cannot reach the control plane to stream run events.');
	}

	if (!response.ok) {
		const body = await response.text().catch(() => '');
		throw new RunStreamError(problemMessage(body, response.status), response.status);
	}
	if (!response.body) {
		throw new RunStreamError('The control plane returned an empty event stream.');
	}

	options.onOpen?.();
	const reader = response.body.getReader();
	const decoder = new TextDecoder();
	const parser = new SSEParser();

	const dispatch = (frames: SSEFrame[]): boolean => {
		for (const frame of frames) {
			const event = parseRunEvent(frame);
			if (!event) continue;
			options.onEvent(event);
			if (event.type === 'run.completed' || event.type === 'run.failed') return true;
		}
		return false;
	};

	const cancelReader = (): void => {
		void reader.cancel().catch(() => undefined);
	};
	const onAbort = (): void => cancelReader();
	if (options.signal) {
		if (options.signal.aborted) {
			cancelReader();
			reader.releaseLock();
			return;
		}
		options.signal.addEventListener('abort', onAbort, { once: true });
	}

	try {
		while (!options.signal?.aborted) {
			const { done, value } = await reader.read();
			if (done) break;
			if (dispatch(parser.push(decoder.decode(value, { stream: true })))) {
				cancelReader();
				return;
			}
		}
		const tail = decoder.decode();
		dispatch([...parser.push(tail), ...parser.flush()]);
	} catch (error) {
		if (options.signal?.aborted) return;
		if (error instanceof RunStreamError) throw error;
		throw new RunStreamError('The run event stream was interrupted. Try reconnecting.');
	} finally {
		options.signal?.removeEventListener('abort', onAbort);
		reader.releaseLock();
	}
}
