<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import { preferences } from '$lib/preferences.svelte';
	import { createSettingsApi } from '$lib/settings/client';
	import type { SystemTabActions } from '$lib/settings/flow';
	import PreferencesTab from './PreferencesTab.svelte';
	import SystemTab from './SystemTab.svelte';
	import NotificationsTab from './NotificationsTab.svelte';
	import AccountTab from './AccountTab.svelte';
	import CredentialsTab from './CredentialsTab.svelte';

	type SettingsTab = 'preferences' | 'system' | 'notifications' | 'account' | 'credentials';
	const TABS: SettingsTab[] = ['preferences', 'system', 'notifications', 'account', 'credentials'];

	const api = createSettingsApi();
	function resolveTabParam(raw: string | null): SettingsTab {
		return TABS.includes(raw as SettingsTab) ? (raw as SettingsTab) : 'preferences';
	}
	const activeTab = $derived<SettingsTab>(resolveTabParam(page.url.searchParams.get('tab')));
	let systemDirty = $state(false);
	let systemActions = $state<SystemTabActions | null>(null);
	let pendingTab = $state<SettingsTab | null>(null);
	let tabSwitchOpen = $state(false);
	let tabSaving = $state(false);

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
			if (!preferences.loaded) await preferences.activate(api);
			else if (!preferences.serverTimezone) await preferences.loadServerTimezone(api);
		})();
	});

	function commitTab(tab: SettingsTab): void {
		const params = new URLSearchParams(page.url.searchParams);
		if (tab === 'preferences') params.delete('tab');
		else params.set('tab', tab);
		const qs = params.toString();
		void goto(qs ? `/settings?${qs}` : '/settings', {
			keepFocus: true,
			noScroll: true
		});
	}

	function selectTab(tab: SettingsTab): void {
		if (tab === activeTab) return;
		if (activeTab === 'system' && systemDirty) {
			pendingTab = tab;
			tabSwitchOpen = true;
			return;
		}
		commitTab(tab);
	}

	function keepEditingTab(): void {
		tabSwitchOpen = false;
		pendingTab = null;
	}

	function discardAndSwitchTab(): void {
		systemActions?.discard();
		systemDirty = false;
		tabSwitchOpen = false;
		const target = pendingTab;
		pendingTab = null;
		if (target) commitTab(target);
	}

	async function saveAndSwitchTab(): Promise<void> {
		if (tabSaving) return;
		tabSaving = true;
		try {
			const saved = systemActions ? await systemActions.save() : systemDirty;
			if (!saved) {
				tabSwitchOpen = false;
				pendingTab = null;
				return;
			}
			systemDirty = false;
			tabSwitchOpen = false;
			const target = pendingTab;
			pendingTab = null;
			if (target) commitTab(target);
		} finally {
			tabSaving = false;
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
		<SystemTab
			{api}
			onDirtyChange={(dirty) => (systemDirty = dirty)}
			registerActions={(actions) => (systemActions = actions)}
		/>
	{:else if activeTab === 'notifications'}
		<NotificationsTab {api} />
	{:else if activeTab === 'account'}
		<AccountTab {api} />
	{:else}
		<CredentialsTab {api} />
	{/if}
</div>

<AlertDialog.Root bind:open={tabSwitchOpen}>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('settings.system.unsavedTitle')}</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('settings.system.unsavedDescription')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={tabSaving} onclick={keepEditingTab}>
				{i18n.t('settings.system.keepEditing')}
			</AlertDialog.Cancel>
			<Button type="button" variant="outline" disabled={tabSaving} onclick={discardAndSwitchTab}>
				{i18n.t('settings.system.discard')}
			</Button>
			<Button type="button" disabled={tabSaving} onclick={() => void saveAndSwitchTab()}>
				{tabSaving ? i18n.t('settings.saving') : i18n.t('settings.system.saveChanges')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
