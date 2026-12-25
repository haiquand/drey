import { test as base, expect } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { promises as fs } from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';

export interface DreyServer {
	baseURL: string;
	dataDir: string;
	tempDir: string;
	process: ChildProcess;
	/** Session cookie captured by ensureOwner for Node-side apiRequest calls. */
	sessionCookie?: string;
}

async function freePort(): Promise<number> {
	const server = net.createServer();
	await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
	const address = server.address();
	if (!address || typeof address === 'string') {
		server.close();
		throw new Error('could not allocate a localhost port for drey-server');
	}
	const port = address.port;
	await new Promise<void>((resolve, reject) => server.close((error) => (error ? reject(error) : resolve())));
	return port;
}

async function waitForHealth(baseURL: string, child: ChildProcess): Promise<void> {
	const deadline = Date.now() + 30_000;
	let lastError = '';
	while (Date.now() < deadline) {
		if (child.exitCode !== null) {
			throw new Error(`drey-server exited before becoming healthy (code ${child.exitCode})`);
		}
		try {
			const response = await fetch(`${baseURL}/healthz`);
			if (response.ok) return;
			lastError = `HTTP ${response.status}`;
		} catch (error) {
			lastError = error instanceof Error ? error.message : String(error);
		}
		await new Promise((resolve) => setTimeout(resolve, 150));
	}
	throw new Error(`timed out waiting for drey-server /healthz: ${lastError}`);
}

async function stopServer(child: ChildProcess): Promise<void> {
	if (child.exitCode !== null) return;
	child.kill('SIGTERM');
	const timeout = setTimeout(() => child.kill('SIGKILL'), 10_000);
	try {
		await once(child, 'exit');
	} catch {
		// The process may already be gone.
	} finally {
		clearTimeout(timeout);
	}
}

const MASTER_KEY = '0123456789abcdef'.repeat(4);

async function launchServer(
	envOverrides: Record<string, string> = {}
): Promise<{ server: DreyServer; cleanup: () => Promise<void> }> {
	const serverBin = path.resolve(process.cwd(), '..', 'bin', 'drey-server');
	try {
		await fs.access(serverBin);
	} catch {
		throw new Error(`missing ${serverBin}; run "make e2e-test" so the web assets and server binary are built`);
	}

	const tempDir = await fs.mkdtemp(path.join(os.tmpdir(), 'drey-e2e-'));
	const dataDir = path.join(tempDir, 'data');
	const cacheDir = path.join(tempDir, 'restic-cache');
	const port = await freePort();
	const baseURL = `http://127.0.0.1:${port}`;
	const child = spawn(serverBin, [], {
		env: {
			...process.env,
			DREY_DATA_DIR: dataDir,
			DREY_LISTEN: `127.0.0.1:${port}`,
			DREY_MASTER_KEY: MASTER_KEY,
			DREY_RESTIC_PATH: process.env.DREY_RESTIC_PATH || 'restic',
			// Forward-compatible Wave 2 safety defaults; ignored until then.
			DREY_HOOK_ALLOWED_HOSTS: 'loopback',
			DREY_GITOPS_ALLOW_LOCAL_REPOS: 'true',
			// Keep the directory picker rooted inside this test's temp tree so
			// /sources FileTree assertions never depend on host directories.
			DREY_BROWSE_ROOTS: tempDir,
			DREY_LOG_LEVEL: process.env.DREY_E2E_LOG_LEVEL || 'warn',
			RESTIC_CACHE_DIR: cacheDir,
			DREY_ALLOW_INIT_NONEMPTY_DIR: 'false',
			...envOverrides
		},
		stdio: ['ignore', 'pipe', 'pipe']
	});
	const output: string[] = [];
	child.stdout?.on('data', (chunk) => output.push(String(chunk)));
	child.stderr?.on('data', (chunk) => output.push(String(chunk)));

	const cleanup = async (): Promise<void> => {
		await stopServer(child);
		await fs.rm(tempDir, { recursive: true, force: true });
	};

	try {
		await waitForHealth(baseURL, child);
	} catch (error) {
		await cleanup();
		throw new Error(`${error instanceof Error ? error.message : String(error)}\n${output.join('')}`);
	}
	return {
		server: { baseURL, dataDir, tempDir, process: child },
		cleanup
	};
}

export const test = base.extend<
	Record<string, never>,
	{
		server: DreyServer;
		serverAgents: DreyServer;
		serverDeclarativeYAML: DreyServer;
		serverAllowNonEmptyInit: DreyServer;
		serverGitOps: DreyServer;
		serverOwnerAuth: DreyServer;
		serverBackupsV3: DreyServer;
		serverM63: DreyServer;
		serverJobs: DreyServer;
		serverM65: DreyServer;
		serverM65Empty: DreyServer;
		serverWave2A: DreyServer;
		serverWave2AOverview: DreyServer;
		serverAuthMatrix: DreyServer;
		serverWave2B: DreyServer;
		serverV011: DreyServer;
		serverDefaultSourceDir: DreyServer;
	}
>({
	server: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverAgents: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverDeclarativeYAML: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverAllowNonEmptyInit: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer({ DREY_ALLOW_INIT_NONEMPTY_DIR: 'true' });
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverGitOps: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverOwnerAuth: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverBackupsV3: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverM63: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverJobs: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverM65: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverM65Empty: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverWave2A: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverWave2AOverview: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverAuthMatrix: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverWave2B: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverV011: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			try {
				await use(server);
			} finally {
				await cleanup();
			}
		},
		{ scope: 'worker' }
	],
	serverDefaultSourceDir: [
		async ({}, use) => {
			const { server, cleanup } = await launchServer();
			const defaultDir = path.join(server.tempDir, 'default-sources');
			await fs.mkdir(path.join(defaultDir, 'app-data'), { recursive: true });
			await fs.writeFile(path.join(defaultDir, 'app-data', 'notes.txt'), 'hello\n');
			await stopServer(server.process);
			const port = new URL(server.baseURL).port;
			const { spawn: spawnChild } = await import('node:child_process');
			const child = spawnChild(path.resolve(process.cwd(), '..', 'bin', 'drey-server'), [], {
				env: {
					...process.env,
					DREY_DATA_DIR: server.dataDir,
					DREY_LISTEN: `127.0.0.1:${port}`,
					DREY_MASTER_KEY: MASTER_KEY,
					DREY_RESTIC_PATH: process.env.DREY_RESTIC_PATH || 'restic',
					DREY_HOOK_ALLOWED_HOSTS: 'loopback',
					DREY_GITOPS_ALLOW_LOCAL_REPOS: 'true',
					DREY_BROWSE_ROOTS: server.tempDir,
					DREY_DEFAULT_SOURCE_DIR: defaultDir,
					DREY_LOG_LEVEL: process.env.DREY_E2E_LOG_LEVEL || 'warn',
					RESTIC_CACHE_DIR: path.join(server.tempDir, 'restic-cache'),
					DREY_ALLOW_INIT_NONEMPTY_DIR: 'false'
				},
				stdio: ['ignore', 'pipe', 'pipe']
			});
			const restarted: DreyServer = { ...server, process: child };
			try {
				await waitForHealth(restarted.baseURL, child);
				await use(restarted);
			} finally {
				await stopServer(child);
				await cleanup();
			}
		},
		{ scope: 'worker' }
	]
});

export { expect };

export const OWNER_USERNAME = 'owner';
export const OWNER_PASSWORD = 'drey-e2e-owner-123';

function sessionCookieFromResponse(response: Response): string | undefined {
	const getSetCookie = (response.headers as Headers & { getSetCookie?: () => string[] }).getSetCookie;
	const lines =
		typeof getSetCookie === 'function'
			? getSetCookie.call(response.headers)
			: [response.headers.get('set-cookie') ?? ''];
	for (const line of lines) {
		const match = /(?:^|,)\s*drey_session=([^;,\s]+)/.exec(line);
		if (match) return `drey_session=${match[1]}`;
	}
	return undefined;
}

/**
 * Initialises the single owner account through the public setup endpoint and
 * keeps the resulting HttpOnly session cookie for Node-side apiRequest calls.
 * If the account already exists, signs in to obtain a fresh cookie.
 */
export async function ensureOwner(
	server: DreyServer,
	username = OWNER_USERNAME,
	password = OWNER_PASSWORD
): Promise<void> {
	if (server.sessionCookie) return;
	const post = (requestPath: string) =>
		fetch(`${server.baseURL}${requestPath}`, {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ username, password })
		});
	let response = await post('/api/v1/auth/setup');
	if (response.status === 409) {
		response = await post('/api/v1/auth/login');
	}
	if (response.status !== 200) {
		const body = await response.text().catch(() => '');
		throw new Error(`owner auth failed with HTTP ${response.status}: ${body}`);
	}
	server.sessionCookie = sessionCookieFromResponse(response);
	if (!server.sessionCookie) {
		throw new Error('owner auth response did not include a drey_session cookie');
	}
}

export async function login(page: import('@playwright/test').Page, server: DreyServer): Promise<void> {
	await ensureOwner(server);
	await page.goto(server.baseURL);
	const loginField = page.locator('#login-username');
	const overviewHeading = page.getByRole('heading', { name: 'Overview', level: 1 });
	await expect(loginField.or(overviewHeading)).toBeVisible();
	if (await loginField.isVisible().catch(() => false)) {
		await loginField.fill(OWNER_USERNAME);
		await page.locator('#login-password').fill(OWNER_PASSWORD);
		await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	}
	await expect(overviewHeading).toBeVisible();
}

export async function apiRequest<T>(
	server: DreyServer,
	method: string,
	requestPath: string,
	body?: unknown
): Promise<{ status: number; data: T }> {
	await ensureOwner(server);
	const response = await fetch(`${server.baseURL}${requestPath}`, {
		method,
		headers: {
			Cookie: server.sessionCookie ?? '',
			...(body === undefined ? {} : { 'Content-Type': 'application/json' })
		},
		body: body === undefined ? undefined : JSON.stringify(body)
	});
	const text = await response.text();
	const data = text ? (JSON.parse(text) as T) : (undefined as T);
	return { status: response.status, data };
}
