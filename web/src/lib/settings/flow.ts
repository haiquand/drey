import type {
	CreateGitProviderRequest,
	GitProvider,
	NotificationSettings,
	OwnerAPIToken,
	UpdateGitProviderRequest,
	UpdateNotificationSettingsRequest,
	UpdateSystemSettingsRequest
} from './client';
import type { MessageKey } from '$lib/i18n/en';

export const CONCURRENCY_MIN = 1;
export const CONCURRENCY_MAX = 16;

export const PROVIDER_TYPES = ['github', 'gitea', 'forgejo', 'gitlab', 'generic'] as const;
export type ProviderType = (typeof PROVIDER_TYPES)[number];

export const PROVIDER_DEFAULT_BASE_URLS: Record<ProviderType, string> = {
	github: 'https://github.com',
	gitea: '',
	forgejo: '',
	gitlab: 'https://gitlab.com',
	generic: ''
};

export function providerDefaultBaseUrl(type: string): string {
	return PROVIDER_DEFAULT_BASE_URLS[type as ProviderType] ?? '';
}

export function isProviderType(value: unknown): value is ProviderType {
	return typeof value === 'string' && (PROVIDER_TYPES as readonly string[]).includes(value);
}

export function isValidHttpUrl(raw: string): boolean {
	const trimmed = raw.trim();
	if (!trimmed) return false;
	if (/[\u0000-\u001f\u007f]/.test(trimmed)) return false;
	try {
		const parsed = new URL(trimmed);
		if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return false;
		if (!parsed.hostname) return false;
		if (parsed.username || parsed.password) return false;
		return true;
	} catch {
		return false;
	}
}

export function notificationUrlError(url: string, enabled = false): 'required' | 'invalid' | null {
	const trimmed = url.trim();
	if (!trimmed) return enabled ? 'required' : null;
	return isValidHttpUrl(trimmed) ? null : 'invalid';
}

export type NotificationSecretAction =
	| { type: 'preserve' }
	| { type: 'replace'; value: string }
	| { type: 'clear' };

export interface NotificationUpdateInput {
	enabled: boolean;
	url: string;
	events?: string[] | null;
	secretAction?: NotificationSecretAction;
}

/**
 * Builds the PUT /settings/notifications payload. Secret semantics match the
 * backend: omitted preserves, empty string clears, non-empty replaces.
 */
export function buildNotificationUpdate(
	input: NotificationUpdateInput
): UpdateNotificationSettingsRequest {
	const payload: UpdateNotificationSettingsRequest = {
		enabled: Boolean(input.enabled),
		url: input.url.trim(),
		events: input.events && input.events.length > 0 ? [...input.events] : ['on_error']
	};
	if (input.secretAction?.type === 'replace') {
		payload.secret = input.secretAction.value;
	} else if (input.secretAction?.type === 'clear') {
		payload.secret = '';
	}
	return payload;
}

export function canSendNotificationTest(settings: NotificationSettings, testing = false): boolean {
	return Boolean(settings.enabled && isValidHttpUrl(settings.url) && !testing);
}

export function notificationEventList(settings: NotificationSettings): string[] {
	const events = settings.events?.filter((event) => typeof event === 'string' && event.trim()) ?? [];
	return events.length > 0 ? events : ['on_error'];
}

export function notificationTestSummary(result: {
	ok: boolean;
	status_code: number;
	duration_ms: number;
	error?: string;
}): string {
	const parts = [
		result.ok ? 'OK' : 'Failed',
		result.status_code > 0 ? `HTTP ${result.status_code}` : '',
		`${Math.max(0, Math.round(result.duration_ms))} ms`
	].filter(Boolean);
	const base = parts.join(' · ');
	return result.error ? `${base} · ${result.error}` : base;
}

export const NOTIFICATION_PAYLOAD_PREVIEW = JSON.stringify(
	{
		event: 'backup.failed',
		status: 'failed',
		backup: 'nightly-backup',
		job: 'nightly-job',
		repository: 'local-vault',
		source: 'Core',
		error: 'restic exited with status 1',
		at: '2026-01-02T03:04:05Z'
	},
	null,
	2
);

export interface SystemTabActions {
	save: () => Promise<boolean>;
	discard: () => void;
}

export interface SystemDraft {
	maxConcurrentBackups: number;
	defaultOverlap: 'skip' | 'queue';
}

export function clampConcurrency(value: number): number {
	if (!Number.isFinite(value)) return CONCURRENCY_MIN;
	return Math.min(CONCURRENCY_MAX, Math.max(CONCURRENCY_MIN, Math.trunc(value)));
}

export function systemDraftFromSettings(settings: {
	max_concurrent_backups: number;
	default_overlap: string;
}): SystemDraft {
	return {
		maxConcurrentBackups: clampConcurrency(settings.max_concurrent_backups),
		defaultOverlap: settings.default_overlap === 'queue' ? 'queue' : 'skip'
	};
}

export function isSystemDraftDirty(
	draft: SystemDraft,
	saved: { max_concurrent_backups: number; default_overlap: string }
): boolean {
	const normalized = systemDraftFromSettings(saved);
	return (
		draft.maxConcurrentBackups !== normalized.maxConcurrentBackups ||
		draft.defaultOverlap !== normalized.defaultOverlap
	);
}

export function validateSystemDraft(draft: SystemDraft): MessageKey | null {
	if (
		!Number.isInteger(draft.maxConcurrentBackups) ||
		draft.maxConcurrentBackups < CONCURRENCY_MIN ||
		draft.maxConcurrentBackups > CONCURRENCY_MAX
	) {
		return 'settings.system.errors.concurrency';
	}
	if (draft.defaultOverlap !== 'skip' && draft.defaultOverlap !== 'queue') {
		return 'settings.system.errors.overlap';
	}
	return null;
}

export function buildSystemUpdate(
	draft: SystemDraft,
	saved: { max_concurrent_backups: number; default_overlap: string },
	envLocked: boolean
): UpdateSystemSettingsRequest {
	const normalized = systemDraftFromSettings(saved);
	const payload: UpdateSystemSettingsRequest = {};
	if (!envLocked && draft.maxConcurrentBackups !== normalized.maxConcurrentBackups) {
		payload.max_concurrent_backups = draft.maxConcurrentBackups;
	}
	if (draft.defaultOverlap !== normalized.defaultOverlap) {
		payload.default_overlap = draft.defaultOverlap;
	}
	return payload;
}

export function formatUptime(seconds: number | null | undefined): string {
	const total = Math.max(0, Math.floor(Number(seconds ?? 0)));
	if (!Number.isFinite(total)) return '0s';
	const days = Math.floor(total / 86400);
	const hours = Math.floor((total % 86400) / 3600);
	const minutes = Math.floor((total % 3600) / 60);
	const secs = total % 60;
	if (days > 0) return hours > 0 ? `${days}d ${hours}h` : `${days}d`;
	if (hours > 0) return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
	if (minutes > 0) return `${minutes}m`;
	return `${secs}s`;
}

export function shortCommit(commit: string | null | undefined): string {
	const trimmed = (commit ?? '').trim();
	if (!trimmed) return 'dev';
	return trimmed.length > 7 ? trimmed.slice(0, 7) : trimmed;
}

export interface PasswordChangeInput {
	current: string;
	next: string;
	confirm: string;
}

export type PasswordChangeErrorKey =
	| 'settings.account.password.errors.currentRequired'
	| 'settings.account.password.errors.newRequired'
	| 'settings.account.password.errors.tooShort'
	| 'settings.account.password.errors.sameAsCurrent'
	| 'settings.account.password.errors.confirmRequired'
	| 'settings.account.password.errors.mismatch';

export interface PasswordChangeValidation {
	current: PasswordChangeErrorKey | null;
	next: PasswordChangeErrorKey | null;
	confirm: PasswordChangeErrorKey | null;
	valid: boolean;
}

export function validatePasswordChange(input: PasswordChangeInput): PasswordChangeValidation {
	const current = input.current
		? null
		: ('settings.account.password.errors.currentRequired' as const);
	let next: PasswordChangeErrorKey | null = null;
	if (!input.next) next = 'settings.account.password.errors.newRequired';
	else if (input.next.length < 8) next = 'settings.account.password.errors.tooShort';
	else if (input.next === input.current) next = 'settings.account.password.errors.sameAsCurrent';
	let confirm: PasswordChangeErrorKey | null = null;
	if (!input.confirm) confirm = 'settings.account.password.errors.confirmRequired';
	else if (input.confirm !== input.next) confirm = 'settings.account.password.errors.mismatch';
	return {
		current,
		next,
		confirm,
		valid: current === null && next === null && confirm === null
	};
}

export const TOKEN_EXPIRY_OPTIONS = [
	{ value: 'never', days: 0 },
	{ value: '90', days: 90 },
	{ value: '1y', days: 365 }
] as const;
export type TokenExpiryChoice = (typeof TOKEN_EXPIRY_OPTIONS)[number]['value'];

export function expiryDaysForChoice(choice: string): number {
	const found = TOKEN_EXPIRY_OPTIONS.find((option) => option.value === choice);
	return found ? found.days : 0;
}

export function buildTokenCreateRequest(name: string, expiryChoice: string): { name: string; expires_in_days?: number } {
	const trimmed = name.trim();
	const days = expiryDaysForChoice(expiryChoice);
	return {
		name: trimmed,
		...(days > 0 ? { expires_in_days: days } : {})
	};
}

export function tokenMasked(token: Pick<OwnerAPIToken, 'masked'> | null | undefined): string {
	return token?.masked?.trim() || 'drey_pat_••••';
}

export function isTokenExpired(
	token: Pick<OwnerAPIToken, 'expires_at'>,
	now: Date = new Date()
): boolean {
	if (!token.expires_at) return false;
	const expires = Date.parse(token.expires_at);
	if (Number.isNaN(expires)) return false;
	return expires <= now.getTime();
}

export function formatTokenExpiry(
	token: Pick<OwnerAPIToken, 'expires_at'>,
	now: Date = new Date()
): string {
	if (!token.expires_at) return 'never';
	const expires = Date.parse(token.expires_at);
	if (Number.isNaN(expires)) return token.expires_at;
	if (expires <= now.getTime()) return 'expired';
	const days = Math.ceil((expires - now.getTime()) / 86_400_000);
	return `${days}d`;
}

export interface ProviderFormValues {
	id?: string;
	name: string;
	providerType: string;
	baseUrl: string;
	authType?: string;
	authSecret: string;
}

export function nextProviderBaseUrl(
	previousType: string,
	nextType: string,
	currentBaseUrl: string,
	userCustomized: boolean
): string {
	if (userCustomized) return currentBaseUrl;
	const previousDefault = providerDefaultBaseUrl(previousType);
	const trimmed = currentBaseUrl.trim();
	if (trimmed && trimmed !== previousDefault) return currentBaseUrl;
	return providerDefaultBaseUrl(nextType);
}

export function emptyProviderForm(providerType: ProviderType = 'github'): ProviderFormValues {
	return {
		name: '',
		providerType,
		baseUrl: providerDefaultBaseUrl(providerType),
		authType: 'token',
		authSecret: ''
	};
}

export function providerToForm(provider: GitProvider): ProviderFormValues {
	return {
		id: provider.id,
		name: provider.name,
		providerType: isProviderType(provider.provider_type) ? provider.provider_type : 'generic',
		baseUrl: provider.base_url,
		authType: provider.auth_type,
		authSecret: ''
	};
}

export type ProviderFormErrorKey =
	| 'settings.credentials.providers.errors.nameRequired'
	| 'settings.credentials.providers.errors.urlRequired'
	| 'settings.credentials.providers.errors.urlInvalid'
	| 'settings.credentials.providers.errors.secretRequired';

export function validateProviderForm(
	values: ProviderFormValues,
	mode: 'create' | 'edit'
): ProviderFormErrorKey | null {
	if (!values.name.trim()) return 'settings.credentials.providers.errors.nameRequired';
	const url = values.baseUrl.trim();
	if (!url) return 'settings.credentials.providers.errors.urlRequired';
	if (!isValidHttpUrl(url)) return 'settings.credentials.providers.errors.urlInvalid';
	if (mode === 'create' && !values.authSecret.trim()) {
		return 'settings.credentials.providers.errors.secretRequired';
	}
	return null;
}

export function buildProviderCreateRequest(values: ProviderFormValues): CreateGitProviderRequest {
	return {
		name: values.name.trim(),
		provider_type: isProviderType(values.providerType) ? values.providerType : 'generic',
		base_url: values.baseUrl.trim().replace(/\/+$/, ''),
		auth_type: 'token',
		auth_secret: values.authSecret.trim()
	};
}

export function buildProviderUpdateRequest(
	values: ProviderFormValues,
	existing?: Pick<GitProvider, 'auth_type' | 'has_auth_secret'> | null
): UpdateGitProviderRequest {
	const secret = values.authSecret.trim();
	const keepNone = Boolean(existing && existing.auth_type === 'none' && !secret);
	const payload: UpdateGitProviderRequest = {
		name: values.name.trim(),
		provider_type: isProviderType(values.providerType) ? values.providerType : 'generic',
		base_url: values.baseUrl.trim().replace(/\/+$/, ''),
		auth_type: keepNone ? 'none' : 'token'
	};
	if (secret) payload.auth_secret = secret;
	return payload;
}

export function canDeleteProvider(provider: Pick<GitProvider, 'used_by_count'>): boolean {
	return (provider.used_by_count ?? 0) <= 0;
}

export function providerTypeLabelKey(type: string): MessageKey {
	switch (type) {
		case 'github':
			return 'settings.credentials.providers.types.github';
		case 'gitea':
			return 'settings.credentials.providers.types.gitea';
		case 'forgejo':
			return 'settings.credentials.providers.types.forgejo';
		case 'gitlab':
			return 'settings.credentials.providers.types.gitlab';
		default:
			return 'settings.credentials.providers.types.generic';
	}
}

export type SopsKeyValidationCode = 'empty' | 'prefix' | 'multiline' | 'control' | 'tooLong';

export type SopsKeyValidation =
	| { ok: true; value: string }
	| { ok: false; code: SopsKeyValidationCode };

export function validateSopsAgeKey(raw: string): SopsKeyValidation {
	const trimmed = (raw ?? '').trim();
	if (!trimmed) return { ok: false, code: 'empty' };
	if (trimmed.length > 4096) return { ok: false, code: 'tooLong' };
	if (!trimmed.startsWith('AGE-SECRET-KEY-1')) return { ok: false, code: 'prefix' };
	if (/[\s]/.test(trimmed)) return { ok: false, code: 'multiline' };
	if (/[\u0000-\u001f\u007f]/.test(trimmed)) return { ok: false, code: 'control' };
	return { ok: true, value: trimmed };
}

export function describeSettingsError(error: unknown): string {
	if (typeof error === 'string' && error.trim()) return error;
	if (error instanceof Error && error.message.trim()) return error.message;
	if (error && typeof error === 'object') {
		const problem = error as { detail?: unknown; title?: unknown; status?: unknown };
		if (typeof problem.detail === 'string' && problem.detail.trim()) return problem.detail;
		if (typeof problem.title === 'string' && problem.title.trim()) return problem.title;
		if (typeof problem.status === 'number' && problem.status === 409) {
			return 'This change conflicts with the current server configuration.';
		}
	}
	return 'The request failed. Check the connection and try again.';
}

export interface NotificationDraftSnapshot {
	enabled: boolean;
	url: string;
}

export interface NotificationSaveRequest {
	draft: NotificationDraftSnapshot;
	secretAction: NotificationSecretAction;
}

/** Keeps user edits made while a PUT is in flight instead of overwriting them. */
export function mergeNotificationDraft(
	current: NotificationDraftSnapshot,
	submitted: NotificationDraftSnapshot,
	updated: NotificationDraftSnapshot
): NotificationDraftSnapshot {
	return {
		enabled: current.enabled === submitted.enabled ? updated.enabled : current.enabled,
		url: current.url === submitted.url ? updated.url : current.url
	};
}

export type NotificationSaveSender = (
	request: NotificationSaveRequest
) => Promise<NotificationSettings>;

/**
 * Serializes notification webhook saves. Preserve-secret saves requested while
 * another save is running mark a pending follow-up so blur/change events are
 * flushed with the latest draft instead of being dropped.
 */
export class NotificationSaveCoordinator {
	private active: Promise<boolean> | null = null;
	private pendingPreserve = false;
	private lastPersisted: NotificationDraftSnapshot | null = null;
	private generation = 0;
	private onBusyChange?: (busy: boolean) => void;

	constructor(onBusyChange?: (busy: boolean) => void) {
		this.onBusyChange = onBusyChange;
	}

	reset(): void {
		this.generation += 1;
		this.active = null;
		this.pendingPreserve = false;
		this.lastPersisted = null;
		this.onBusyChange?.(false);
	}

	setPersisted(draft: NotificationDraftSnapshot): void {
		this.lastPersisted = { ...draft };
	}

	get busy(): boolean {
		return this.active !== null;
	}

	isDraftPersisted(draft: NotificationDraftSnapshot): boolean {
		if (!this.lastPersisted) return false;
		return (
			this.lastPersisted.enabled === draft.enabled &&
			this.lastPersisted.url === draft.url.trim()
		);
	}

	async save(
		getDraft: () => NotificationDraftSnapshot,
		onUpdate: (updated: NotificationSettings, nextDraft: NotificationDraftSnapshot) => void,
		send: NotificationSaveSender,
		secretAction: NotificationSecretAction = { type: 'preserve' }
	): Promise<boolean> {
		if (this.active) {
			if (secretAction.type === 'preserve') {
				this.pendingPreserve = true;
				return this.active;
			}
			await this.active;
		}
		const generation = this.generation;
		this.onBusyChange?.(true);
		let run: Promise<boolean>;
		run = this.runLoop(generation, getDraft, onUpdate, send, secretAction);
		this.active = run;
		try {
			return await run;
		} finally {
			if (this.active === run) {
				this.active = null;
				this.onBusyChange?.(false);
			}
		}
	}

	private async runLoop(
		generation: number,
		getDraft: () => NotificationDraftSnapshot,
		onUpdate: (updated: NotificationSettings, nextDraft: NotificationDraftSnapshot) => void,
		send: NotificationSaveSender,
		initialAction: NotificationSecretAction
	): Promise<boolean> {
		let action: NotificationSecretAction = initialAction;
		let first = true;
		try {
			while (first || this.pendingPreserve) {
				if (generation !== this.generation) return false;
				first = false;
				this.pendingPreserve = false;
				const submitted = getDraft();
				const currentAction = action;
				action = { type: 'preserve' };
				const updated = await send({
					draft: { enabled: submitted.enabled, url: submitted.url.trim() },
					secretAction: currentAction
				});
				if (generation !== this.generation) return false;
				const latest = getDraft();
				const nextDraft = mergeNotificationDraft(latest, submitted, {
					enabled: updated.enabled,
					url: updated.url
				});
				this.lastPersisted = { enabled: updated.enabled, url: updated.url };
				onUpdate(updated, nextDraft);
			}
			return true;
		} catch (error) {
			this.pendingPreserve = false;
			throw error;
		}
	}
}
