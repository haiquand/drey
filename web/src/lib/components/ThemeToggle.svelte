<script lang="ts">
	import { theme } from '$lib/theme.svelte';
	import Button from './Button.svelte';
</script>

<Button variant="ghost" size="sm" onclick={() => theme.toggle()} aria-label="Toggle color theme">
	{#if theme.dark}
		<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
			<circle cx="12" cy="12" r="4" />
			<path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41" />
		</svg>
		<span class="sr-only">Use light theme</span>
	{:else}
		<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
			<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79Z" />
		</svg>
		<span class="sr-only">Use dark theme</span>
	{/if}
</Button>
