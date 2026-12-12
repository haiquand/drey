<script lang="ts">
	import '../app.css';
	import { auth } from '$lib/auth.svelte';
	import { theme } from '$lib/theme.svelte';
	import AppShell from '$lib/components/AppShell.svelte';
	import LoginGate from '$lib/components/LoginGate.svelte';
	import { onMount } from 'svelte';
	import type { Snippet } from 'svelte';

	let { children }: { children: Snippet } = $props();
	let booting = $state(true);

	onMount(async () => {
		theme.init();
		try {
			await auth.restore();
		} finally {
			booting = false;
		}
	});
</script>

{#if booting}
	<div class="flex min-h-screen items-center justify-center text-sm text-slate-500 dark:text-slate-400">
		Loading Drey…
	</div>
{:else if auth.token}
	<AppShell>{@render children()}</AppShell>
{:else}
	<LoginGate />
{/if}
