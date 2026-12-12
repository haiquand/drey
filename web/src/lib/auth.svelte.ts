import { goto } from '$app/navigation';
import { api, setUnauthorizedHandler } from './api/client';
import { clearStoredToken, getStoredToken, setStoredToken } from './api/token';

class AuthStore {
	token = $state<string | null>(null);
	loading = $state(true);
	error = $state<string | null>(null);

	constructor() {
		setUnauthorizedHandler(() => this.onUnauthorized());
	}

	async restore(): Promise<void> {
		this.loading = true;
		const stored = getStoredToken();
		if (!stored) {
			this.loading = false;
			return;
		}
		if (await this.verify(stored)) {
			this.token = stored;
		} else {
			clearStoredToken();
			this.error = 'Your stored admin token is no longer valid. Sign in again.';
		}
		this.loading = false;
	}

	async login(rawToken: string): Promise<boolean> {
		const token = rawToken.trim();
		if (!token) {
			this.error = 'Enter the single-admin bearer token.';
			return false;
		}
		this.loading = true;
		this.error = null;
		const { error } = await api.GET('/api/v1/version', { headers: { Authorization: `Bearer ${token}` } });
		if (error) {
			this.error = error.title || error.detail || 'Invalid or expired admin token.';
			this.loading = false;
			return false;
		}
		setStoredToken(token);
		this.token = token;
		this.loading = false;
		return true;
	}

	logout(): void {
		clearStoredToken();
		this.token = null;
		this.error = null;
		void goto('/');
	}

	private async verify(token: string): Promise<boolean> {
		const { error } = await api.GET('/api/v1/version', { headers: { Authorization: `Bearer ${token}` } });
		return !error;
	}

	private onUnauthorized(): void {
		this.token = null;
		this.loading = false;
		this.error = 'Your session expired. Sign in again.';
		if (window.location.pathname !== '/') void goto('/');
	}
}

export const auth = new AuthStore();
