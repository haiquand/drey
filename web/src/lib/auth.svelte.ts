import { setUnauthorizedHandler } from './api/client';
import { clearStoredToken, getStoredToken, setStoredToken } from './api/token';
import { MockAuthError, mockAuthApi } from '$lib/mock/auth';

function errorCodeFor(error: unknown): string {
	if (error instanceof MockAuthError) {
		if (error.status === 409) {
			return error.message.toLowerCase().includes('initialized')
				? 'auth.error.alreadyInitialized'
				: 'auth.error.notInitialized';
		}
		if (error.status === 401) return 'auth.error.invalidCredentials';
		const message = error.message.toLowerCase();
		if (message.includes('password')) return 'auth.error.passwordTooShort';
		if (message.includes('username')) return 'auth.error.usernameRequired';
		return 'auth.error.generic';
	}
	return 'auth.error.network';
}

class AuthStore {
	token = $state<string | null>(null);
	loading = $state(true);
	error = $state<string | null>(null);
	initialized = $state(false);
	authenticated = $state(false);
	username = $state('');

	constructor() {
		setUnauthorizedHandler(() => this.onUnauthorized());
	}

	async restore(): Promise<void> {
		this.loading = true;
		this.error = null;
		let stored: string | null = null;
		try {
			stored = getStoredToken();
		} catch {
			// Storage-denied browsers simply have no readable token.
			stored = null;
		}
		try {
			const status = await mockAuthApi.status(stored);
			this.initialized = status.initialized;
			this.authenticated = status.authenticated;
			this.username = status.username;
			this.token = status.authenticated ? stored : null;
			if (!status.authenticated && stored) {
				try {
					clearStoredToken();
				} catch {
					// Best-effort cleanup only.
				}
			}
		} catch {
			this.authenticated = false;
			this.token = null;
			this.error = 'auth.error.network';
		} finally {
			this.loading = false;
		}
	}

	async setup(username: string, password: string): Promise<boolean> {
		this.loading = true;
		this.error = null;
		try {
			const session = await mockAuthApi.setup({ username, password });
			try {
				setStoredToken(session.token);
			} catch {
				// In-memory session still works when storage is denied.
			}
			this.token = session.token;
			this.username = session.username;
			this.initialized = true;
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
			const session = await mockAuthApi.login({ username, password });
			try {
				setStoredToken(session.token);
			} catch {
				// In-memory session still works when storage is denied.
			}
			this.token = session.token;
			this.username = session.username;
			this.initialized = true;
			this.authenticated = true;
			return true;
		} catch (error) {
			this.error = errorCodeFor(error);
			return false;
		} finally {
			this.loading = false;
		}
	}

	logout(): void {
		const current = this.token;
		this.token = null;
		this.error = null;
		this.authenticated = false;
		this.username = '';
		try {
			clearStoredToken();
		} catch {
			// Storage can be denied; the in-memory session is still cleared above.
		}
		void mockAuthApi.logout(current).catch(() => {});
	}

	private onUnauthorized(): void {
		this.token = null;
		this.loading = false;
		this.authenticated = false;
		this.error = null;
	}
}

export const auth = new AuthStore();

