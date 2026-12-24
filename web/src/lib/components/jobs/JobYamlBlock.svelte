<script lang="ts">
	import { tokenizeYamlLine, type YamlToken } from '$lib/backups/v3/yaml';
	import { cn } from '$lib/utils';

	interface Props {
		yaml: string;
		title?: string;
		class?: string;
	}

	let { yaml, title = '', class: className = '' }: Props = $props();

	interface HighlightLine {
		tokens: YamlToken[];
	}

	function tokenizeLine(line: string): YamlToken[] {
		const listMatch = /^(\s*-\s+)(.*)$/.exec(line);
		if (!listMatch) return tokenizeYamlLine(line);
		const [, prefix, rest] = listMatch;
		return [
			{ text: prefix, kind: 'punct' },
			...tokenizeYamlLine(rest)
		];
	}

	function tokenClass(kind: YamlToken['kind']): string {
		switch (kind) {
			case 'key':
				return 'text-sky-300';
			case 'string':
				return 'text-emerald-300';
			case 'number':
				return 'text-amber-300';
			case 'punct':
				return 'text-slate-500';
			default:
				return 'text-slate-200';
		}
	}

	const lines = $derived.by((): HighlightLine[] => {
		const normalized = yaml.replace(/\r\n/g, '\n').replace(/\n$/, '');
		if (!normalized) return [];
		return normalized.split('\n').map((line) => ({ tokens: tokenizeLine(line) }));
	});
</script>

<div
	data-slot="code-block"
	class={cn(
		'relative overflow-hidden rounded-2xl border border-border bg-slate-950 text-slate-100 dark:border-slate-800',
		className
	)}
>
	{#if title}
		<div
			class="flex items-center justify-between border-b border-slate-800 bg-slate-900/80 px-4 py-2 text-xs text-slate-400"
		>
			<span class="truncate font-medium text-slate-200">{title}</span>
			<span class="font-mono uppercase tracking-wide">YAML</span>
		</div>
	{/if}
	<pre class="max-h-[34rem] overflow-auto p-4 text-xs leading-relaxed"><code class="font-mono">{#each lines as line, index (index)}<span class="block min-w-max">{#each line.tokens as token, tokenIndex (tokenIndex)}<span class={tokenClass(token.kind)}>{token.text}</span>{/each}</span>{#if index < lines.length - 1}{'\n'}{/if}{/each}</code></pre>
</div>
