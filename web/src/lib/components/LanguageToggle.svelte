<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';

	let {
		onchange
	}: {
		onchange?: (locale: 'en' | 'zh-CN') => void;
	} = $props();

	function setLocale(locale: 'en' | 'zh-CN'): void {
		i18n.setLocale(locale);
		onchange?.(locale);
	}
</script>

<div
	class="inline-flex items-center rounded-full border border-border bg-card p-0.5"
	role="group"
	aria-label={i18n.t('language.label')}
>
	<Button
		type="button"
		variant={i18n.locale === 'en' ? 'default' : 'ghost'}
		size="xs"
		class="h-6 rounded-full px-2.5 text-[11px]"
		aria-pressed={i18n.locale === 'en'}
		onclick={() => setLocale('en')}
	>
		{i18n.t('language.en')}
	</Button>
	<Button
		type="button"
		variant={i18n.locale === 'zh-CN' ? 'default' : 'ghost'}
		size="xs"
		class="h-6 rounded-full px-2.5 text-[11px]"
		aria-pressed={i18n.locale === 'zh-CN'}
		onclick={() => setLocale('zh-CN')}
	>
		{i18n.t('language.zh')}
	</Button>
</div>
