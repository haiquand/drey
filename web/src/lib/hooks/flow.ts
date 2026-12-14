import type { components } from '$lib/api/schema';

export type Hook = components['schemas']['HookResponse'];
export type HookTestResult = components['schemas']['HookTestResponse'];
export type TransientHookTestRequest = components['schemas']['TransientHookTestRequest'];
export type CreateHookRequest = components['schemas']['CreateHookRequest'];
export type UpdateHookRequest = components['schemas']['UpdateHookRequest'];

export type HookMethod = 'GET' | 'POST' | 'PUT';

export const HOOK_METHODS: HookMethod[] = ['GET', 'POST', 'PUT'];

const HEADER_NAME = /^[A-Za-z0-9!#$%&'*+.^_`|~-]+$/;
const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;
const MAX_BODY_TEMPLATE = 64 * 1024;

export interface HookFormValues {
	name: string;
	type: string;
	method: HookMethod;
	url: string;
	/** "Header: value" lines, one per header. */
	headers: string;
	bodyTemplate: string;
	/** Write-only: always empty when an existing hook is loaded. */
	secret: string;
	secretHeader: string;
	secretPrefix: string;
	enabled: boolean;
}

export interface HookConfig {
	method?: string;
	url: string;
	headers?: Record<string, string>;
	body_template?: string;
	secret_header?: string;
	secret_prefix?: string;
}

export type HookPayloadResult<T> = { ok: true; payload: T } | { ok: false; error: string };

export type HookApi = {
	listHooks(): Promise<Hook[]>;
	createHook(input: CreateHookRequest): Promise<Hook>;
	updateHook(id: string, input: UpdateHookRequest): Promise<Hook>;
	deleteHook(id: string): Promise<void>;
	testHook(id: string): Promise<HookTestResult>;
	testHookConfig?(input: TransientHookTestRequest): Promise<HookTestResult>;
};

export interface HookTestState {
	hookId: string;
	statusCode: number;
	durationMs: number;
	/** Human label for an unsaved draft test (no stored hook id exists). */
	label?: string;
}

export interface HooksState {
	loading: boolean;
	error: string | null;
	hooks: Hook[];
	mutating: boolean;
	testingId: string | null;
	testResult: HookTestState | null;
	notice: string | null;
}

export function createHooksState(): HooksState {
	return {
		loading: false,
		error: null,
		hooks: [],
		mutating: false,
		testingId: null,
		testResult: null,
		notice: null
	};
}

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	return 'The request failed. Check the connection and try again.';
}

export function emptyHookForm(): HookFormValues {
	return {
		name: '',
		type: 'http',
		method: 'POST',
		url: '',
		headers: 'Content-Type: application/json',
		bodyTemplate: '',
		secret: '',
		secretHeader: '',
		secretPrefix: '',
		enabled: true
	};
}

function configString(config: Record<string, unknown>, key: string): string {
	const value = config[key];
	return typeof value === 'string' ? value : '';
}

function headerLines(headers: Record<string, string> | undefined): string {
	if (!headers) return '';
	return Object.entries(headers)
		.map(([name, value]) => `${name}: ${value}`)
		.join('\n');
}

/**
 * Maps a stored hook into form values. The secret is deliberately always blank:
 * the API never returns it, and an empty field means "keep the existing one".
 */
export function hookToForm(hook: Hook): HookFormValues {
	const config = (hook.config ?? {}) as Record<string, unknown>;
	const headers =
		config.headers && typeof config.headers === 'object'
			? (config.headers as Record<string, string>)
			: undefined;
	const method = (configString(config, 'method') || 'POST').toUpperCase();
	return {
		name: hook.name,
		type: hook.type || 'http',
		method: HOOK_METHODS.includes(method as HookMethod) ? (method as HookMethod) : 'POST',
		url: configString(config, 'url'),
		headers: headerLines(headers),
		bodyTemplate: configString(config, 'body_template'),
		secret: '',
		secretHeader: configString(config, 'secret_header'),
		secretPrefix: configString(config, 'secret_prefix'),
		enabled: hook.enabled
	};
}

export type HeaderParse =
	| { ok: true; headers: Record<string, string> }
	| { ok: false; error: string };

export function parseHeaderLines(raw: string): HeaderParse {
	const headers: Record<string, string> = {};
	const seen = new Set<string>();
	for (const [index, line] of raw.split('\n').entries()) {
		const trimmed = line.trim();
		if (!trimmed) continue;
		const separator = trimmed.indexOf(':');
		if (separator <= 0) {
			return { ok: false, error: `Header line ${index + 1} must look like "Name: value".` };
		}
		const name = trimmed.slice(0, separator).trim();
		const value = trimmed.slice(separator + 1).trim();
		if (!HEADER_NAME.test(name)) {
			return { ok: false, error: `Header line ${index + 1} has an invalid header name.` };
		}
		if (CONTROL_CHARS.test(value)) {
			return { ok: false, error: `Header "${name}" contains control characters.` };
		}
		const key = name.toLowerCase();
		if (seen.has(key)) return { ok: false, error: `Duplicate header "${name}".` };
		seen.add(key);
		headers[name] = value;
	}
	return { ok: true, headers };
}

function validateConfigFields(form: HookFormValues): string | null {
	if (!HOOK_METHODS.includes(form.method)) return 'Method must be GET, POST or PUT.';
	const url = form.url.trim();
	if (!url) return 'URL is required.';
	let parsed: URL;
	try {
		parsed = new URL(url);
	} catch {
		return 'URL must be a valid absolute http:// or https:// URL.';
	}
	if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
		return 'URL must use http:// or https://.';
	}
	if (parsed.username || parsed.password) return 'URL must not embed credentials.';
	const secretHeader = form.secretHeader.trim();
	if (secretHeader && !HEADER_NAME.test(secretHeader)) {
		return 'Secret header must be a valid HTTP header name.';
	}
	if (CONTROL_CHARS.test(form.secretPrefix)) {
		return 'Secret prefix contains control characters.';
	}
	if (form.bodyTemplate.length > MAX_BODY_TEMPLATE) {
		return 'Body template is larger than the 64 KiB limit.';
	}
	return null;
}

function validateBase(form: HookFormValues): string | null {
	const name = form.name.trim();
	if (!name) return 'Hook name is required.';
	if (CONTROL_CHARS.test(name)) return 'Hook name contains control characters.';
	if (form.type.trim() !== '' && form.type.trim() !== 'http') return 'Only the generic HTTP hook type is supported.';
	return validateConfigFields(form);
}

function buildConfigPayload(form: HookFormValues): HookPayloadResult<HookConfig> {
	const configError = validateConfigFields(form);
	if (configError) return { ok: false, error: configError };
	const parsedHeaders = parseHeaderLines(form.headers);
	if (!parsedHeaders.ok) return parsedHeaders;

	const config: HookConfig = { method: form.method, url: form.url.trim() };
	if (Object.keys(parsedHeaders.headers).length > 0) config.headers = parsedHeaders.headers;
	if (form.bodyTemplate.trim() !== '') config.body_template = form.bodyTemplate;
	const secretHeader = form.secretHeader.trim();
	const secretPrefix = form.secretPrefix;
	if (secretHeader) config.secret_header = secretHeader;
	if (secretPrefix) config.secret_prefix = secretPrefix;
	return { ok: true, payload: config };
}

export function buildHookConfig(form: HookFormValues): HookPayloadResult<HookConfig> {
	const baseError = validateBase(form);
	if (baseError) return { ok: false, error: baseError };
	return buildConfigPayload(form);
}

/** Builds the flat transient payload for POST /api/v1/hooks/test (not persisted). */
export function buildTransientHookTestPayload(
	form: HookFormValues
): HookPayloadResult<TransientHookTestRequest> {
	const built = buildConfigPayload(form);
	if (!built.ok) return built;
	const payload: TransientHookTestRequest = {
		url: built.payload.url,
		method: built.payload.method
	};
	if (built.payload.headers) payload.headers = built.payload.headers;
	if (built.payload.body_template !== undefined) payload.body_template = built.payload.body_template;
	if (built.payload.secret_header) payload.secret_header = built.payload.secret_header;
	if (built.payload.secret_prefix) payload.secret_prefix = built.payload.secret_prefix;
	if (form.secret !== '') payload.secret = form.secret;
	return { ok: true, payload };
}

export function buildCreateHookPayload(
	form: HookFormValues
): HookPayloadResult<CreateHookRequest> {
	const built = buildHookConfig(form);
	if (!built.ok) return built;
	const payload: CreateHookRequest = {
		name: form.name.trim(),
		type: 'http',
		config: { ...built.payload },
		enabled: form.enabled
	};
	// An empty secret input on create means "no shared secret configured".
	if (form.secret !== '') payload.secret = form.secret;
	return { ok: true, payload };
}

export function buildUpdateHookPayload(
	form: HookFormValues
): HookPayloadResult<UpdateHookRequest> {
	const built = buildHookConfig(form);
	if (!built.ok) return built;
	const payload: UpdateHookRequest = {
		name: form.name.trim(),
		type: 'http',
		config: { ...built.payload },
		enabled: form.enabled
	};
	// Blank secret = keep the currently stored secret untouched.
	if (form.secret !== '') payload.secret = form.secret;
	return { ok: true, payload };
}

export function hookMethod(hook: Hook): string {
	const method = (hook.config as Record<string, unknown> | undefined)?.method;
	return typeof method === 'string' && method.trim() !== '' ? method.toUpperCase() : 'POST';
}

export function hookURL(hook: Hook): string {
	const url = (hook.config as Record<string, unknown> | undefined)?.url;
	return typeof url === 'string' ? url : '';
}

export function canTestHook(hook: Hook): boolean {
	return hook.enabled;
}

function sortHooks(hooks: Hook[]): Hook[] {
	return [...hooks].sort((left, right) => left.name.localeCompare(right.name));
}

export async function loadHooks(state: HooksState, api: HookApi): Promise<void> {
	state.loading = true;
	state.error = null;
	try {
		state.hooks = sortHooks(await api.listHooks());
	} catch (error) {
		state.error = describeError(error);
	} finally {
		state.loading = false;
	}
}

export async function createHook(
	state: HooksState,
	api: HookApi,
	form: HookFormValues
): Promise<Hook | null> {
	const built = buildCreateHookPayload(form);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const created = await api.createHook(built.payload);
		state.hooks = sortHooks([...state.hooks, created]);
		state.notice = `Hook ${created.name} created.`;
		return created;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function updateHook(
	state: HooksState,
	api: HookApi,
	id: string,
	form: HookFormValues
): Promise<Hook | null> {
	const built = buildUpdateHookPayload(form);
	if (!built.ok) {
		state.error = built.error;
		return null;
	}
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		const updated = await api.updateHook(id, built.payload);
		state.hooks = sortHooks(state.hooks.map((hook) => (hook.id === id ? updated : hook)));
		state.notice = `Hook ${updated.name} updated.`;
		return updated;
	} catch (error) {
		state.error = describeError(error);
		return null;
	} finally {
		state.mutating = false;
	}
}

export async function deleteHook(state: HooksState, api: HookApi, id: string): Promise<boolean> {
	state.mutating = true;
	state.error = null;
	state.notice = null;
	try {
		await api.deleteHook(id);
		state.hooks = state.hooks.filter((hook) => hook.id !== id);
		if (state.testResult?.hookId === id) state.testResult = null;
		state.notice = 'Hook deleted.';
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.mutating = false;
	}
}

export async function testHook(state: HooksState, api: HookApi, id: string): Promise<boolean> {
	state.testingId = id;
	state.error = null;
	state.notice = null;
	state.testResult = null;
	try {
		const result = await api.testHook(id);
		state.testResult = {
			hookId: id,
			statusCode: result.status_code,
			durationMs: result.duration_ms
		};
		state.notice = `Hook test succeeded with HTTP ${result.status_code} in ${result.duration_ms} ms.`;
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.testingId = null;
	}
}

export async function testHookConfig(
	state: HooksState,
	api: HookApi,
	form: HookFormValues
): Promise<boolean> {
	const built = buildTransientHookTestPayload(form);
	if (!built.ok) {
		state.error = built.error;
		return false;
	}
	if (!api.testHookConfig) {
		state.error = 'Hook test is not configured.';
		return false;
	}
	state.testingId = 'transient';
	state.error = null;
	state.notice = null;
	state.testResult = null;
	try {
		const result = await api.testHookConfig(built.payload);
		const label = form.name.trim() || form.url.trim() || 'Hook draft';
		state.testResult = {
			hookId: 'transient',
			statusCode: result.status_code,
			durationMs: result.duration_ms,
			label
		};
		state.notice = `Hook test succeeded with HTTP ${result.status_code} in ${result.duration_ms} ms.`;
		return true;
	} catch (error) {
		state.error = describeError(error);
		return false;
	} finally {
		state.testingId = null;
	}
}
