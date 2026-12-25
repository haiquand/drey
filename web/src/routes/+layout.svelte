<script lang="ts">
	import '../app.css';
	import { auth } from '$lib/auth.svelte';
	import { theme } from '$lib/theme.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { runtimeState } from '$lib/runtime-state.svelte';
	import { createSettingsApi } from '$lib/settings/client';
	import { i18n } from '$lib/i18n/index.svelte';
	import AppShell from '$lib/components/AppShell.svelte';
	import { Toaster } from '$lib/components/ui/sonner';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { onMount } from 'svelte';
	import type { Snippet } from 'svelte';

	let { children }: { children: Snippet } = $props();
	let booting = $state(true);
	let authenticatedSession = false;
	const settingsApi = createSettingsApi();

	const path = $derived(page.url.pathname);
	const isAuthRoute = $derived(path === '/setup' || path === '/login');

	onMount(async () => {
		try {
			// Theme setup probes storage/`matchMedia`, which can throw in
			// privacy-restricted browsers; keep it inside the guard so the boot
			// flag is cleared no matter what.
			theme.init();
			await auth.restore();
			if (auth.authenticated) {
				authenticatedSession = true;
				await preferences.activate(settingsApi);
				await runtimeState.load();
			} else {
				preferences.resetUnauthenticated();
				runtimeState.reset();
			}
		} finally {
			booting = false;
		}
	});

	$effect(() => {
		if (booting) return;
		if (auth.authenticated) {
			if (!authenticatedSession) {
				authenticatedSession = true;
				void preferences.activate(settingsApi);
				void runtimeState.load();
			}
		} else if (authenticatedSession) {
			authenticatedSession = false;
			preferences.resetForSignedOut();
			runtimeState.reset();
		}
		if (isAuthRoute) {
			if (auth.authenticated) {
				if (!preferences.loading) void goto('/', { replaceState: true });
			} else if (path === '/setup' && auth.initialized) {
				void goto('/login', { replaceState: true });
			} else if (path === '/login' && !auth.initialized) {
				void goto('/setup', { replaceState: true });
			}
			return;
		}
		if (!auth.authenticated) {
			void goto(auth.initialized ? '/login' : '/setup', { replaceState: true });
		}
	});
</script>

{#if booting}
	<div class="flex min-h-screen items-center justify-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else if isAuthRoute}
	{@render children()}
{:else if auth.authenticated}
	<AppShell>{@render children()}</AppShell>
{:else}
	<div class="flex min-h-screen items-center justify-center text-sm text-muted-foreground">
		{i18n.t('common.redirecting')}
	</div>
{/if}

<Toaster position="top-center" />
