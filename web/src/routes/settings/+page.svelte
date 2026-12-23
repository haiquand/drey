<script lang="ts">
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import { preferences } from '$lib/preferences.svelte';
	import { createSettingsApi } from '$lib/settings/client';
	import PreferencesTab from './PreferencesTab.svelte';
	import SystemTab from './SystemTab.svelte';
	import NotificationsTab from './NotificationsTab.svelte';
	import AccountTab from './AccountTab.svelte';
	import CredentialsTab from './CredentialsTab.svelte';

	type SettingsTab = 'preferences' | 'system' | 'notifications' | 'account' | 'credentials';
	const TABS: SettingsTab[] = ['preferences', 'system', 'notifications', 'account', 'credentials'];

	const api = createSettingsApi();
	const queryTab = page.url.searchParams.get('tab');
	const initialTab: SettingsTab = TABS.includes(queryTab as SettingsTab)
		? (queryTab as SettingsTab)
		: 'preferences';
	let activeTab = $state<SettingsTab>(initialTab);

	const tabLabels: Record<SettingsTab, string> = {
		get preferences() {
			return i18n.t('settings.tabs.preferences');
		},
		get system() {
			return i18n.t('settings.tabs.system');
		},
		get notifications() {
			return i18n.t('settings.tabs.notifications');
		},
		get account() {
			return i18n.t('settings.tabs.account');
		},
		get credentials() {
			return i18n.t('settings.tabs.credentials');
		}
	};

	const tabDescriptions = $derived<Record<SettingsTab, string>>({
		preferences: i18n.t('settings.tabs.preferencesDescription'),
		system: i18n.t('settings.tabs.systemDescription'),
		notifications: i18n.t('settings.tabs.notificationsDescription'),
		account: i18n.t('settings.tabs.accountDescription'),
		credentials: i18n.t('settings.tabs.credentialsDescription')
	});

	onMount(() => {
		void (async () => {
			if (!preferences.loaded) await preferences.load(api);
			try {
				const state = await api.getState();
				if (state.default_timezone) preferences.setServerTimezone(state.default_timezone);
			} catch {
				// Non-fatal: timezone display falls back to UTC.
			}
		})();
	});

	function selectTab(tab: SettingsTab): void {
		activeTab = tab;
		try {
			if (typeof window !== 'undefined') {
				const url = new URL(window.location.href);
				url.searchParams.set('tab', tab);
				window.history.replaceState(window.history.state, '', url);
			}
		} catch {
			// URL syncing is best-effort.
		}
	}
</script>

<div class="space-y-6">
	<Breadcrumb.Root>
		<Breadcrumb.List>
			<Breadcrumb.Item>
				<Breadcrumb.Link href="/settings" class="text-xs">
					{i18n.t('settings.title')}
				</Breadcrumb.Link>
			</Breadcrumb.Item>
			<Breadcrumb.Separator />
			<Breadcrumb.Item>
				<Breadcrumb.Page class="text-xs font-medium">
					{tabLabels[activeTab]}
				</Breadcrumb.Page>
			</Breadcrumb.Item>
		</Breadcrumb.List>
	</Breadcrumb.Root>

	<div>
		<h1 class="text-2xl font-semibold tracking-tight">{tabLabels[activeTab]}</h1>
		<p class="mt-1.5 text-sm text-muted-foreground">{tabDescriptions[activeTab]}</p>
	</div>

	<div class="w-full overflow-x-auto">
		<div
			class="inline-flex items-center gap-1 rounded-full border border-border bg-card p-1"
			role="tablist"
			aria-label={i18n.t('settings.tabs.label')}
		>
			{#each TABS as tab (tab)}
				{@const active = activeTab === tab}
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
					onclick={() => selectTab(tab)}
				>
					{tabLabels[tab]}
				</button>
			{/each}
		</div>
	</div>

	{#if activeTab === 'preferences'}
		<PreferencesTab {api} />
	{:else if activeTab === 'system'}
		<SystemTab {api} />
	{:else if activeTab === 'notifications'}
		<NotificationsTab {api} />
	{:else if activeTab === 'account'}
		<AccountTab {api} />
	{:else}
		<CredentialsTab {api} />
	{/if}
</div>
