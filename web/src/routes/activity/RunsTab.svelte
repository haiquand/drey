<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import ArchiveIcon from '@lucide/svelte/icons/archive';
	import SearchIcon from '@lucide/svelte/icons/search';
	import SquareIcon from '@lucide/svelte/icons/square';
	import ScrollTextIcon from '@lucide/svelte/icons/scroll-text';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Input } from '$lib/components/ui/input';
	import * as Select from '$lib/components/ui/select';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { describeError } from '$lib/syncs/flow';
	import { cn } from '$lib/utils';
	import { createActivityApi } from '$lib/runs/activity-client';
	import {
		activityLogLineClass,
		activityLogLines,
		activityOperationLabelKey,
		activityRunDestination,
		activityRunDisplayName,
		activityRunKind,
		activityRunKindLabelKey,
		activityStepOperations,
		activityStepSummaryParts,
		formatActivityElapsed,
		normalizeActivityKind,
		normalizeActivityStatus,
		type ActivityKindFilter,
		type ActivityRunItem,
		type ActivityStatusFilter
	} from '$lib/runs/activity';
	import ActivityKindChip from '$lib/runs/ActivityKindChip.svelte';
	import ActivityStatusBadge from '$lib/runs/ActivityStatusBadge.svelte';
	import Pagination from './Pagination.svelte';

	const api = createActivityApi();

	let kind = $state<ActivityKindFilter>('all');
	let status = $state<ActivityStatusFilter>(
		normalizeActivityStatus(page.url.searchParams.get('status'))
	);
	let query = $state('');
	let pageNumber = $state(1);
	let pageSize = $state(20);
	let items = $state<ActivityRunItem[]>([]);
	let total = $state(0);
	let loading = $state(true);
	let error = $state<string | null>(null);
	let now = $state(Date.now());

	let cancelOpen = $state(false);
	let cancelTarget = $state<ActivityRunItem | null>(null);
	let cancelBusy = $state(false);
	let cancelError = $state<string | null>(null);

	let logOpen = $state(false);
	let logTarget = $state<ActivityRunItem | null>(null);
	let logLoading = $state(false);
	let logAvailable = $state(false);
	let logLines = $state<string[]>([]);

	let seq = 0;
	let destroyed = false;
	let searchTimer: ReturnType<typeof setTimeout> | null = null;

	const kindOptions: { value: ActivityKindFilter; labelKey:
		| 'activity.runs.filter.kind.all'
		| 'activity.runs.filter.kind.backups'
		| 'activity.runs.filter.kind.jobs'
		| 'activity.runs.filter.kind.maintenance' }[] = [
		{ value: 'all', labelKey: 'activity.runs.filter.kind.all' },
		{ value: 'backups', labelKey: 'activity.runs.filter.kind.backups' },
		{ value: 'jobs', labelKey: 'activity.runs.filter.kind.jobs' },
		{ value: 'maintenance', labelKey: 'activity.runs.filter.kind.maintenance' }
	];

	const statusOptions: { value: ActivityStatusFilter; labelKey:
		| 'activity.runs.filter.status.all'
		| 'activity.runs.filter.status.running'
		| 'activity.runs.filter.status.failed'
		| 'activity.runs.filter.status.warnings' }[] = [
		{ value: 'all', labelKey: 'activity.runs.filter.status.all' },
		{ value: 'running', labelKey: 'activity.runs.filter.status.running' },
		{ value: 'failed', labelKey: 'activity.runs.filter.status.failed' },
		{ value: 'warnings', labelKey: 'activity.runs.filter.status.warnings' }
	];

	const hasFilters = $derived(kind !== 'all' || status !== 'all' || query.trim().length > 0);
	const totalPages = $derived(Math.max(1, Math.ceil(total / Math.max(1, pageSize))));
	const summary = $derived(
		i18n.t('pagination.runsSummary', {
			page: pageNumber,
			totalPages,
			total
		})
	);

	onMount(() => {
		void loadRuns();
		const clock = setInterval(() => {
			now = Date.now();
		}, 1_000);
		return () => {
			destroyed = true;
			if (searchTimer) clearTimeout(searchTimer);
			clearInterval(clock);
		};
	});

	async function loadRuns(): Promise<void> {
		const current = ++seq;
		loading = true;
		error = null;
		try {
			const result = await api.listRuns({
				kind,
				status,
				q: query,
				page: pageNumber,
				pageSize
			});
			if (current !== seq) return;
			items = result.items;
			total = result.total;
			const nextTotalPages = Math.max(1, Math.ceil(result.total / Math.max(1, pageSize)));
			if (pageNumber > nextTotalPages && result.total > 0) {
				pageNumber = nextTotalPages;
				await loadRuns();
				return;
			}
		} catch (caught) {
			if (current !== seq) return;
			error = describeError(caught);
			items = [];
			total = 0;
		} finally {
			if (current === seq) loading = false;
		}
	}

	function updateKind(value: string): void {
		kind = normalizeActivityKind(value);
		pageNumber = 1;
		void loadRuns();
	}

	function updateStatus(value: string): void {
		status = normalizeActivityStatus(value);
		pageNumber = 1;
		void loadRuns();
	}

	function scheduleSearch(value: string): void {
		query = value;
		if (searchTimer) clearTimeout(searchTimer);
		searchTimer = setTimeout(() => {
			searchTimer = null;
			pageNumber = 1;
			if (!destroyed) void loadRuns();
		}, 300);
	}

	function clearFilters(): void {
		if (searchTimer) {
			clearTimeout(searchTimer);
			searchTimer = null;
		}
		kind = 'all';
		status = 'all';
		query = '';
		pageNumber = 1;
		void loadRuns();
	}

	function changePage(next: number): void {
		pageNumber = Math.max(1, next);
		void loadRuns();
	}

	function changePageSize(next: number): void {
		pageSize = next;
		pageNumber = 1;
		void loadRuns();
	}

	function kindLabel(value: ActivityKindFilter): string {
		const entry = kindOptions.find((option) => option.value === value) ?? kindOptions[0];
		return i18n.t(entry.labelKey);
	}

	function statusLabel(value: ActivityStatusFilter): string {
		const entry = statusOptions.find((option) => option.value === value) ?? statusOptions[0];
		return i18n.t(entry.labelKey);
	}

	function stepSummary(item: ActivityRunItem): string {
		const parts = activityStepSummaryParts(item);
		if (parts.count <= 0) return '';
		return i18n.t('activity.runs.stepsSummary', {
			count: parts.count,
			steps: activityStepOperations(item)
				.map((operation) => i18n.t(activityOperationLabelKey(operation)))
				.join(', ')
		});
	}

	function operationLabel(item: ActivityRunItem): string {
		const kind = activityRunKind(item);
		return i18n.t('activity.runs.operationRun', {
			operation: i18n.t(activityRunKindLabelKey(kind))
		});
	}

	function openDestination(item: ActivityRunItem): void {
		void goto(activityRunDestination(item));
	}

	function requestCancel(item: ActivityRunItem): void {
		cancelTarget = item;
		cancelError = null;
		cancelOpen = true;
	}

	async function confirmCancel(): Promise<void> {
		if (!cancelTarget || cancelBusy) return;
		cancelBusy = true;
		cancelError = null;
		const target = cancelTarget;
		try {
			if (activityRunKind(target) === 'job') {
				await api.cancelJobRun(target.id);
			} else {
				await api.cancelRun(target.id);
			}
			cancelOpen = false;
			toast.success(i18n.t('activity.runs.toast.canceled'));
			await loadRuns();
		} catch (caught) {
			cancelError = describeError(caught);
			toast.error(i18n.t('activity.runs.toast.cancelFailed'));
		} finally {
			cancelBusy = false;
		}
	}

	function openLog(item: ActivityRunItem): void {
		logTarget = item;
		logOpen = true;
		logLines = [];
		logAvailable = Boolean(item.has_log);
		if (!item.has_log) {
			logLoading = false;
			return;
		}
		logLoading = true;
		const runId = item.id;
		void (async () => {
			try {
				const result = await api.getRunLog(runId);
				if (logTarget?.id !== runId) return;
				logLines = activityLogLines(result.content);
				logAvailable = Boolean(result.available) && logLines.length > 0;
			} catch {
				if (logTarget?.id !== runId) return;
				logLines = [];
				logAvailable = false;
			} finally {
				if (logTarget?.id === runId) logLoading = false;
			}
		})();
	}

	async function copyLog(): Promise<void> {
		const text = logLines.join('\n');
		if (await copyTextToClipboard(text)) {
			toast.success(i18n.t('activity.runs.toast.logCopied'));
		} else {
			toast.error(i18n.t('activity.runs.toast.logCopyFailed'));
		}
	}
</script>

<div class="space-y-4">
	<div class="flex flex-col justify-between gap-3 lg:flex-row lg:items-center">
		<div class="flex flex-wrap items-center gap-2">
			<Select.Root type="single" value={kind} onValueChange={updateKind}>
				<Select.Trigger
					class="min-w-[168px] rounded-full text-xs"
					aria-label={i18n.t('activity.runs.filter.kindLabel')}
				>
					<span class="text-muted-foreground">
						{i18n.t('activity.runs.filter.kindLabel')}
					</span>
					<span class="font-medium">{kindLabel(kind)}</span>
				</Select.Trigger>
				<Select.Content>
					{#each kindOptions as option (option.value)}
						<Select.Item value={option.value} label={i18n.t(option.labelKey)}>
							{i18n.t(option.labelKey)}
						</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
			<Select.Root type="single" value={status} onValueChange={updateStatus}>
				<Select.Trigger
					class="min-w-[168px] rounded-full text-xs"
					aria-label={i18n.t('activity.runs.filter.statusLabel')}
				>
					<span class="text-muted-foreground">
						{i18n.t('activity.runs.filter.statusLabel')}
					</span>
					<span class="font-medium">{statusLabel(status)}</span>
				</Select.Trigger>
				<Select.Content>
					{#each statusOptions as option (option.value)}
						<Select.Item value={option.value} label={i18n.t(option.labelKey)}>
							{i18n.t(option.labelKey)}
						</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		</div>
		<div class="relative w-full shrink-0 sm:w-64">
			<SearchIcon
				class="pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-muted-foreground"
				aria-hidden="true"
			/>
			<Input
				type="text"
				value={query}
				oninput={(event) => scheduleSearch(event.currentTarget.value)}
				placeholder={i18n.t('activity.runs.searchPlaceholder')}
				aria-label={i18n.t('activity.runs.searchPlaceholder')}
				class="h-9 rounded-full pr-8 pl-8 text-xs"
			/>
			{#if query}
				<button
					type="button"
					class="absolute top-1/2 right-2.5 -translate-y-1/2 rounded-full p-1 text-muted-foreground hover:bg-muted"
					aria-label={i18n.t('activity.runs.clearSearch')}
					onclick={() => scheduleSearch('')}
				>
					<XIcon class="size-3.5" aria-hidden="true" />
				</button>
			{/if}
		</div>
	</div>

	{#if error}
		<Alert.Root variant="destructive" class="border-rose-200 bg-rose-50 dark:border-rose-900/60 dark:bg-rose-950/30">
			<Alert.Title>{i18n.t('activity.runs.errorTitle')}</Alert.Title>
			<Alert.Description>{error}</Alert.Description>
			<Alert.Action>
				<Button variant="outline" size="sm" onclick={() => void loadRuns()}>
					{i18n.t('common.retry')}
				</Button>
			</Alert.Action>
		</Alert.Root>
	{/if}

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		{#if loading && items.length === 0}
			<div class="space-y-3 p-5">
				{#each Array(4) as _, index (index)}
					<div class="flex items-center justify-between gap-4">
						<div class="space-y-2">
							<Skeleton class="h-4 w-48 rounded-full" />
							<Skeleton class="h-3 w-64 rounded-full" />
						</div>
						<Skeleton class="h-6 w-24 rounded-full" />
					</div>
				{/each}
			</div>
		{:else if items.length === 0}
			<div class="flex flex-col items-center justify-center gap-2.5 px-6 py-14 text-center">
				<span class="flex size-11 items-center justify-center rounded-full bg-muted text-muted-foreground">
					<SearchIcon class="size-5" aria-hidden="true" />
				</span>
				<p class="text-sm font-medium">
					{hasFilters
						? i18n.t('activity.runs.noMatchTitle')
						: i18n.t('activity.runs.emptyTitle')}
				</p>
				<p class="text-xs text-muted-foreground">
					{hasFilters
						? i18n.t('activity.runs.noMatchDescription')
						: i18n.t('activity.runs.emptyDescription')}
				</p>
				{#if hasFilters}
					<Button variant="outline" size="sm" class="mt-1" onclick={clearFilters}>
						{i18n.t('activity.runs.clearFilters')}
					</Button>
				{/if}
			</div>
		{:else}
			<div class="overflow-x-auto">
				<Table.Root class="min-w-[880px]">
					<Table.Caption class="sr-only">{i18n.t('activity.tab.runs')}</Table.Caption>
					<Table.Header>
						<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
							<Table.Head class="pl-6">{i18n.t('activity.runs.col.run')}</Table.Head>
							<Table.Head>{i18n.t('activity.runs.col.started')}</Table.Head>
							<Table.Head>{i18n.t('activity.runs.col.duration')}</Table.Head>
							<Table.Head>{i18n.t('activity.runs.col.status')}</Table.Head>
							<Table.Head class="pr-6 text-right">{i18n.t('activity.runs.col.actions')}</Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body>
						{#each items as item (item.id)}
							{@const destination = activityRunDestination(item)}
							{@const runKind = activityRunKind(item)}
							{@const failed = (item.status ?? '').toLowerCase() === 'failed'}
							{@const summaryText = runKind === 'job' ? stepSummary(item) : ''}
							<Table.Row
								class={cn(
									'group cursor-pointer align-top transition-colors hover:bg-muted/40',
									failed && 'border-l-[3px] border-l-rose-500'
								)}
								onclick={() => openDestination(item)}
							>
								<Table.Cell class={cn('py-4 pr-4', failed ? 'pl-5' : 'pl-6')}>
									<div class="flex min-w-0 flex-wrap items-center gap-2">
										<a
											href={destination}
											class="rounded-sm text-sm font-medium group-hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
											onclick={(event) => event.stopPropagation()}
										>
											{activityRunDisplayName(item)}
										</a>
										{#if runKind === 'job' && item.run_number !== null && item.run_number !== undefined}
											<span class="font-mono text-xs tabular-nums text-muted-foreground">
												#{item.run_number}
											</span>
										{/if}
										<ActivityKindChip {item} />
									</div>
									{#if summaryText}
										<div class="mt-1 truncate font-mono text-xs text-muted-foreground">
											{summaryText}
										</div>
									{/if}
									{#if !summaryText}
										<div class="mt-1 truncate font-mono text-xs text-muted-foreground">
											{operationLabel(item)}
										</div>
									{/if}
									{#if item.error}
										<div
											class={cn(
												'mt-1 break-words text-[11px]',
												failed
													? 'text-rose-600 dark:text-rose-400'
													: 'text-amber-600 dark:text-amber-400'
											)}
										>
											{item.error}
										</div>
									{/if}
								</Table.Cell>
								<Table.Cell
									class="whitespace-nowrap py-4 text-xs tabular-nums text-muted-foreground"
									title={preferences.formatTooltip(item.started_at)}
								>
									{preferences.formatTimestamp(item.started_at, { now: new Date(now) })}
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-4 text-xs tabular-nums">
									{formatActivityElapsed(item, now, i18n.locale)}
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-4">
									<ActivityStatusBadge status={item.status} />
								</Table.Cell>
								<Table.Cell class="py-4 pr-6" onclick={(event) => event.stopPropagation()}>
									<div class="flex items-center justify-end gap-1.5">
										{#if item.cancelable}
											<Button
												type="button"
												variant="outline"
												size="icon-sm"
												class="border-rose-200 bg-card text-rose-600 hover:bg-rose-50 hover:text-rose-700 dark:border-rose-900/70 dark:hover:bg-rose-950/40"
												aria-label={i18n.t('activity.runs.cancelLabel')}
												title={i18n.t('activity.runs.cancelLabel')}
												onclick={(event) => {
													event.stopPropagation();
													requestCancel(item);
												}}
											>
												<SquareIcon class="size-3.5" aria-hidden="true" />
											</Button>
										{/if}
										{#if runKind !== 'job'}
											<Button
												type="button"
												variant="outline"
												size="icon-sm"
												class="bg-card text-muted-foreground hover:text-foreground"
												aria-label={i18n.t('activity.runs.viewLog')}
												title={i18n.t('activity.runs.viewLog')}
												onclick={(event) => {
													event.stopPropagation();
													openLog(item);
												}}
											>
												<ScrollTextIcon class="size-4" aria-hidden="true" />
											</Button>
										{/if}
									</div>
								</Table.Cell>
							</Table.Row>
						{/each}
					</Table.Body>
				</Table.Root>
			</div>
			<Pagination
				page={pageNumber}
				{pageSize}
				{total}
				{summary}
				onPageChange={changePage}
				onPageSizeChange={changePageSize}
			/>
		{/if}
	</div>
</div>

<AlertDialog.Root bind:open={cancelOpen}>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('activity.runs.cancelDialog.title')}</AlertDialog.Title>
			<AlertDialog.Description>
				{cancelTarget
					? i18n.t('activity.runs.cancelDialog.description', {
							name: activityRunDisplayName(cancelTarget)
						})
					: i18n.t('activity.runs.cancelDialog.description', { name: '' })}
			</AlertDialog.Description>
		</AlertDialog.Header>
		{#if cancelError}
			<p class="text-xs text-rose-600 dark:text-rose-400">{cancelError}</p>
		{/if}
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={cancelBusy}>
				{i18n.t('activity.runs.cancelDialog.close')}
			</AlertDialog.Cancel>
			<AlertDialog.Action
				variant="destructive"
				disabled={cancelBusy}
				onclick={(event) => {
					event.preventDefault();
					void confirmCancel();
				}}
			>
				{cancelBusy
					? i18n.t('activity.runs.cancelDialog.working')
					: i18n.t('activity.runs.cancelDialog.confirm')}
			</AlertDialog.Action>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>

<Dialog.Root bind:open={logOpen}>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
		<Dialog.Header>
			<div class="flex flex-wrap items-center gap-2">
				<Dialog.Title class="truncate text-base font-semibold">
					{logTarget ? activityRunDisplayName(logTarget) : i18n.t('activity.runs.viewLog')}
				</Dialog.Title>
				{#if logTarget}
					<ActivityStatusBadge status={logTarget.status} />
					<ActivityKindChip item={logTarget} />
				{/if}
			</div>
			<Dialog.Description class="text-xs text-muted-foreground">
				{logTarget ? operationLabel(logTarget) : ''}
			</Dialog.Description>
		</Dialog.Header>

		{#if logTarget}
			<div class="flex flex-wrap items-center gap-x-5 gap-y-1.5 text-xs">
				<span class="inline-flex items-center gap-1.5">
					<span class="text-muted-foreground">{i18n.t('activity.runs.col.started')}</span>
					<span class="font-mono tabular-nums text-foreground/80">
						{preferences.formatAbsolute(logTarget.started_at)}
					</span>
				</span>
				<span class="inline-flex items-center gap-1.5">
					<span class="text-muted-foreground">{i18n.t('activity.runs.col.duration')}</span>
					<span class="font-mono tabular-nums text-foreground/80">
						{formatActivityElapsed(logTarget, now, i18n.locale)}
					</span>
				</span>
				{#if logAvailable && logLines.length > 0}
					<Button
						type="button"
						variant="outline"
						size="sm"
						class="ml-auto rounded-full bg-card"
						onclick={() => void copyLog()}
					>
						<CopyIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('activity.runs.copyLog')}
					</Button>
				{/if}
			</div>

			{#if logLoading}
				<div class="rounded-2xl border border-border bg-muted/40 p-4 text-xs text-muted-foreground">
					{i18n.t('activity.runs.logLoading')}
				</div>
			{:else if logAvailable && logLines.length > 0}
				<div
					class="max-h-80 space-y-1 overflow-auto rounded-2xl border border-zinc-800 bg-zinc-950 p-4 font-mono text-[11px] leading-relaxed text-zinc-200"
				>
					{#each logLines as line, index (index)}
						<div class={cn('whitespace-pre', activityLogLineClass(line))}>{line}</div>
					{/each}
				</div>
			{:else}
				<div
					class="flex flex-col items-center justify-center gap-2.5 rounded-2xl border border-border bg-muted/40 px-6 py-10 text-center"
				>
					<span
						class="flex size-11 items-center justify-center rounded-full border border-border bg-card text-muted-foreground"
					>
						<ArchiveIcon class="size-5" aria-hidden="true" />
					</span>
					<p class="text-sm font-medium">{i18n.t('activity.runs.logRecycledTitle')}</p>
					<p class="max-w-[380px] text-xs leading-relaxed text-muted-foreground">
						{i18n.t('activity.runs.logRecycledDescription')}
					</p>
				</div>
			{/if}
		{/if}
	</Dialog.Content>
</Dialog.Root>
