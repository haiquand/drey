/**
 * Test-only in-memory auth fixture matching the cookie-only auth contract.
 *
 * Production auth uses the generated OpenAPI client (`/api/v1/auth/*`) with an
 * HttpOnly cookie session. Nothing under `src/lib` imports this fixture.
 */

export interface AuthStatusResponse {
	initialized: boolean;
	auth_enabled: boolean;
	setup_token_required: boolean;
	authenticated: boolean;
	username: string;
}

export interface AuthCredentials {
	username: string;
	password: string;
}

export interface AuthSessionResponse {
	username: string;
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
	authenticated: boolean;
	setupTokenRequired: boolean;
}

function createInitialState(): MockAuthState {
	return {
		initialized: false,
		username: '',
		password: '',
		authenticated: false,
		setupTokenRequired: false
	};
}

let state = createInitialState();

export const mockAuthApi = {
	async status(): Promise<AuthStatusResponse> {
		return {
			initialized: state.initialized,
			auth_enabled: state.initialized,
			setup_token_required: state.setupTokenRequired,
			authenticated: state.authenticated,
			username: state.authenticated ? state.username : ''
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
		state.authenticated = true;
		return { username };
	},

	async login(credentials: AuthCredentials): Promise<AuthSessionResponse> {
		if (!state.initialized) {
			throw new MockAuthError('Invalid username or password.', 401);
		}
		const username = (credentials.username ?? '').trim();
		if (username !== state.username || credentials.password !== state.password) {
			throw new MockAuthError('Invalid username or password.', 401);
		}
		state.authenticated = true;
		return { username: state.username };
	},

	async logout(): Promise<void> {
		state.authenticated = false;
	}
};

/** Test helper: clears in-memory owner account and sessions. */
export function resetMockAuth(): void {
	state = createInitialState();
}

/** Test helper: pre-initialize the mock owner without going through setup. */
export async function seedMockOwner(username = 'owner', password = 'drey-owner-123'): Promise<void> {
	resetMockAuth();
	await mockAuthApi.setup({ username, password });
}
