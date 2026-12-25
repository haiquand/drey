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

	it('flags bare localStorage access outside safeStorage.ts', () => {
		expect(
			checkSvelteSource('src/lib/foo.svelte.ts', 'const v = localStorage.getItem("k");').map(
				(v) => v.rule
			)
		).toEqual(['no-bare-local-storage']);
		expect(
			checkSvelteSource('src/routes/x.svelte', '<script>globalThis.localStorage.removeItem("k");</script>').map(
				(v) => v.rule
			)
		).toEqual(['no-bare-local-storage']);
	});

	it('allows localStorage inside safeStorage.ts and in comments', () => {
		expect(
			checkSvelteSource('src/lib/safeStorage.ts', 'export const s = globalThis.localStorage;')
		).toEqual([]);
		expect(
			checkSvelteSource('src/lib/other.ts', '// avoid localStorage directly\nexport const x = 1;')
		).toEqual([]);
	});

	it('flags Sheet usage outside the mobile sidebar allowlist', () => {
		expect(
			checkSvelteSource(
				'src/routes/activity/+page.svelte',
				'<script>import * as Sheet from "$lib/components/ui/sheet/index.js";</script><Sheet.Root />'
			).map((v) => v.rule)
		).toEqual(['no-sheet-component']);
		expect(
			checkSvelteSource(
				'src/lib/components/ui/sidebar/sidebar.svelte',
				'<script>import * as Sheet from "$lib/components/ui/sheet/index.js";</script><Sheet.Root />'
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/lib/components/ui/sheet/index.ts',
				'export { default as Sheet } from "./sheet.svelte";'
			)
		).toEqual([]);
	});

	it('flags legacy hand-rolled primitive imports but allows shadcn-svelte ui primitives', () => {
		expect(
			checkSvelteSource(
				'src/routes/x.svelte',
				'<script>import Button from "$lib/components/Button.svelte";</script>'
			).map((v) => v.rule)
		).toEqual(['no-legacy-primitives']);
		expect(
			checkSvelteSource(
				'src/routes/x.svelte',
				'<script>import { Button } from "$lib/components/ui/button/index.js";</script>'
			)
		).toEqual([]);
	});

	it('flags toast.error using success-state i18n keys while allowing catch-block delete errors', () => {
		expect(
			checkSvelteSource(
				'src/routes/sources/[id]/+page.svelte',
				"toast.error(i18n.t('sources.toast.deleted', { name }));"
			).map((v) => v.rule)
		).toEqual(['no-error-toast-on-success']);
		expect(
			checkSvelteSource(
				'src/routes/backups/+page.svelte',
				"toast.error(i18n.t('backups.pauseDialog.toastUndone'));"
			).map((v) => v.rule)
		).toEqual(['no-error-toast-on-success']);
		expect(
			checkSvelteSource(
				'src/routes/settings/CredentialsTab.svelte',
				'toast.error(providerDeleteError);'
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/routes/backups/+page.svelte',
				"toast.error(i18n.t('backups.list.error.action'));"
			)
		).toEqual([]);
	});

	it('catches multiline toast.error, Sheet subpath imports, and localStorage after "//" inside a string', () => {
		expect(
			checkSvelteSource(
				'src/routes/sources/[id]/+page.svelte',
				"toast.error(\n\ti18n.t('sources.toast.deleted', { name })\n);"
			).map((v) => v.rule)
		).toEqual(['no-error-toast-on-success']);
		expect(
			checkSvelteSource(
				'src/routes/activity/+page.svelte',
				'<script>import Sheet from "$lib/components/ui/sheet/sheet.svelte";</script>'
			).map((v) => v.rule)
		).toEqual(['no-sheet-component']);
		expect(
			checkSvelteSource(
				'src/routes/activity/+page.svelte',
				'<script>import Content from "$lib/components/ui/sheet/sheet-content.svelte";</script>'
			).map((v) => v.rule)
		).toEqual(['no-sheet-component']);
		expect(
			checkSvelteSource(
				'src/lib/example.ts',
				"const s = 'a // b'; localStorage.getItem('k');"
			).map((v) => v.rule)
		).toEqual(['no-bare-local-storage']);
	});

	it('flags text line content used as {#each} key', () => {
		expect(
			checkSvelteSource(
				'src/routes/repositories/[id]/+page.svelte',
				"{#each logContent().split('\\n') as line (line)}<div>{line}</div>{/each}"
			).map((v) => v.rule)
		).toEqual(['no-text-line-each-key']);
		expect(
			checkSvelteSource(
				'src/routes/logs.svelte',
				'{#each logLines as entry (entry)}<div>{entry}</div>{/each}'
			).map((v) => v.rule)
		).toEqual(['no-text-line-each-key']);
		expect(
			checkSvelteSource(
				'src/routes/raw.svelte',
				'{#each output.split(/\\r?\\n/) as row (row)}<div>{row}</div>{/each}'
			).map((v) => v.rule)
		).toEqual(['no-text-line-each-key']);
		expect(
			checkSvelteSource(
				'src/routes/item.svelte',
				'{#each rows as line (line)}<div>{line}</div>{/each}'
			).map((v) => v.rule)
		).toEqual(['no-text-line-each-key']);
	});

	it('allows index keys, object property keys, and non-line string lists in {#each}', () => {
		expect(
			checkSvelteSource(
				'src/routes/repositories/[id]/+page.svelte',
				"{#each logContent().split('\\n') as line, idx (idx)}<div>{line}</div>{/each}"
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/routes/snapshots/+page.svelte',
				'{#each pageData.items as snapshot (`${snapshot.repo_id}:${snapshot.id}`)}<div>{snapshot.id}</div>{/each}'
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/routes/settings/+page.svelte',
				'{#each TABS as tab (tab)}<button>{tab}</button>{/each}'
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/routes/backups/+page.svelte',
				'{#each draft.tags as tag (tag)}<span>{tag}</span>{/each}'
			)
		).toEqual([]);
		expect(
			checkSvelteSource(
				'src/routes/ignored.svelte',
				"// svelte-guard-ignore\n{#each logContent().split('\\n') as line (line)}<div>{line}</div>{/each}"
			)
		).toEqual([]);
	});
});
