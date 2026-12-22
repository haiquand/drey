<script lang="ts">
	import { untrack } from 'svelte';
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import type { WebhookSecretInfo } from '$lib/syncs/flow';

	type WebhookSecretDialogMode = 'created' | 'rotated';

	interface Props {
		open?: boolean;
		mode?: WebhookSecretDialogMode;
		secretInfo?: WebhookSecretInfo | null;
	}

	let { open = $bindable(false), mode = 'rotated', secretInfo = null }: Props = $props();

	let shown = $state<WebhookSecretInfo | null>(null);

	const title = $derived(
		mode === 'created' ? 'GitOps sync created' : 'Webhook secret rotated'
	);
	const description = $derived(
		mode === 'created'
			? 'Use this webhook URL and one-time secret to trigger the new sync.'
			: 'The previous webhook secret is no longer accepted.'
	);
	const alertTitle = $derived(
		mode === 'created' ? 'Webhook secret shown once' : 'New secret shown once'
	);

	$effect(() => {
		const isOpen = open;
		const info = secretInfo;
		const currentMode = mode;
		if (!isOpen || !info) {
			untrack(() => {
				shown = null;
			});
			return;
		}
		if (currentMode && info !== untrack(() => shown)) {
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

<Dialog bind:open maxWidth="max-w-2xl" {title} {description}>
	{#if shown}
		<div class="space-y-4">
			<Alert variant="warning" title={alertTitle}>
				Copy the webhook URL and secret now. This secret is <strong>shown once</strong> and will
				be cleared as soon as this dialog closes; rotate the secret if you lose it.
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
