import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { compile } from 'svelte/compiler';
import inputSource from '../src/lib/components/Input.svelte?raw';
import layoutSource from '../src/routes/+layout.svelte?raw';
import { theme } from '../src/lib/theme.svelte';
import { clearStoredToken, getStoredToken, setStoredToken } from '../src/lib/api/token';
import { auth } from '../src/lib/auth.svelte';
import {
	authErrorMessage,
	performLogin,
	performRestore,
	type AuthState,
	type AuthVersionResult
} from '../src/lib/auth-flow';

function newState(): AuthState {
	return { token: null, loading: false, error: null };
}

function storageDenied(): never {
	throw new DOMException('The operation is insecure.', 'SecurityError');
}

// Simulates privacy/security-restricted browsers (blocked cookies, sandboxed
// iframes, Safari private mode) where every storage access throws.
function throwingStorage(): Storage {
	return {
		getItem: storageDenied,
		setItem: storageDenied,
		removeItem: storageDenied,
		clear: storageDenied,
		key: storageDenied,
		get length(): number {
			return storageDenied();
		}
	} as unknown as Storage;
}

class MemoryStorage {
	private values = new Map<string, string>();
	getItem(key: string): string | null {
		return this.values.get(key) ?? null;
	}
	setItem(key: string, value: string): void {
		this.values.set(key, value);
	}
	removeItem(key: string): void {
		this.values.delete(key);
	}
	clear(): void {
		this.values.clear();
	}
}

function installStorage(): MemoryStorage {
	const storage = new MemoryStorage();
	Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true });
	return storage;
}

describe('Input component', () => {
	it('compiles its input with two-way value binding', async () => {
		const compiled = await compile(inputSource, {
			filename: 'src/lib/components/Input.svelte',
			generate: 'client'
		});
		// Wrapping the shadcn Input still compiles to a two-way value getter/setter.
		expect(compiled.js.code).toMatch(/get value\(\)[\s\S]*set value\(\$\$value\)/);
	});
});

describe('auth flow', () => {
	it('sends the supplied token, never an empty value', async () => {
		const state = newState();
		const request = vi.fn(async (_token: string): Promise<AuthVersionResult> => ({ status: 200 }));
		const store = vi.fn();
		await expect(performLogin(state, '  supplied-token  ', request, store)).resolves.toBe(true);
		expect(request).toHaveBeenCalledWith('supplied-token');
		expect(store).toHaveBeenCalledWith('supplied-token');
		expect(state.token).toBe('supplied-token');
		expect(state.loading).toBe(false);
	});

	it('treats an empty-body 401 as a failure', async () => {
		const state = newState();
		const store = vi.fn();
		await expect(performLogin(state, 'bad-token', async () => ({ status: 401 }), store)).resolves.toBe(false);
		expect(store).not.toHaveBeenCalled();
		expect(state.token).toBeNull();
		expect(state.loading).toBe(false);
		expect(state.error).toBe('Invalid or expired admin token.');
	});

	it('unwinds loading and reports network failures', async () => {
		const state = newState();
		const store = vi.fn();
		await expect(
			performLogin(state, 'token', async () => {
				throw new Error('offline');
			}, store)
		).resolves.toBe(false);
		expect(store).not.toHaveBeenCalled();
		expect(state.loading).toBe(false);
		expect(state.error).toContain('Cannot reach the control plane');
	});

	it('does not store a token after a 5xx response', async () => {
		const state = newState();
		const store = vi.fn();
		await expect(
			performLogin(state, 'token', async () => ({ status: 503, error: { title: 'Unavailable' } }), store)
		).resolves.toBe(false);
		expect(store).not.toHaveBeenCalled();
		expect(state.loading).toBe(false);
		expect(state.error).toBe('Unavailable');
	});

	it('only clears a stored token after a 401 during restore', async () => {
		const clear401 = vi.fn();
		const state401 = newState();
		await performRestore(state401, () => 'stored', clear401, async () => ({ status: 401 }));
		expect(clear401).toHaveBeenCalledOnce();
		expect(state401.token).toBeNull();
		expect(state401.loading).toBe(false);

		const clear500 = vi.fn();
		const state500 = newState();
		await performRestore(state500, () => 'stored', clear500, async () => ({ status: 500 }));
		expect(clear500).not.toHaveBeenCalled();
		expect(state500.token).toBeNull();
		expect(state500.loading).toBe(false);
		expect(state500.error).toContain('HTTP 500');

		const clearNetwork = vi.fn();
		const stateNetwork = newState();
		await performRestore(stateNetwork, () => 'stored', clearNetwork, async () => {
			throw new Error('offline');
		});
		expect(clearNetwork).not.toHaveBeenCalled();
		expect(stateNetwork.loading).toBe(false);
		expect(stateNetwork.error).toContain('Cannot reach the control plane');
	});

	it('maps empty-body error statuses without treating them as success', () => {
		expect(authErrorMessage(401)).toBe('Invalid or expired admin token.');
		expect(authErrorMessage(503)).toContain('HTTP 503');
	});
});

describe('layout boot guard', () => {
	it('clears the boot flag in a finally block covering theme init and auth restore', () => {
		const onMountBody = layoutSource.slice(layoutSource.indexOf('onMount('));
		expect(onMountBody).toMatch(
			/try\s*\{[\s\S]*theme\.init\(\);[\s\S]*await auth\.restore\(\);[\s\S]*\}\s*finally\s*\{\s*booting = false;/
		);
	});
});

describe('theme boot hardening', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		theme.dark = false;
	});

	it('boots without throwing when storage, matchMedia and the DOM are blocked', () => {
		vi.stubGlobal('localStorage', throwingStorage());
		vi.stubGlobal('window', {
			matchMedia: () => {
				throw new DOMException('matchMedia denied', 'SecurityError');
			}
		});
		vi.stubGlobal('document', {
			documentElement: {
				classList: {
					toggle: () => {
						throw new DOMException('classList denied', 'SecurityError');
					}
				}
			}
		});

		// `theme.init()` must never propagate, otherwise the route layout would
		// leave `booting` stuck at `true`.
		expect(() => theme.init()).not.toThrow();
		expect(theme.dark).toBe(false);
		expect(() => theme.toggle()).not.toThrow();
		expect(theme.dark).toBe(true);
	});

	it('applies a stored preference even when writes are blocked', () => {
		const storage = {
			getItem: () => 'dark',
			setItem: storageDenied,
			removeItem: storageDenied,
			clear: storageDenied,
			key: storageDenied,
			length: 0
		} as unknown as Storage;
		vi.stubGlobal('localStorage', storage);
		vi.stubGlobal('window', { matchMedia: () => ({ matches: false }) });
		vi.stubGlobal('document', { documentElement: { classList: { toggle: vi.fn() } } });

		expect(() => theme.init()).not.toThrow();
		expect(theme.dark).toBe(true);
	});
});

describe('token storage helpers', () => {
	const originalStorage = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');

	afterEach(() => {
		if (originalStorage) {
			Object.defineProperty(globalThis, 'localStorage', originalStorage);
		} else {
			Reflect.deleteProperty(globalThis, 'localStorage');
		}
	});

	it('reads, writes and clears the stored token normally', () => {
		const storage = installStorage();

		setStoredToken('normal-token');
		expect(storage.getItem('drey.admin.token')).toBe('normal-token');
		expect(getStoredToken()).toBe('normal-token');

		clearStoredToken();
		expect(storage.getItem('drey.admin.token')).toBeNull();
		expect(getStoredToken()).toBeNull();
	});

	it('treats an unavailable localStorage object as no storage', () => {
		Object.defineProperty(globalThis, 'localStorage', { value: undefined, configurable: true });

		expect(getStoredToken()).toBeNull();
		expect(() => setStoredToken('unused')).not.toThrow();
		expect(() => clearStoredToken()).not.toThrow();
	});

	it('never throws when resolving the localStorage getter itself throws SecurityError', () => {
		Object.defineProperty(globalThis, 'localStorage', {
			get() {
				storageDenied();
			},
			configurable: true
		});

		expect(getStoredToken()).toBeNull();
		expect(() => setStoredToken('unused')).not.toThrow();
		expect(() => clearStoredToken()).not.toThrow();
	});
});

describe('auth loading unwinds when storage throws', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
	});

	it('treats a denied stored-token read as no token, not a network error', async () => {
		vi.stubGlobal('localStorage', throwingStorage());
		const state = newState();
		const request = vi.fn(async (): Promise<AuthVersionResult> => ({ status: 200 }));

		await expect(performRestore(state, getStoredToken, clearStoredToken, request)).resolves.toBeUndefined();

		expect(request).not.toHaveBeenCalled();
		expect(state.loading).toBe(false);
		expect(state.token).toBeNull();
		expect(state.error).toBeNull();
	});

	it('stays silent when the stored-token callback itself throws SecurityError', async () => {
		const state = newState();
		const clear = vi.fn();

		await performRestore(
			state,
			() => {
				throw new DOMException('storage denied', 'SecurityError');
			},
			clear,
			async () => ({ status: 200 })
		);

		expect(clear).not.toHaveBeenCalled();
		expect(state.loading).toBe(false);
		expect(state.token).toBeNull();
		expect(state.error).toBeNull();
	});

	it('reports an unexpected stored-token failure as a network error', async () => {
		const state = newState();

		await performRestore(
			state,
			() => {
				throw new Error('unexpected');
			},
			vi.fn(),
			async () => ({ status: 200 })
		);

		expect(state.loading).toBe(false);
		expect(state.error).toContain('Cannot reach the control plane');
	});

	it('logs out without throwing when storage removal is denied', async () => {
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
		vi.stubGlobal('localStorage', throwingStorage());
		const fetchMock = vi.fn(async () => new Response(null, { status: 204 }));
		vi.stubGlobal('fetch', fetchMock);
		const { auth: freshAuth } = await import('../src/lib/auth.svelte');
		freshAuth.token = 'in-memory-token';
		freshAuth.error = 'previous error';

		await expect(freshAuth.logout()).resolves.toBeUndefined();
		expect(fetchMock).toHaveBeenCalledOnce();
		expect(freshAuth.token).toBeNull();
		expect(freshAuth.error).toBeNull();
		expect(() => clearStoredToken()).not.toThrow();
	});

	it('falls back to an in-memory session when persisting the token is denied', async () => {
		vi.stubGlobal('localStorage', throwingStorage());
		const state = newState();

		await expect(performLogin(state, 'token', async () => ({ status: 200 }), setStoredToken)).resolves.toBe(true);

		expect(state.loading).toBe(false);
		expect(state.token).toBe('token');
		expect(getStoredToken()).toBeNull();
	});
});

describe('API client auth middleware', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	it('keeps an explicit Authorization header even with a stale stored token', async () => {
		const storage = installStorage();
		storage.setItem('drey.admin.token', 'stale-token');
		const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const request = new Request(input, init);
			return new Response(JSON.stringify({ component: 'drey-server', version: 'test', go_version: 'go' }), {
				status: 200,
				headers: { 'content-type': 'application/json' }
			});
		});
		vi.stubGlobal('fetch', fetchMock);
		const { api } = await import('../src/lib/api/client');

		await api.GET('/api/v1/version', { headers: { Authorization: 'Bearer supplied-token' } });
		const sent = fetchMock.mock.calls[0]?.[0] as Request;
		expect(sent.headers.get('Authorization')).toBe('Bearer supplied-token');
	});

	it('clears the stored token and invokes the unauthorized handler on 401', async () => {
		const storage = installStorage();
		storage.setItem('drey.admin.token', 'stale-token');
		const unauthorized = vi.fn();
		vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 401 })));
		const { api, setUnauthorizedHandler } = await import('../src/lib/api/client');
		setUnauthorizedHandler(unauthorized);

		await api.GET('/api/v1/version', { headers: { Authorization: 'Bearer stale-token' } });
		expect(storage.getItem('drey.admin.token')).toBeNull();
		expect(unauthorized).toHaveBeenCalledOnce();
	});

	it('does not clear the stored token on 5xx', async () => {
		const storage = installStorage();
		storage.setItem('drey.admin.token', 'stored-token');
		const unauthorized = vi.fn();
		vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 503 })));
		const { api, setUnauthorizedHandler } = await import('../src/lib/api/client');
		setUnauthorizedHandler(unauthorized);

		await api.GET('/api/v1/version', { headers: { Authorization: 'Bearer stored-token' } });
		expect(storage.getItem('drey.admin.token')).toBe('stored-token');
		expect(unauthorized).not.toHaveBeenCalled();
	});
});
