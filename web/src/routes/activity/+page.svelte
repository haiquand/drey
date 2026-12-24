<script lang="ts">
	import { page } from '$app/state';
	import AuditLogsView from './AuditLogsView.svelte';
	import RunsView from '$lib/components/RunsView.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';

	type ActivityTab = 'runs' | 'audits';
	const initialTab: ActivityTab =
		page.url.searchParams.get('tab') === 'audits' || page.url.searchParams.get('run')
			? page.url.searchParams.get('tab') === 'audits'
				? 'audits'
				: 'runs'
			: 'runs';
	let activeTab = $state<ActivityTab>(initialTab);

	const tabs: Array<{ value: ActivityTab; labelKey: 'activity.tab.runs' | 'activity.tab.audits' }> = [
		{ value: 'runs', labelKey: 'activity.tab.runs' },
		{ value: 'audits', labelKey: 'activity.tab.audits' }
	];
</script>

<div class="space-y-6">
	<div class="flex flex-wrap items-start justify-between gap-4">
		<div>
			<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('activity.title')}</h1>
			<p class="mt-2 max-w-2xl text-sm text-muted-foreground">
				{i18n.t('activity.subtitle')}
			</p>
		</div>
	</div>

	<div class="w-full overflow-x-auto">
		<div
			class="inline-flex items-center gap-1 rounded-full border border-border bg-card p-1"
			role="tablist"
			aria-label={i18n.t('activity.tabsLabel')}
		>
			{#each tabs as tab (tab.value)}
				{@const active = activeTab === tab.value}
				<button
					type="button"
					role="tab"
					aria-selected={active}
					class={cn(
						'whitespace-nowrap rounded-full px-4 py-1.5 text-xs font-medium transition-colors',
						active
							? 'bg-primary text-primary-foreground shadow-sm'
							: 'text-muted-foreground hover:bg-muted hover:text-foreground'
					)}
					onclick={() => (activeTab = tab.value)}
				>
					{i18n.t(tab.labelKey)}
				</button>
			{/each}
		</div>
	</div>

	{#if activeTab === 'runs'}
		<RunsView embedded />
	{:else}
		<AuditLogsView />
	{/if}
</div>
