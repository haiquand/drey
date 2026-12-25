<script lang="ts">
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import InfoIcon from '@lucide/svelte/icons/info';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PauseCircleIcon from '@lucide/svelte/icons/pause-circle';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import SendIcon from '@lucide/svelte/icons/send';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Switch } from '$lib/components/ui/switch';
	import { copyTextToClipboard } from '$lib/components/clipboard';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import { preferences } from '$lib/preferences.svelte';
	import type { NotificationSettings, SettingsApi } from '$lib/settings/client';
	import {
		NOTIFICATION_PAYLOAD_PREVIEW,
		buildNotificationUpdate,
		canSendNotificationTest,
		describeSettingsError,
		notificationEventList,
		notificationTestSummary,
		notificationUrlError,
		NotificationSaveCoordinator,
		type NotificationDraftSnapshot,
		type NotificationSecretAction
	} from '$lib/settings/flow';

	let { api }: { api: SettingsApi } = $props();

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let settings = $state<NotificationSettings | null>(null);
	let draftEnabled = $state(false);
	let draftUrl = $state('');
	let saving = $state(false);
	let saved = $state(false);
	const saveCoordinator = new NotificationSaveCoordinator((busy) => {
		saving = busy;
	});
	let saveError = $state<string | null>(null);

	let secretEditing = $state(false);
	let secretDraft = $state('');
	let showSecret = $state(false);
	let secretError = $state<string | null>(null);
	let clearOpen = $state(false);

	let testing = $state(false);

	const urlIssue = $derived(notificationUrlError(draftUrl, draftEnabled));
	const canTest = $derived(
		Boolean(settings && draftEnabled && !urlIssue && !testing && !saving)
	);
	const events = $derived(settings ? notificationEventList(settings) : ['on_error']);
	const hasSecret = $derived(Boolean(settings?.has_secret));
	const lastTestLabel = $derived.by(() => {
		if (!settings?.last_test_at) return i18n.t('settings.notifications.neverTested');
		const time = preferences.formatTimestamp(settings.last_test_at);
		if (settings.last_test_ok === true) {
			return i18n.t('settings.notifications.lastTestOk', { time });
		}
		if (settings.last_test_ok === false) {
			return i18n.t('settings.notifications.lastTestFailed', { time });
		}
		return time;
	});

	onMount(() => {
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		try {
			const loaded = await api.getNotificationSettings();
			saveCoordinator.reset();
			saveCoordinator.setPersisted({ enabled: loaded.enabled, url: loaded.url });
			settings = loaded;
			draftEnabled = loaded.enabled;
			draftUrl = loaded.url;
			saveError = null;
		} catch (error) {
			loadError = describeSettingsError(error);
		} finally {
			loading = false;
		}
	}

	async function persist(
		secretAction: NotificationSecretAction = { type: 'preserve' }
	): Promise<boolean> {
		saved = false;
		saveError = null;
		try {
			const ok = await saveCoordinator.save(
				(): NotificationDraftSnapshot => ({ enabled: draftEnabled, url: draftUrl }),
				(updated, nextDraft) => {
					settings = updated;
					draftEnabled = nextDraft.enabled;
					draftUrl = nextDraft.url;
					saved =
						nextDraft.enabled === updated.enabled &&
						nextDraft.url.trim() === updated.url;
				},
				(request) => {
					const payload = buildNotificationUpdate({
						enabled: request.draft.enabled,
						url: request.draft.url,
						events,
						secretAction: request.secretAction
					});
					return api.updateNotificationSettings(payload);
				},
				secretAction
			);
			return ok;
		} catch (error) {
			saveError = describeSettingsError(error);
			toast.error(saveError);
			return false;
		}
	}

	async function toggleEnabled(checked: boolean): Promise<void> {
		draftEnabled = checked;
		if (checked && urlIssue) {
			saveError = i18n.t('settings.notifications.urlRequired');
			return;
		}
		await persist();
	}

	async function commitUrl(): Promise<void> {
		saved = false;
		if (urlIssue) {
			saveError = null;
			return;
		}
		if (!saveCoordinator.busy && saveCoordinator.isDraftPersisted({ enabled: draftEnabled, url: draftUrl })) {
			return;
		}
		await persist();
	}

	function startSecretEdit(): void {
		secretEditing = true;
		secretDraft = '';
		secretError = null;
		showSecret = false;
	}

	function cancelSecretEdit(): void {
		secretEditing = false;
		secretDraft = '';
		secretError = null;
		showSecret = false;
	}

	async function saveSecret(): Promise<void> {
		if (!secretDraft.trim()) {
			secretError = i18n.t('settings.notifications.secretRequired');
			return;
		}
		secretError = null;
		const ok = await persist({ type: 'replace', value: secretDraft });
		if (!ok) return;
		secretEditing = false;
		secretDraft = '';
		showSecret = false;
		toast.success(i18n.t('settings.notifications.secretSaved'));
	}

	async function confirmClearSecret(): Promise<void> {
		const ok = await persist({ type: 'clear' });
		if (!ok) return;
		clearOpen = false;
		toast.success(i18n.t('settings.notifications.secretCleared'));
	}

	async function sendTest(): Promise<void> {
		if (!canTest) return;
		testing = true;
		try {
			const result = await api.testNotificationSettings();
			const summary = notificationTestSummary(result);
			if (result.ok) {
				toast.success(i18n.t('settings.notifications.testSuccessSummary', { summary }));
			} else {
				toast.error(i18n.t('settings.notifications.testFailedSummary', { summary }));
			}
			try {
				const refreshed = await api.getNotificationSettings();
				settings = refreshed;
			} catch {
				// Test result toast is still shown even if refresh fails.
			}
		} catch (error) {
			toast.error(describeSettingsError(error));
		} finally {
			testing = false;
		}
	}

	async function copyPayload(): Promise<void> {
		if (await copyTextToClipboard(NOTIFICATION_PAYLOAD_PREVIEW)) {
			toast.success(i18n.t('settings.notifications.payloadCopied'));
		} else {
			toast.error(i18n.t('settings.notifications.copyFailed'));
		}
	}
</script>

{#if loading}
	<div class="h-72 animate-pulse rounded-2xl bg-muted"></div>
{:else if loadError || !settings}
	<Alert.Root variant="destructive">
		<Alert.Title>{i18n.t('settings.notifications.loadErrorTitle')}</Alert.Title>
		<Alert.Description>{loadError ?? i18n.t('settings.notifications.loadErrorFallback')}</Alert.Description>
	</Alert.Root>
	<Button class="mt-4" variant="outline" onclick={() => void load()}>
		{i18n.t('common.retry')}
	</Button>
{:else}
	<div class="space-y-4">
		<Card.Root class="overflow-hidden">
			<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3 border-b border-border">
				<div class="flex items-start gap-2.5">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
						<SendIcon class="size-4" aria-hidden="true" />
					</span>
					<div>
						<Card.Title class="text-sm">{i18n.t('settings.notifications.title')}</Card.Title>
						<Card.Description class="mt-1 text-xs">
							{i18n.t('settings.notifications.description')}
						</Card.Description>
					</div>
				</div>
				<div class="flex items-center gap-2.5">
					{#if saved}
						<span class="rounded-full border border-emerald-200 bg-emerald-50 px-2.5 py-0.5 text-[11px] font-medium text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300">
							{i18n.t('settings.saved')}
						</span>
					{/if}
					<Label for="notify-enabled" class="text-xs font-medium">
						{i18n.t('settings.notifications.enabled')}
					</Label>
					<Switch
						id="notify-enabled"
						checked={draftEnabled}
						disabled={saving}
						onCheckedChange={(checked) => void toggleEnabled(checked)}
					/>
				</div>
			</Card.Header>

			<Card.Content class="space-y-6">
				{#if !draftEnabled}
					<div
						class="flex items-start gap-2 rounded-2xl border border-amber-200 border-l-[3px] border-l-amber-500 bg-amber-50/80 px-4 py-3 text-xs leading-relaxed text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/30 dark:text-amber-200"
					>
						<PauseCircleIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
						<span>{i18n.t('settings.notifications.disabledNote')}</span>
					</div>
				{/if}

				<div class="space-y-2">
					<Label for="notify-url" class="text-xs font-medium">
						{i18n.t('settings.notifications.url')}
					</Label>
					<Input
						id="notify-url"
						bind:value={draftUrl}
						onchange={() => void commitUrl()}
						onblur={() => {
							if (!urlIssue && draftUrl.trim() !== (settings?.url ?? '')) void commitUrl();
						}}
						placeholder="https://hooks.example.com/drey/alerts"
						autocomplete="off"
						spellcheck={false}
						class={cn('font-mono text-xs', urlIssue && draftUrl.length > 0 && 'border-rose-500')}
					/>
					{#if urlIssue}
						<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
							{i18n.t(
								urlIssue === 'required'
									? 'settings.notifications.urlRequired'
									: 'settings.notifications.urlInvalid'
							)}
						</p>
					{/if}
					<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
						{i18n.t('settings.notifications.urlHint')}
					</p>
				</div>

				<div class="space-y-2">
					<p class="text-xs font-medium">{i18n.t('settings.notifications.secret')}</p>
					{#if secretEditing}
						<div class="space-y-3 rounded-2xl border border-border bg-muted/30 p-4">
							<div class="relative">
								<Input
									id="notify-secret-input"
									type={showSecret ? 'text' : 'password'}
									bind:value={secretDraft}
									oninput={() => (secretError = null)}
									placeholder={i18n.t('settings.notifications.secretPlaceholder')}
									autocomplete="new-password"
									spellcheck={false}
									class={cn('pr-11 font-mono text-xs', secretError && 'border-rose-500')}
								/>
								<Button
									type="button"
									variant="ghost"
									size="icon-sm"
									class="absolute right-1 top-1/2 -translate-y-1/2"
									aria-label={showSecret
										? i18n.t('auth.hidePassword')
										: i18n.t('auth.showPassword')}
									onclick={() => (showSecret = !showSecret)}
								>
									{#if showSecret}
										<EyeOffIcon class="size-4" aria-hidden="true" />
									{:else}
										<EyeIcon class="size-4" aria-hidden="true" />
									{/if}
								</Button>
							</div>
							{#if secretError}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{secretError}</p>
							{:else}
								<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('settings.notifications.secretHint')}
								</p>
							{/if}
							<div class="flex items-center justify-end gap-2">
								<Button
									type="button"
									variant="outline"
									size="sm"
									disabled={saving}
									onclick={cancelSecretEdit}
								>
									{i18n.t('common.cancel')}
								</Button>
								<Button
									type="button"
									size="sm"
									disabled={saving}
									onclick={() => void saveSecret()}
								>
									{saving
										? i18n.t('settings.saving')
										: i18n.t('settings.notifications.secretSave')}
								</Button>
							</div>
						</div>
					{:else}
						<div
							class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-muted/30 px-4 py-3"
						>
							<div class="flex flex-wrap items-center gap-2">
								<span class="text-xs font-medium">
									{i18n.t('settings.notifications.secret')}
								</span>
								{#if hasSecret}
									<span
										class="inline-flex items-center gap-1.5 text-xs font-medium text-emerald-700 dark:text-emerald-400"
									>
										<LockIcon class="size-3.5" aria-hidden="true" />
										{i18n.t('settings.notifications.secretConfigured')}
									</span>
								{:else}
									<span class="text-xs text-muted-foreground">
										{i18n.t('settings.notifications.secretNotConfigured')}
									</span>
								{/if}
							</div>
							<div class="flex items-center gap-2">
								<Button
									type="button"
									variant="outline"
									size="sm"
									disabled={saving}
									onclick={startSecretEdit}
								>
									{hasSecret
										? i18n.t('settings.notifications.secretReplace')
										: i18n.t('settings.notifications.secretConfigure')}
								</Button>
								{#if hasSecret}
									<Button
										type="button"
										variant="outline"
										size="sm"
										class="border-rose-200 text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-400 dark:hover:bg-rose-950/40"
										disabled={saving}
										onclick={() => (clearOpen = true)}
									>
										{i18n.t('settings.notifications.secretClear')}
									</Button>
								{/if}
							</div>
						</div>
					{/if}
				</div>

				<div class="space-y-2">
					<p class="text-xs font-medium">{i18n.t('settings.notifications.events')}</p>
					<div
						class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-muted/30 px-4 py-3"
					>
						<span class="inline-flex items-center gap-2 text-xs font-medium">
							<span
								class="flex size-4 shrink-0 items-center justify-center rounded-full bg-emerald-500 text-white"
							>
								<CheckIcon class="size-2.5" aria-hidden="true" />
							</span>
							{i18n.t('settings.notifications.eventFailure')}
						</span>
						<code class="font-mono text-[11px] text-muted-foreground">on_error</code>
					</div>
					<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
						{i18n.t('settings.notifications.eventsHint')}
					</p>
				</div>

				<div class="space-y-2">
					<div class="flex flex-wrap items-center justify-between gap-3">
						<p class="text-xs font-medium">{i18n.t('settings.notifications.payload')}</p>
						<Button type="button" variant="outline" size="sm" onclick={() => void copyPayload()}>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('settings.notifications.copyPayload')}
						</Button>
					</div>
					<pre class="overflow-x-auto rounded-2xl bg-zinc-950 p-4 font-mono text-[11px] leading-relaxed text-zinc-100 selection:bg-zinc-700 dark:bg-black">{NOTIFICATION_PAYLOAD_PREVIEW}</pre>
					<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
						{i18n.t('settings.notifications.payloadNote')}
					</p>
				</div>
			</Card.Content>

			<div
				class="flex flex-wrap items-center justify-between gap-4 border-t border-border bg-muted/20 px-6 py-4"
			>
				<div class="flex flex-wrap items-center gap-x-5 gap-y-1.5 text-[11px] text-muted-foreground">
					<span class="inline-flex items-center gap-1.5">
						{i18n.t('settings.notifications.lastTest')}:
						<span
							class={cn(
								'tabular-nums',
								settings.last_test_ok === true && 'font-medium text-emerald-700 dark:text-emerald-400',
								settings.last_test_ok === false && 'font-medium text-rose-600 dark:text-rose-400'
							)}
						>
							{lastTestLabel}
						</span>
					</span>
					<span class="inline-flex items-center gap-1.5">
						{i18n.t('settings.notifications.lastDelivery')}:
						<span class="font-mono text-foreground">
							{settings.last_delivery_at
								? preferences.formatTimestamp(settings.last_delivery_at)
								: i18n.t('settings.notifications.noDelivery')}
						</span>
					</span>
				</div>
				<div class="flex flex-wrap items-center justify-end gap-2">
					{#if !canTest && !testing}
						<span class="text-[11px] text-muted-foreground">
							{i18n.t('settings.notifications.testHint')}
						</span>
					{/if}
					<Button
						type="button"
						variant="outline"
						size="sm"
						disabled={!canTest}
						onclick={() => void sendTest()}
					>
						<RefreshCwIcon
							class={cn('size-3.5', testing && 'animate-spin')}
							aria-hidden="true"
						/>
						{testing
							? i18n.t('settings.notifications.testing')
							: i18n.t('settings.notifications.testButton')}
					</Button>
				</div>
			</div>
		</Card.Root>

		{#if saveError}
			<Alert.Root variant="destructive">
				<Alert.Title>{i18n.t('settings.notifications.saveErrorTitle')}</Alert.Title>
				<Alert.Description>{saveError}</Alert.Description>
			</Alert.Root>
		{/if}

		<p class="flex items-start gap-2 text-[11px] text-muted-foreground">
			<InfoIcon class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
			<span>{i18n.t('settings.notifications.gitWebhookNote')}</span>
		</p>
	</div>

	<AlertDialog.Root bind:open={clearOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('settings.notifications.clearTitle')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('settings.notifications.clearDescription')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" disabled={saving}>
					{i18n.t('common.cancel')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					disabled={saving}
					onclick={() => void confirmClearSecret()}
				>
					{i18n.t('settings.notifications.secretClear')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>
{/if}
