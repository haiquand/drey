<script lang="ts">
	import { page } from '$app/state';
	import { auth } from '$lib/auth.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { Snippet } from 'svelte';
	import LayoutDashboardIcon from '@lucide/svelte/icons/layout-dashboard';
	import ArchiveIcon from '@lucide/svelte/icons/archive';
	import WorkflowIcon from '@lucide/svelte/icons/workflow';
	import HistoryIcon from '@lucide/svelte/icons/history';
	import ActivityIcon from '@lucide/svelte/icons/activity';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import DatabaseIcon from '@lucide/svelte/icons/database';
	import BotIcon from '@lucide/svelte/icons/bot';
	import GitBranchIcon from '@lucide/svelte/icons/git-branch';
	import SettingsIcon from '@lucide/svelte/icons/settings';
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import ChevronUpIcon from '@lucide/svelte/icons/chevron-up';
	import LogOutIcon from '@lucide/svelte/icons/log-out';
	import * as Sidebar from '$lib/components/ui/sidebar';
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
	import * as Avatar from '$lib/components/ui/avatar';
	import { Button } from '$lib/components/ui/button';
	import LogoutConfirmDialog from '$lib/components/LogoutConfirmDialog.svelte';

	let { children }: { children: Snippet } = $props();
	let logoutOpen = $state(false);

	const navGroups = [
		{
			labelKey: 'nav.groups.operations' as const,
			items: [
				{ href: '/', labelKey: 'nav.overview' as const, icon: LayoutDashboardIcon },
				{ href: '/backups', labelKey: 'nav.backups' as const, icon: ArchiveIcon },
				{ href: '/jobs', labelKey: 'nav.jobs' as const, icon: WorkflowIcon },
				{ href: '/snapshots', labelKey: 'nav.snapshots' as const, icon: HistoryIcon },
				{ href: '/activity', labelKey: 'nav.activity' as const, icon: ActivityIcon }
			]
		},
		{
			labelKey: 'nav.groups.resources' as const,
			items: [
				{ href: '/sources', labelKey: 'nav.sources' as const, icon: FolderIcon },
				{ href: '/repositories', labelKey: 'nav.repositories' as const, icon: DatabaseIcon },
				{ href: '/agents', labelKey: 'nav.agents' as const, icon: BotIcon }
			]
		},
		{
			labelKey: 'nav.groups.automation' as const,
			items: [{ href: '/gitops', labelKey: 'nav.gitops' as const, icon: GitBranchIcon }]
		},
		{
			labelKey: 'nav.groups.system' as const,
			items: [{ href: '/settings', labelKey: 'nav.settings' as const, icon: SettingsIcon }]
		}
	];

	const path = $derived(page.url.pathname);
	const username = $derived(auth.username || 'owner');
	const initial = $derived(username.slice(0, 1).toUpperCase() || 'D');

	function isActive(href: string): boolean {
		if (href === '/') return path === '/';
		if (href === '/activity') return path === '/activity' || path.startsWith('/activity/') || path === '/runs' || path.startsWith('/runs/');
		if (href === '/gitops') return path === '/gitops' || path.startsWith('/gitops/') || path === '/syncs' || path.startsWith('/syncs/');
		return path === href || path.startsWith(`${href}/`);
	}
</script>

<Sidebar.Provider style="--sidebar-width: 240px;" class="min-h-screen bg-background">
	<Sidebar.Root collapsible="offcanvas" class="border-sidebar-border [&_[data-slot=sidebar-inner]]:bg-sidebar">
		<Sidebar.Header class="h-16 justify-center border-b border-sidebar-border px-5 py-4">
			<a href="/" class="flex items-center gap-2.5 text-left">
				<span
					class="flex size-8 shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground shadow-sm"
				>
					<ShieldCheckIcon class="size-4" aria-hidden="true" />
				</span>
				<span class="text-base font-semibold tracking-tight">Drey</span>
			</a>
		</Sidebar.Header>

		<Sidebar.Content class="gap-5 px-3 py-5">
			{#each navGroups as group (group.labelKey)}
				<Sidebar.Group class="p-0">
					<Sidebar.GroupLabel class="px-3 pb-1.5 text-[10px] uppercase tracking-widest text-muted-foreground">
						{i18n.t(group.labelKey)}
					</Sidebar.GroupLabel>
					<Sidebar.GroupContent>
						<Sidebar.Menu class="gap-1">
							{#each group.items as item (item.href)}
								{@const active = isActive(item.href)}
								<Sidebar.MenuItem>
									<Sidebar.MenuButton
										isActive={active}
										class="h-9 gap-2.5 rounded-full px-3 text-sm font-medium data-active:bg-sidebar-accent data-active:text-sidebar-accent-foreground"
									>
										{#snippet child({ props })}
											<a
												{...props}
												href={item.href}
												aria-current={active ? 'page' : undefined}
											>
												<item.icon class="size-4 shrink-0" aria-hidden="true" />
												<span class="truncate">{i18n.t(item.labelKey)}</span>
											</a>
										{/snippet}
									</Sidebar.MenuButton>
								</Sidebar.MenuItem>
							{/each}
						</Sidebar.Menu>
					</Sidebar.GroupContent>
				</Sidebar.Group>
			{/each}
		</Sidebar.Content>

		<Sidebar.Footer class="border-t border-sidebar-border p-3">
			<DropdownMenu.Root>
				<DropdownMenu.Trigger>
					{#snippet child({ props })}
						<button
							{...props}
							type="button"
							class="flex h-10 w-full items-center justify-between gap-2 rounded-full border border-sidebar-border bg-muted/50 px-2.5 text-left transition-colors hover:bg-muted"
						>
							<span class="flex min-w-0 items-center gap-2.5">
								<Avatar.Root class="size-7">
									<Avatar.Fallback
										class="bg-primary text-[11px] font-semibold text-primary-foreground"
									>
										{initial}
									</Avatar.Fallback>
								</Avatar.Root>
								<span class="truncate text-xs font-medium">{username}</span>
							</span>
							<ChevronUpIcon class="mr-1 size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
						</button>
					{/snippet}
				</DropdownMenu.Trigger>
				<DropdownMenu.Content side="top" align="end" class="rounded-2xl p-1.5">
					<DropdownMenu.Item
						variant="destructive"
						class="rounded-full px-3 py-2 text-xs font-medium"
						onSelect={() => (logoutOpen = true)}
					>
						<LogOutIcon class="size-3.5" aria-hidden="true" />
						<span>{i18n.t('nav.logOut')}</span>
					</DropdownMenu.Item>
				</DropdownMenu.Content>
			</DropdownMenu.Root>
		</Sidebar.Footer>
	</Sidebar.Root>

	<Sidebar.Inset class="min-w-0 bg-background">
		<div class="flex items-center justify-between border-b border-border bg-card/85 px-4 py-3 backdrop-blur md:hidden">
			<div class="flex items-center gap-2">
				<Sidebar.Trigger class="rounded-full" aria-label={i18n.t('nav.openNavigation')} />
				<span class="flex items-center gap-2 text-sm font-semibold">
					<ShieldCheckIcon class="size-4" aria-hidden="true" />
					Drey
				</span>
			</div>
			<Button variant="outline" size="sm" class="rounded-full" onclick={() => (logoutOpen = true)}>
				{i18n.t('nav.logOut')}
			</Button>
		</div>
		<div class="max-w-[1360px] mx-auto px-6 md:px-8 py-6 w-full flex-1">
			{@render children()}
		</div>
	</Sidebar.Inset>
</Sidebar.Provider>

<LogoutConfirmDialog bind:open={logoutOpen} />
