/**
 * Safe wrapper around `localStorage` that never throws in SSR, restricted
 * iframes, or privacy-hardened browsers (issue #133, #226).
 */
function getLocalStorage(): Storage | null {
	try {
		if (typeof globalThis === 'undefined' || typeof globalThis.localStorage === 'undefined') {
			return null;
		}
		return globalThis.localStorage;
	} catch {
		return null;
	}
}

export function getStorageItem(key: string): string | null {
	try {
		const storage = getLocalStorage();
		if (!storage) return null;
		return storage.getItem(key);
	} catch {
		return null;
	}
}

export function setStorageItem(key: string, value: string): void {
	try {
		const storage = getLocalStorage();
		if (!storage) return;
		storage.setItem(key, value);
	} catch {
		// Persistence is best-effort; never break the UI when storage is blocked or full.
	}
}

export function removeStorageItem(key: string): void {
	try {
		const storage = getLocalStorage();
		if (!storage) return;
		storage.removeItem(key);
	} catch {
		// Clearing is best-effort; never break auth or boot transitions for it.
	}
}
