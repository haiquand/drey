<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import type { WebhookSecretInfo } from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		secretInfo?: WebhookSecretInfo | null;
	}

	let { open = $bindable(false), secretInfo = null }: Props = $props();

	let shown = $state<WebhookSecretInfo | null>(null);

	$effect(() => {
		const isOpen = open;
		const info = secretInfo;
		if (!isOpen) {
			untrack(() => {
				shown = null;
			});
			return;
		}
		if (info && info !== untrack(() => shown)) {
			untrack(() => {
				shown = info;
			});
		}
	});

	function close(): void {
		shown = null;
		open = false;
	}
</script>

<Dialog
	bind:open
	maxWidth="max-w-2xl"
	title="Webhook secret rotated"
	description="The previous webhook secret is no longer accepted."
>
	{#if shown}
		<div class="space-y-4">
			<Alert variant="warning" title="New secret shown once">
				Copy the new webhook URL and secret now. This secret is <strong>shown once</strong> and will
				be cleared as soon as this dialog closes.
			</Alert>
			<div class="space-y-2">
				<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
					Webhook URL for {shown.syncName}
				</p>
				<CodeBlock code={shown.webhookUrl} language="url" title="Webhook URL" />
			</div>
			<div class="space-y-2">
				<p class="text-xs font-medium uppercase tracking-wide text-slate-500 dark:text-slate-400">
					One-time Webhook Secret
				</p>
				<CodeBlock code={shown.webhookSecret} language="secret" title="Webhook Secret" />
			</div>
			<div class="flex justify-end">
				<Button onclick={close}>Done</Button>
			</div>
		</div>
	{:else}
		<p class="text-sm text-slate-500 dark:text-slate-400">No webhook secret is available.</p>
	{/if}
</Dialog>
