#!/usr/bin/env node
// Parses `go test -json` output and reports the Top 10 slowest leaf tests,
// Top 5 slowest packages, and full failure/race outputs (issue #226).
// Pure Node ESM with zero dependencies.
// Threshold warnings are soft (never fail CI on runner jitter).
import { appendFileSync, readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

const DEFAULT_TOP_TESTS = 10;
const DEFAULT_TOP_PACKAGES = 5;
const DEFAULT_SLOW_TEST_WARN_SEC = 10;
const DEFAULT_SLOW_SUITE_WARN_SEC = 120;
const MAX_FAILURE_OUTPUT_LINES = 120;

/**
 * Parse NDJSON lines produced by `go test -json`.
 *
 * @param {string} raw
 * @param {{
 *   topTests?: number;
 *   topPackages?: number;
 *   slowTestWarnSec?: number;
 *   slowSuiteWarnSec?: number;
 * }} [options]
 */
export function analyzeGoTestJSON(raw, options = {}) {
	const topTests = options.topTests ?? DEFAULT_TOP_TESTS;
	const topPackages = options.topPackages ?? DEFAULT_TOP_PACKAGES;
	const slowTestWarnSec = options.slowTestWarnSec ?? DEFAULT_SLOW_TEST_WARN_SEC;
	const slowSuiteWarnSec = options.slowSuiteWarnSec ?? DEFAULT_SLOW_SUITE_WARN_SEC;

	/** @type {{ pkg: string; test: string; elapsed: number; status: string }[]} */
	const allTests = [];
	/** @type {{ pkg: string; elapsed: number; status: string }[]} */
	const packages = [];
	/** @type {{ header: string; output: string }[]} */
	const failures = [];
	/** @type {Map<string, string[]>} */
	const outputBuffers = new Map();

	let minTs = Infinity;
	let maxTs = -Infinity;
	const parentKeys = new Set();

	const appendOutput = (key, text) => {
		if (!text) return;
		let buf = outputBuffers.get(key);
		if (!buf) {
			buf = [];
			outputBuffers.set(key, buf);
		}
		buf.push(text);
		if (buf.length > MAX_FAILURE_OUTPUT_LINES) {
			buf.shift();
		}
	};

	for (const line of raw.split(/\r?\n/)) {
		const trimmed = line.trim();
		if (!trimmed) continue;
		/** @type {{ Time?: string; Action?: string; Package?: string; Test?: string; Elapsed?: number; Output?: string }} */
		let ev;
		try {
			ev = JSON.parse(trimmed);
		} catch {
			continue;
		}
		if (ev.Time) {
			const ms = Date.parse(ev.Time);
			if (!Number.isNaN(ms)) {
				if (ms < minTs) minTs = ms;
				if (ms > maxTs) maxTs = ms;
			}
		}
		const pkg = ev.Package ?? '';
		const bufKey = ev.Test ? `${pkg}::${ev.Test}` : `${pkg}::`;
		if (ev.Action === 'output' && typeof ev.Output === 'string') {
			appendOutput(bufKey, ev.Output);
			continue;
		}
		if (ev.Action === 'pass' || ev.Action === 'fail') {
			const elapsed = typeof ev.Elapsed === 'number' ? ev.Elapsed : 0;
			if (ev.Test) {
				allTests.push({ pkg, test: ev.Test, elapsed, status: ev.Action });
				const slash = ev.Test.lastIndexOf('/');
				if (slash > 0) {
					parentKeys.add(`${pkg}::${ev.Test.slice(0, slash)}`);
				}
				if (ev.Action === 'fail') {
					const output = (outputBuffers.get(bufKey) ?? []).join('').trimEnd();
					failures.push({
						header: `FAIL ${pkg} ${ev.Test} (${elapsed.toFixed(2)}s)`,
						output
					});
				}
			} else if (pkg) {
				packages.push({ pkg, elapsed, status: ev.Action });
				if (ev.Action === 'fail') {
					const output = (outputBuffers.get(bufKey) ?? []).join('').trimEnd();
					failures.push({
						header: `FAIL ${pkg} (${elapsed.toFixed(2)}s)`,
						output
					});
				}
			}
			// Drop buffers for passing tests to keep memory flat on large suites.
			if (ev.Action === 'pass') {
				outputBuffers.delete(bufKey);
			}
		}
	}

	// Keep leaf tests so a parent test does not double-count alongside its subtests.
	// Also propagate ancestor markers for deeply nested subtests.
	const ancestorKeys = new Set();
	for (const entry of allTests) {
		let name = entry.test;
		while (true) {
			const slash = name.lastIndexOf('/');
			if (slash <= 0) break;
			name = name.slice(0, slash);
			ancestorKeys.add(`${entry.pkg}::${name}`);
		}
	}
	const leafTests = allTests.filter(
		(entry) => !parentKeys.has(`${entry.pkg}::${entry.test}`) && !ancestorKeys.has(`${entry.pkg}::${entry.test}`)
	);

	leafTests.sort((a, b) => b.elapsed - a.elapsed || a.pkg.localeCompare(b.pkg) || a.test.localeCompare(b.test));
	packages.sort((a, b) => b.elapsed - a.elapsed || a.pkg.localeCompare(b.pkg));

	const slowestTests = leafTests.slice(0, topTests);
	const slowestPackages = packages.slice(0, topPackages);
	const wallSeconds = Number.isFinite(minTs) && Number.isFinite(maxTs) && maxTs >= minTs ? (maxTs - minTs) / 1000 : 0;

	/** @type {string[]} */
	const warnings = [];
	for (const entry of slowestTests) {
		if (entry.elapsed > slowTestWarnSec) {
			warnings.push(
				`Slow Go test (${entry.elapsed.toFixed(2)}s > ${slowTestWarnSec}s threshold): ${entry.pkg} ${entry.test}`
			);
		}
	}
	if (wallSeconds > slowSuiteWarnSec) {
		warnings.push(
			`Slow Go test suite wall time (${wallSeconds.toFixed(1)}s > ${slowSuiteWarnSec}s threshold)`
		);
	}

	return {
		slowestTests,
		slowestPackages,
		wallSeconds,
		totalLeafTests: leafTests.length,
		totalPackages: packages.length,
		failures,
		warnings
	};
}

/**
 * Format analysis result as Markdown for stdout and $GITHUB_STEP_SUMMARY.
 *
 * @param {ReturnType<typeof analyzeGoTestJSON>} report
 */
export function formatMarkdownReport(report) {
	const lines = [
		'### Go Test Timing Summary',
		'',
		`- Leaf tests: **${report.totalLeafTests}** | Packages: **${report.totalPackages}** | Wall time: **${report.wallSeconds.toFixed(2)}s**`,
		''
	];

	if (report.failures.length > 0) {
		lines.push('#### Failures', '');
		for (const f of report.failures) {
			lines.push(`- **${f.header}**`);
			if (f.output) {
				lines.push('', '```text', f.output, '```', '');
			}
		}
		lines.push('');
	}

	lines.push('#### Slowest Top 10 Leaf Tests', '', '| # | Elapsed (s) | Status | Package | Test |', '| ---: | ---: | :---: | :--- | :--- |');
	if (report.slowestTests.length === 0) {
		lines.push('| 1 | 0.00 | - | - | *(no test events)* |');
	} else {
		report.slowestTests.forEach((entry, idx) => {
			lines.push(
				`| ${idx + 1} | ${entry.elapsed.toFixed(2)} | ${entry.status} | \`${entry.pkg}\` | \`${entry.test}\` |`
			);
		});
	}

	lines.push('', '#### Slowest Top 5 Packages', '', '| # | Elapsed (s) | Status | Package |', '| ---: | ---: | :---: | :--- |');
	if (report.slowestPackages.length === 0) {
		lines.push('| 1 | 0.00 | - | *(no package events)* |');
	} else {
		report.slowestPackages.forEach((entry, idx) => {
			lines.push(`| ${idx + 1} | ${entry.elapsed.toFixed(2)} | ${entry.status} | \`${entry.pkg}\` |`);
		});
	}

	if (report.warnings.length > 0) {
		lines.push('', '#### Soft Threshold Warnings', '');
		for (const w of report.warnings) {
			lines.push(`- ${w}`);
		}
	}

	lines.push('');
	return lines.join('\n');
}

function parsePositiveNumber(value, fallback) {
	if (!value) return fallback;
	const n = Number(value);
	return Number.isFinite(n) && n > 0 ? n : fallback;
}

function main() {
	const inputPath = process.argv[2];
	const raw = inputPath ? readFileSync(inputPath, 'utf8') : readFileSync(0, 'utf8');
	const report = analyzeGoTestJSON(raw, {
		slowTestWarnSec: parsePositiveNumber(process.env.SLOW_TEST_WARN_SEC, DEFAULT_SLOW_TEST_WARN_SEC),
		slowSuiteWarnSec: parsePositiveNumber(process.env.SLOW_SUITE_WARN_SEC, DEFAULT_SLOW_SUITE_WARN_SEC)
	});
	const markdown = formatMarkdownReport(report);
	process.stdout.write(markdown);
	if (process.env.GITHUB_ACTIONS === 'true') {
		for (const w of report.warnings) {
			process.stdout.write(`::warning::${w}\n`);
		}
	}
	if (process.env.GITHUB_STEP_SUMMARY) {
		appendFileSync(process.env.GITHUB_STEP_SUMMARY, markdown + '\n', 'utf8');
	}
}

const invokedPath = process.argv[1] ? pathToFileURL(process.argv[1]).href : '';
if (invokedPath && invokedPath === import.meta.url) {
	main();
}
