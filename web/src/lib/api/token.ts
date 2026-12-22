const TOKEN_KEY = 'drey.admin.token';

export function getStoredToken(): string | null {
	try {
		// Resolving `localStorage` itself can throw SecurityError in sandboxed or
		// opaque-origin browsers, so keep the property access inside try/catch.
		const storage = globalThis.localStorage;
		if (!storage) return null;
		return storage.getItem(TOKEN_KEY);
	} catch {
		// Storage access can throw SecurityError in restricted browsers; fall
		// back to the HttpOnly cookie session.
		return null;
	}
}

export function setStoredToken(token: string): void {
	try {
		const storage = globalThis.localStorage;
		if (!storage) return;
		storage.setItem(TOKEN_KEY, token);
	} catch {
		// Persisting is best-effort; in-memory/session auth still works.
	}
}

/**
 * Best-effort removal: restricted browsers can deny storage access, but signing
 * out must still clear the in-memory session.
 */
export function clearStoredToken(): void {
	try {
		const storage = globalThis.localStorage;
		if (!storage) return;
		storage.removeItem(TOKEN_KEY);
	} catch {
		// Storage is blocked; the caller's in-memory state still wins.
	}
}
