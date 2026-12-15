export interface LatestRequestTicket {
	token: number;
	signal: AbortSignal;
}

export interface LatestRequestGuard {
	next(): LatestRequestTicket;
	isLatest(token: number): boolean;
	reset(): void;
}

/**
 * Coordinates concurrent async requests so only the newest one may apply its
 * result. Calling next() or reset() aborts the previous in-flight signal.
 */
export function createLatestRequestGuard(): LatestRequestGuard {
	let currentToken = 0;
	let activeController: AbortController | null = null;

	function abortActive(): void {
		if (!activeController) return;
		activeController.abort();
		activeController = null;
	}

	return {
		next(): LatestRequestTicket {
			abortActive();
			const token = ++currentToken;
			const controller = new AbortController();
			activeController = controller;
			return { token, signal: controller.signal };
		},
		isLatest(token: number): boolean {
			return token === currentToken;
		},
		reset(): void {
			abortActive();
			currentToken += 1;
		}
	};
}
