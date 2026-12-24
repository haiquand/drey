<script lang="ts">
	import BanIcon from '@lucide/svelte/icons/ban';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import { i18n } from '$lib/i18n/index.svelte';
	import { agentStatusMeta, type Agent } from '$lib/agents/flow';
	import { cn } from '$lib/utils';

	let {
		agent,
		class: className = ''
	}: { agent: Pick<Agent, 'online' | 'revoked_at' | 'last_seen_at'>; class?: string } = $props();

	const meta = $derived(agentStatusMeta(agent));
</script>

{#if meta.kind === 'online'}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-emerald-200/80 bg-emerald-50 px-2.5 py-0.5 text-[11px] font-medium text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/50 dark:text-emerald-400',
			className
		)}
	>
		<span class="relative flex size-1.5" aria-hidden="true">
			<span class="absolute inline-flex size-full animate-ping rounded-full bg-emerald-400 opacity-75"></span>
			<span class="relative inline-flex size-1.5 rounded-full bg-emerald-500"></span>
		</span>
		{i18n.t(meta.labelKey)}
	</span>
{:else if meta.kind === 'offline'}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-zinc-200 bg-zinc-100 px-2.5 py-0.5 text-[11px] font-medium text-zinc-600 dark:border-zinc-700 dark:bg-zinc-800/80 dark:text-zinc-400',
			className
		)}
	>
		<span class="size-1.5 rounded-full bg-zinc-400" aria-hidden="true"></span>
		{i18n.t(meta.labelKey)}
	</span>
{:else if meta.kind === 'waiting'}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-zinc-300 bg-card px-2.5 py-0.5 text-[11px] font-medium text-zinc-600 dark:border-zinc-700 dark:text-zinc-300',
			className
		)}
	>
		<ClockIcon class="size-3" aria-hidden="true" />
		{i18n.t(meta.labelKey)}
	</span>
{:else}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-zinc-200 bg-zinc-100 px-2.5 py-0.5 text-[11px] font-medium text-zinc-500 dark:border-zinc-700 dark:bg-zinc-800/60 dark:text-zinc-500',
			className
		)}
	>
		<BanIcon class="size-3" aria-hidden="true" />
		{i18n.t(meta.labelKey)}
	</span>
{/if}
