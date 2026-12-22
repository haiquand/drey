<script lang="ts">
	import type { Snippet } from 'svelte';
	import LanguageToggle from './LanguageToggle.svelte';
	import ThemeToggle from './ThemeToggle.svelte';

	let {
		maxWidth = 'max-w-[420px]',
		children
	}: {
		maxWidth?: string;
		children: Snippet;
	} = $props();
</script>

<div class="relative flex min-h-screen w-full items-center justify-center bg-background px-4 py-10">
	<div class="absolute right-4 top-4 z-10 flex items-center gap-2 sm:right-6 sm:top-6">
		<LanguageToggle />
		<ThemeToggle />
	</div>
	<div
		class="animate-scale-in w-full {maxWidth} rounded-3xl border border-border bg-card p-6 text-card-foreground shadow-sm sm:p-8"
	>
		{@render children()}
	</div>
</div>
