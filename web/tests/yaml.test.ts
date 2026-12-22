import { beforeEach, describe, expect, it, vi } from 'vitest';
import entityYamlDialogSource from '../src/lib/components/EntityYamlDialog.svelte?raw';
import repositoriesPageSource from '../src/routes/repositories/+page.svelte?raw';
import sourcesPageSource from '../src/routes/sources/+page.svelte?raw';
import backupsPageSource from '../src/routes/backups/+page.svelte?raw';
import backupEditorSource from '../src/lib/components/backups/BackupEditor.svelte?raw';
import hooksPageSource from '../src/routes/hooks/+page.svelte?raw';
import { createLatestRequestGuard } from '../src/lib/async/latest-request';
import {
	applyDeclarativeYaml,
	bundleYamlTemplate,
	confirmationsSatisfied,
	createEntityYamlDocumentState,
	describeApply,
	describeError,
	describePlan,
	entityYamlTemplate,
	extractRepositoryNamesFromYaml,
	extractRequiredRepoNamesFromMessage,
	formatEntityYaml,
	importEntityYamlDocument,
	loadEntityYamlDocument,
	missingConfirmationRepoNames,
	parseNonEmptyDirectoryWarning,
	planDeclarativeYaml,
	planRequiresConfirmation,
	requiredRepoNamesFromPlan,
	secretOmissionNotice,
	updateEntityYamlDocument,
	warningFromPlan,
	type EntityYamlApi,
	type EntityYamlKind,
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

function createFakeYamlApi(overrides: Partial<EntityYamlApi> = {}): EntityYamlApi {
	return {
		getEntityYaml: vi.fn(async (kind: EntityYamlKind, id: string) => `kind: ${kind}\nid: ${id}\n`),
		importEntityYaml: vi.fn(async () => undefined),
		updateEntityYaml: vi.fn(async () => undefined),
		formatYaml: vi.fn(async (yaml: string) => yaml.trimEnd() + '\n'),
		planYaml: vi.fn(async () => plan()),
		applyYaml: vi.fn(async () => applyResponse()),
		getAllowInitNonemptyDir: vi.fn(async () => true),
		...overrides
	};
}

const REPO_YAML = `version: 1
name: non-empty
type: local
location: /srv/restic/non-empty
password: secret
`;

describe('entity YAML templates, hints and parsing helpers', () => {
	it('builds versioned entity and bundle templates', () => {
		for (const kind of ['repos', 'sources', 'backups', 'hooks'] as const) {
			expect(entityYamlTemplate(kind)).toContain('version: 1');
		}
		expect(entityYamlTemplate('repos')).toContain('password:');
		expect(entityYamlTemplate('hooks')).toContain('http:');
		const bundle = bundleYamlTemplate();
		for (const section of ['repositories:', 'sources:', 'backups:', 'hooks:']) {
			expect(bundle).toContain(section);
		}
	});

	it('warns that omitted repository passwords and hook secrets are preserved on edit', () => {
		expect(secretOmissionNotice('repos')).toContain('password');
		expect(secretOmissionNotice('repos')).toContain('sealed repository password');
		expect(secretOmissionNotice('hooks')).toContain('secret');
		expect(secretOmissionNotice('hooks')).toContain('sealed hook secret');
		expect(secretOmissionNotice('sources')).toBeNull();
		expect(secretOmissionNotice('backups')).toBeNull();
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
		expect(warning?.message).toContain('non-empty directory');
		expect(warningFromPlan(plan())).toBeNull();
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
		await expect(formatEntityYaml(api, 'version: 1\n')).resolves.toBe('version: 1\nname: foo\n');
		await expect(formatEntityYaml(api, '   ')).rejects.toThrow('Paste');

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
	});

	it('surfaces non-empty confirmation warnings from entity import/apply errors', async () => {
		const api = createFakeYamlApi({
			importEntityYaml: vi.fn(async () => {
				throw new Error(
					'warning: non-empty directory is not a restic repository; enable DREY_ALLOW_INIT_NONEMPTY_DIR to allow initialization; requires_confirmation=true: confirm_repo_name must match repository name "non-empty"'
				);
			}),
			applyYaml: vi.fn(async () => {
				throw new Error('confirm_repo_name must match repository name "alpha"');
			})
		});
		const imported = await importEntityYamlDocument(api, 'repos', REPO_YAML);
		expect(imported.ok).toBe(false);
		if (!imported.ok) {
			expect(imported.warning?.repoNames).toEqual(['non-empty']);
			expect(imported.error).toContain('non-empty directory');
		}

		const applied = await applyDeclarativeYaml(api, 'version: 1\nrepositories:\n  - name: alpha\n');
		expect(applied.ok).toBe(false);
		if (!applied.ok) expect(applied.warning?.repoNames).toEqual(['alpha']);
	});

	it('passes confirm_repo_name only when supplied and keeps omitted secrets out of the payload', async () => {
		const api = createFakeYamlApi();
		await importEntityYamlDocument(api, 'repos', REPO_YAML);
		expect(api.importEntityYaml).toHaveBeenLastCalledWith('repos', REPO_YAML, undefined);

		await importEntityYamlDocument(api, 'repos', REPO_YAML, ' non-empty ');
		expect(api.importEntityYaml).toHaveBeenLastCalledWith('repos', REPO_YAML, 'non-empty');

		const omittedPasswordYaml = `version: 1
name: prod
type: local
location: /srv/restic/prod
`;
		await updateEntityYamlDocument(api, 'repos', 'repo-1', omittedPasswordYaml);
		expect(api.updateEntityYaml).toHaveBeenLastCalledWith(
			'repos',
			'repo-1',
			omittedPasswordYaml,
			undefined
		);
		expect(omittedPasswordYaml).not.toContain('password');

		await updateEntityYamlDocument(api, 'hooks', 'hook-1', 'version: 1\nname: notify\n');
		expect(api.updateEntityYaml).toHaveBeenLastCalledWith(
			'hooks',
			'hook-1',
			'version: 1\nname: notify\n',
			undefined
		);

		const blank = await updateEntityYamlDocument(api, 'repos', 'repo-1', '   ');
		expect(blank).toEqual({ ok: false, error: 'Paste a YAML document first.', warning: null });
	});

	it('guards entity YAML loads against stale out-of-order resolve and reject responses', async () => {
		for (const staleOutcome of ['resolve', 'reject'] as const) {
			const slow = deferred<string>();
			const fast = deferred<string>();
			let calls = 0;
			const api = createFakeYamlApi({
				getEntityYaml: vi.fn(() => {
					calls += 1;
					return calls === 1 ? slow.promise : fast.promise;
				})
			});
			const guard = createLatestRequestGuard();
			const state = createEntityYamlDocumentState();

			const first = loadEntityYamlDocument(state, api, guard, 'repos', 'repo-1');
			const second = loadEntityYamlDocument(state, api, guard, 'repos', 'repo-1');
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

	it('guards load state when switching entity targets and reports current failures', async () => {
		const repo = deferred<string>();
		const api = createFakeYamlApi({
			getEntityYaml: vi.fn((kind: EntityYamlKind, id: string) => {
				if (kind === 'repos' && id === 'repo-1') return repo.promise;
				if (id === 'source-bad') return Promise.reject(new Error('source YAML unavailable'));
				return Promise.resolve('version: 1\nname: documents\n');
			})
		});
		const guard = createLatestRequestGuard();
		const state = createEntityYamlDocumentState();
		const stale = loadEntityYamlDocument(state, api, guard, 'repos', 'repo-1');
		const current = await loadEntityYamlDocument(state, api, guard, 'sources', 'source-1');
		expect(current).toBe('version: 1\nname: documents\n');
		repo.resolve('version: 1\nname: stale-repo\n');
		await stale;
		expect(state.key).toBe('sources:source-1');
		expect(state.yaml).toBe('version: 1\nname: documents\n');

		const failed = await loadEntityYamlDocument(state, api, guard, 'sources', 'source-bad');
		expect(failed).toBeNull();
		expect(state.error).toBe('source YAML unavailable');
		expect(state.yaml).toBe('');
	});

	it('reset clears pending loads so late results are ignored', async () => {
		const pending = deferred<string>();
		const api = createFakeYamlApi({
			getEntityYaml: vi.fn(() => pending.promise)
		});
		const guard = createLatestRequestGuard();
		const state = createEntityYamlDocumentState();
		const load = loadEntityYamlDocument(state, api, guard, 'hooks', 'hook-1');
		guard.reset();
		state.key = null;
		state.loading = false;
		pending.resolve('version: 1\nname: late\n');
		await expect(load).resolves.toBeNull();
		expect(state.yaml).toBe('');
	});
});

describe('dual-mode YAML UI source contracts', () => {
	it('renders a reusable guarded YAML dialog with CodeBlock view, edit and import modes', () => {
		expect(entityYamlDialogSource).toContain('createLatestRequestGuard');
		expect(entityYamlDialogSource).toContain('CodeBlock');
		expect(entityYamlDialogSource).toContain('View ${meta.title} YAML');
		expect(entityYamlDialogSource).toContain('Edit ${meta.title} YAML');
		expect(entityYamlDialogSource).toContain('Import ${meta.title} YAML');
		expect(entityYamlDialogSource).toContain('Format / Validate');
		expect(entityYamlDialogSource).toContain('const submitted = yaml;');
		expect(entityYamlDialogSource).toContain(
			'!formatGuard.isLatest(token) || !open || yaml !== submitted'
		);
		expect(entityYamlDialogSource).toContain('if (formatGuard.isLatest(token)) formatting = false;');
		expect(entityYamlDialogSource).toContain('formatGuard.reset()');
		expect(entityYamlDialogSource).toContain('Confirm repository name');
		expect(entityYamlDialogSource).toContain('confirmationReady');
		expect(entityYamlDialogSource).toContain('allow_init_nonempty_dir');
		expect(entityYamlDialogSource).toContain('secretNotice');
		expect(entityYamlDialogSource).toContain('Plan bundle');
		expect(entityYamlDialogSource).toContain('Apply bundle');
		expect(entityYamlDialogSource).toContain('untrack');
		const applySection = entityYamlDialogSource.slice(
			entityYamlDialogSource.indexOf('async function applyBundle'),
			entityYamlDialogSource.indexOf('async function saveEntity')
		);
		expect(applySection).toMatch(
			/await onSaved\?\.\(\);\s*if \(!saveGuard\.isLatest\(token\) \|\| !open \|\| yaml !== submitted\) return;/
		);
		const saveSection = entityYamlDialogSource.slice(
			entityYamlDialogSource.indexOf('async function saveEntity'),
			entityYamlDialogSource.indexOf('async function submit')
		);
		expect(saveSection).toMatch(
			/await onSaved\?\.\(\);\s*if \(!saveGuard\.isLatest\(token\) \|\| !open \|\| yaml !== submitted\) return;/
		);
	});

	it('wires Import YAML and per-row View/Edit YAML actions into the non-backup entity pages', () => {
		for (const source of [repositoriesPageSource, sourcesPageSource, hooksPageSource]) {
			expect(source).toContain('EntityYamlDialog');
			expect(source).toContain('Import YAML');
			expect(source).toContain('View YAML');
			expect(source).toContain('Edit YAML');
		}
		expect(repositoriesPageSource).toContain('kind="repos"');
		expect(sourcesPageSource).toContain('kind="sources"');
		expect(hooksPageSource).toContain('kind="hooks"');
	});

	it('keeps Backups V3 YAML read-only with a live preview and Copy YAML action', () => {
		expect(backupsPageSource).not.toContain('EntityYamlDialog');
		expect(backupEditorSource).toContain("backups.config.yaml.title");
		expect(backupEditorSource).toContain('draftToCanonicalYaml');
		expect(backupEditorSource).toContain('copyYaml');
		expect(backupEditorSource).not.toContain('contenteditable');
		expect(backupEditorSource).not.toContain('Textarea');
	});
});

describe('entity YAML OpenAPI client', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
		vi.unstubAllEnvs();
		vi.resetModules();
		vi.stubEnv('VITE_API_BASE_URL', 'http://localhost');
	});

	function installTokenStorage() {
		const storage = {
			getItem: (key: string) => (key === 'drey.admin.token' ? 'stored-token' : null),
			setItem: vi.fn(),
			removeItem: vi.fn(),
			clear: vi.fn(),
			key: vi.fn(),
			length: 1
		} as unknown as Storage;
		Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true });
	}

	it('wires entity GET/POST/PUT, format, plan, apply and state endpoints', async () => {
		installTokenStorage();
		const requests: { method: string; url: string; body: string; auth: string | null }[] = [];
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
					auth: request.headers.get('Authorization')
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
		const { createEntityYamlApi } = await import('../src/lib/yaml/client');
		const client = createEntityYamlApi();

		expect(await client.getEntityYaml('repos', 'r1')).toContain('/api/v1/repos/r1/yaml');
		expect(await client.getEntityYaml('sources', 's1')).toContain('/api/v1/sources/s1/yaml');
		expect(await client.getEntityYaml('backups', 'b1')).toContain('/api/v1/backups/b1/yaml');
		expect(await client.getEntityYaml('hooks', 'h1')).toContain('/api/v1/hooks/h1/yaml');

		await client.importEntityYaml('repos', REPO_YAML, ' non-empty ');
		await client.updateEntityYaml('hooks', 'hook-1', 'version: 1\nname: notify\n');
		expect(await client.formatYaml('version: 1\nname: x\n')).toBe('version: 1\nname: formatted\n');
		await client.planYaml('version: 1\nname: x\n');
		await client.applyYaml('version: 1\nname: x\n', ['repo-one']);
		await client.applyYaml('version: 1\nname: x\n');
		expect(await client.getAllowInitNonemptyDir?.()).toBe(true);

		expect(requests.map((item) => `${item.method} ${item.url}`)).toEqual([
			'GET http://localhost/api/v1/repos/r1/yaml',
			'GET http://localhost/api/v1/sources/s1/yaml',
			'GET http://localhost/api/v1/backups/b1/yaml',
			'GET http://localhost/api/v1/hooks/h1/yaml',
			'POST http://localhost/api/v1/repos/yaml',
			'PUT http://localhost/api/v1/hooks/hook-1/yaml',
			'POST http://localhost/api/v1/yaml/format',
			'POST http://localhost/api/v1/yaml/plan',
			'POST http://localhost/api/v1/yaml/apply',
			'POST http://localhost/api/v1/yaml/apply',
			'GET http://localhost/api/v1/state'
		]);
		expect(requests.every((item) => item.auth === 'Bearer stored-token')).toBe(true);
		expect(JSON.parse(requests[4].body)).toEqual({
			yaml: REPO_YAML,
			confirm_repo_name: 'non-empty'
		});
		expect(JSON.parse(requests[5].body)).toEqual({ yaml: 'version: 1\nname: notify\n' });
		expect(JSON.parse(requests[8].body)).toEqual({
			yaml: 'version: 1\nname: x\n',
			confirm_repo_names: ['repo-one']
		});
		expect(JSON.parse(requests[9].body)).toEqual({ yaml: 'version: 1\nname: x\n' });
	});

	it('surfaces 409 confirmation details as thrown errors', async () => {
		installTokenStorage();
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
		const { createEntityYamlApi } = await import('../src/lib/yaml/client');
		const error = await createEntityYamlApi()
			.importEntityYaml('repos', REPO_YAML)
			.catch((caught: unknown) => caught);
		expect(error).toBeInstanceOf(Error);
		expect((error as Error).message).toContain('confirm_repo_name must match repository name');
	});
});
