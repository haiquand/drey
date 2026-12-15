<script lang="ts">
	import { onDestroy } from 'svelte';
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { Button } from '$lib/components/ui/button';
	import { cn } from '$lib/utils';

	interface Props {
		code: string;
		language?: string;
		title?: string;
		class?: string;
	}

	let { code, language = '', title = '', class: className = '' }: Props = $props();

	let copied = $state(false);
	let copyTimer: ReturnType<typeof setTimeout> | null = null;

	async function copyCode(): Promise<void> {
		if (!code) return;
		try {
			if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(code);
			} else if (typeof document !== 'undefined') {
				const area = document.createElement('textarea');
				area.value = code;
				area.style.position = 'fixed';
				area.style.opacity = '0';
				document.body.appendChild(area);
				area.select();
				document.execCommand('copy');
				area.remove();
			}
			copied = true;
			if (copyTimer) clearTimeout(copyTimer);
			copyTimer = setTimeout(() => (copied = false), 1500);
		} catch {
			copied = false;
		}
	}

	onDestroy(() => {
		if (copyTimer) clearTimeout(copyTimer);
	});
</script>

<div
	data-slot="code-block"
	class={cn(
		'relative overflow-hidden rounded-lg border border-slate-200 bg-slate-950 text-slate-100 dark:border-slate-800',
		className
	)}
>
	{#if title || language}
		<div
			class="flex items-center justify-between gap-2 border-b border-slate-800 bg-slate-900/80 px-4 py-2 pr-12 text-xs text-slate-400"
		>
			<span class="truncate font-medium text-slate-200">{title}</span>
			{#if language}<span class="font-mono uppercase tracking-wide">{language}</span>{/if}
		</div>
	{/if}
	<Button
		variant="ghost"
		size="icon-sm"
		class="absolute right-2 top-2 text-slate-300 hover:bg-slate-800 hover:text-slate-50"
		onclick={copyCode}
		aria-label="Copy code"
		title={copied ? 'Copied' : 'Copy code'}
	>
		{#if copied}<CheckIcon />{:else}<CopyIcon />{/if}
	</Button>
	<pre class="max-h-[28rem] overflow-auto p-4 text-xs leading-relaxed"><code class="font-mono">{code}</code></pre>
</div>
