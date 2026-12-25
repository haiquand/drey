<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import AuditLogsView from './AuditLogsView.svelte';
	import RunsTab from './RunsTab.svelte';

	type ActivityTab = 'runs' | 'audits';
	const activeTab = $derived<ActivityTab>(
		page.url.searchParams.get('tab') === 'audits' ? 'audits' : 'runs'
	);

	const tabs: Array<{ value: ActivityTab; labelKey: 'activity.tab.runs' | 'activity.tab.audits' }> = [
		{ value: 'runs', labelKey: 'activity.tab.runs' },
		{ value: 'audits', labelKey: 'activity.tab.audits' }
	];

	function selectTab(tab: ActivityTab): void {
		if (tab === activeTab) return;
		const params = new URLSearchParams(page.url.searchParams);
		if (tab === 'audits') params.set('tab', 'audits');
		else params.delete('tab');
		const qs = params.toString();
		void goto(qs ? `/activity?${qs}` : '/activity', {
			noScroll: true,
			keepFocus: true
		});
	}
</script>

<div class="space-y-5">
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
					onclick={() => selectTab(tab.value)}
				>
					{i18n.t(tab.labelKey)}
				</button>
			{/each}
		</div>
	</div>

	{#if activeTab === 'runs'}
		<RunsTab />
	{:else}
		<AuditLogsView />
	{/if}
</div>
