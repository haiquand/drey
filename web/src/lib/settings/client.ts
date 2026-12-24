import { api } from '$lib/api/client';
import type { components, operations } from '$lib/api/schema';

type ErrorModel = components['schemas']['ErrorModel'];

export type PreferencesDocument = components['schemas']['PreferencesDocument'];
export type PreferencesRequest = components['schemas']['PreferencesRequest'];
export type SystemSettings = components['schemas']['SystemSettingsResponse'];
export type UpdateSystemSettingsRequest = components['schemas']['UpdateSystemSettingsRequest'];
export type NotificationSettings = components['schemas']['NotificationSettingsResponse'];
export type UpdateNotificationSettingsRequest =
	components['schemas']['UpdateNotificationSettingsRequest'];
export type NotificationTestResult = components['schemas']['NotificationTestResultResponse'];
export type SopsKeyStatus = components['schemas']['SopsKeyResponse'];
export type GitProvider = components['schemas']['GitProviderResponse'];
export type CreateGitProviderRequest = components['schemas']['CreateGitProviderRequest'];
export type UpdateGitProviderRequest = components['schemas']['UpdateGitProviderRequest'];
export type OwnerAPIToken = components['schemas']['OwnerAPITokenResponse'];
export type CreateOwnerAPITokenRequest = components['schemas']['CreateOwnerAPITokenRequest'];
export type AuthPasswordRequest = components['schemas']['AuthPasswordRequest'];
export type StateResponse = components['schemas']['StateResponse'];
export type GitSyncListResponse = components['schemas']['GitSyncListResponse'];
export type GitSync = components['schemas']['GitSyncResponse'];

export type SettingsApi = {
	getPreferences(): Promise<PreferencesDocument>;
	updatePreferences(input: PreferencesRequest): Promise<PreferencesDocument>;
	getSystemSettings(): Promise<SystemSettings>;
	updateSystemSettings(input: UpdateSystemSettingsRequest): Promise<SystemSettings>;
	getNotificationSettings(): Promise<NotificationSettings>;
	updateNotificationSettings(input: UpdateNotificationSettingsRequest): Promise<NotificationSettings>;
	testNotificationSettings(): Promise<NotificationTestResult>;
	getSopsKeySettings(): Promise<SopsKeyStatus>;
	updateSopsKeySettings(privateKey: string): Promise<SopsKeyStatus>;
	deleteSopsKeySettings(): Promise<void>;
	listGitProviders(): Promise<GitProvider[]>;
	getGitProvider(id: string): Promise<GitProvider>;
	createGitProvider(input: CreateGitProviderRequest): Promise<GitProvider>;
	updateGitProvider(id: string, input: UpdateGitProviderRequest): Promise<GitProvider>;
	deleteGitProvider(id: string): Promise<void>;
	listOwnerTokens(): Promise<OwnerAPIToken[]>;
	createOwnerToken(input: CreateOwnerAPITokenRequest): Promise<OwnerAPIToken>;
	revokeOwnerToken(id: string): Promise<void>;
	changePassword(input: AuthPasswordRequest): Promise<void>;
	getState(): Promise<StateResponse>;
	listSyncs(): Promise<GitSync[]>;
};

export class SettingsApiError extends Error {
	readonly status: number;

	constructor(message: string, status = 0) {
		super(message);
		this.name = 'SettingsApiError';
		this.status = status;
	}
}

interface ApiResult<T> {
	data?: T;
	error?: unknown;
	response: Response;
}

function problemMessage(error: unknown, status: number): string {
	const problem = error as ErrorModel | undefined;
	if (problem && typeof problem === 'object') {
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
	}
	if (status === 401) return 'Your session is no longer valid. Sign in again.';
	if (status === 409) return 'This change conflicts with the current server configuration.';
	if (status >= 500) return `The control plane returned HTTP ${status}. Try again.`;
	return `Request failed with HTTP ${status}.`;
}

function unwrap<T>(result: ApiResult<T>): T {
	if (result.error || !result.response.ok || result.data === undefined) {
		throw new SettingsApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
	return result.data;
}

function ensureOk(result: { error?: unknown; response: Response }): void {
	if (result.error || !result.response.ok) {
		throw new SettingsApiError(
			problemMessage(result.error, result.response.status),
			result.response.status
		);
	}
}

/** Typed OpenAPI adapter for the Settings, Account and Credentials tabs. */
export function createSettingsApi(): SettingsApi {
	return {
		async getPreferences(): Promise<PreferencesDocument> {
			return unwrap(await api.GET('/api/v1/auth/preferences'));
		},

		async updatePreferences(input: PreferencesRequest): Promise<PreferencesDocument> {
			return unwrap(await api.PUT('/api/v1/auth/preferences', { body: input }));
		},

		async getSystemSettings(): Promise<SystemSettings> {
			return unwrap(await api.GET('/api/v1/settings/system'));
		},

		async updateSystemSettings(input: UpdateSystemSettingsRequest): Promise<SystemSettings> {
			return unwrap(await api.PUT('/api/v1/settings/system', { body: input }));
		},

		async getNotificationSettings(): Promise<NotificationSettings> {
			return unwrap(await api.GET('/api/v1/settings/notifications'));
		},

		async updateNotificationSettings(
			input: UpdateNotificationSettingsRequest
		): Promise<NotificationSettings> {
			return unwrap(await api.PUT('/api/v1/settings/notifications', { body: input }));
		},

		async testNotificationSettings(): Promise<NotificationTestResult> {
			return unwrap(await api.POST('/api/v1/settings/notifications/test'));
		},

		async getSopsKeySettings(): Promise<SopsKeyStatus> {
			return unwrap(await api.GET('/api/v1/settings/sops-key'));
		},

		async updateSopsKeySettings(privateKey: string): Promise<SopsKeyStatus> {
			return unwrap(
				await api.PUT('/api/v1/settings/sops-key', { body: { private_key: privateKey } })
			);
		},

		async deleteSopsKeySettings(): Promise<void> {
			await ensureOk(await api.DELETE('/api/v1/settings/sops-key'));
		},

		async listGitProviders(): Promise<GitProvider[]> {
			const data = unwrap(await api.GET('/api/v1/git-providers'));
			return data.providers ?? [];
		},

		async getGitProvider(id: string): Promise<GitProvider> {
			return unwrap(
				await api.GET('/api/v1/git-providers/{id}', { params: { path: { id } } })
			);
		},

		async createGitProvider(input: CreateGitProviderRequest): Promise<GitProvider> {
			return unwrap(await api.POST('/api/v1/git-providers', { body: input }));
		},

		async updateGitProvider(id: string, input: UpdateGitProviderRequest): Promise<GitProvider> {
			return unwrap(
				await api.PATCH('/api/v1/git-providers/{id}', {
					params: { path: { id } },
					body: input
				})
			);
		},

		async deleteGitProvider(id: string): Promise<void> {
			await ensureOk(
				await api.DELETE('/api/v1/git-providers/{id}', { params: { path: { id } } })
			);
		},

		async listOwnerTokens(): Promise<OwnerAPIToken[]> {
			const data = unwrap(await api.GET('/api/v1/auth/tokens'));
			return data.tokens ?? [];
		},

		async createOwnerToken(input: CreateOwnerAPITokenRequest): Promise<OwnerAPIToken> {
			return unwrap(await api.POST('/api/v1/auth/tokens', { body: input }));
		},

		async revokeOwnerToken(id: string): Promise<void> {
			await ensureOk(
				await api.DELETE('/api/v1/auth/tokens/{id}', { params: { path: { id } } })
			);
		},

		async changePassword(input: AuthPasswordRequest): Promise<void> {
			await ensureOk(await api.POST('/api/v1/auth/password', { body: input }));
		},

		async getState(): Promise<StateResponse> {
			return unwrap(await api.GET('/api/v1/state'));
		},

		async listSyncs(): Promise<GitSync[]> {
			const data = unwrap(await api.GET('/api/v1/syncs'));
			return data.syncs ?? [];
		}
	};
}

export type UpdateNotificationSettingsOperation =
	operations['updateNotificationSettings']['requestBody'];
