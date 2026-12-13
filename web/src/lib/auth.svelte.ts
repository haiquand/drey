import { api, setUnauthorizedHandler } from './api/client';
import { clearStoredToken, getStoredToken, setStoredToken } from './api/token';
import {
	performLogin,
	performRestore,
	type AuthVersionResult,
	type RequestVersion
} from './auth-flow';

class AuthStore {
	token = $state<string | null>(null);
	loading = $state(true);
	error = $state<string | null>(null);
	private requestVersion: RequestVersion = async (token) => {
		const { response, error } = await api.GET('/api/v1/version', {
			headers: { Authorization: `Bearer ${token}` }
		});
		return { status: response.status, error } satisfies AuthVersionResult;
	};

	constructor() {
		setUnauthorizedHandler(() => this.onUnauthorized());
	}

	async restore(): Promise<void> {
		await performRestore(this, getStoredToken, clearStoredToken, this.requestVersion);
	}

	async login(rawToken: string): Promise<boolean> {
		return performLogin(this, rawToken, this.requestVersion, setStoredToken);
	}

	logout(): void {
		try {
			clearStoredToken();
		} catch {
			// Storage can be denied; the in-memory session is still cleared below.
		}
		this.token = null;
		this.error = null;
		if (typeof window !== 'undefined') window.location.assign('/');
	}

	private onUnauthorized(): void {
		this.token = null;
		this.loading = false;
		this.error = 'Your session expired. Sign in again.';
		if (typeof window !== 'undefined' && window.location.pathname !== '/') {
			window.location.assign('/');
		}
	}
}

export const auth = new AuthStore();
