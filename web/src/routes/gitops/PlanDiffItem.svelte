<script lang="ts">
	import FileCodeIcon from '@lucide/svelte/icons/file-code';
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		fieldDiffSummary,
		formatDiffValue,
		planItemConflictOwner,
		planItemLocation,
		sanitizeFieldDiff,
		type PlanItem
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';

	interface Props {
		item: PlanItem;
	}

	let { item }: Props = $props();

	const action = $derived((item.action ?? '').trim().toLowerCase());
	const location = $derived(planItemLocation(item));
	const owner = $derived(planItemConflictOwner(item));
	const fields = $derived((item.fields ?? []).map((field) => sanitizeFieldDiff(field)));

	const actionLabel = $derived.by(() => {
		switch (action) {
			case 'conflict':
				return i18n.t('gitops.detail.conflictBadge');
			case 'warning':
				return i18n.t('gitops.detail.warningBadge');
			case 'delete':
				return i18n.t('gitops.detail.deleteBadge');
			case 'update':
				return i18n.t('gitops.detail.updateBadge');
			case 'create':
				return i18n.t('gitops.detail.createBadge');
			default:
				return (item.action ?? '').toUpperCase();
		}
	});

	const actionClass = $derived.by(() => {
		switch (action) {
			case 'conflict':
			case 'delete':
				return 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/40 dark:text-rose-300';
			case 'warning':
				return 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300';
			case 'update':
				return 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800/60 dark:bg-sky-950/40 dark:text-sky-300';
			case 'create':
				return 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300';
			default:
				return 'border-border bg-muted text-muted-foreground';
		}
	});

	const rowAccent = $derived(
		action === 'conflict' || action === 'delete'
			? 'border-l-rose-500'
			: action === 'warning'
				? 'border-l-amber-500'
				: action === 'create'
					? 'border-l-emerald-500'
					: 'border-l-sky-500'
	);
</script>

<div
	class={cn(
		'space-y-3 border-b border-l-[3px] border-b-border px-5 py-4 last:border-b-0',
		rowAccent
	)}
	data-plan-item-action={action}
>
	<div class="flex flex-wrap items-center gap-2">
		<span
			class={cn(
				'inline-flex items-center rounded-full border px-2.5 py-0.5 text-[10px] font-semibold uppercase tracking-wide',
				actionClass
			)}
		>
			{actionLabel}
		</span>
		<Badge variant="outline" class="rounded-full text-[10px] font-medium">
			{item.entity_type}
		</Badge>
		<span class="font-mono text-[13px] font-semibold text-foreground">{item.name}</span>
		{#if location}
			<span
				class="inline-flex items-center gap-1 rounded-full border border-border bg-muted/60 px-2 py-0.5 font-mono text-[10px] text-muted-foreground"
				title={location}
				data-location-pill
			>
				<FileCodeIcon class="size-2.5 shrink-0" aria-hidden="true" />
				{location}
			</span>
		{/if}
		{#if owner}
			<span
				class="inline-flex items-center rounded-full border border-rose-200 bg-rose-50 px-2 py-0.5 font-mono text-[10px] font-medium text-rose-700 dark:border-rose-800/60 dark:bg-rose-950/40 dark:text-rose-300"
			>
				{i18n.t('gitops.detail.ownerBadge', { owner })}
			</span>
		{/if}
		{#if item.requires_repo_confirm}
			<span
				class="inline-flex items-center rounded-full border border-amber-200 bg-amber-50 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300"
			>
				{i18n.t('gitops.detail.requiresRepoConfirm')}
			</span>
		{/if}
	</div>

	{#if item.reason}
		<p class="text-xs leading-relaxed text-muted-foreground">{item.reason}</p>
	{/if}

	{#if fields.length > 0}
		<div class="overflow-hidden rounded-xl border border-border">
			<table class="w-full table-fixed text-left text-xs">
				<thead class="bg-muted/50 text-[10px] uppercase tracking-wide text-muted-foreground">
					<tr>
						<th scope="col" class="w-[28%] px-3 py-2 font-medium">
							{i18n.t('gitops.detail.fields.field')}
						</th>
						<th scope="col" class="w-[36%] px-3 py-2 font-medium">
							{i18n.t('gitops.detail.fields.db')}
						</th>
						<th scope="col" class="w-[36%] px-3 py-2 font-medium">
							{i18n.t('gitops.detail.fields.git')}
						</th>
					</tr>
				</thead>
				<tbody>
					{#each fields as field, index (`${field.field}:${index}`)}
						<tr class="border-t border-border align-top" title={fieldDiffSummary(field)}>
							<td class="break-all px-3 py-2 font-mono text-[11px] text-muted-foreground">
								{field.field}
							</td>
							<td
								class={cn(
									'break-all px-3 py-2 font-mono text-[11px]',
									field.secret
										? 'font-semibold text-muted-foreground'
										: 'text-rose-700 dark:text-rose-300'
								)}
							>
								{formatDiffValue(field.old, field.secret)}
							</td>
							<td
								class={cn(
									'break-all px-3 py-2 font-mono text-[11px]',
									field.secret
										? 'font-semibold text-muted-foreground'
										: 'text-emerald-700 dark:text-emerald-300'
								)}
							>
								{formatDiffValue(field.new, field.secret)}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</div>
