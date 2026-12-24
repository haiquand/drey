<script lang="ts">
	import Dialog from '$lib/components/Dialog.svelte';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		open?: boolean;
		syncName: string;
		yaml: string;
	}

	let { open = $bindable(false), syncName, yaml }: Props = $props();
</script>

<Dialog
	bind:open
	maxWidth="max-w-4xl"
	title={`${i18n.t('gitops.yaml.title')} — ${syncName}`}
	description={i18n.t('gitops.yaml.description')}
>
	{#if yaml.trim()}
		<CodeBlock code={yaml} language="yaml" title={i18n.t('gitops.yaml.label')} />
	{:else}
		<p class="rounded-2xl border border-dashed border-border p-6 text-center text-xs text-muted-foreground">
			{i18n.t('gitops.yaml.empty')}
		</p>
	{/if}
</Dialog>
