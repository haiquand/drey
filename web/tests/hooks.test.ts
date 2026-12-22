import { describe, expect, it, vi } from 'vitest';
import hookFormSource from '../src/routes/hooks/HookFormDialog.svelte?raw';
import hooksPageSource from '../src/routes/hooks/+page.svelte?raw';
import hooksClientSource from '../src/lib/hooks/client.ts?raw';
import {
	buildCreateHookPayload,
	buildHookConfig,
	buildTransientHookTestPayload,
	buildUpdateHookPayload,
	canTestHook,
	createHook,
	createHooksState,
	deleteHook,
	emptyHookForm,
	hookMethod,
	hookToForm,
	hookURL,
	loadHooks,
	parseHeaderLines,
	testHook,
	testHookConfig,
	updateHook,
	type Hook,
	type HookApi
} from '../src/lib/hooks/flow';

const CREATED_AT = '2026-01-02T03:04:05Z';

function hook(overrides: Partial<Hook> = {}): Hook {
	return {
		id: 'hook-1',
		name: 'notify',
		type: 'http',
		config: {
			method: 'POST',
			url: 'https://hooks.example/notify',
			headers: { 'X-Env': 'prod' },
			body_template: '{"status":"{{status}}"}',
			secret_header: 'Authorization',
			secret_prefix: 'Bearer '
		},
		has_secret: true,
		enabled: true,
		managed_by: 'ui',
		created_at: CREATED_AT,
		updated_at: CREATED_AT,
		...overrides
	};
}

function createFakeApi(initial: Hook[] = [hook()]): HookApi {
	let counter = initial.length;
	const hooks = initial.map((item) => ({ ...item }));
	return {
		listHooks: vi.fn(async () => hooks.map((item) => ({ ...item }))),
		createHook: vi.fn(async (input) => {
			const created = hook({
				id: `created-${++counter}`,
				name: input.name,
				type: input.type,
				config: input.config,
				has_secret: Boolean(input.secret),
				enabled: input.enabled ?? true
			});
			hooks.push(created);
			return created;
		}),
		updateHook: vi.fn(async (id, input) => {
			const updated = hook({
				id,
				name: input.name ?? 'notify',
				type: input.type ?? 'http',
				config: input.config ?? {},
				enabled: input.enabled ?? true
			});
			const index = hooks.findIndex((item) => item.id === id);
			if (index >= 0) hooks[index] = updated;
			return updated;
		}),
		deleteHook: vi.fn(async (id) => {
			const index = hooks.findIndex((item) => item.id === id);
			if (index >= 0) hooks.splice(index, 1);
		}),
		testHook: vi.fn(async () => ({ status_code: 204, duration_ms: 42 })),
		testHookConfig: vi.fn(async () => ({ status_code: 204, duration_ms: 42 }))
	};
}

describe('hook form UX source contracts', () => {
	it('uses aligned placeholders and puts Test next to Save', () => {
		expect(hookFormSource).toContain('{{job_name}}');
		expect(hookFormSource).toContain('{{run_id}}');
		expect(hookFormSource).toContain('{{status}}');
		expect(hookFormSource).toContain('{{error_msg}}');
		expect(hookFormSource).toContain('Test hook');
		expect(hookFormSource).not.toContain('{{.Status}}');
	});

	it('enables the Test button in create mode with the transient form values', () => {
		expect(hookFormSource).toContain("mode === 'create' ? url.trim() !== '' : Boolean(hook)");
		expect(hookFormSource).toContain('onTest?.(formValues())');
		expect(hookFormSource).not.toContain('disabled={saving || testing || !hook}');
		expect(hookFormSource).toContain('not saved');
		expect(hooksPageSource).toContain('testHookConfig');
		expect(hooksClientSource).toContain('/api/v1/hooks/test');
	});

	it('clears transient secrets when closing or submitting and marks required labels', () => {
		expect(hookFormSource).toContain("secret = ''");
		expect(hookFormSource).toContain('text-rose-500');
		expect(hookFormSource).not.toContain('localStorage');
	});

	it('renders inline test success feedback inside the dialog', () => {
		expect(hooksPageSource).toContain('testResult={hooksState.testResult}');
		expect(hookFormSource).toContain('testResult');
		expect(hookFormSource).toContain('Hook test succeeded');
		expect(hookFormSource).toContain('testResult.statusCode');
		expect(hookFormSource).toContain('testResult.durationMs');
	});
});

describe('hook form defaults', () => {
	it('prefills JSON Content-Type for new hooks', () => {
		expect(emptyHookForm().headers).toBe('Content-Type: application/json');
		expect(emptyHookForm().secret).toBe('');
	});
});

describe('hook config validation', () => {
	it('parses "Name: value" header lines and rejects malformed input', () => {
		expect(parseHeaderLines('X-Env: prod\nAuthorization: Bearer abc')).toEqual({
			ok: true,
			headers: { 'X-Env': 'prod', Authorization: 'Bearer abc' }
		});
		expect(parseHeaderLines('')).toEqual({ ok: true, headers: {} });
		expect(parseHeaderLines('missing-colon')).toEqual({
			ok: false,
			error: expect.stringContaining('Name: value')
		});
		expect(parseHeaderLines(': empty-name')).toEqual({
			ok: false,
			error: expect.stringContaining('Name: value')
		});
		expect(parseHeaderLines('Bad Header: value')).toEqual({
			ok: false,
			error: expect.stringContaining('invalid header name')
		});
		expect(parseHeaderLines('X-Test: a\nx-test: b')).toEqual({
			ok: false,
			error: expect.stringContaining('Duplicate')
		});
		expect(parseHeaderLines('X-Test: a\u0000b')).toEqual({
			ok: false,
			error: expect.stringContaining('control characters')
		});
	});

	it('builds a normalized config with method, headers and body template', () => {
		const built = buildHookConfig({
			...emptyHookForm(),
			name: 'notify',
			method: 'PUT',
			url: ' https://hooks.example/notify ',
			headers: 'X-Env: prod',
			bodyTemplate: '{"status":"{{status}}"}',
			secretHeader: 'X-Signature',
			secretPrefix: 'sha256='
		});
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.payload).toEqual({
			method: 'PUT',
			url: 'https://hooks.example/notify',
			headers: { 'X-Env': 'prod' },
			body_template: '{"status":"{{status}}"}',
			secret_header: 'X-Signature',
			secret_prefix: 'sha256='
		});
	});

	it('rejects missing names, bad URLs, credentials and unsupported methods', () => {
		const base = { ...emptyHookForm(), name: 'hook', url: 'https://hooks.example/x' };
		expect(buildHookConfig({ ...base, name: '  ' }).ok).toBe(false);
		expect(buildHookConfig({ ...base, url: '' }).ok).toBe(false);
		expect(buildHookConfig({ ...base, url: 'ftp://hooks.example/x' }).ok).toBe(false);
		expect(buildHookConfig({ ...base, url: 'https://user:pass@hooks.example/x' }).ok).toBe(false);
		expect(buildHookConfig({ ...base, url: 'not a url' }).ok).toBe(false);
		expect(
			buildHookConfig({ ...base, method: 'DELETE' as 'GET' }).ok
		).toBe(false);
		expect(buildHookConfig({ ...base, secretHeader: 'Bad Header' }).ok).toBe(false);
	});
});

describe('transient hook test payloads and dispatch', () => {
	it('builds flat stateless test payloads without requiring a hook name', () => {
		const built = buildTransientHookTestPayload({
			...emptyHookForm(),
			name: '',
			method: 'PUT',
			url: ' https://hooks.example/notify ',
			headers: 'X-Env: prod\nContent-Type: application/json',
			bodyTemplate: '{"status":"{{status}}"}',
			secret: 'transient-secret',
			secretHeader: 'X-Signature',
			secretPrefix: 'sha256='
		});
		expect(built.ok).toBe(true);
		if (!built.ok) return;
		expect(built.payload).toEqual({
			url: 'https://hooks.example/notify',
			method: 'PUT',
			headers: { 'X-Env': 'prod', 'Content-Type': 'application/json' },
			body_template: '{"status":"{{status}}"}',
			secret: 'transient-secret',
			secret_header: 'X-Signature',
			secret_prefix: 'sha256='
		});
	});

	it('omits a blank transient secret and validates URL/header fields', () => {
		const base = { ...emptyHookForm(), name: '', url: 'https://hooks.example/notify' };
		const blank = buildTransientHookTestPayload({ ...base, secret: '' });
		expect(blank.ok).toBe(true);
		if (!blank.ok) return;
		expect(blank.payload).not.toHaveProperty('secret');
		expect(buildTransientHookTestPayload({ ...base, url: 'ftp://hooks.example/x' }).ok).toBe(false);
		expect(buildTransientHookTestPayload({ ...base, headers: 'Bad Header: value' }).ok).toBe(false);
	});

	it('dispatches transient tests through the stateless API without storing the secret', async () => {
		const storage = {
			getItem: vi.fn(),
			setItem: vi.fn(),
			removeItem: vi.fn(),
			clear: vi.fn(),
			key: vi.fn(),
			length: 0
		} as unknown as Storage;
		vi.stubGlobal('localStorage', storage);
		try {
			const state = createHooksState();
			const api = createFakeApi();
			const ok = await testHookConfig(state, api, {
				...emptyHookForm(),
				name: 'draft-hook',
				url: 'https://hooks.example/notify',
				secret: 'do-not-persist-transient-secret'
			});
			expect(ok).toBe(true);
			expect(api.testHookConfig).toHaveBeenCalledWith(
				expect.objectContaining({
					url: 'https://hooks.example/notify',
					secret: 'do-not-persist-transient-secret'
				})
			);
			expect(state.testResult).toEqual({
				hookId: 'transient',
				statusCode: 204,
				durationMs: 42,
				label: 'draft-hook'
			});
			expect(state.testingId).toBeNull();
			expect(JSON.stringify(state)).not.toContain('do-not-persist-transient-secret');
			expect(storage.setItem).not.toHaveBeenCalled();

			vi.mocked(api.testHookConfig!).mockRejectedValueOnce(new Error('hook returned a non-2xx status'));
			expect(
				await testHookConfig(state, api, {
					...emptyHookForm(),
					url: 'https://hooks.example/notify'
				})
			).toBe(false);
			expect(state.testingId).toBeNull();
			expect(state.error).toBe('hook returned a non-2xx status');
		} finally {
			vi.unstubAllGlobals();
		}
	});
});

describe('hook payloads and secret hygiene', () => {
	it('includes a typed secret once and keeps blank secrets out of the payload', () => {
		const base = {
			...emptyHookForm(),
			name: 'notify',
			url: 'https://hooks.example/notify'
		};
		const created = buildCreateHookPayload({ ...base, secret: 'super-secret' });
		expect(created.ok).toBe(true);
		if (!created.ok) return;
		expect(created.payload.secret).toBe('super-secret');

		const noSecret = buildCreateHookPayload({ ...base, secret: '' });
		expect(noSecret.ok).toBe(true);
		if (!noSecret.ok) return;
		expect(noSecret.payload).not.toHaveProperty('secret');

		const updated = buildUpdateHookPayload({ ...base, secret: '' });
		expect(updated.ok).toBe(true);
		if (!updated.ok) return;
		expect(updated.payload).not.toHaveProperty('secret');
	});

	it('never prefills or persists a stored secret in form values', () => {
		const source = hook({
			config: {
				method: 'GET',
				url: 'https://hooks.example/notify',
				secret: 'should-be-ignored'
			}
		});
		const form = hookToForm(source);
		expect(form.secret).toBe('');
		expect(JSON.stringify(form)).not.toContain('should-be-ignored');
		expect(form.method).toBe('GET');
		expect(form.headers).toBe('');
		expect(form.secretHeader).toBe('');
		expect(form.enabled).toBe(true);
	});

	it('defaults a missing method to POST and exposes list helpers', () => {
		const source = hook({ config: { url: 'https://hooks.example/x' } });
		expect(hookToForm(source).method).toBe('POST');
		expect(hookMethod(source)).toBe('POST');
		expect(hookURL(source)).toBe('https://hooks.example/x');
		expect(canTestHook(source)).toBe(true);
		expect(canTestHook(hook({ enabled: false }))).toBe(false);
	});
});

describe('hook state actions', () => {
	it('loads and sorts hooks', async () => {
		const state = createHooksState();
		const api = createFakeApi([
			hook({ id: 'b', name: 'zeta' }),
			hook({ id: 'a', name: 'alpha' })
		]);
		await loadHooks(state, api);
		expect(state.loading).toBe(false);
		expect(state.hooks.map((item) => item.name)).toEqual(['alpha', 'zeta']);
	});

	it('creates a hook without retaining the secret in state', async () => {
		const state = createHooksState();
		const api = createFakeApi([]);
		const created = await createHook(state, api, {
			...emptyHookForm(),
			name: 'notify',
			url: 'https://hooks.example/notify',
			secret: 'do-not-store'
		});
		expect(created).not.toBeNull();
		expect(state.mutating).toBe(false);
		expect(JSON.stringify(state)).not.toContain('do-not-store');
	});

	it('updates without sending a blank secret and deletes hooks', async () => {
		const state = createHooksState();
		const api = createFakeApi();
		await loadHooks(state, api);

		const updated = await updateHook(state, api, 'hook-1', hookToForm(state.hooks[0]));
		expect(updated).not.toBeNull();
		const updateCall = vi.mocked(api.updateHook).mock.calls[0];
		expect(updateCall[1]).not.toHaveProperty('secret');
		expect(state.mutating).toBe(false);

		expect(await deleteHook(state, api, 'hook-1')).toBe(true);
		expect(state.hooks).toHaveLength(0);
	});

	it('tests a hook and surfaces status and duration', async () => {
		const state = createHooksState();
		const api = createFakeApi();
		await loadHooks(state, api);

		expect(await testHook(state, api, 'hook-1')).toBe(true);
		expect(state.testResult).toEqual({ hookId: 'hook-1', statusCode: 204, durationMs: 42 });
		expect(state.notice).toContain('HTTP 204');
		expect(state.testingId).toBeNull();

		api.testHook = vi.fn(async () => {
			throw new Error('hook returned a non-2xx status');
		});
		expect(await testHook(state, api, 'hook-1')).toBe(false);
		expect(state.testingId).toBeNull();
		expect(state.error).toBe('hook returned a non-2xx status');
	});

	it('keeps loading and mutating flags unwound after failures', async () => {
		const state = createHooksState();
		const api = createFakeApi();
		api.listHooks = vi.fn(async () => {
			throw new Error('offline');
		});
		await loadHooks(state, api);
		expect(state.loading).toBe(false);
		expect(state.error).toBe('offline');

		api.createHook = vi.fn(async () => {
			throw new Error('invalid config');
		});
		expect(
			await createHook(state, api, {
				...emptyHookForm(),
				name: 'notify',
				url: 'https://hooks.example/x'
			})
		).toBeNull();
		expect(state.mutating).toBe(false);
		expect(state.error).toBe('invalid config');
	});
});
