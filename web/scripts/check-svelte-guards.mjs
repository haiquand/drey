#!/usr/bin/env node
// Deterministic static guards for Svelte 5 patterns that are easy to regress
// (issue #77, Spec §2). Pure Node ESM with zero external dependencies.
import { promises as fs } from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const NUMBER_INPUT_RE = /\btype\s*=\s*(?:"number"|'number')/;
const BIND_VALUE_RE = /\bbind:value\b/;
const EFFECT_RE = /\$effect\s*\(/;
const UNTRACK_RE = /\buntrack\s*\(/;
const SET_TIMEOUT_RE = /\bsetTimeout\s*\(/;
const CLEAR_TIMEOUT_RE = /\bclearTimeout\s*\(/;
const IGNORE_MARKER = '// svelte-guard-ignore';

/**
 * Check one Svelte source file and return its guard violations.
 *
 * @param {string} filePath
 * @param {string} source
 * @returns {{ file: string; rule: string; reason: string }[]}
 */
export function checkSvelteSource(filePath, source) {
	const violations = [];
	const base = path.basename(filePath);

	if (NUMBER_INPUT_RE.test(source) && BIND_VALUE_RE.test(source)) {
		violations.push({
			file: filePath,
			rule: 'number-input-bind-value',
			reason:
				'file combines type="number" with bind:value; use a text input with inputmode="numeric" and parse explicitly'
		});
	}

	if (base.endsWith('Dialog.svelte')) {
		if (EFFECT_RE.test(source) && !UNTRACK_RE.test(source) && !source.includes(IGNORE_MARKER)) {
			violations.push({
				file: filePath,
				rule: 'dialog-effect-without-untrack',
				reason:
					'dialog uses $effect( without untrack(; wrap non-reactive reads in untrack() or annotate with // svelte-guard-ignore'
			});
		}
		if (SET_TIMEOUT_RE.test(source) && !CLEAR_TIMEOUT_RE.test(source)) {
			violations.push({
				file: filePath,
				rule: 'dialog-timeout-without-clear',
				reason:
					'dialog uses setTimeout( without clearTimeout; ensure timers are cleared on teardown/reset'
			});
		}
	}

	return violations;
}

/**
 * Recursively collect `.svelte` files under a directory.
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
		} else if (entry.isFile() && entry.name.endsWith('.svelte')) {
			files.push(entryPath);
		}
	}
	return files;
}

/**
 * Scan a directory tree of `.svelte` files.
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
		`check-svelte-guards: OK (${files.length} Svelte files scanned; number-input, dialog $effect/untrack and setTimeout/clearTimeout guards passed)`
	);
}

const invokedPath = process.argv[1] ? pathToFileURL(path.resolve(process.argv[1])).href : '';
if (invokedPath && invokedPath === import.meta.url) {
	main().catch((error) => {
		console.error(error instanceof Error ? error.message : String(error));
		process.exitCode = 1;
	});
}
