<script lang="ts">
	import { onMount } from 'svelte';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import SearchIcon from '@lucide/svelte/icons/search';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Alert from '$lib/components/ui/alert';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import * as Select from '$lib/components/ui/select';
	import { Skeleton } from '$lib/components/ui/skeleton';
	import * as Table from '$lib/components/ui/table';
	import { i18n } from '$lib/i18n/index.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { describeError } from '$lib/syncs/flow';
	import { cn } from '$lib/utils';
	import { createActivityApi } from '$lib/runs/activity-client';
	import {
		auditDetailLines,
		auditMatchesQuery,
		auditResourceLabelKey,
		auditResourceTypeForGroup,
		auditStatusMeta,
		auditTriggerKind,
		type AuditLog,
		type AuditResourceGroup
	} from '$lib/runs/activity';
	import Pagination from './Pagination.svelte';

	type AuditGroupFilter = AuditResourceGroup | 'all' | 'other';

	const api = createActivityApi();

	let group = $state<AuditGroupFilter>('all');
	let query = $state('');
	let pageNumber = $state(1);
	let pageSize = $state(20);
	let audits = $state<AuditLog[]>([]);
	let total = $state(0);
	let loading = $state(true);
	let error = $state<string | null>(null);
	let expandedId = $state<string | null>(null);
	let now = $state(Date.now());

	let seq = 0;
	let destroyed = false;
	let searchTimer: ReturnType<typeof setTimeout> | null = null;

	const groupOptions: { value: AuditGroupFilter; labelKey:
		| 'activity.audit.resource.all'
		| 'activity.audit.resource.gitops'
		| 'activity.audit.resource.backups'
		| 'activity.audit.resource.repositories'
		| 'activity.audit.resource.sources'
		| 'activity.audit.resource.agents'
		| 'activity.audit.resource.auth' }[] = [
		{ value: 'all', labelKey: 'activity.audit.resource.all' },
		{ value: 'gitops', labelKey: 'activity.audit.resource.gitops' },
		{ value: 'backups', labelKey: 'activity.audit.resource.backups' },
		{ value: 'repositories', labelKey: 'activity.audit.resource.repositories' },
		{ value: 'sources', labelKey: 'activity.audit.resource.sources' },
		{ value: 'agents', labelKey: 'activity.audit.resource.agents' },
		{ value: 'auth', labelKey: 'activity.audit.resource.auth' }
	];

	const hasFilters = $derived(group !== 'all' || query.trim().length > 0);
	const totalPages = $derived(Math.max(1, Math.ceil(total / Math.max(1, pageSize))));
	const summary = $derived(
		i18n.t('pagination.auditsSummary', {
			page: pageNumber,
			totalPages,
			total
		})
	);

	onMount(() => {
		void loadAudits();
		const clock = setInterval(() => {
			now = Date.now();
		}, 30_000);
		return () => {
			destroyed = true;
			if (searchTimer) clearTimeout(searchTimer);
			clearInterval(clock);
		};
	});

	async function loadAudits(): Promise<void> {
		const current = ++seq;
		loading = true;
		error = null;
		const search = query.trim();
		const resourceType =
			group === 'all' || group === 'other' ? undefined : auditResourceTypeForGroup(group);
		try {
			if (search) {
				const result = await api.listAudits({
					resource_type: resourceType,
					limit: 500,
					offset: 0
				});
				if (current !== seq) return;
				const filtered = result.audits.filter((entry) =>
					auditMatchesQuery(entry, search, group === 'all' ? 'all' : group)
				);
				total = filtered.length;
				const nextTotalPages = Math.max(1, Math.ceil(total / Math.max(1, pageSize)));
				if (pageNumber > nextTotalPages) pageNumber = nextTotalPages;
				const start = (pageNumber - 1) * pageSize;
				audits = filtered.slice(start, start + pageSize);
			} else {
				const result = await api.listAudits({
					resource_type: resourceType,
					limit: pageSize,
					offset: (pageNumber - 1) * pageSize
				});
				if (current !== seq) return;
				audits = result.audits;
				total = result.total;
				const nextTotalPages = Math.max(1, Math.ceil(result.total / Math.max(1, pageSize)));
				if (pageNumber > nextTotalPages && result.total > 0) {
					pageNumber = nextTotalPages;
					await loadAudits();
					return;
				}
			}
		} catch (caught) {
			if (current !== seq) return;
			error = describeError(caught);
			audits = [];
			total = 0;
		} finally {
			if (current === seq) loading = false;
		}
	}

	function updateGroup(value: string): void {
		if (
			value === 'all' ||
			value === 'gitops' ||
			value === 'backups' ||
			value === 'repositories' ||
			value === 'sources' ||
			value === 'agents' ||
			value === 'auth'
		) {
			group = value;
		} else {
			group = 'all';
		}
		pageNumber = 1;
		expandedId = null;
		void loadAudits();
	}

	function scheduleSearch(value: string): void {
		query = value;
		expandedId = null;
		if (searchTimer) clearTimeout(searchTimer);
		searchTimer = setTimeout(() => {
			searchTimer = null;
			pageNumber = 1;
			if (!destroyed) void loadAudits();
		}, 300);
	}

	function clearFilters(): void {
		if (searchTimer) {
			clearTimeout(searchTimer);
			searchTimer = null;
		}
		group = 'all';
		query = '';
		pageNumber = 1;
		expandedId = null;
		void loadAudits();
	}

	function changePage(next: number): void {
		pageNumber = Math.max(1, next);
		expandedId = null;
		void loadAudits();
	}

	function changePageSize(next: number): void {
		pageSize = next;
		pageNumber = 1;
		expandedId = null;
		void loadAudits();
	}

	function toggleAudit(id: string): void {
		expandedId = expandedId === id ? null : id;
	}

	function groupLabel(value: AuditGroupFilter): string {
		const entry = groupOptions.find((option) => option.value === value) ?? groupOptions[0];
		return i18n.t(entry.labelKey);
	}

	function triggerLabel(trigger: string): string {
		const kind = auditTriggerKind(trigger);
		if (kind === 'manual') return i18n.t('activity.audit.trigger.manual');
		if (kind === 'webhook') return i18n.t('activity.audit.trigger.webhook');
		if (kind === 'schedule') return i18n.t('activity.audit.trigger.schedule');
		return trigger || '—';
	}

	function statusClasses(tone: 'success' | 'danger' | 'warning' | 'muted'): string {
		if (tone === 'success') return 'text-emerald-600 dark:text-emerald-400';
		if (tone === 'danger') return 'text-rose-600 dark:text-rose-400';
		if (tone === 'warning') return 'text-amber-600 dark:text-amber-400';
		return 'text-muted-foreground';
	}

	function statusDot(tone: 'success' | 'danger' | 'warning' | 'muted'): string {
		if (tone === 'success') return 'bg-emerald-500';
		if (tone === 'danger') return 'bg-rose-500';
		if (tone === 'warning') return 'bg-amber-500';
		return 'bg-zinc-400';
	}
</script>

<div class="space-y-4">
	<div class="flex flex-col justify-between gap-3 sm:flex-row sm:items-center">
		<Select.Root
			type="single"
			value={group}
			onValueChange={updateGroup}
		>
			<Select.Trigger
				class="min-w-[190px] rounded-full text-xs"
				aria-label={i18n.t('activity.audit.filterLabel')}
			>
				<span class="font-medium">{groupLabel(group)}</span>
			</Select.Trigger>
			<Select.Content>
				{#each groupOptions as option (option.value)}
					<Select.Item value={option.value} label={i18n.t(option.labelKey)}>
						{i18n.t(option.labelKey)}
					</Select.Item>
				{/each}
			</Select.Content>
		</Select.Root>

		<div class="relative w-full shrink-0 sm:w-64">
			<SearchIcon
				class="pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-muted-foreground"
				aria-hidden="true"
			/>
			<Input
				type="text"
				value={query}
				oninput={(event) => scheduleSearch(event.currentTarget.value)}
				placeholder={i18n.t('activity.audit.searchPlaceholder')}
				aria-label={i18n.t('activity.audit.searchPlaceholder')}
				class="h-9 rounded-full pr-8 pl-8 text-xs"
			/>
			{#if query}
				<button
					type="button"
					class="absolute top-1/2 right-2.5 -translate-y-1/2 rounded-full p-1 text-muted-foreground hover:bg-muted"
					aria-label={i18n.t('activity.audit.clearSearch')}
					onclick={() => scheduleSearch('')}
				>
					<XIcon class="size-3.5" aria-hidden="true" />
				</button>
			{/if}
		</div>
	</div>

	{#if error}
		<Alert.Root variant="destructive" class="border-rose-200 bg-rose-50 dark:border-rose-900/60 dark:bg-rose-950/30">
			<Alert.Title>{i18n.t('activity.audit.errorTitle')}</Alert.Title>
			<Alert.Description>{error}</Alert.Description>
			<Alert.Action>
				<Button variant="outline" size="sm" onclick={() => void loadAudits()}>
					{i18n.t('common.retry')}
				</Button>
			</Alert.Action>
		</Alert.Root>
	{/if}

	<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
		{#if loading && audits.length === 0}
			<div class="space-y-3 p-5">
				{#each Array(4) as _, index (index)}
					<div class="flex items-center justify-between gap-4">
						<Skeleton class="h-4 w-40 rounded-full" />
						<Skeleton class="h-4 w-56 rounded-full" />
						<Skeleton class="h-6 w-20 rounded-full" />
					</div>
				{/each}
			</div>
		{:else if audits.length === 0}
			<div class="flex flex-col items-center justify-center gap-2.5 px-6 py-14 text-center">
				<span class="flex size-11 items-center justify-center rounded-full bg-muted text-muted-foreground">
					<SearchIcon class="size-5" aria-hidden="true" />
				</span>
				<p class="text-sm font-medium">
					{hasFilters
						? i18n.t('activity.audit.noMatchTitle')
						: i18n.t('activity.audit.emptyTitle')}
				</p>
				<p class="text-xs text-muted-foreground">
					{hasFilters
						? i18n.t('activity.audit.noMatchDescription')
						: i18n.t('activity.audit.emptyDescription')}
				</p>
				{#if hasFilters}
					<Button variant="outline" size="sm" class="mt-1" onclick={clearFilters}>
						{i18n.t('activity.audit.clearFilters')}
					</Button>
				{/if}
			</div>
		{:else}
			<div class="overflow-x-auto">
				<Table.Root class="min-w-[780px]">
					<Table.Caption class="sr-only">{i18n.t('activity.tab.audits')}</Table.Caption>
					<Table.Header>
						<Table.Row class="bg-muted/50 text-[11px] uppercase tracking-wider">
							<Table.Head class="pl-6">{i18n.t('activity.audit.columns.time')}</Table.Head>
							<Table.Head>{i18n.t('activity.audit.columns.action')}</Table.Head>
							<Table.Head>{i18n.t('activity.audit.columns.target')}</Table.Head>
							<Table.Head>{i18n.t('activity.audit.columns.trigger')}</Table.Head>
							<Table.Head class="pr-6">{i18n.t('activity.audit.columns.status')}</Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body>
						{#each audits as audit (audit.id)}
							{@const expanded = expandedId === audit.id}
							{@const status = auditStatusMeta(audit.status)}
							{@const lines = expanded ? auditDetailLines(audit) : []}
							<Table.Row
								tabindex={0}
								role="button"
								aria-expanded={expanded}
								class={cn(
									'cursor-pointer transition-colors hover:bg-muted/40 focus-visible:bg-muted/40 focus-visible:outline-none',
									expanded && 'bg-muted/30'
								)}
								onclick={() => toggleAudit(audit.id)}
								onkeydown={(event) => {
									if (event.key === 'Enter' || event.key === ' ') {
										event.preventDefault();
										toggleAudit(audit.id);
									}
								}}
							>
								<Table.Cell
									class="whitespace-nowrap py-4 pl-6 text-xs tabular-nums text-muted-foreground"
									title={preferences.formatTooltip(audit.created_at)}
								>
									{preferences.formatTimestamp(audit.created_at, { now: new Date(now) })}
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-4 font-mono text-xs font-medium">
									{audit.action}
								</Table.Cell>
								<Table.Cell class="py-4">
									<span class="flex min-w-0 flex-wrap items-center gap-2">
										<Badge variant="outline" class="rounded-full px-2.5 py-0.5 text-[11px] font-medium">
											{i18n.t(auditResourceLabelKey(audit.resource_type))}
										</Badge>
										<span class="text-sm font-medium">{audit.resource_name || '—'}</span>
									</span>
								</Table.Cell>
								<Table.Cell class="whitespace-nowrap py-4 text-xs text-muted-foreground">
									{triggerLabel(audit.trigger)}
								</Table.Cell>
								<Table.Cell class="py-4 pr-6">
									<span class="flex items-center justify-between gap-3">
										<span class="inline-flex items-center gap-1.5 whitespace-nowrap">
											<span
												class={cn('size-2 rounded-full', statusDot(status.tone))}
												aria-hidden="true"
											></span>
											<span class={cn('text-[11px] font-medium', statusClasses(status.tone))}>
												{i18n.t(status.labelKey)}
											</span>
										</span>
										<ChevronDownIcon
											class={cn(
												'size-4 text-muted-foreground transition-transform',
												expanded && 'rotate-180'
											)}
											aria-hidden="true"
										/>
									</span>
								</Table.Cell>
							</Table.Row>
							{#if expanded}
								<Table.Row class="hover:bg-transparent">
									<Table.Cell
										colspan={5}
										class="border-t border-border/70 bg-muted/30 px-6 py-4"
									>
										<pre
											class="overflow-x-auto rounded-2xl border border-border bg-card p-4 font-mono text-[11px] leading-relaxed text-foreground/80"><code>{#each lines as line, index (index)}<span class={cn('block whitespace-pre', line.highlight && 'font-medium text-rose-600 dark:text-rose-400')}>{line.text}</span>{/each}</code></pre>
									</Table.Cell>
								</Table.Row>
							{/if}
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
