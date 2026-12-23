import { api, setUnauthorizedHandler } from './api/client';
import { preferences } from './preferences.svelte';
import type { components } from './api/schema';

const LEGACY_TOKEN_KEY = 'drey.admin.token';

function clearLegacyStoredToken(): void {
	try {
		const storage = globalThis.localStorage;
		if (!storage) return;
		storage.removeItem(LEGACY_TOKEN_KEY);
	} catch {
		// Storage can be denied in restricted browsers; nothing to clean up.
	}
}

type ErrorModel = components['schemas']['ErrorModel'];
type AuthStatus = components['schemas']['AuthStatusResponse'];
type AuthSession = components['schemas']['AuthSessionResponse'];

interface AuthApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

class AuthApiError extends Error {
	status: number;

	constructor(message: string, status: number) {
		super(message);
		this.name = 'AuthApiError';
		this.status = status;
	}
}

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	if (problem && typeof problem === 'object') {
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	return `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: AuthApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new AuthApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
	return result.data;
}

function errorCodeFor(error: unknown): string {
	if (error instanceof AuthApiError) {
		if (error.status === 409) return 'auth.error.alreadyInitialized';
		if (error.status === 429) return 'auth.error.rateLimited';
		const message = error.message.toLowerCase();
		if (message.includes('setup token')) return 'auth.error.invalidSetupToken';
		if (error.status === 401) return 'auth.error.invalidCredentials';
		if (message.includes('password')) return 'auth.error.passwordTooShort';
		if (message.includes('username')) return 'auth.error.usernameRequired';
		if (error.status === 400) return 'auth.error.generic';
		if (error.status >= 500) return 'auth.error.generic';
		return 'auth.error.generic';
	}
	return 'auth.error.network';
}

class AuthStore {
	/** Session state is carried only by the HttpOnly cookie. */
	loading = $state(true);
	error = $state<string | null>(null);
	initialized = $state(false);
	authEnabled = $state(false);
	setupTokenRequired = $state(false);
	authenticated = $state(false);
	username = $state('');

	constructor() {
		setUnauthorizedHandler(() => this.onUnauthorized());
	}

	async restore(): Promise<void> {
		clearLegacyStoredToken();
		this.loading = true;
		this.error = null;
		try {
			const status: AuthStatus = unwrap(await api.GET('/api/v1/auth/status'));
			this.initialized = status.initialized;
			this.authEnabled = status.auth_enabled;
			this.setupTokenRequired = status.setup_token_required ?? false;
			this.authenticated = status.authenticated;
			this.username = status.username;
		} catch {
			this.authenticated = false;
			this.username = '';
			this.error = 'auth.error.network';
		} finally {
			this.loading = false;
		}
	}

	async setup(
		username: string,
		password: string,
		setupToken = '',
		preferences?: components['schemas']['PreferencesRequest']
	): Promise<boolean> {
		this.loading = true;
		this.error = null;
		try {
			const body: {
				username: string;
				password: string;
				setup_token?: string;
				preferences?: components['schemas']['PreferencesRequest'];
			} = {
				username,
				password
			};
			const trimmedSetupToken = setupToken.trim();
			if (trimmedSetupToken) body.setup_token = trimmedSetupToken;
			if (preferences) body.preferences = preferences;
			const session: AuthSession = unwrap(
				await api.POST('/api/v1/auth/setup', {
					body
				})
			);
			this.username = session.username;
			this.initialized = true;
			this.authEnabled = true;
			this.authenticated = true;
			return true;
		} catch (error) {
			this.error = errorCodeFor(error);
			return false;
		} finally {
			this.loading = false;
		}
	}

	async login(username: string, password: string): Promise<boolean> {
		this.loading = true;
		this.error = null;
		try {
			const session: AuthSession = unwrap(
				await api.POST('/api/v1/auth/login', {
					body: { username, password }
				})
			);
			this.username = session.username;
			this.initialized = true;
			this.authEnabled = true;
			this.authenticated = true;
			return true;
		} catch (error) {
			this.error = errorCodeFor(error);
			return false;
		} finally {
			this.loading = false;
		}
	}

	async logout(): Promise<void> {
		const wasAuthenticated = this.authenticated;
		this.error = null;
		try {
			if (wasAuthenticated) {
				const result = await api.POST('/api/v1/auth/logout');
				if ((result.error || !result.response.ok) && result.response.status !== 401) {
					this.error = 'auth.error.logoutFailed';
				}
			}
		} catch {
			if (wasAuthenticated) this.error = 'auth.error.logoutFailed';
		} finally {
			// Clear local state only after the server cookie-clearing response
			// settles so layout navigation cannot race an in-flight logout.
			this.authenticated = false;
			this.username = '';
			this.loading = false;
			preferences.resetForSignedOut();
		}
	}

	clearSession(): void {
		this.loading = false;
		this.authenticated = false;
		this.username = '';
		this.error = null;
		preferences.resetForSignedOut();
	}

	private onUnauthorized(): void {
		this.clearSession();
	}
}

export const auth = new AuthStore();
