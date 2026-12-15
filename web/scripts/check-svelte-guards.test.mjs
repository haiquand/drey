import { describe, expect, it } from 'vitest';
import { checkSvelteSource } from './check-svelte-guards.mjs';

describe('check-svelte-guards', () => {
	it('flags type="number" combined with bind:value', () => {
		const violations = checkSvelteSource(
			'src/routes/example.svelte',
			'<script>let count = $state(0);</script>\n<input type="number" bind:value={count} />'
		);
		expect(violations.map((v) => v.rule)).toEqual(['number-input-bind-value']);
	});

	it('allows type="number" without bind:value and bind:value without type="number"', () => {
		expect(
			checkSvelteSource('src/routes/a.svelte', '<input type="number" value={count} />')
		).toEqual([]);
		expect(
			checkSvelteSource('src/routes/b.svelte', '<input type="text" bind:value={count} />')
		).toEqual([]);
	});

	it('flags a Dialog $effect without untrack', () => {
		const violations = checkSvelteSource(
			'src/routes/FooDialog.svelte',
			'<script>$effect(() => { x = y; });</script>'
		);
		expect(violations.map((v) => v.rule)).toEqual(['dialog-effect-without-untrack']);
	});

	it('allows a Dialog $effect with untrack or an ignore annotation', () => {
		expect(
			checkSvelteSource(
				'src/routes/FooDialog.svelte',
				'<script>import { untrack } from "svelte"; $effect(() => { const v = untrack(() => x); });</script>'
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/routes/FooDialog.svelte',
				'<script>// svelte-guard-ignore\n$effect(() => { x = y; });</script>'
			)
		).toEqual([]);
	});

	it('flags a Dialog setTimeout without clearTimeout', () => {
		const violations = checkSvelteSource(
			'src/routes/FooDialog.svelte',
			'<script>let timer = setTimeout(() => {}, 100);</script>'
		);
		expect(violations.map((v) => v.rule)).toEqual(['dialog-timeout-without-clear']);
	});

	it('allows a Dialog setTimeout paired with clearTimeout', () => {
		expect(
			checkSvelteSource(
				'src/routes/FooDialog.svelte',
				'<script>let timer = setTimeout(() => {}, 100); clearTimeout(timer);</script>'
			)
		).toEqual([]);
	});
});
