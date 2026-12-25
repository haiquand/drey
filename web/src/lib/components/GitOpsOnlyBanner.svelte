<script lang="ts">
	import LockIcon from '@lucide/svelte/icons/lock';
	import GitBranchIcon from '@lucide/svelte/icons/git-branch';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		variant?: 'banner' | 'page';
		backHref?: string;
		backLabel?: string;
		class?: string;
	}

	let { variant = 'banner', backHref = '', backLabel = '', class: className = '' }: Props = $props();
</script>

{#if variant === 'page'}
	<div
		data-testid="gitops-only-locked-page"
		class={cn(
			'space-y-4 rounded-2xl border border-zinc-300 border-l-[3px] border-l-zinc-500 bg-zinc-100/80 p-6 dark:border-zinc-700 dark:border-l-zinc-400 dark:bg-zinc-900/60',
			className
		)}
	>
		<div class="flex items-start gap-3">
			<span
				class="flex size-9 shrink-0 items-center justify-center rounded-full bg-zinc-200 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-200"
			>
				<LockIcon class="size-4" aria-hidden="true" />
			</span>
			<div class="min-w-0 space-y-1">
				<h2 class="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
					{i18n.t('gitopsOnly.lockedPageTitle')}
				</h2>
				<p class="text-xs leading-relaxed text-zinc-600 dark:text-zinc-400">
					{i18n.t('gitopsOnly.lockedPageDescription')}
				</p>
			</div>
		</div>
		<div class="flex flex-wrap items-center gap-2 pt-1">
			{#if backHref}
				<Button href={backHref} variant="outline" size="sm" class="rounded-full bg-card">
					{backLabel || i18n.t('gitopsOnly.backToList')}
				</Button>
			{/if}
			<Button href="/gitops" size="sm" class="rounded-full">
				<GitBranchIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('gitopsOnly.goToGitops')}
			</Button>
		</div>
	</div>
{:else}
	<div
		data-testid="gitops-only-banner"
		class={cn(
			'flex flex-col gap-3 rounded-2xl border border-l-[3px] border-zinc-300 border-l-zinc-500 bg-zinc-100/80 px-5 py-3.5 dark:border-zinc-700 dark:border-l-zinc-400 dark:bg-zinc-900/60 sm:flex-row sm:items-center sm:justify-between',
			className
		)}
	>
		<div class="flex items-start gap-3 text-xs">
			<LockIcon
				class="mt-0.5 size-4 shrink-0 text-zinc-600 dark:text-zinc-400"
				aria-hidden="true"
			/>
			<div class="min-w-0">
				<p class="font-semibold text-zinc-900 dark:text-zinc-100">
					{i18n.t('gitopsOnly.bannerTitle')}
				</p>
				<p class="mt-0.5 leading-relaxed text-zinc-600 dark:text-zinc-400">
					{i18n.t('gitopsOnly.bannerDescription')}
				</p>
			</div>
		</div>
		<Button
			href="/gitops"
			variant="outline"
			size="sm"
			class="shrink-0 self-start rounded-full bg-card sm:self-auto"
		>
			<GitBranchIcon class="size-3.5" aria-hidden="true" />
			{i18n.t('gitopsOnly.goToGitops')}
		</Button>
	</div>
{/if}
