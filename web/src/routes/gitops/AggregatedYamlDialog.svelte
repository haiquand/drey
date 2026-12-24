<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import * as Dialog from '$lib/components/ui/dialog';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		open?: boolean;
		syncName: string;
		yaml: string;
	}

	let { open = $bindable(false), syncName, yaml }: Props = $props();
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-4xl">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">
				{`${i18n.t('gitops.yaml.title')} — ${syncName}`}
			</Dialog.Title>
			<Dialog.Description>{i18n.t('gitops.yaml.description')}</Dialog.Description>
		</Dialog.Header>
		<div class="text-sm text-muted-foreground">
			{#if yaml.trim()}
				<CodeBlock code={yaml} language="yaml" title={i18n.t('gitops.yaml.label')} />
			{:else}
				<p class="rounded-2xl border border-dashed border-border p-6 text-center text-xs text-muted-foreground">
					{i18n.t('gitops.yaml.empty')}
				</p>
			{/if}
		</div>
		<Dialog.Footer>
			<Button variant="secondary" size="sm" onclick={() => (open = false)}>Close</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
