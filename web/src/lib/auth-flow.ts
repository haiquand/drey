export interface AuthApiError {
	title?: string;
	detail?: string;
}

export interface AuthVersionResult {
	status: number;
	error?: AuthApiError;
}

export type RequestVersion = (token: string) => Promise<AuthVersionResult>;

export interface AuthState {
	token: string | null;
	loading: boolean;
	error: string | null;
}

const NETWORK_ERROR = 'Cannot reach the control plane. Check the connection and try again.';

/** Storage-restricted browsers throw `SecurityError` when localStorage is read. */
function isStorageDeniedError(error: unknown): boolean {
	if (typeof DOMException !== 'undefined' && error instanceof DOMException) {
		return error.name === 'SecurityError';
	}
	return error instanceof Error && error.name === 'SecurityError';
}

export function authErrorMessage(status: number, error?: AuthApiError): string {
	if (status === 401) return error?.title || error?.detail || 'Invalid or expired admin token.';
	if (status >= 500) return error?.title || error?.detail || `Control plane returned HTTP ${status}. Try again.`;
	return error?.title || error?.detail || `Request failed with HTTP ${status}.`;
}

export async function performLogin(
	state: AuthState,
	rawToken: string,
	requestVersion: RequestVersion,
	storeToken: (token: string) => void
): Promise<boolean> {
	const token = rawToken.trim();
	if (!token) {
		state.error = 'Enter the single-admin bearer token.';
		return false;
	}

	state.loading = true;
	state.error = null;
	try {
		const result = await requestVersion(token);
		if (result.status !== 200) {
			state.error = authErrorMessage(result.status, result.error);
			return false;
		}
		storeToken(token);
		state.token = token;
		return true;
	} catch {
		state.error = NETWORK_ERROR;
		return false;
	} finally {
		state.loading = false;
	}
}

export async function performRestore(
	state: AuthState,
	getStoredToken: () => string | null,
	clearStoredToken: () => void,
	requestVersion: RequestVersion
): Promise<void> {
	state.loading = true;
	state.error = null;

	let stored: string | null;
	try {
		stored = getStoredToken();
	} catch (error) {
		// A storage-denied browser simply has no readable token; show the login
		// form instead of a misleading network error.
		state.token = null;
		state.error = isStorageDeniedError(error) ? null : NETWORK_ERROR;
		state.loading = false;
		return;
	}

	if (!stored) {
		state.loading = false;
		return;
	}

	try {
		const result = await requestVersion(stored);
		if (result.status === 200) {
			state.token = stored;
			return;
		}
		if (result.status === 401) {
			clearStoredToken();
			state.token = null;
			state.error = 'Your stored admin token is no longer valid. Sign in again.';
			return;
		}
		state.token = null;
		state.error = authErrorMessage(result.status, result.error);
	} catch {
		state.token = null;
		state.error = NETWORK_ERROR;
	} finally {
		state.loading = false;
	}
}
