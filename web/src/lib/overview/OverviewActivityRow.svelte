<script lang="ts">
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import {
		activityRunDestination,
		activityRunDisplayName,
		activityRunKind,
		activityStepOperations,
		activityStepSummaryParts,
		formatActivityElapsed,
		type ActivityRunItem
	} from '$lib/runs/activity';
	import ActivityKindChip from '$lib/runs/ActivityKindChip.svelte';
	import ActivityStatusBadge from '$lib/runs/ActivityStatusBadge.svelte';
	import { cn } from '$lib/utils';

	let { item, now }: { item: ActivityRunItem; now: number } = $props();

	const destination = $derived(activityRunDestination(item));
	const kind = $derived(activityRunKind(item));
	const stepSummary = $derived.by(() => {
		if (kind !== 'job') return '';
		const parts = activityStepSummaryParts(item);
		if (parts.count <= 0) return '';
		return i18n.t('activity.runs.stepsSummary', {
			count: parts.count,
			steps: activityStepOperations(item).join(', ')
		});
	});
	const elapsed = $derived(formatActivityElapsed(item, now, i18n.locale));
	const failed = $derived((item.status ?? '').toLowerCase() === 'failed');
	const operationRun = $derived(
		i18n.t('activity.runs.operationRun', {
			operation: i18n.t(
				kind === 'job'
					? 'activity.runs.kind.job'
					: kind === 'backup'
						? 'activity.runs.kind.backup'
						: kind === 'check'
							? 'activity.runs.kind.check'
							: kind === 'forget'
								? 'activity.runs.kind.forget'
								: kind === 'restore'
									? 'activity.runs.kind.restore'
									: 'activity.runs.kind.other'
			)
		})
	);
</script>

<a
	href={destination}
	class={cn(
		'group relative block px-5 py-3.5 text-left transition-colors hover:bg-muted/40 focus-visible:bg-muted/40 focus-visible:outline-none',
		failed && 'border-l-[3px] border-l-rose-500'
	)}
>
	<span class="flex items-start justify-between gap-4">
		<span class="block min-w-0 flex-1">
			<span class="flex flex-wrap items-center gap-2">
				<ActivityStatusBadge status={item.status} />
				<span class="truncate text-sm font-medium group-hover:underline">
					{activityRunDisplayName(item)}
				</span>
				{#if kind === 'job' && item.run_number !== null && item.run_number !== undefined}
					<span class="font-mono text-xs tabular-nums text-muted-foreground">
						#{item.run_number}
					</span>
				{/if}
				<ActivityKindChip {item} />
			</span>
			<span class="mt-1 block truncate font-mono text-xs text-muted-foreground">
				{stepSummary || operationRun}
			</span>
			{#if item.error}
				<span
					class={cn(
						'mt-1 block break-words text-[11px]',
						failed ? 'text-rose-600 dark:text-rose-400' : 'text-amber-600 dark:text-amber-400'
					)}
				>
					{item.error}
				</span>
			{/if}
		</span>
		<span class="block shrink-0 text-right">
			<span
				class="block whitespace-nowrap text-xs tabular-nums text-muted-foreground"
				title={preferences.formatTooltip(item.started_at)}
			>
				{preferences.formatTimestamp(item.started_at, { now: new Date(now) })}
			</span>
			<span class="mt-0.5 block whitespace-nowrap text-[11px] tabular-nums text-muted-foreground">
				{elapsed}
			</span>
		</span>
	</span>
</a>
