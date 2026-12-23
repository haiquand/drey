<script lang="ts">
	import { toast } from 'svelte-sonner';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { CodeBlock } from '$lib/components/ui/code-block';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { WebhookSecretInfo } from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		mode?: 'created' | 'rotated';
		info?: WebhookSecretInfo | null;
	}

	let { open = $bindable(false), mode = 'created', info = null }: Props = $props();

	const title = $derived(
		mode === 'created' ? i18n.t('gitops.secret.createdTitle') : i18n.t('gitops.secret.rotatedTitle')
	);

	async function copyValue(value: string, successKey: 'gitops.secret.copiedUrl' | 'gitops.secret.copiedSecret'): Promise<void> {
		if (!value) return;
		if (await copyTextToClipboard(value)) {
			toast.success(i18n.t(successKey));
		} else {
			toast.error(i18n.t('gitops.secret.copyFailed'));
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="rounded-3xl sm:max-w-2xl">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">{title}</Dialog.Title>
			<Dialog.Description class="text-xs">
				{i18n.t('gitops.secret.description')}
			</Dialog.Description>
		</Dialog.Header>

		{#if info}
			<div class="space-y-4">
				<div
					class="rounded-2xl border border-amber-200 border-l-[3px] border-l-amber-500 bg-amber-50/90 px-4 py-3 text-xs text-amber-800 dark:border-amber-900/60 dark:border-l-amber-400 dark:bg-amber-950/35 dark:text-amber-200"
				>
					<p class="font-semibold">{i18n.t('gitops.secret.oneTime')}</p>
					<p class="mt-1 leading-relaxed">{i18n.t('gitops.secret.warning')}</p>
				</div>

				<div class="space-y-1.5">
					<div class="flex items-center justify-between gap-2">
						<span class="text-xs font-medium">{i18n.t('gitops.secret.urlLabel')}</span>
						<Button
							type="button"
							variant="outline"
							size="sm"
							class="rounded-full"
							onclick={() => void copyValue(info.webhookUrl, 'gitops.secret.copiedUrl')}
						>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('gitops.secret.copyUrl')}
						</Button>
					</div>
					<CodeBlock code={info.webhookUrl} title={info.webhookUrl} />
				</div>

				<div class="space-y-1.5">
					<div class="flex items-center justify-between gap-2">
						<span class="text-xs font-medium">{i18n.t('gitops.secret.secretLabel')}</span>
						<Button
							type="button"
							variant="outline"
							size="sm"
							class="rounded-full"
							onclick={() => void copyValue(info.webhookSecret, 'gitops.secret.copiedSecret')}
						>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('gitops.secret.copySecret')}
						</Button>
					</div>
					<CodeBlock code={info.webhookSecret} title={info.webhookSecret} />
				</div>
			</div>
		{/if}

		<Dialog.Footer>
			<Button type="button" class="rounded-full" onclick={() => (open = false)}>
				{i18n.t('gitops.secret.done')}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
