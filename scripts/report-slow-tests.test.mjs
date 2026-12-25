import assert from 'node:assert/strict';
import test from 'node:test';
import { analyzeGoTestJSON, formatMarkdownReport } from './report-slow-tests.mjs';

test('deduplicates parent tests, sorts top tests/packages, preserves failure/race outputs, and emits soft warnings', () => {
	const sample = [
		{ Time: '2026-12-25T00:00:00.000Z', Action: 'run', Package: 'example.com/a', Test: 'TestParent' },
		{ Time: '2026-12-25T00:00:00.100Z', Action: 'run', Package: 'example.com/a', Test: 'TestParent/sub1' },
		{ Time: '2026-12-25T00:00:12.100Z', Action: 'pass', Package: 'example.com/a', Test: 'TestParent/sub1', Elapsed: 12.0 },
		{ Time: '2026-12-25T00:00:15.100Z', Action: 'pass', Package: 'example.com/a', Test: 'TestParent/sub2', Elapsed: 3.0 },
		{ Time: '2026-12-25T00:00:15.200Z', Action: 'pass', Package: 'example.com/a', Test: 'TestParent', Elapsed: 15.2 },
		{ Time: '2026-12-25T00:00:15.250Z', Action: 'output', Package: 'example.com/b', Test: 'TestBroken', Output: '    foo_test.go:42: got 500, want 503\n' },
		{ Time: '2026-12-25T00:00:15.260Z', Action: 'output', Package: 'example.com/b', Test: 'TestBroken', Output: 'WARNING: DATA RACE\nWrite at 0x00c000123456\n' },
		{ Time: '2026-12-25T00:00:15.300Z', Action: 'fail', Package: 'example.com/b', Test: 'TestBroken', Elapsed: 1.5 },
		{ Time: '2026-12-25T00:00:15.300Z', Action: 'pass', Package: 'example.com/a', Elapsed: 15.3 },
		{ Time: '2026-12-25T00:00:15.350Z', Action: 'output', Package: 'example.com/b', Output: 'FAIL\texample.com/b\t2.100s\n' },
		{ Time: '2026-12-25T00:02:10.000Z', Action: 'fail', Package: 'example.com/b', Elapsed: 2.1 },
		'not-json-line'
	]
		.map((entry) => (typeof entry === 'string' ? entry : JSON.stringify(entry)))
		.join('\n');

	const report = analyzeGoTestJSON(sample, { slowTestWarnSec: 10, slowSuiteWarnSec: 120 });

	assert.equal(report.totalLeafTests, 3);
	assert.deepEqual(
		report.slowestTests.map((t) => t.test),
		['TestParent/sub1', 'TestParent/sub2', 'TestBroken']
	);
	assert.equal(report.totalPackages, 2);
	assert.deepEqual(
		report.slowestPackages.map((p) => p.pkg),
		['example.com/a', 'example.com/b']
	);
	assert.equal(report.failures.length, 2);
	assert.match(report.failures[0].output, /got 500, want 503/);
	assert.match(report.failures[0].output, /WARNING: DATA RACE/);
	assert.equal(report.warnings.length, 2);
	assert.ok(report.wallSeconds > 129 && report.wallSeconds < 131);

	const md = formatMarkdownReport(report);
	assert.match(md, /Slowest Top 10 Leaf Tests/);
	assert.match(md, /Slowest Top 5 Packages/);
	assert.match(md, /TestParent\/sub1/);
	assert.doesNotMatch(md, /`TestParent`/);
	assert.match(md, /foo_test\.go:42: got 500, want 503/);
	assert.match(md, /WARNING: DATA RACE/);
	assert.match(md, /Soft Threshold Warnings/);
});

test('default suite warn threshold does not warn on 108s CI run', () => {
	const sample = [
		{ Time: '2026-12-25T00:00:00.000Z', Action: 'run', Package: 'example.com/a', Test: 'TestFast' },
		{ Time: '2026-12-25T00:01:48.000Z', Action: 'pass', Package: 'example.com/a', Test: 'TestFast', Elapsed: 1.0 },
		{ Time: '2026-12-25T00:01:48.000Z', Action: 'pass', Package: 'example.com/a', Elapsed: 108.0 }
	]
		.map((entry) => JSON.stringify(entry))
		.join('\n');

	const report = analyzeGoTestJSON(sample);
	assert.equal(report.warnings.length, 0);
});
