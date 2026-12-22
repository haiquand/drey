/**
 * Isolated Mock Auth API matching the frozen contract in M6.1 spec §3.2.
 *
 * Wave 2 replaces this adapter with the generated OpenAPI client (`/api/v1/auth/*`).
 * No real credentials are persisted; sessions live in memory only.
 */

export interface AuthStatusResponse {
	initialized: boolean;
	auth_enabled: boolean;
	token_auth_configured: boolean;
	authenticated: boolean;
	username: string;
}

export interface AuthCredentials {
	username: string;
	password: string;
}

export interface AuthSessionResponse {
	username: string;
	token: string;
}

export class MockAuthError extends Error {
	status: number;
	constructor(message: string, status: number) {
		super(message);
		this.name = 'MockAuthError';
		this.status = status;
	}
}

interface MockAuthState {
	initialized: boolean;
	username: string;
	password: string;
	sessions: Map<string, string>;
}

function createInitialState(): MockAuthState {
	return {
		initialized: false,
		username: '',
		password: '',
		sessions: new Map()
	};
}

let state = createInitialState();
let tokenCounter = 0;

function nextToken(username: string): string {
	tokenCounter += 1;
	const random =
		typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
			? crypto.randomUUID()
			: `${Date.now()}-${tokenCounter}`;
	return `drey_mock_${username}_${random}`;
}

export const mockAuthApi = {
	async status(token?: string | null): Promise<AuthStatusResponse> {
		const normalized = token?.trim() ?? '';
		const authenticated = normalized !== '' && state.sessions.has(normalized);
		return {
			initialized: state.initialized,
			auth_enabled: true,
			token_auth_configured: false,
			authenticated,
			username: authenticated ? (state.sessions.get(normalized) ?? '') : ''
		};
	},

	async setup(credentials: AuthCredentials): Promise<AuthSessionResponse> {
		if (state.initialized) {
			throw new MockAuthError('Drey is already initialized.', 409);
		}
		const username = (credentials.username ?? '').trim();
		if (!username) throw new MockAuthError('Username is required.', 400);
		if ((credentials.password ?? '').length < 8) {
			throw new MockAuthError('Password must be at least 8 characters.', 400);
		}
		state.initialized = true;
		state.username = username;
		state.password = credentials.password;
		const token = nextToken(username);
		state.sessions.set(token, username);
		return { username, token };
	},

	async login(credentials: AuthCredentials): Promise<AuthSessionResponse> {
		if (!state.initialized) {
			throw new MockAuthError('Invalid username or password.', 401);
		}
		const username = (credentials.username ?? '').trim();
		if (username !== state.username || credentials.password !== state.password) {
			throw new MockAuthError('Invalid username or password.', 401);
		}
		const token = nextToken(username);
		state.sessions.set(token, username);
		return { username, token };
	},

	async logout(token?: string | null): Promise<void> {
		const normalized = token?.trim() ?? '';
		if (normalized) state.sessions.delete(normalized);
	}
};

/** Test helper: clears in-memory owner account and sessions. */
export function resetMockAuth(): void {
	state = createInitialState();
	tokenCounter = 0;
}

/** Test helper: pre-initialize the mock owner without going through setup. */
export async function seedMockOwner(username = 'owner', password = 'drey-owner-123'): Promise<void> {
	resetMockAuth();
	await mockAuthApi.setup({ username, password });
}
