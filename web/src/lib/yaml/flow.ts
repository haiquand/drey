import type { components } from '$lib/api/schema';
import type { LatestRequestGuard } from '$lib/async/latest-request';

export type HookYamlKind = 'hooks';
export type YamlDialogMode = 'view' | 'edit' | 'import';
export type ImportScope = 'entity' | 'bundle';

export type YamlPlanResponse = components['schemas']['YamlPlanResponse'];
export type YamlPlanWarning = components['schemas']['YamlPlanWarning'];
export type YamlApplyResponse = components['schemas']['YamlApplyResponse'];

export interface HookYamlMeta {
	/** Lowercase singular noun, e.g. "hook". */
	label: string;
	/** Capitalized singular noun, e.g. "Hook". */
	title: string;
	secretNotice: string;
}

export const HOOK_YAML_META: HookYamlMeta = {
	label: 'hook',
	title: 'Hook',
	secretNotice:
		'The hook secret is never exported. Leave secret out when editing to keep the existing sealed hook secret.'
};

export interface HookYamlApi {
	getHookYaml(id: string): Promise<string>;
	importHookYaml(yaml: string, confirmRepoName?: string): Promise<void>;
	updateHookYaml(id: string, yaml: string, confirmRepoName?: string): Promise<void>;
	formatYaml(yaml: string): Promise<string>;
	planYaml(yaml: string): Promise<YamlPlanResponse>;
	applyYaml(yaml: string, confirmRepoNames?: string[]): Promise<YamlApplyResponse>;
	getAllowInitNonemptyDir?(): Promise<boolean>;
}

export interface HookYamlDocumentState {
	loading: boolean;
	error: string | null;
	yaml: string;
	key: string | null;
}

export function createHookYamlDocumentState(): HookYamlDocumentState {
	return { loading: false, error: null, yaml: '', key: null };
}

export interface NonEmptyDirectoryWarning {
	message: string;
	repoNames: string[];
	requiresConfirmation: boolean;
	/** True when every warning is informational/non-blocking and does not gate Apply. */
	nonBlocking?: boolean;
	/** Raw plan warnings so dialogs can distinguish blocking vs non-blocking notices. */
	items?: YamlPlanWarning[];
}

export type YamlMutationResult =
	| { ok: true }
	| { ok: false; error: string; warning: NonEmptyDirectoryWarning | null };

export type YamlPlanResult =
	| { ok: true; plan: YamlPlanResponse; warning: NonEmptyDirectoryWarning | null }
	| { ok: false; error: string; warning: NonEmptyDirectoryWarning | null };

export type YamlApplyResult =
	| { ok: true; result: YamlApplyResponse }
	| { ok: false; error: string; warning: NonEmptyDirectoryWarning | null };

export function describeError(error: unknown): string {
	if (typeof error === 'string' && error.trim() !== '') return error;
	if (error instanceof Error && error.message.trim() !== '') return error.message;
	if (error && typeof error === 'object') {
		const problem = error as { detail?: unknown; title?: unknown };
		if (typeof problem.detail === 'string' && problem.detail.trim() !== '') {
			return problem.detail;
		}
		if (typeof problem.title === 'string' && problem.title.trim() !== '') {
			return problem.title;
		}
	}
	return 'The request failed. Check the connection and try again.';
}

export function hookSecretNotice(): string {
	return HOOK_YAML_META.secretNotice;
}

export function hookYamlTemplate(): string {
	return `version: 1
name: notify
enabled: true
http:
  url: https://hooks.example/notify
  method: POST
`;
}

export function bundleYamlTemplate(): string {
	return `version: 1
repositories:
  - name: nightly-repo
    type: local
    location: /srv/restic/nightly-repo
    password: change-me
sources:
  - name: documents
    paths:
      - /srv/documents
backups:
  - name: nightly-documents
    repo_name: nightly-repo
    source_name: documents
    tags:
      - nightly
hooks:
  - name: notify
    enabled: true
    http:
      url: https://hooks.example/notify
      method: POST
`;
}

export function requiredRepoNamesFromPlan(
	plan: YamlPlanResponse | null | undefined,
	fallback: string[] = []
): string[] {
	const names: string[] = [];
	for (const name of plan?.requires_confirmation_repos ?? []) {
		if (name) names.push(name);
	}
	for (const warning of plan?.warnings ?? []) {
		if (warning.kind === 'non_empty_directory' && warning.requires_confirmation && warning.name) {
			names.push(warning.name);
		}
	}
	if (names.length === 0 && plan?.requires_confirmation) names.push(...fallback);
	return [...new Set(names.map((name) => name.trim()).filter(Boolean))];
}

export function planRequiresConfirmation(plan: YamlPlanResponse | null | undefined): boolean {
	if (!plan) return false;
	if (plan.requires_confirmation) return true;
	if (requiredRepoNamesFromPlan(plan).length > 0) return true;
	return (plan.warnings ?? []).some((warning) => Boolean(warning.requires_confirmation));
}

export function warningFromPlan(
	plan: YamlPlanResponse | null | undefined
): NonEmptyDirectoryWarning | null {
	if (!plan) return null;
	const warnings = plan.warnings ?? [];
	const repoNames = requiredRepoNamesFromPlan(plan);
	if (warnings.length === 0 && !plan.requires_confirmation && repoNames.length === 0) return null;
	const messages = [...new Set(warnings.map((warning) => warning.message.trim()).filter(Boolean))];
	const requiresConfirmation =
		Boolean(plan.requires_confirmation) ||
		repoNames.length > 0 ||
		warnings.some((warning) => Boolean(warning.requires_confirmation));
	return {
		message:
			messages.join(' ') || 'Non-empty directory requires explicit repository name confirmation.',
		repoNames,
		requiresConfirmation,
		nonBlocking: !requiresConfirmation,
		items: warnings
	};
}

function stripYamlComment(raw: string): string {
	const trimmedStart = raw.trimStart();
	if (trimmedStart.startsWith('#')) return '';
	const hash = raw.indexOf(' #');
	return hash >= 0 ? raw.slice(0, hash) : raw;
}

function unquoteYamlScalar(raw: string): string {
	const value = raw.trim();
	if (
		(value.startsWith('"') && value.endsWith('"')) ||
		(value.startsWith("'") && value.endsWith("'"))
	) {
		return value.slice(1, -1);
	}
	return value;
}

/** Lightweight extraction of repository names from single-entity or bundle YAML. */
export function extractRepositoryNamesFromYaml(yaml: string): string[] {
	const names: string[] = [];
	let topLevelName: string | null = null;
	let inRepositories = false;
	for (const rawLine of yaml.split(/\r?\n/)) {
		const line = stripYamlComment(rawLine);
		if (line.trim() === '') continue;
		const indent = line.length - line.trimStart().length;
		const content = line.trim();
		if (indent === 0) {
			if (/^repositories\s*:\s*$/.test(content)) {
				inRepositories = true;
				continue;
			}
			if (inRepositories && /^[A-Za-z0-9_.-]+\s*:/.test(content)) {
				inRepositories = false;
			}
			const topMatch = /^name\s*:\s*(.+)$/.exec(content);
			if (topMatch && !inRepositories) topLevelName = unquoteYamlScalar(topMatch[1]);
			continue;
		}
		if (!inRepositories) continue;
		const itemMatch = /^(?:-\s*)?name\s*:\s*(.+)$/.exec(content);
		if (itemMatch) names.push(unquoteYamlScalar(itemMatch[1]));
	}
	if (names.length > 0) return [...new Set(names.filter(Boolean))];
	return topLevelName ? [topLevelName] : [];
}

export function extractRequiredRepoNamesFromMessage(message: string): string[] {
	const names: string[] = [];
	const patterns = [
		/confirm_repo_name(?:s)?\s+must\s+match\s+repository\s+names?\s+["']?([^"'\s;,]+)["']?/gi,
		/confirm_repo_name(?:s)?\s*[:=]\s*["']?([^"'\s;,]+)["']?/gi,
		/confirm_repo_names?\s+(?:must\s+include|for)\s+["']?([^"'\s;,]+)["']?/gi
	];
	for (const pattern of patterns) {
		for (const match of message.matchAll(pattern)) {
			const name = match[1]?.trim();
			if (name && !name.startsWith('must')) names.push(name);
		}
	}
	return [...new Set(names)];
}

export function isNonEmptyDirectoryMessage(message: string): boolean {
	return /non[-_ ]empty directory|non_empty_directory|DREY_ALLOW_INIT_NONEMPTY_DIR|confirm_repo_name\s+must\s+match\s+repository\s+name|requires_confirmation\s*=\s*true/i.test(
		message
	);
}

export function parseNonEmptyDirectoryWarning(
	error: unknown,
	yaml = ''
): NonEmptyDirectoryWarning | null {
	const message = describeError(error);
	if (!isNonEmptyDirectoryMessage(message)) return null;
	const repoNames = extractRequiredRepoNamesFromMessage(message);
	if (repoNames.length === 0) repoNames.push(...extractRepositoryNamesFromYaml(yaml));
	return {
		message,
		repoNames: [...new Set(repoNames)],
		requiresConfirmation: true
	};
}

export function confirmationsSatisfied(
	repoNames: string[],
	confirmations: Record<string, string> | string[] | null | undefined
): boolean {
	if (repoNames.length === 0) return true;
	if (Array.isArray(confirmations)) {
		return repoNames.every((name, index) => (confirmations[index] ?? '').trim() === name);
	}
	const values = confirmations ?? {};
	return repoNames.every((name) => (values[name] ?? '').trim() === name);
}

export function missingConfirmationRepoNames(
	repoNames: string[],
	confirmations: Record<string, string>
): string[] {
	return repoNames.filter((name) => (confirmations[name] ?? '').trim() !== name);
}

export function describePlan(plan: YamlPlanResponse): string {
	const creates = plan.creates?.length ?? 0;
	const updates = plan.updates?.length ?? 0;
	return `Plan ready: ${creates} create${creates === 1 ? '' : 's'}, ${updates} update${updates === 1 ? '' : 's'}.`;
}

export function describeApply(result: YamlApplyResponse): string {
	const created = result.created?.length ?? 0;
	const updated = result.updated?.length ?? 0;
	const warnings = result.warnings?.length ?? 0;
	return `Applied YAML: ${created} create${created === 1 ? '' : 's'}, ${updated} update${updated === 1 ? '' : 's'}${warnings > 0 ? `, ${warnings} warning${warnings === 1 ? '' : 's'}` : ''}.`;
}

export async function loadHookYamlDocument(
	state: HookYamlDocumentState,
	api: HookYamlApi,
	guard: LatestRequestGuard,
	id: string
): Promise<string | null> {
	const key = `hooks:${id}`;
	const { token } = guard.next();
	const isCurrent = () => state.key === key && guard.isLatest(token);
	if (state.key !== key) {
		state.yaml = '';
		state.key = key;
	}
	state.loading = true;
	state.error = null;
	try {
		const yaml = await api.getHookYaml(id);
		if (!isCurrent()) return null;
		state.yaml = yaml;
		return yaml;
	} catch (error) {
		if (isCurrent()) {
			state.yaml = '';
			state.error = describeError(error);
		}
		return null;
	} finally {
		if (isCurrent()) state.loading = false;
	}
}

export async function importHookYamlDocument(
	api: HookYamlApi,
	yaml: string,
	confirmRepoName = ''
): Promise<YamlMutationResult> {
	if (yaml.trim() === '') {
		return { ok: false, error: 'Paste a YAML document first.', warning: null };
	}
	const confirmation = confirmRepoName.trim();
	try {
		await api.importHookYaml(yaml, confirmation || undefined);
		return { ok: true };
	} catch (error) {
		return {
			ok: false,
			error: describeError(error),
			warning: parseNonEmptyDirectoryWarning(error, yaml)
		};
	}
}

export async function updateHookYamlDocument(
	api: HookYamlApi,
	id: string,
	yaml: string,
	confirmRepoName = ''
): Promise<YamlMutationResult> {
	if (yaml.trim() === '') {
		return { ok: false, error: 'Paste a YAML document first.', warning: null };
	}
	const confirmation = confirmRepoName.trim();
	try {
		await api.updateHookYaml(id, yaml, confirmation || undefined);
		return { ok: true };
	} catch (error) {
		return {
			ok: false,
			error: describeError(error),
			warning: parseNonEmptyDirectoryWarning(error, yaml)
		};
	}
}

export async function planDeclarativeYaml(
	api: HookYamlApi,
	yaml: string
): Promise<YamlPlanResult> {
	if (yaml.trim() === '') {
		return { ok: false, error: 'Paste a YAML document first.', warning: null };
	}
	try {
		const plan = await api.planYaml(yaml);
		return { ok: true, plan, warning: warningFromPlan(plan) };
	} catch (error) {
		const message = describeError(error);
		return {
			ok: false,
			error: message,
			warning: parseNonEmptyDirectoryWarning(error, yaml)
		};
	}
}

export async function applyDeclarativeYaml(
	api: HookYamlApi,
	yaml: string,
	confirmRepoNames: string[] = []
): Promise<YamlApplyResult> {
	if (yaml.trim() === '') {
		return { ok: false, error: 'Paste a YAML document first.', warning: null };
	}
	try {
		const confirmations = [...new Set(confirmRepoNames.map((name) => name.trim()).filter(Boolean))];
		const result = await api.applyYaml(yaml, confirmations);
		return { ok: true, result };
	} catch (error) {
		return {
			ok: false,
			error: describeError(error),
			warning: parseNonEmptyDirectoryWarning(error, yaml)
		};
	}
}

export async function formatHookYaml(api: HookYamlApi, yaml: string): Promise<string> {
	if (yaml.trim() === '') throw new Error('Paste a YAML document first.');
	return api.formatYaml(yaml);
}
