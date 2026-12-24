<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import Clock3Icon from '@lucide/svelte/icons/clock-3';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		HOOK_TRIGGERS,
		jobHookStripItems,
		type Job,
		type JobHookCatalogEntry,
		type JobHookStripItem,
		type JobRun
	} from '$lib/jobs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		job: Pick<Job, 'hooks'>;
		run?: JobRun | null;
		hookCatalog?: ReadonlyArray<JobHookCatalogEntry> | null;
		catalogError?: boolean;
		class?: string;
	}

	let {
		job,
		run = null,
		hookCatalog = null,
		catalogError = false,
		class: className = ''
	}: Props = $props();

	const items = $derived(jobHookStripItems(job, run, hookCatalog));
	const grouped = $derived(
		HOOK_TRIGGERS.map((trigger) => ({
			trigger,
			items: items.filter((item) => item.trigger === trigger)
		})).filter((group) => group.items.length > 0)
	);

	function triggerLabel(trigger: string): string {
		if (trigger === 'on_start') return i18n.t('jobs.hooks.on_start');
		if (trigger === 'on_success') return i18n.t('jobs.hooks.on_success');
		return i18n.t('jobs.hooks.on_failure');
	}

	function statusLabel(item: JobHookStripItem): string {
		switch (item.status) {
			case 'success':
				return i18n.t('jobs.hooks.status.success');
			case 'warning':
				return i18n.t('jobs.hooks.status.warning');
			case 'not_applicable':
				return item.enabled
					? i18n.t('jobs.hooks.status.notApplicable')
					: i18n.t('jobs.hooks.status.disabled');
			default:
				return i18n.t('jobs.hooks.status.pending');
		}
	}

	function displayLabel(item: JobHookStripItem): string {
		return item.unresolved ? i18n.t('jobs.hooks.unresolved') : item.label;
	}

	function toneClass(item: JobHookStripItem): string {
		switch (item.status) {
			case 'success':
				return 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/30 dark:text-emerald-300';
			case 'warning':
				return 'border-amber-300 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/30 dark:text-amber-300';
			case 'not_applicable':
				return 'border-border bg-muted/50 text-muted-foreground';
			default:
				return 'border-border bg-card text-foreground';
		}
	}
</script>

<div
	class={cn(
		'flex flex-wrap items-center gap-x-6 gap-y-2.5 rounded-2xl border border-border bg-card px-4 py-3',
		className
	)}
	aria-label={i18n.t('jobs.hooks.aria')}
	data-job-hooks
>
	<span class="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
		{i18n.t('jobs.hooks.title')}
	</span>
	{#if catalogError}
		<span class="text-[11px] text-amber-600 dark:text-amber-400">
			{i18n.t('jobs.hooks.catalogUnavailable')}
		</span>
	{/if}
	{#if grouped.length === 0}
		<span class="text-xs text-muted-foreground">{i18n.t('jobs.hooks.empty')}</span>
	{:else}
		{#each grouped as group (group.trigger)}
			<div class="flex flex-wrap items-center gap-2">
				<span class="font-mono text-[11px] text-muted-foreground">{triggerLabel(group.trigger)}</span>
				{#each group.items as item (`${item.trigger}:${item.kind}:${item.hookId ?? item.label}`)}
					{@const pillClass = cn(
						'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium',
						toneClass(item)
					)}
					{#if item.tooltip}
						<Tooltip.Root>
							<Tooltip.Trigger>
								{#snippet child({ props })}
									<span
										{...props}
										class={pillClass}
										title={item.tooltip}
										data-hook-label={displayLabel(item)}
										data-hook-status={item.status}
									>
										{#if item.status === 'warning'}
											<TriangleAlertIcon class="size-3.5 shrink-0" aria-hidden="true" />
										{:else}
											<CheckIcon class="size-3.5 shrink-0" aria-hidden="true" />
										{/if}
										<span class="font-mono">{displayLabel(item)}</span>
										<span class="sr-only">{statusLabel(item)}</span>
									</span>
								{/snippet}
							</Tooltip.Trigger>
							<Tooltip.Content>{item.tooltip}</Tooltip.Content>
						</Tooltip.Root>
					{:else}
						<span
							class={pillClass}
							title={`${displayLabel(item)} · ${statusLabel(item)}`}
							data-hook-label={displayLabel(item)}
							data-hook-status={item.status}
						>
							{#if item.status === 'success'}
								<CheckIcon class="size-3.5 shrink-0" aria-hidden="true" />
							{:else if item.status === 'warning'}
								<TriangleAlertIcon class="size-3.5 shrink-0" aria-hidden="true" />
							{:else if item.status === 'pending'}
								<Clock3Icon class="size-3.5 shrink-0" aria-hidden="true" />
							{:else}
								<MinusIcon class="size-3.5 shrink-0" aria-hidden="true" />
							{/if}
							<span class="font-mono">{displayLabel(item)}</span>
							<span class="sr-only">{statusLabel(item)}</span>
						</span>
					{/if}
				{/each}
			</div>
		{/each}
	{/if}
</div>
