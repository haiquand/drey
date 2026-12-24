import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { compile } from 'svelte/compiler';
// @ts-expect-error node builtins are available in the vitest runtime
import { readFileSync } from 'node:fs';
// @ts-expect-error node builtins are available in the vitest runtime
import { fileURLToPath } from 'node:url';
import inputSource from '../src/lib/components/ui/input/input.svelte?raw';
import layoutSource from '../src/routes/+layout.svelte?raw';
import { theme } from '../src/lib/theme.svelte';
import { auth } from '../src/lib/auth.svelte';

const clientSource = readFileSync(
	fileURLToPath(new URL('../src/lib/api/client.ts', import.meta.url)),
	'utf8'
);
const authStoreSource = readFileSync(
	fileURLToPath(new URL('../src/lib/auth.svelte.ts', import.meta.url)),
	'utf8'
);
const sseSource = readFileSync(
	fileURLToPath(new URL('../src/lib/runs/sse.ts', import.meta.url)),
	'utf8'
);
const snapshotDownloadSource = readFileSync(
	fileURLToPath(new URL('../src/lib/snapshots/download.ts', import.meta.url)),
	'utf8'
);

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
			filename: 'src/lib/components/ui/input/input.svelte',
			generate: 'client'
		});
		// The shadcn Input keeps a bindable value prop and compiles two-way value binding.
		expect(inputSource).toMatch(/value\s*=\s*\$bindable\(/);
		expect(inputSource).toMatch(/\bbind:value\b/);
		expect(compiled.js.code).toMatch(/prop\(\$\$props,\s*['"]value['"]/);
		expect(compiled.js.code).toMatch(/\.bind_value\(input(?:_1)?,\s*value\)/);
	});
});

describe('cookie-only auth production code', () => {
	it('never reads or stores owner tokens in browser storage', () => {
		for (const [name, source] of Object.entries({
			clientSource,
			sseSource,
			snapshotDownloadSource
		})) {
			expect(source, name).not.toContain('localStorage');
			expect(source, name).not.toContain('drey.admin.token');
			expect(source, name).not.toContain('getStoredToken');
		}
		// Auth init only removes the legacy key once; it never reads or writes it.
		expect(authStoreSource).toContain('removeStorageItem(LEGACY_TOKEN_KEY)');
		expect(authStoreSource).not.toContain('getStorageItem');
		expect(authStoreSource).not.toContain('setStorageItem');
		expect(authStoreSource).not.toContain('getItem');
		expect(authStoreSource).not.toContain('setItem');
		expect(authStoreSource).not.toContain('getStoredToken');
		expect(clientSource).toContain("credentials: 'include'");
		expect(sseSource).toContain("credentials: 'include'");
		expect(snapshotDownloadSource).toContain("credentials: 'include'");
		expect(sseSource).not.toContain('Authorization');
		expect(snapshotDownloadSource).not.toContain('Authorization');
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

describe('API client cookie middleware', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	it('sends credentials include and ignores stale localStorage tokens', async () => {
		const storage = installStorage();
		storage.setItem('drey.admin.token', 'stale-token');
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) =>
				new Response(JSON.stringify({ component: 'drey-server', version: 'test', go_version: 'go' }), {
					status: 200,
					headers: { 'content-type': 'application/json' }
				})
		);
		vi.stubGlobal('fetch', fetchMock);
		const { api } = await import('../src/lib/api/client');

		await api.GET('/api/v1/version');
		const sent = fetchMock.mock.calls[0]?.[0] as Request;
		expect(sent.credentials).toBe('include');
		expect(sent.headers.get('Authorization')).toBeNull();
		expect(sent.url).toBe('http://localhost/api/v1/version');
	});

	it('keeps an explicit Authorization header when supplied by a caller', async () => {
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) =>
				new Response(JSON.stringify({ component: 'drey-server', version: 'test', go_version: 'go' }), {
					status: 200,
					headers: { 'content-type': 'application/json' }
				})
		);
		vi.stubGlobal('fetch', fetchMock);
		const { api } = await import('../src/lib/api/client');

		await api.GET('/api/v1/version', { headers: { Authorization: 'Bearer supplied-token' } });
		const sent = fetchMock.mock.calls[0]?.[0] as Request;
		expect(sent.headers.get('Authorization')).toBe('Bearer supplied-token');
	});

	it('invokes the unauthorized handler on 401 but not on 5xx', async () => {
		const unauthorized = vi.fn();
		const fetchMock = vi.fn(async () => new Response(null, { status: 401 }));
		vi.stubGlobal('fetch', fetchMock);
		const { api, setUnauthorizedHandler } = await import('../src/lib/api/client');
		setUnauthorizedHandler(unauthorized);

		await api.GET('/api/v1/version');
		expect(unauthorized).toHaveBeenCalledOnce();

		unauthorized.mockClear();
		fetchMock.mockResolvedValue(new Response(null, { status: 503 }));
		await api.GET('/api/v1/version');
		expect(unauthorized).not.toHaveBeenCalled();
	});

	it('does not treat a 401 from login as an expired session', async () => {
		const unauthorized = vi.fn();
		const fetchMock = vi.fn(
			async () =>
				new Response(JSON.stringify({ title: 'Unauthorized', detail: 'invalid' }), {
					status: 401,
					headers: { 'content-type': 'application/json' }
				})
		);
		vi.stubGlobal('fetch', fetchMock);
		const { api, setUnauthorizedHandler } = await import('../src/lib/api/client');
		setUnauthorizedHandler(unauthorized);

		await api.POST('/api/v1/auth/login', { body: { username: 'owner', password: 'wrong' } });
		expect(unauthorized).not.toHaveBeenCalled();
	});
});

describe('AuthStore cookie flow', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('restores auth status, removes legacy stored token and exposes setup token requirement', async () => {
		const storage = installStorage();
		storage.setItem('drey.admin.token', 'stale-legacy-token');
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) =>
				new Response(
					JSON.stringify({
						initialized: true,
						auth_enabled: true,
						setup_token_required: true,
						authenticated: true,
						username: 'owner'
					}),
					{ status: 200, headers: { 'content-type': 'application/json' } }
				)
		);
		vi.stubGlobal('fetch', fetchMock);
		const { auth: freshAuth } = await import('../src/lib/auth.svelte');
		await freshAuth.restore();
		expect(freshAuth.loading).toBe(false);
		expect(freshAuth.initialized).toBe(true);
		expect(freshAuth.setupTokenRequired).toBe(true);
		expect(freshAuth.authenticated).toBe(true);
		expect(freshAuth.username).toBe('owner');
		expect(storage.getItem('drey.admin.token')).toBeNull();
		const sent = fetchMock.mock.calls[0]?.[0] as Request;
		expect(sent.credentials).toBe('include');
	});

	it('submits setup token and relies on the cookie session without storing a token', async () => {
		let body: Record<string, unknown> = {};
		let credentials = '';
		const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const request = new Request(input, init);
			body = JSON.parse(await request.text()) as Record<string, unknown>;
			credentials = request.credentials;
			return new Response(JSON.stringify({ username: 'owner' }), {
				status: 200,
				headers: { 'content-type': 'application/json' }
			});
		});
		vi.stubGlobal('fetch', fetchMock);
		vi.stubGlobal('localStorage', throwingStorage());
		const { auth: freshAuth } = await import('../src/lib/auth.svelte');

		await expect(freshAuth.setup('owner', 'owner-password-123', ' setup-token-2026-abcdef ')).resolves.toBe(true);
		expect(body).toEqual({
			username: 'owner',
			password: 'owner-password-123',
			setup_token: 'setup-token-2026-abcdef'
		});
		expect(credentials).toBe('include');
		expect(freshAuth.authenticated).toBe(true);
		expect(freshAuth.username).toBe('owner');
	});

	it('logs out through the cookie endpoint and clears local state', async () => {
		vi.stubGlobal('localStorage', throwingStorage());
		const fetchMock = vi.fn(
			async (_input: RequestInfo | URL, _init?: RequestInit) =>
				new Response(JSON.stringify({}), {
					status: 200,
					headers: { 'content-type': 'application/json' }
				})
		);
		vi.stubGlobal('fetch', fetchMock);
		const { auth: freshAuth } = await import('../src/lib/auth.svelte');
		freshAuth.authenticated = true;
		freshAuth.username = 'owner';
		freshAuth.error = 'previous error';

		await expect(freshAuth.logout()).resolves.toBeUndefined();
		expect(fetchMock).toHaveBeenCalledOnce();
		const sent = fetchMock.mock.calls[0]?.[0] as Request;
		expect(sent.credentials).toBe('include');
		expect(freshAuth.authenticated).toBe(false);
		expect(freshAuth.username).toBe('');
		expect(freshAuth.error).toBeNull();
		expect(freshAuth.loading).toBe(false);
	});

	it('maps auth errors to stable error codes', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(JSON.stringify({ detail: 'too many login attempts; try again later' }), {
						status: 429,
						headers: { 'content-type': 'application/problem+json' }
					})
			)
		);
		const { auth: freshAuth } = await import('../src/lib/auth.svelte');
		await expect(freshAuth.login('owner', 'wrong-password')).resolves.toBe(false);
		expect(freshAuth.error).toBe('auth.error.rateLimited');
	});
});

// Keep the exported singleton referenced so tree-shaking does not mask wiring.
void auth;
