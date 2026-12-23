<script lang="ts">
	import GitCommitHorizontalIcon from '@lucide/svelte/icons/git-commit-horizontal';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import LockIcon from '@lucide/svelte/icons/lock';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		commitPillState,
		shortCommitSha,
		type GitSync,
		type SyncPlan
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		sync: Pick<
			GitSync,
			| 'applying'
			| 'applying_commit_sha'
			| 'last_commit_sha'
			| 'remote_head_sha'
			| 'last_status'
			| 'scan_paths'
		>;
		plan?: SyncPlan | null;
		prefix?: boolean;
		showOutsideHint?: boolean;
		class?: string;
	}

	let {
		sync,
		plan = null,
		prefix = false,
		showOutsideHint = false,
		class: className = ''
	}: Props = $props();

	const state = $derived(commitPillState(sync, plan));
	const scanPathsText = $derived((sync.scan_paths ?? ['.']).join(', ') || '.');
	const outsideHint = $derived(
		state.kind === 'outside_head'
			? i18n.t('gitops.commit.outsideHeadHint', {
					head: shortCommitSha(state.remoteHeadSha),
					paths: scanPathsText,
					sha: shortCommitSha(state.appliedSha)
				})
			: ''
	);
</script>

{#if state.kind === 'applying'}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-amber-200 bg-amber-50 px-2.5 py-0.5 font-mono text-[11px] font-medium text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300',
			className
		)}
		data-commit-state="applying"
	>
		<LockIcon class="size-3 shrink-0" aria-hidden="true" />
		<Loader2Icon class="size-3 shrink-0 animate-spin" aria-hidden="true" />
		<span>{i18n.t('gitops.commit.applying', { sha: shortCommitSha(state.applyingSha) })}</span>
	</span>
{:else if state.kind === 'outside_head'}
	<span class={cn('inline-flex flex-wrap items-center gap-1.5', className)}>
		<span
			class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-amber-300 bg-amber-50/80 px-2.5 py-0.5 font-mono text-[11px] font-medium text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/30 dark:text-amber-300"
			title={outsideHint}
			data-commit-state="outside_head"
		>
			<GitCommitHorizontalIcon class="size-3 shrink-0" aria-hidden="true" />
			<span>
				{prefix
					? i18n.t('gitops.commit.applied', { sha: shortCommitSha(state.appliedSha) })
					: shortCommitSha(state.appliedSha)}
			</span>
		</span>
		{#if showOutsideHint}
			<span class="text-[11px] text-amber-700/90 dark:text-amber-300/90">{outsideHint}</span>
		{/if}
	</span>
{:else if state.kind === 'planned'}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-border bg-card px-2.5 py-0.5 font-mono text-[11px] font-medium text-foreground',
			className
		)}
		data-commit-state="planned"
	>
		<GitCommitHorizontalIcon class="size-3 shrink-0 text-muted-foreground" aria-hidden="true" />
		{#if state.appliedSha && state.appliedSha !== state.plannedSha}
			<span>{i18n.t('gitops.commit.applied', { sha: shortCommitSha(state.appliedSha) })}</span>
			<span class="text-muted-foreground" aria-hidden="true">→</span>
		{/if}
		<span
			class={cn(
				'font-semibold',
				sync.last_status === 'pending_approval'
					? 'text-amber-700 dark:text-amber-300'
					: 'text-rose-700 dark:text-rose-300'
			)}
		>
			{i18n.t('gitops.commit.planned', { sha: shortCommitSha(state.plannedSha) })}
		</span>
	</span>
{:else}
	<span
		class={cn(
			'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-border bg-muted/50 px-2.5 py-0.5 font-mono text-[11px] font-medium text-foreground',
			className
		)}
		title={state.appliedSha
			? i18n.t('gitops.commit.applied', { sha: shortCommitSha(state.appliedSha) })
			: i18n.t('gitops.commit.none')}
		data-commit-state="applied"
	>
		<GitCommitHorizontalIcon class="size-3 shrink-0 text-muted-foreground" aria-hidden="true" />
		<span>
			{state.appliedSha && prefix
				? i18n.t('gitops.commit.applied', { sha: shortCommitSha(state.appliedSha) })
				: shortCommitSha(state.appliedSha)}
		</span>
	</span>
{/if}
