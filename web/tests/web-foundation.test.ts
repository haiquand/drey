import { beforeEach, describe, expect, it, vi } from 'vitest';
import { compile } from 'svelte/compiler';
import inputSource from '../src/lib/components/Input.svelte?raw';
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
		expect(compiled.js.code).toContain('bind_value');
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
