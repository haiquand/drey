<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import ChevronUpIcon from '@lucide/svelte/icons/chevron-up';
	import WebhookIcon from '@lucide/svelte/icons/webhook';
	import LockIcon from '@lucide/svelte/icons/lock';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Switch } from '$lib/components/ui/switch';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { GitSync, WebhookSecretInfo } from '$lib/syncs/flow';

	interface Props {
		sync: GitSync;
		disabled?: boolean;
		onToggle: (enabled: boolean) => Promise<boolean>;
		onRotate: () => Promise<WebhookSecretInfo | null>;
	}

	let { sync, disabled = false, onToggle, onRotate }: Props = $props();

	let collapsed = $state(false);
	let toggling = $state(false);
	let rotateOpen = $state(false);
	let rotating = $state(false);
	let rotateError = $state<string | null>(null);
	let secretInfo = $state<WebhookSecretInfo | null>(null);
	let lastSyncId = '';

	$effect(() => {
		const id = sync.id;
		if (id === untrack(() => lastSyncId)) return;
		lastSyncId = id;
		untrack(() => {
			secretInfo = null;
			rotateError = null;
			rotateOpen = false;
			rotating = false;
			toggling = false;
		});
	});

	onDestroy(() => {
		secretInfo = null;
	});

	async function toggleWebhook(checked: boolean): Promise<void> {
		if (disabled || toggling) return;
		toggling = true;
		try {
			await onToggle(checked);
		} finally {
			toggling = false;
		}
	}

	async function copyValue(
		value: string,
		successKey: 'gitops.webhooks.copiedUrl' | 'gitops.webhooks.copiedSecret'
	): Promise<void> {
		if (!value) return;
		if (await copyTextToClipboard(value)) {
			toast.success(i18n.t(successKey));
		} else {
			toast.error(i18n.t('gitops.webhooks.copyFailed'));
		}
	}

	function openRotate(): void {
		rotateError = null;
		rotateOpen = true;
	}

	async function confirmRotate(): Promise<void> {
		if (rotating) return;
		rotating = true;
		rotateError = null;
		try {
			const info = await onRotate();
			if (info) {
				secretInfo = info;
				rotateOpen = false;
			} else {
				rotateError = i18n.t('gitops.webhooks.rotateFailed');
			}
		} finally {
			rotating = false;
		}
	}

	function hideSecret(): void {
		secretInfo = null;
	}
</script>

<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
	<div class="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-4">
		<div class="flex items-start gap-2.5">
			<span
				class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
			>
				<WebhookIcon class="size-4" aria-hidden="true" />
			</span>
			<div>
				<h2 class="text-sm font-semibold">{i18n.t('gitops.webhooks.title')}</h2>
				<p class="mt-0.5 text-xs text-muted-foreground">
					{i18n.t('gitops.webhooks.description')}
				</p>
			</div>
		</div>
		<Button
			type="button"
			variant="outline"
			size="sm"
			class="rounded-full bg-card"
			onclick={() => {
				collapsed = !collapsed;
				if (collapsed) secretInfo = null;
			}}
		>
			{collapsed ? i18n.t('gitops.webhooks.show') : i18n.t('gitops.webhooks.hide')}
			{#if collapsed}
				<ChevronDownIcon class="size-3.5" aria-hidden="true" />
			{:else}
				<ChevronUpIcon class="size-3.5" aria-hidden="true" />
			{/if}
		</Button>
	</div>

	{#if !collapsed}
		<div class="space-y-5 px-5 py-4">
			<div class="flex flex-wrap items-center justify-between gap-3">
				<div>
					<p class="text-xs font-medium">{i18n.t('gitops.webhooks.enabledLabel')}</p>
					<p class="mt-0.5 text-[11px] text-muted-foreground">
						{sync.webhook_enabled
							? i18n.t('gitops.webhooks.enabled')
							: i18n.t('gitops.webhooks.disabled')}
					</p>
				</div>
				<Switch
					checked={sync.webhook_enabled}
					disabled={disabled || toggling}
					aria-label={i18n.t('gitops.webhooks.enabledLabel')}
					onCheckedChange={(checked) => void toggleWebhook(Boolean(checked))}
				/>
			</div>

			<div class="space-y-1.5">
				<p class="text-xs font-medium">{i18n.t('gitops.webhooks.urlLabel')}</p>
				<div class="flex flex-wrap items-center gap-2">
					<Input
						readonly
						value={sync.webhook_url}
						class="min-w-0 flex-1 font-mono text-xs"
						aria-label={i18n.t('gitops.webhooks.urlLabel')}
					/>
					<Button
						type="button"
						variant="outline"
						size="sm"
						class="rounded-full bg-card"
						onclick={() => void copyValue(sync.webhook_url, 'gitops.webhooks.copiedUrl')}
					>
						<CopyIcon class="size-3.5" aria-hidden="true" />
						{i18n.t('gitops.webhooks.copyUrl')}
					</Button>
				</div>
				<p class="text-[11px] text-muted-foreground">{i18n.t('gitops.webhooks.urlHint')}</p>
			</div>

			<div class="space-y-2">
				<p class="text-xs font-medium">{i18n.t('gitops.webhooks.secretLabel')}</p>
				{#if secretInfo}
					<div
						class="space-y-3 rounded-2xl border border-amber-200 border-l-[3px] border-l-amber-500 bg-amber-50/90 px-4 py-3 dark:border-amber-900/60 dark:bg-amber-950/30"
					>
						<p class="text-xs font-semibold text-amber-800 dark:text-amber-200">
							{i18n.t('gitops.webhooks.revealWarning')}
						</p>
						<div class="flex flex-wrap items-center gap-2">
							<Input
								readonly
								value={secretInfo.webhookSecret}
								class="min-w-0 flex-1 border-amber-300 bg-card font-mono text-xs dark:border-amber-800/60"
								aria-label={i18n.t('gitops.webhooks.secretLabel')}
							/>
							<Button
								type="button"
								variant="outline"
								size="sm"
								class="rounded-full bg-card"
								onclick={() =>
									void copyValue(secretInfo?.webhookSecret ?? '', 'gitops.webhooks.copiedSecret')}
							>
								<CopyIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('gitops.webhooks.copySecret')}
							</Button>
							<Button
								type="button"
								variant="outline"
								size="sm"
								class="rounded-full bg-card"
								onclick={hideSecret}
							>
								{i18n.t('gitops.webhooks.hideSecret')}
							</Button>
						</div>
					</div>
				{:else}
					<div class="flex flex-wrap items-center gap-2">
						<span
							class="inline-flex items-center gap-1.5 rounded-full border border-border bg-muted/50 px-2.5 py-0.5 font-mono text-[11px] text-muted-foreground"
						>
							<LockIcon class="size-3" aria-hidden="true" />
							{sync.has_webhook_secret
								? i18n.t('gitops.webhooks.secretMasked')
								: i18n.t('gitops.webhooks.secretMissing')}
						</span>
						<Button
							type="button"
							variant="outline"
							size="sm"
							class="rounded-full bg-card"
							disabled={disabled || rotating}
							onclick={openRotate}
						>
							{i18n.t('gitops.webhooks.rotate')}
						</Button>
					</div>
				{/if}
				<p class="text-[11px] text-muted-foreground">{i18n.t('gitops.webhooks.helper')}</p>
			</div>
		</div>
	{/if}
</div>

<AlertDialog.Root bind:open={rotateOpen}>
	<AlertDialog.Content class="rounded-3xl sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('gitops.webhooks.rotateConfirmTitle')}</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('gitops.webhooks.rotateConfirmDescription')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		{#if rotateError}
			<p class="text-xs text-rose-600 dark:text-rose-400">{rotateError}</p>
		{/if}
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" class="rounded-full" disabled={rotating}>
				{i18n.t('gitops.webhooks.rotateCancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				class="rounded-full"
				disabled={rotating}
				onclick={() => void confirmRotate()}
			>
				{rotating
					? i18n.t('gitops.webhooks.rotating')
					: i18n.t('gitops.webhooks.rotateConfirmButton')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
