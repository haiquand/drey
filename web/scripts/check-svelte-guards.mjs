#!/usr/bin/env node
// Deterministic static guards for Svelte 5 and WebUI conventions
// (issue #77, #226). Pure Node ESM with zero external dependencies.
import { promises as fs } from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const NUMBER_INPUT_RE = /\btype\s*=\s*(?:"number"|'number')/;
const BIND_VALUE_RE = /\bbind:value\b/;
const EFFECT_RE = /\$effect\s*\(/;
const UNTRACK_RE = /\buntrack\s*\(/;
const SET_TIMEOUT_RE = /\bsetTimeout\s*\(/;
const CLEAR_TIMEOUT_RE = /\bclearTimeout\s*\(/;
const BARE_LOCAL_STORAGE_RE = /\b(?:globalThis\.|window\.)?localStorage\b/;
const SHEET_IMPORT_RE = /from\s+['"][^'"]*components\/ui\/sheet(?:\/[^'"]*)?['"]/;
const SHEET_TAG_RE = /<Sheet\./;
const LEGACY_PRIMITIVE_IMPORT_RE =
	/from\s+['"][^'"]*components\/(?:Alert|Badge|Button|Card|Dialog|Input|RunsView|EntityYamlDialog|JobYamlDialog)\.svelte['"]/;
const TOAST_ERROR_SUCCESS_KEY_RE =
	/\btoast\.error\s*\([^;]{0,200}['"][^'"]*(?:\.deleted|\.delete\.success|\.toastDeleted|\.toastRevoked|\.toastUndone|\.canceled|\.resumed|\.saved|\.created|\.copied|\.copySuccess|\.applySuccess|\.rotateSuccess)['"]/;
const EACH_BARE_KEY_RE =
	/\{#each\s+([^}]+?)\s+as\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(\s*\2\s*\)\s*\}/g;
const LINE_SPLIT_EXPR_RE = /\.split\s*\(/;
const LINE_COLLECTION_EXPR_RE =
	/\b(?:lines|logLines|yamlLines|outputLines|rawLines|textLines)\b/;
const LINE_ITEM_IDENT_RE = /^(?:line|rawLine|logLine|textLine)$/;
const IGNORE_MARKER = '// svelte-guard-ignore';

function normalizeSlash(filePath) {
	return filePath.split(path.sep).join('/');
}

/**
 * Strip HTML, block, and line comments without truncating string literals
 * that contain "//" (such as "a // b" or URLs).
 *
 * @param {string} source
 * @returns {string}
 */
function stripComments(source) {
	let out = '';
	let i = 0;
	const n = source.length;
	while (i < n) {
		const ch = source[i];
		const next = source[i + 1];

		// HTML comment
		if (ch === '<' && source.startsWith('<!--', i)) {
			const end = source.indexOf('-->', i + 4);
			i = end === -1 ? n : end + 3;
			continue;
		}
		// Block comment
		if (ch === '/' && next === '*') {
			const end = source.indexOf('*/', i + 2);
			i = end === -1 ? n : end + 2;
			continue;
		}
		// Line comment
		if (ch === '/' && next === '/') {
			const end = source.indexOf('\n', i + 2);
			i = end === -1 ? n : end;
			continue;
		}
		// String / template literals: preserve contents verbatim
		if (ch === "'" || ch === '"' || ch === '`') {
			const quote = ch;
			out += ch;
			i++;
			while (i < n) {
				const c = source[i];
				out += c;
				i++;
				if (c === '\\' && i < n) {
					out += source[i];
					i++;
					continue;
				}
				if (c === quote) break;
			}
			continue;
		}
		out += ch;
		i++;
	}
	return out;
}

function isSafeStorageFile(normPath) {
	return normPath.endsWith('/lib/safeStorage.ts') || normPath === 'src/lib/safeStorage.ts';
}

function isSheetAllowedFile(normPath) {
	return (
		normPath.includes('/components/ui/sheet/') ||
		normPath.startsWith('src/lib/components/ui/sheet/') ||
		normPath.endsWith('/components/ui/sidebar/sidebar.svelte')
	);
}

/**
 * Check one source file (`.svelte` or `.ts`) and return its guard violations.
 *
 * @param {string} filePath
 * @param {string} source
 * @returns {{ file: string; rule: string; reason: string }[]}
 */
export function checkSvelteSource(filePath, source) {
	const violations = [];
	const norm = normalizeSlash(filePath);
	const base = path.basename(filePath);
	const isSvelte = filePath.endsWith('.svelte');
	const code = stripComments(source);

	if (isSvelte) {
		if (NUMBER_INPUT_RE.test(code) && BIND_VALUE_RE.test(code)) {
			violations.push({
				file: filePath,
				rule: 'number-input-bind-value',
				reason:
					'file combines type="number" with bind:value; use a text input with inputmode="numeric" and parse explicitly'
			});
		}

		if (base.endsWith('Dialog.svelte')) {
			if (EFFECT_RE.test(code) && !UNTRACK_RE.test(code) && !source.includes(IGNORE_MARKER)) {
				violations.push({
					file: filePath,
					rule: 'dialog-effect-without-untrack',
					reason:
						'dialog uses $effect( without untrack(; wrap non-reactive reads in untrack() or annotate with // svelte-guard-ignore'
				});
			}
			if (SET_TIMEOUT_RE.test(code) && !CLEAR_TIMEOUT_RE.test(code)) {
				violations.push({
					file: filePath,
					rule: 'dialog-timeout-without-clear',
					reason:
						'dialog uses setTimeout( without clearTimeout; ensure timers are cleared on teardown/reset'
				});
			}
		}

		if (!source.includes(IGNORE_MARKER)) {
			EACH_BARE_KEY_RE.lastIndex = 0;
			let match;
			while ((match = EACH_BARE_KEY_RE.exec(code)) !== null) {
				const expr = match[1].trim();
				const item = match[2];
				if (
					LINE_SPLIT_EXPR_RE.test(expr) ||
					LINE_COLLECTION_EXPR_RE.test(expr) ||
					LINE_ITEM_IDENT_RE.test(item)
				) {
					violations.push({
						file: filePath,
						rule: 'no-text-line-each-key',
						reason:
							'text line content used as {#each} key can throw each_key_duplicate on repeated or blank lines; use an index key such as "as line, idx (idx)"'
					});
					break;
				}
			}
		}
	}

	if (
		!isSafeStorageFile(norm) &&
		BARE_LOCAL_STORAGE_RE.test(code) &&
		!source.includes(IGNORE_MARKER)
	) {
		violations.push({
			file: filePath,
			rule: 'no-bare-local-storage',
			reason:
				'direct localStorage access is forbidden; use getStorageItem/setStorageItem/removeStorageItem from $lib/safeStorage'
		});
	}

	if (
		!isSheetAllowedFile(norm) &&
		(SHEET_IMPORT_RE.test(code) || SHEET_TAG_RE.test(code)) &&
		!source.includes(IGNORE_MARKER)
	) {
		violations.push({
			file: filePath,
			rule: 'no-sheet-component',
			reason:
				'Sheet is forbidden in feature UI (DESIGN.md); use a centered Dialog instead (mobile ui/sidebar drawer is allowlisted)'
		});
	}

	if (LEGACY_PRIMITIVE_IMPORT_RE.test(code)) {
		violations.push({
			file: filePath,
			rule: 'no-legacy-primitives',
			reason:
				'legacy hand-rolled primitive import is forbidden; use shadcn-svelte primitives under $lib/components/ui/*'
		});
	}

	if (TOAST_ERROR_SUCCESS_KEY_RE.test(code)) {
		violations.push({
			file: filePath,
			rule: 'no-error-toast-on-success',
			reason:
				'toast.error() references a success-state i18n key; use toast.success() for successful delete/undo/revoke/action paths'
		});
	}

	return violations;
}

/**
 * Recursively collect `.svelte` and non-test `.ts` files under a directory.
 *
 * @param {string} root
 * @returns {Promise<string[]>}
 */
export async function collectSvelteFiles(root) {
	/** @type {string[]} */
	const files = [];
	/** @type {import('node:fs').Dirent[]} */
	let entries;
	try {
		entries = await fs.readdir(root, { withFileTypes: true });
	} catch (error) {
		throw new Error(
			`check-svelte-guards: cannot read ${root}: ${error instanceof Error ? error.message : String(error)}`
		);
	}
	entries.sort((a, b) => a.name.localeCompare(b.name));
	for (const entry of entries) {
		const entryPath = path.join(root, entry.name);
		if (entry.isDirectory()) {
			files.push(...(await collectSvelteFiles(entryPath)));
		} else if (entry.isFile()) {
			const name = entry.name;
			if (
				name.endsWith('.svelte') ||
				(name.endsWith('.ts') &&
					!name.endsWith('.d.ts') &&
					!name.endsWith('.test.ts') &&
					!name.endsWith('.spec.ts'))
			) {
				files.push(entryPath);
			}
		}
	}
	return files;
}

/**
 * Scan a directory tree of `.svelte` and `.ts` files.
 *
 * @param {string} root
 * @returns {Promise<{ files: string[]; violations: { file: string; rule: string; reason: string }[] }>}
 */
export async function checkSvelteDirectory(root) {
	const files = await collectSvelteFiles(root);
	/** @type {{ file: string; rule: string; reason: string }[]} */
	const violations = [];
	for (const file of files) {
		const source = await fs.readFile(file, 'utf8');
		violations.push(...checkSvelteSource(file, source));
	}
	return { files, violations };
}

async function main() {
	const defaultRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', 'src');
	const root = process.argv[2] ? path.resolve(process.argv[2]) : defaultRoot;
	const { files, violations } = await checkSvelteDirectory(root);

	if (violations.length > 0) {
		console.error(`check-svelte-guards: FAIL (${violations.length} violation(s))`);
		for (const violation of violations) {
			console.error(`  ${violation.file}: [${violation.rule}] ${violation.reason}`);
		}
		process.exitCode = 1;
		return;
	}

	console.log(
		`check-svelte-guards: OK (${files.length} source files scanned; number-input, dialog $effect/untrack, setTimeout/clearTimeout, safeStorage, Sheet, legacy-primitives, toast and text-line each-key guards passed)`
	);
}

const invokedPath = process.argv[1] ? pathToFileURL(path.resolve(process.argv[1])).href : '';
if (invokedPath && invokedPath === import.meta.url) {
	main().catch((error) => {
		console.error(error instanceof Error ? error.message : String(error));
		process.exitCode = 1;
	});
}
