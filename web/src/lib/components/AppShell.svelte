<script lang="ts">
	import { page } from '$app/state';
	import { auth } from '$lib/auth.svelte';
	import { cn } from '$lib/utils';
	import type { Snippet } from 'svelte';
	import Button from './Button.svelte';
	import ThemeToggle from './ThemeToggle.svelte';

	let { children }: { children: Snippet } = $props();
	let mobileOpen = $state(false);
	const navItems = [
		{ href: '/', label: 'Overview' },
		{ href: '/repositories', label: 'Repositories' },
		{ href: '/agents', label: 'Agents' },
		{ href: '/sources', label: 'Sources' },
		{ href: '/backups', label: 'Backups' },
		{ href: '/jobs', label: 'Jobs' },
		{ href: '/hooks', label: 'Hooks' },
		{ href: '/runs', label: 'Runs' },
		{ href: '/snapshots', label: 'Snapshots' },
		{ href: '/syncs', label: 'Syncs' }
	];
	const activePath = $derived(page.url.pathname);
	const activeItem = $derived(
		navItems.find((item) =>
			item.href === '/' ? activePath === '/' : activePath === item.href || activePath.startsWith(`${item.href}/`)
		)
	);
	const title = $derived(activeItem?.label ?? 'Drey');
</script>

<div class="min-h-screen">
	{#if mobileOpen}
		<button type="button" class="fixed inset-0 z-30 bg-slate-950/50 md:hidden" aria-label="Close navigation" onclick={() => (mobileOpen = false)}></button>
	{/if}
	<aside
		class={cn('fixed inset-y-0 left-0 z-40 flex w-64 flex-col border-r border-slate-200 bg-white transition-transform dark:border-slate-800 dark:bg-slate-900 md:translate-x-0', mobileOpen ? 'translate-x-0' : '-translate-x-full')}
	>
		<div class="flex h-16 items-center gap-3 border-b border-slate-200 px-5 dark:border-slate-800">
			<div class="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-600 text-sm font-bold text-white">D</div>
			<div><p class="text-sm font-semibold">Drey</p><p class="text-xs text-slate-500 dark:text-slate-400">Control plane</p></div>
		</div>
		<nav class="flex-1 space-y-1 p-3" aria-label="Main navigation">
			{#each navItems as item}
				<a
					href={item.href}
					aria-current={activeItem?.href === item.href ? 'page' : undefined}
					onclick={() => (mobileOpen = false)}
					class={cn('flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition', activeItem?.href === item.href ? 'bg-indigo-50 text-indigo-700 dark:bg-indigo-500/10 dark:text-indigo-300' : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100')}
				><span class="h-1.5 w-1.5 rounded-full bg-current opacity-70"></span>{item.label}</a>
			{/each}
		</nav>
		<div class="border-t border-slate-200 p-4 text-xs text-slate-500 dark:border-slate-800 dark:text-slate-400">Signed in with an admin bearer token.</div>
	</aside>
	<div class="md:pl-64">
		<header class="sticky top-0 z-20 flex h-16 items-center justify-between gap-3 border-b border-slate-200 bg-white/85 px-4 backdrop-blur dark:border-slate-800 dark:bg-slate-900/85 md:px-8">
			<div class="flex items-center gap-3">
				<Button variant="ghost" size="sm" class="md:hidden" aria-label="Open navigation" onclick={() => (mobileOpen = true)}>
					<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M4 6h16M4 12h16M4 18h16" /></svg>
				</Button>
				<h2 class="text-base font-semibold">{title}</h2>
			</div>
			<div class="flex items-center gap-2"><ThemeToggle /><Button variant="outline" size="sm" onclick={() => auth.logout()}>Sign out</Button></div>
		</header>
		<main class="p-4 md:p-8"><div class="mx-auto max-w-6xl">{@render children()}</div></main>
	</div>
</div>
