<script lang="ts">
	import SunIcon from '@lucide/svelte/icons/sun';
	import MoonIcon from '@lucide/svelte/icons/moon';
	import { Button } from '$lib/components/ui/button';
	import { theme } from '$lib/theme.svelte';
	import { i18n } from '$lib/i18n/index.svelte';

	let { compact = false }: { compact?: boolean } = $props();
</script>

<Button
	type="button"
	variant="outline"
	size="sm"
	class="gap-1.5 rounded-full bg-card px-3"
	onclick={() => theme.toggle()}
	aria-label={i18n.t('theme.toggle')}
	title={theme.dark ? i18n.t('theme.useLight') : i18n.t('theme.useDark')}
>
	{#if theme.dark}
		<SunIcon class="size-3.5" aria-hidden="true" />
	{:else}
		<MoonIcon class="size-3.5" aria-hidden="true" />
	{/if}
	{#if !compact}
		<span class="text-xs font-medium">
			{theme.dark ? i18n.t('theme.light') : i18n.t('theme.dark')}
		</span>
	{/if}
</Button>
