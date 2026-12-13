const TOKEN_KEY = 'drey.admin.token';

export function getStoredToken(): string | null {
	if (typeof localStorage === 'undefined') return null;
	return localStorage.getItem(TOKEN_KEY);
}

export function setStoredToken(token: string): void {
	if (typeof localStorage === 'undefined') return;
	localStorage.setItem(TOKEN_KEY, token);
}

/**
 * Best-effort removal: restricted browsers can deny storage access, but signing
 * out must still clear the in-memory session.
 */
export function clearStoredToken(): void {
	if (typeof localStorage === 'undefined') return;
	try {
		localStorage.removeItem(TOKEN_KEY);
	} catch {
		// Storage is blocked; the caller's in-memory state still wins.
	}
}
