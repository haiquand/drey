import { beforeEach, describe, expect, it, vi } from 'vitest';
import hookYamlDialogSource from '../src/routes/hooks/HookYamlDialog.svelte?raw';
import repositoriesPageSource from '../src/routes/repositories/+page.svelte?raw';
import sourcesPageSource from '../src/routes/sources/+page.svelte?raw';
import backupsPageSource from '../src/routes/backups/+page.svelte?raw';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import hooksPageSource from '../src/routes/hooks/+page.svelte?raw';
import { createLatestRequestGuard } from '../src/lib/async/latest-request';
import {
	HOOK_YAML_META,
	applyDeclarativeYaml,
	bundleYamlTemplate,
	confirmationsSatisfied,
	createHookYamlDocumentState,
	describeApply,
	describeError,
	describePlan,
	extractRepositoryNamesFromYaml,
	extractRequiredRepoNamesFromMessage,
	formatHookYaml,
	hookSecretNotice,
	hookYamlTemplate,
	importHookYamlDocument,
	loadHookYamlDocument,
	missingConfirmationRepoNames,
	parseNonEmptyDirectoryWarning,
	planDeclarativeYaml,
	planRequiresConfirmation,
	requiredRepoNamesFromPlan,
	updateHookYamlDocument,
	warningFromPlan,
	type HookYamlApi,
	type YamlApplyResponse,
	type YamlPlanResponse
} from '../src/lib/yaml/flow';

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

function plan(overrides: Partial<YamlPlanResponse> = {}): YamlPlanResponse {
	return {
		creates: [{ kind: 'repositories', name: 'repo-one' }],
		updates: [],
		warnings: [],
		requires_confirmation: false,
		requires_confirmation_repos: [],
		...overrides
	};
}

function applyResponse(overrides: Partial<YamlApplyResponse> = {}): YamlApplyResponse {
	return {
		created: [{ kind: 'repositories', name: 'repo-one' }],
		updated: [],
		warnings: [],
		...overrides
	};
}

function createFakeYamlApi(overrides: Partial<HookYamlApi> = {}): HookYamlApi {
	return {
		getHookYaml: vi.fn(async (id: string) => `kind: hooks\nid: ${id}\n`),
		importHookYaml: vi.fn(async () => undefined),
		updateHookYaml: vi.fn(async () => undefined),
		formatYaml: vi.fn(async (yaml: string) => yaml.trimEnd() + '\n'),
		planYaml: vi.fn(async () => plan()),
		applyYaml: vi.fn(async () => applyResponse()),
		getAllowInitNonemptyDir: vi.fn(async () => true),
		...overrides
	};
}

const HOOK_YAML = `version: 1
name: notify
enabled: true
http:
  url: https://hooks.example/notify
  method: POST
`;

const REPO_YAML = `version: 1
name: non-empty
type: local
location: /srv/restic/non-empty
password: secret
`;

describe('entity YAML templates, hints and parsing helpers', () => {
	it('builds hooks-only entity and multi-entity bundle templates', () => {
		expect(HOOK_YAML_META).toMatchObject({
			label: 'hook',
			title: 'Hook'
		});
		expect('kind' in HOOK_YAML_META).toBe(false);
		expect('plural' in HOOK_YAML_META).toBe(false);
		const hookTemplate = hookYamlTemplate();
		expect(hookTemplate).toContain('version: 1');
		expect(hookTemplate).toContain('name: notify');
		expect(hookTemplate).toContain('http:');
		const bundle = bundleYamlTemplate();
		for (const section of ['repositories:', 'sources:', 'backups:', 'hooks:']) {
			expect(bundle).toContain(section);
		}
	});

	it('warns that omitted hook secrets are preserved on edit', () => {
		expect(hookSecretNotice()).toContain('secret');
		expect(hookSecretNotice()).toContain('sealed hook secret');
	});

	it('extracts repository names from single-entity and bundle YAML', () => {
		expect(extractRepositoryNamesFromYaml(REPO_YAML)).toEqual(['non-empty']);
		expect(
			extractRepositoryNamesFromYaml(`version: 1
repositories:
  - name: alpha
    type: local
    location: /srv/alpha
  - name: "beta"
    type: local
    location: /srv/beta
sources:
  - name: documents
    paths:
      - /data
`)
		).toEqual(['alpha', 'beta']);
		expect(extractRepositoryNamesFromYaml('version: 1\nsources:\n  - name: documents\n')).toEqual([]);
	});

	it('parses non-empty directory warnings from errors and YAML fallbacks', () => {
		const blocked = parseNonEmptyDirectoryWarning(
			new Error(
				'non-empty directory is not a restic repository; enable DREY_ALLOW_INIT_NONEMPTY_DIR to allow initialization'
			),
			REPO_YAML
		);
		expect(blocked).not.toBeNull();
		expect(blocked?.repoNames).toEqual(['non-empty']);
		expect(blocked?.requiresConfirmation).toBe(true);

		const confirmation = parseNonEmptyDirectoryWarning(
			new Error(
				'warning: non-empty directory is not a restic repository; enable DREY_ALLOW_INIT_NONEMPTY_DIR to allow initialization; requires_confirmation=true: confirm_repo_name must match repository name "confirmed"'
			),
			''
		);
		expect(confirmation?.repoNames).toEqual(['confirmed']);

		expect(parseNonEmptyDirectoryWarning(new Error('invalid YAML: missing name'), REPO_YAML)).toBeNull();
		expect(
			parseNonEmptyDirectoryWarning(
				new Error('invalid entity YAML: unknown field "confirm_repo_name"'),
				REPO_YAML
			)
		).toBeNull();
		expect(extractRequiredRepoNamesFromMessage('confirm_repo_name must match repository name prod')).toEqual([
			'prod'
		]);
	});

	it('derives plan warnings and required confirmation names', () => {
		const response = plan({
			warnings: [
				{
					kind: 'non_empty_directory',
					entity: 'repositories',
					name: 'confirmed',
					message: 'non-empty directory is not a restic repository',
					requires_confirmation: true
				}
			],
			requires_confirmation: true,
			requires_confirmation_repos: ['confirmed']
		});
		expect(requiredRepoNamesFromPlan(response)).toEqual(['confirmed']);
		expect(planRequiresConfirmation(response)).toBe(true);
		const warning = warningFromPlan(response);
		expect(warning?.repoNames).toEqual(['confirmed']);
		expect(warning?.requiresConfirmation).toBe(true);
		expect(warning?.nonBlocking).toBe(false);
		expect(warning?.message).toContain('non-empty directory');
		expect(warning?.items).toHaveLength(1);
		expect(warningFromPlan(plan())).toBeNull();
	});

	it('surfaces non-blocking plan warnings without requiring confirmation', () => {
		const response = plan({
			warnings: [
				{
					kind: 'agent_repo_grant_missing',
					entity: 'backups',
					name: 'remote-docs',
					message: '  agent "pve-1" lacks grant for repository "vault"  ',
					requires_confirmation: false
				},
				{
					kind: 'agent_repo_grant_missing',
					entity: 'backups',
					name: 'remote-docs',
					message: 'agent "pve-1" lacks grant for repository "vault"',
					requires_confirmation: false
				}
			],
			requires_confirmation: false,
			requires_confirmation_repos: []
		});
		expect(requiredRepoNamesFromPlan(response)).toEqual([]);
		expect(planRequiresConfirmation(response)).toBe(false);
		const warning = warningFromPlan(response);
		expect(warning).not.toBeNull();
		expect(warning?.requiresConfirmation).toBe(false);
		expect(warning?.nonBlocking).toBe(true);
		expect(warning?.repoNames).toEqual([]);
		expect(warning?.message).toBe('agent "pve-1" lacks grant for repository "vault"');
		expect(warning?.items).toHaveLength(2);
	});

	it('combines non-blocking and blocking warnings while keeping repoNames scoped to confirmations', () => {
		const response = plan({
			creates: [{ kind: 'backups', name: 'remote-docs' }],
			updates: [{ kind: 'repositories', name: 'confirmed' }],
			warnings: [
				{
					kind: 'agent_repo_grant_missing',
					entity: 'backups',
					name: 'remote-docs',
					message: 'agent grant missing',
					requires_confirmation: false
				},
				{
					kind: 'non_empty_directory',
					entity: 'repositories',
					name: 'confirmed',
					message: 'non-empty directory requires confirmation',
					requires_confirmation: true
				}
			],
			requires_confirmation: false,
			requires_confirmation_repos: []
		});
		expect(requiredRepoNamesFromPlan(response)).toEqual(['confirmed']);
		expect(planRequiresConfirmation(response)).toBe(true);
		const warning = warningFromPlan(response);
		expect(warning?.requiresConfirmation).toBe(true);
		expect(warning?.nonBlocking).toBe(false);
		expect(warning?.repoNames).toEqual(['confirmed']);
		expect(warning?.message).toContain('agent grant missing');
		expect(warning?.message).toContain('non-empty directory requires confirmation');
		expect(warning?.items).toHaveLength(2);
	});

	it('gates confirmations on exact repository names after trimming surrounding whitespace', () => {
		expect(confirmationsSatisfied(['confirmed'], {})).toBe(false);
		expect(confirmationsSatisfied(['confirmed'], { confirmed: 'wrong' })).toBe(false);
		expect(confirmationsSatisfied(['confirmed'], { confirmed: 'CONFIRMED' })).toBe(false);
		expect(confirmationsSatisfied(['confirmed'], { confirmed: '  confirmed  ' })).toBe(true);
		expect(
			confirmationsSatisfied(['alpha', 'beta'], { alpha: 'alpha', beta: 'beta' })
		).toBe(true);
		expect(confirmationsSatisfied(['alpha', 'beta'], { alpha: 'alpha' })).toBe(false);
		expect(missingConfirmationRepoNames(['alpha', 'beta'], { alpha: 'alpha' })).toEqual(['beta']);
	});

	it('formats plan and apply summaries', () => {
		expect(describePlan(plan())).toBe('Plan ready: 1 create, 0 updates.');
		expect(describeApply(applyResponse())).toBe('Applied YAML: 1 create, 0 updates.');
		expect(describeError({ detail: 'detail message' })).toBe('detail message');
	});
});

describe('entity YAML flow helpers', () => {
	it('formats, plans and applies declarative YAML through the API adapter', async () => {
		const api = createFakeYamlApi({
			formatYaml: vi.fn(async () => 'version: 1\nname: foo\n'),
			planYaml: vi.fn(async () => plan()),
			applyYaml: vi.fn(async () => applyResponse())
		});
		await expect(formatHookYaml(api, 'version: 1\n')).resolves.toBe('version: 1\nname: foo\n');
		await expect(formatHookYaml(api, '   ')).rejects.toThrow('Paste');

		const planned = await planDeclarativeYaml(api, 'version: 1\n');
		expect(planned.ok).toBe(true);
		if (planned.ok) {
			expect(planned.warning).toBeNull();
			expect(planned.plan.creates?.[0]?.name).toBe('repo-one');
		}

		const applied = await applyDeclarativeYaml(api, 'version: 1\n', ['repo-one']);
		expect(api.applyYaml).toHaveBeenCalledWith('version: 1\n', ['repo-one']);
		expect(applied.ok).toBe(true);

		const blankPlan = await planDeclarativeYaml(api, '   ');
		expect(blankPlan.ok).toBe(false);
		const blankApply = await applyDeclarativeYaml(api, '   ');
		expect(blankApply.ok).toBe(false);

		const nonBlockingApi = createFakeYamlApi({
			planYaml: vi.fn(async () =>
				plan({
					creates: [{ kind: 'backups', name: 'remote-backup' }],
					updates: [{ kind: 'sources', name: 'remote-src' }],
					warnings: [
						{
							kind: 'agent_repo_grant_missing',
							entity: 'backups',
							name: 'remote-backup',
							message: 'agent "edge-1" lacks grant for repository "main"',
							requires_confirmation: false
						}
					],
					requires_confirmation: false,
					requires_confirmation_repos: []
				})
			)
		});
		const mixedPlan = await planDeclarativeYaml(nonBlockingApi, 'version: 1\n');
		expect(mixedPlan.ok).toBe(true);
		if (mixedPlan.ok) {
			expect(mixedPlan.plan.creates).toHaveLength(1);
			expect(mixedPlan.plan.updates).toHaveLength(1);
			expect(mixedPlan.warning?.requiresConfirmation).toBe(false);
			expect(mixedPlan.warning?.nonBlocking).toBe(true);
			expect(mixedPlan.warning?.message).toContain('agent "edge-1" lacks grant');
		}
	});

	it('surfaces non-empty confirmation warnings from hook import and bundle apply errors', async () => {
		const api = createFakeYamlApi({
			importHookYaml: vi.fn(async () => {
				throw new Error(
					'warning: non-empty directory is not a restic repository; enable DREY_ALLOW_INIT_NONEMPTY_DIR to allow initialization; requires_confirmation=true: confirm_repo_name must match repository name "non-empty"'
				);
			}),
			applyYaml: vi.fn(async () => {
				throw new Error('confirm_repo_name must match repository name "alpha"');
			})
		});
		const imported = await importHookYamlDocument(api, REPO_YAML);
		expect(imported.ok).toBe(false);
		if (!imported.ok) {
			expect(imported.warning?.repoNames).toEqual(['non-empty']);
			expect(imported.error).toContain('non-empty directory');
		}

		const applied = await applyDeclarativeYaml(api, 'version: 1\nrepositories:\n  - name: alpha\n');
		expect(applied.ok).toBe(false);
		if (!applied.ok) expect(applied.warning?.repoNames).toEqual(['alpha']);
	});

	it('passes confirm_repo_name only when supplied and keeps omitted hook secrets out of the payload', async () => {
		const api = createFakeYamlApi();
		await importHookYamlDocument(api, HOOK_YAML);
		expect(api.importHookYaml).toHaveBeenLastCalledWith(HOOK_YAML, undefined);

		await importHookYamlDocument(api, HOOK_YAML, ' non-empty ');
		expect(api.importHookYaml).toHaveBeenLastCalledWith(HOOK_YAML, 'non-empty');

		const omittedSecretYaml = `version: 1
name: notify
enabled: true
http:
  url: https://hooks.example/notify
  method: POST
`;
		await updateHookYamlDocument(api, 'hook-1', omittedSecretYaml);
		expect(api.updateHookYaml).toHaveBeenLastCalledWith('hook-1', omittedSecretYaml, undefined);
		expect(omittedSecretYaml).not.toContain('secret');

		await updateHookYamlDocument(api, 'hook-1', 'version: 1\nname: notify\n', 'non-empty');
		expect(api.updateHookYaml).toHaveBeenLastCalledWith(
			'hook-1',
			'version: 1\nname: notify\n',
			'non-empty'
		);

		const blank = await updateHookYamlDocument(api, 'hook-1', '   ');
		expect(blank).toEqual({ ok: false, error: 'Paste a YAML document first.', warning: null });
	});

	it('guards hook YAML loads against stale out-of-order resolve and reject responses', async () => {
		for (const staleOutcome of ['resolve', 'reject'] as const) {
			const slow = deferred<string>();
			const fast = deferred<string>();
			let calls = 0;
			const api = createFakeYamlApi({
				getHookYaml: vi.fn(() => {
					calls += 1;
					return calls === 1 ? slow.promise : fast.promise;
				})
			});
			const guard = createLatestRequestGuard();
			const state = createHookYamlDocumentState();

			const first = loadHookYamlDocument(state, api, guard, 'hook-1');
			const second = loadHookYamlDocument(state, api, guard, 'hook-1');
			expect(state.loading).toBe(true);
			fast.resolve('version: 1\nname: newest\n');
			await expect(second).resolves.toBe('version: 1\nname: newest\n');
			expect(state.yaml).toBe('version: 1\nname: newest\n');
			expect(state.loading).toBe(false);

			if (staleOutcome === 'resolve') slow.resolve('version: 1\nname: stale\n');
			else slow.reject(new Error('stale failure'));
			await first;
			expect(state.yaml).toBe('version: 1\nname: newest\n');
			expect(state.error).toBeNull();
			expect(state.loading).toBe(false);
		}
	});

	it('guards load state when switching hook targets and reports current failures', async () => {
		const slowHook = deferred<string>();
		const api = createFakeYamlApi({
			getHookYaml: vi.fn((id: string) => {
				if (id === 'hook-1') return slowHook.promise;
				if (id === 'hook-bad') return Promise.reject(new Error('hook YAML unavailable'));
				return Promise.resolve('version: 1\nname: notify\n');
			})
		});
		const guard = createLatestRequestGuard();
		const state = createHookYamlDocumentState();
		const stale = loadHookYamlDocument(state, api, guard, 'hook-1');
		const current = await loadHookYamlDocument(state, api, guard, 'hook-2');
		expect(current).toBe('version: 1\nname: notify\n');
		slowHook.resolve('version: 1\nname: stale-hook\n');
		await stale;
		expect(state.key).toBe('hooks:hook-2');
		expect(state.yaml).toBe('version: 1\nname: notify\n');

		const failed = await loadHookYamlDocument(state, api, guard, 'hook-bad');
		expect(failed).toBeNull();
		expect(state.error).toBe('hook YAML unavailable');
		expect(state.yaml).toBe('');
	});

	it('reset clears pending loads so late results are ignored', async () => {
		const pending = deferred<string>();
		const api = createFakeYamlApi({
			getHookYaml: vi.fn(() => pending.promise)
		});
		const guard = createLatestRequestGuard();
		const state = createHookYamlDocumentState();
		const load = loadHookYamlDocument(state, api, guard, 'hook-1');
		guard.reset();
		state.key = null;
		state.loading = false;
		pending.resolve('version: 1\nname: late\n');
		await expect(load).resolves.toBeNull();
		expect(state.yaml).toBe('');
	});
});

describe('dual-mode YAML UI source contracts', () => {
	it('renders a hooks-only guarded YAML dialog with CodeBlock view, edit and bundle import modes', () => {
		expect(hookYamlDialogSource).toContain('createLatestRequestGuard');
		expect(hookYamlDialogSource).toContain('CodeBlock');
		expect(hookYamlDialogSource).toContain('View ${meta.title} YAML');
		expect(hookYamlDialogSource).toContain('Edit ${meta.title} YAML');
		expect(hookYamlDialogSource).toContain('Import ${meta.title} YAML');
		expect(hookYamlDialogSource).toContain('Format / Validate');
		expect(hookYamlDialogSource).toContain('const submitted = yaml;');
		expect(hookYamlDialogSource).toContain(
			'!formatGuard.isLatest(token) || !open || yaml !== submitted'
		);
		expect(hookYamlDialogSource).toContain('if (formatGuard.isLatest(token)) formatting = false;');
		expect(hookYamlDialogSource).toContain('formatGuard.reset()');
		expect(hookYamlDialogSource).toContain('Confirm repository name');
		expect(hookYamlDialogSource).toContain('confirmationReady');
		expect(hookYamlDialogSource).toContain('!warning.requiresConfirmation');
		expect(hookYamlDialogSource).toContain('yaml-non-blocking-warnings');
		expect(hookYamlDialogSource).toContain('warning && warningRequiresConfirmation');
		expect(hookYamlDialogSource).toContain('blockingWarningMessages[0] ?? BLOCKING_CONFIRMATION_FALLBACK');
		expect(hookYamlDialogSource).not.toContain('blockingWarningMessages[0] ?? warning.message');
		expect(hookYamlDialogSource).toContain('allow_init_nonempty_dir');
		expect(hookYamlDialogSource).toContain('secretNotice');
		expect(hookYamlDialogSource).toContain('Plan bundle');
		expect(hookYamlDialogSource).toContain('Apply bundle');
		expect(hookYamlDialogSource).toContain('untrack');
		expect(hookYamlDialogSource).toContain('createHookYamlApi');
		expect(hookYamlDialogSource).toContain('getHookYaml');
		expect(hookYamlDialogSource).toContain('importHookYamlDocument');
		expect(hookYamlDialogSource).toContain('updateHookYamlDocument');
		expect(hookYamlDialogSource).not.toContain('EntityYamlKind');
		expect(hookYamlDialogSource).not.toContain('ENTITY_YAML_KINDS');
		expect(hookYamlDialogSource).not.toContain('getEntityYaml');
		expect(hookYamlDialogSource).not.toContain('createEntityYamlApi');
		const applySection = hookYamlDialogSource.slice(
			hookYamlDialogSource.indexOf('async function applyBundle'),
			hookYamlDialogSource.indexOf('async function saveEntity')
		);
		expect(applySection).toMatch(
			/await onSaved\?\.\(\);\s*if \(!saveGuard\.isLatest\(token\) \|\| !open \|\| yaml !== submitted\) return;/
		);
		const saveSection = hookYamlDialogSource.slice(
			hookYamlDialogSource.indexOf('async function saveEntity'),
			hookYamlDialogSource.indexOf('async function submit')
		);
		expect(saveSection).toMatch(
			/await onSaved\?\.\(\);\s*if \(!saveGuard\.isLatest\(token\) \|\| !open \|\| yaml !== submitted\) return;/
		);
	});

	it('wires the shadcn YAML dialog into hooks and keeps repositories/sources on single-track YAML', () => {
		expect(hooksPageSource).toContain('HookYamlDialog');
		expect(hooksPageSource).toContain('Import YAML');
		expect(hooksPageSource).toContain('View YAML');
		expect(hooksPageSource).toContain('Edit YAML');
		expect(hooksPageSource).not.toContain('kind="hooks"');
		for (const source of [repositoriesPageSource, sourcesPageSource]) {
			expect(source).not.toContain(['EntityYaml', 'Dialog'].join(''));
			expect(source).not.toContain('HookYamlDialog');
			expect(source).not.toContain('Import YAML');
			expect(source).not.toContain('View YAML');
			expect(source).not.toContain('Edit YAML');
		}
	});

	it('keeps Backups V3 YAML read-only with a live preview and Copy YAML action', () => {
		expect(backupsPageSource).not.toContain(['EntityYaml', 'Dialog'].join(''));
		expect(backupEditorSource).toContain("backups.config.yaml.title");
		expect(backupEditorSource).toContain('draftToCanonicalYaml');
		expect(backupEditorSource).toContain('copyYaml');
		expect(backupEditorSource).not.toContain('contenteditable');
		expect(backupEditorSource).not.toContain('Textarea');
	});
});

describe('hooks-only YAML OpenAPI client', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	it('wires hook GET/POST/PUT, format, plan, apply and state endpoints', async () => {
		const requests: {
			method: string;
			url: string;
			body: string;
			auth: string | null;
			credentials: string;
		}[] = [];
		vi.stubGlobal(
			'fetch',
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const request = new Request(input, init);
				const body =
					request.method === 'GET' || request.method === 'DELETE' ? '' : await request.text();
				requests.push({
					method: request.method,
					url: request.url,
					body,
					auth: request.headers.get('Authorization'),
					credentials: request.credentials
				});
				if (request.url.endsWith('/api/v1/state')) {
					return new Response(JSON.stringify({ allow_init_nonempty_dir: true }), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				if (request.url.endsWith('/api/v1/yaml/format')) {
					return new Response(JSON.stringify({ yaml: 'version: 1\nname: formatted\n' }), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				if (request.url.endsWith('/api/v1/yaml/plan')) {
					return new Response(JSON.stringify(plan()), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				if (request.url.endsWith('/api/v1/yaml/apply')) {
					return new Response(JSON.stringify(applyResponse()), {
						status: 200,
						headers: { 'content-type': 'application/json' }
					});
				}
				if (request.method === 'GET' && request.url.includes('/yaml')) {
					return new Response(
						JSON.stringify({ yaml: `# ${new URL(request.url).pathname}\n` }),
						{ status: 200, headers: { 'content-type': 'application/json' } }
					);
				}
				return new Response(JSON.stringify({}), {
					status: request.method === 'POST' ? 201 : 200,
					headers: { 'content-type': 'application/json' }
				});
			})
		);
		const { createHookYamlApi } = await import('../src/lib/yaml/client');
		const client = createHookYamlApi();

		expect(await client.getHookYaml('h1')).toContain('/api/v1/hooks/h1/yaml');

		await client.importHookYaml(HOOK_YAML, ' non-empty ');
		await client.updateHookYaml('hook-1', 'version: 1\nname: notify\n');
		expect(await client.formatYaml('version: 1\nname: x\n')).toBe('version: 1\nname: formatted\n');
		await client.planYaml('version: 1\nname: x\n');
		await client.applyYaml('version: 1\nname: x\n', ['repo-one']);
		await client.applyYaml('version: 1\nname: x\n');
		expect(await client.getAllowInitNonemptyDir?.()).toBe(true);

		expect(requests.map((item) => `${item.method} ${item.url}`)).toEqual([
			'GET http://localhost/api/v1/hooks/h1/yaml',
			'POST http://localhost/api/v1/hooks/yaml',
			'PUT http://localhost/api/v1/hooks/hook-1/yaml',
			'POST http://localhost/api/v1/yaml/format',
			'POST http://localhost/api/v1/yaml/plan',
			'POST http://localhost/api/v1/yaml/apply',
			'POST http://localhost/api/v1/yaml/apply',
			'GET http://localhost/api/v1/state'
		]);
		expect(requests.every((item) => item.auth === null && item.credentials === 'include')).toBe(true);
		expect(JSON.parse(requests[1].body)).toEqual({
			yaml: HOOK_YAML,
			confirm_repo_name: 'non-empty'
		});
		expect(JSON.parse(requests[2].body)).toEqual({ yaml: 'version: 1\nname: notify\n' });
		expect(JSON.parse(requests[5].body)).toEqual({
			yaml: 'version: 1\nname: x\n',
			confirm_repo_names: ['repo-one']
		});
		expect(JSON.parse(requests[6].body)).toEqual({ yaml: 'version: 1\nname: x\n' });
	});

	it('surfaces 409 confirmation details as thrown errors', async () => {
		vi.stubGlobal(
			'fetch',
			vi.fn(
				async () =>
					new Response(
						JSON.stringify({
							title: 'Conflict',
							detail:
								'warning: non-empty directory is not a restic repository; confirm_repo_name must match repository name "non-empty"'
						}),
						{ status: 409, headers: { 'content-type': 'application/problem+json' } }
					)
			)
		);
		const { createHookYamlApi } = await import('../src/lib/yaml/client');
		const error = await createHookYamlApi()
			.importHookYaml(REPO_YAML)
			.catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(Error);
		expect((error as Error).message).toContain('confirm_repo_name must match repository name');
	});
});
