<script lang="ts">
	import * as Select from '$lib/components/ui/select';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		page: number;
		pageSize: number;
		total: number;
		summary: string;
		onPageChange: (page: number) => void;
		onPageSizeChange: (pageSize: number) => void;
	}

	let { page, pageSize, total, summary, onPageChange, onPageSizeChange }: Props = $props();

	const totalPages = $derived(Math.max(1, Math.ceil(Math.max(0, total) / Math.max(1, pageSize))));
	const sizes = [10, 20, 50] as const;
</script>

<div
	class="flex flex-col justify-between gap-3 border-t border-border bg-muted/20 px-6 py-3.5 text-xs sm:flex-row sm:items-center"
>
	<span class="tabular-nums text-muted-foreground">{summary}</span>
	<div class="flex flex-wrap items-center gap-2">
		<Select.Root
			type="single"
			value={String(pageSize)}
			onValueChange={(value) => {
				const parsed = Number(value);
				if (Number.isFinite(parsed) && parsed > 0) onPageSizeChange(parsed);
			}}
		>
			<Select.Trigger
				class="h-8 rounded-full text-xs"
				aria-label={i18n.t('pagination.pageSizeLabel')}
			>
				<span>{i18n.t('pagination.pageSize', { n: pageSize })}</span>
			</Select.Trigger>
			<Select.Content>
				{#each sizes as size (size)}
					<Select.Item value={String(size)} label={i18n.t('pagination.pageSize', { n: size })}>
						{i18n.t('pagination.pageSize', { n: size })}
					</Select.Item>
				{/each}
			</Select.Content>
		</Select.Root>
		<Button
			type="button"
			variant="outline"
			size="sm"
			class="rounded-full text-xs"
			disabled={page <= 1}
			onclick={() => onPageChange(Math.max(1, page - 1))}
		>
			{i18n.t('pagination.prev')}
		</Button>
		<Button
			type="button"
			variant="outline"
			size="sm"
			class="rounded-full text-xs"
			disabled={page >= totalPages}
			onclick={() => onPageChange(Math.min(totalPages, page + 1))}
		>
			{i18n.t('pagination.next')}
		</Button>
	</div>
</div>
