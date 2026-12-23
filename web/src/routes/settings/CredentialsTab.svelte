<script lang="ts">
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import AlertTriangleIcon from '@lucide/svelte/icons/alert-triangle';
	import CheckIcon from '@lucide/svelte/icons/check';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import GitBranchIcon from '@lucide/svelte/icons/git-branch';
	import InfoIcon from '@lucide/svelte/icons/info';
	import KeyIcon from '@lucide/svelte/icons/key';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Select from '$lib/components/ui/select';
	import { Textarea } from '$lib/components/ui/textarea';
	import * as Tooltip from '$lib/components/ui/tooltip';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import { preferences } from '$lib/preferences.svelte';
	import {
		SettingsApiError,
		type GitProvider,
		type SettingsApi,
		type SopsKeyStatus
	} from '$lib/settings/client';
	import {
		PROVIDER_TYPES,
		buildProviderCreateRequest,
		buildProviderUpdateRequest,
		canDeleteProvider,
		describeSettingsError,
		emptyProviderForm,
		nextProviderBaseUrl,
		providerDefaultBaseUrl,
		providerToForm,
		providerTypeLabelKey,
		validateProviderForm,
		validateSopsAgeKey,
		type ProviderFormValues
	} from '$lib/settings/flow';

	let { api }: { api: SettingsApi } = $props();

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let sops = $state<SopsKeyStatus | null>(null);
	let providers = $state<GitProvider[]>([]);
	let affectedSyncCount = $state(0);
	let syncsAvailable = $state(true);

	let sopsEditing = $state(false);
	let sopsDraft = $state('');
	let sopsError = $state<string | null>(null);
	let sopsSaving = $state(false);
	let sopsClearOpen = $state(false);
	let sopsClearError = $state<string | null>(null);
	let sopsClearing = $state(false);

	let providerDialogOpen = $state(false);
	let providerMode = $state<'create' | 'edit'>('create');
	let providerTarget = $state<GitProvider | null>(null);
	let providerForm = $state<ProviderFormValues>(emptyProviderForm());
	let providerBaseCustomized = $state(false);
	let providerError = $state<string | null>(null);
	let providerSaving = $state(false);
	let showProviderSecret = $state(false);

	let providerDeleteOpen = $state(false);
	let providerDeleteTarget = $state<GitProvider | null>(null);
	let providerDeleteError = $state<string | null>(null);
	let providerDeleting = $state(false);

	const providerTypeOptions = $derived(
		PROVIDER_TYPES.map((type) => ({
			value: type,
			label: i18n.t(providerTypeLabelKey(type))
		}))
	);

	onMount(() => {
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		try {
			const [sopsResult, providerResult, syncsResult] = await Promise.allSettled([
				api.getSopsKeySettings(),
				api.listGitProviders(),
				api.listSyncs()
			]);
			if (sopsResult.status !== 'fulfilled') throw sopsResult.reason;
			if (providerResult.status !== 'fulfilled') throw providerResult.reason;
			sops = sopsResult.value;
			providers = providerResult.value;
			if (syncsResult.status === 'fulfilled') {
				syncsAvailable = true;
				affectedSyncCount = syncsResult.value.filter((sync) => sync.sops_enabled).length;
			} else {
				syncsAvailable = false;
				affectedSyncCount = 0;
			}
			sopsError = null;
		} catch (error) {
			loadError = describeSettingsError(error);
		} finally {
			loading = false;
		}
	}

	async function refreshProviders(): Promise<void> {
		try {
			providers = await api.listGitProviders();
		} catch (error) {
			toast.error(describeSettingsError(error));
		}
	}

	async function refreshSops(): Promise<void> {
		try {
			sops = await api.getSopsKeySettings();
		} catch {
			// Keep the current status if refresh fails.
		}
	}

	function sopsValidationMessage(code: string): string {
		switch (code) {
			case 'empty':
				return i18n.t('settings.credentials.sops.errors.empty');
			case 'prefix':
				return i18n.t('settings.credentials.sops.errors.prefix');
			case 'multiline':
				return i18n.t('settings.credentials.sops.errors.multiline');
			case 'control':
				return i18n.t('settings.credentials.sops.errors.control');
			default:
				return i18n.t('settings.credentials.sops.errors.tooLong');
		}
	}

	function startSopsEdit(): void {
		sopsEditing = true;
		sopsDraft = '';
		sopsError = null;
	}

	function cancelSopsEdit(): void {
		sopsEditing = false;
		sopsDraft = '';
		sopsError = null;
	}

	async function saveSopsKey(): Promise<void> {
		const validation = validateSopsAgeKey(sopsDraft);
		if (!validation.ok) {
			sopsError = sopsValidationMessage(validation.code);
			return;
		}
		sopsSaving = true;
		sopsError = null;
		try {
			const updated = await api.updateSopsKeySettings(validation.value);
			sops = updated;
			sopsDraft = '';
			sopsEditing = false;
			toast.success(i18n.t('settings.credentials.sops.savedToast'));
		} catch (error) {
			sopsError = describeSettingsError(error);
			toast.error(sopsError);
			if (error instanceof SettingsApiError && error.status === 409) await refreshSops();
		} finally {
			sopsSaving = false;
		}
	}

	async function confirmClearSops(): Promise<void> {
		if (sopsClearing) return;
		sopsClearing = true;
		sopsClearError = null;
		try {
			await api.deleteSopsKeySettings();
			sops = { configured: false, source: 'none' };
			sopsClearOpen = false;
			sopsEditing = false;
			sopsDraft = '';
			toast.success(i18n.t('settings.credentials.sops.clearedToast'));
		} catch (error) {
			sopsClearError = describeSettingsError(error);
			toast.error(sopsClearError);
			if (error instanceof SettingsApiError && error.status === 409) {
				await refreshSops();
				sopsClearOpen = false;
			}
		} finally {
			sopsClearing = false;
		}
	}

	function openProviderCreate(): void {
		providerMode = 'create';
		providerTarget = null;
		providerForm = emptyProviderForm('github');
		providerBaseCustomized = false;
		providerError = null;
		showProviderSecret = false;
		providerDialogOpen = true;
	}

	function openProviderEdit(provider: GitProvider): void {
		providerMode = 'edit';
		providerTarget = provider;
		providerForm = providerToForm(provider);
		const defaultUrl = providerDefaultBaseUrl(provider.provider_type);
		providerBaseCustomized = Boolean(provider.base_url && provider.base_url !== defaultUrl);
		providerError = null;
		showProviderSecret = false;
		providerDialogOpen = true;
	}

	function changeProviderType(nextType: string): void {
		const previous = providerForm.providerType;
		const nextUrl = nextProviderBaseUrl(
			previous,
			nextType,
			providerForm.baseUrl,
			providerBaseCustomized
		);
		providerForm = { ...providerForm, providerType: nextType, baseUrl: nextUrl };
		providerError = null;
	}

	async function submitProvider(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (providerSaving) return;
		const validation = validateProviderForm(providerForm, providerMode);
		if (validation) {
			providerError = i18n.t(validation);
			return;
		}
		providerSaving = true;
		providerError = null;
		try {
			if (providerMode === 'create') {
				const created = await api.createGitProvider(buildProviderCreateRequest(providerForm));
				toast.success(
					i18n.t('settings.credentials.providers.toastCreated', { name: created.name })
				);
			} else if (providerTarget) {
				const updated = await api.updateGitProvider(
					providerTarget.id,
					buildProviderUpdateRequest(providerForm, providerTarget)
				);
				toast.success(
					i18n.t('settings.credentials.providers.toastUpdated', { name: updated.name })
				);
			}
			providerDialogOpen = false;
			await refreshProviders();
		} catch (error) {
			providerError = describeSettingsError(error);
		} finally {
			providerSaving = false;
		}
	}

	function openProviderDelete(provider: GitProvider): void {
		if (!canDeleteProvider(provider)) return;
		providerDeleteTarget = provider;
		providerDeleteError = null;
		providerDeleteOpen = true;
	}

	async function confirmProviderDelete(): Promise<void> {
		if (!providerDeleteTarget || providerDeleting) return;
		providerDeleting = true;
		providerDeleteError = null;
		try {
			const name = providerDeleteTarget.name;
			await api.deleteGitProvider(providerDeleteTarget.id);
			providerDeleteOpen = false;
			providerDeleteTarget = null;
			toast.success(i18n.t('settings.credentials.providers.toastDeleted', { name }));
			await refreshProviders();
		} catch (error) {
			providerDeleteError = describeSettingsError(error);
			toast.error(providerDeleteError);
			if (error instanceof SettingsApiError && error.status === 409) await refreshProviders();
		} finally {
			providerDeleting = false;
		}
	}

	function sopsClearText(): string {
		return syncsAvailable
			? i18n.t('settings.credentials.sops.clearDescription', { n: affectedSyncCount })
			: i18n.t('settings.credentials.sops.clearDescriptionFallback');
	}
</script>

{#if loading}
	<div class="space-y-4">
		<div class="h-44 animate-pulse rounded-2xl bg-muted"></div>
		<div class="h-64 animate-pulse rounded-2xl bg-muted"></div>
	</div>
{:else if loadError || !sops}
	<Alert.Root variant="destructive">
		<Alert.Title>{i18n.t('settings.credentials.loadErrorTitle')}</Alert.Title>
		<Alert.Description>{loadError ?? i18n.t('settings.credentials.loadErrorFallback')}</Alert.Description>
	</Alert.Root>
	<Button class="mt-4" variant="outline" onclick={() => void load()}>
		{i18n.t('common.retry')}
	</Button>
{:else}
	<div class="space-y-6">
		<Card.Root>
			<Card.Header>
				<div class="flex items-start gap-2.5">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
						<KeyIcon class="size-4" aria-hidden="true" />
					</span>
					<div>
						<Card.Title class="text-sm">{i18n.t('settings.credentials.sops.title')}</Card.Title>
						<Card.Description class="mt-1 text-xs">
							{i18n.t('settings.credentials.sops.description')}
						</Card.Description>
					</div>
				</div>
			</Card.Header>
			<Card.Content>
				{#if sops.source === 'env'}
					<div
						class="flex flex-wrap items-start gap-3 rounded-2xl border border-border bg-muted/40 px-4 py-4"
					>
						<span
							class="flex size-9 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground"
						>
							<LockIcon class="size-4" aria-hidden="true" />
						</span>
						<div class="min-w-0 flex-1">
							<p class="text-[13px] font-semibold">
								{i18n.t('settings.credentials.sops.envTitle')}
							</p>
							<p class="mt-1 text-xs leading-relaxed text-muted-foreground">
								{i18n.t('settings.credentials.sops.envDescription', {
									var: sops.env_var ?? 'SOPS_AGE_KEY'
								})}
							</p>
							<p class="mt-1.5 text-[11px] leading-relaxed text-muted-foreground">
								{i18n.t('settings.credentials.sops.envNote')}
							</p>
						</div>
						<span
							class="inline-flex shrink-0 items-center rounded-full border border-border bg-card px-2.5 py-1 text-[11px] font-medium text-muted-foreground"
						>
							{i18n.t('settings.credentials.sops.readonly')}
						</span>
					</div>
				{:else if sops.source === 'stored' && !sopsEditing}
					<div
						class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-border bg-muted/30 px-4 py-3.5"
					>
						<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
							<span
								class="inline-flex items-center gap-2 text-xs font-medium text-emerald-700 dark:text-emerald-400"
							>
								<LockIcon class="size-3.5" aria-hidden="true" />
								{i18n.t('settings.credentials.sops.configured')}
							</span>
							{#if sops.updated_at}
								<span class="text-[11px] tabular-nums text-muted-foreground">
									{i18n.t('settings.credentials.sops.updatedAt', {
										time: preferences.formatTimestamp(sops.updated_at)
									})}
								</span>
							{/if}
						</div>
						<div class="flex shrink-0 items-center gap-2">
							<Button type="button" variant="outline" size="sm" onclick={startSopsEdit}>
								{i18n.t('settings.credentials.sops.replace')}
							</Button>
							<Button
								type="button"
								variant="outline"
								size="sm"
								class="border-rose-200 text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-400 dark:hover:bg-rose-950/40"
								onclick={() => {
									sopsClearError = null;
									sopsClearOpen = true;
								}}
							>
								{i18n.t('settings.credentials.sops.clear')}
							</Button>
						</div>
					</div>
				{:else}
					<div class="space-y-3">
						{#if !sops.configured}
							<p class="flex items-center gap-1.5 text-xs text-amber-700 dark:text-amber-400">
								<AlertTriangleIcon class="size-3.5 shrink-0" aria-hidden="true" />
								{i18n.t('settings.credentials.sops.notConfigured')}
							</p>
						{/if}
						<Textarea
							id="sops-age-key"
							bind:value={sopsDraft}
							rows={3}
							spellcheck={false}
							placeholder={i18n.t('settings.credentials.sops.pastePlaceholder')}
							class={cn(
								'min-h-24 resize-y font-mono text-[13px] leading-relaxed',
								sopsError && 'border-rose-500'
							)}
							oninput={() => (sopsError = null)}
						/>
						{#if sopsError}
							<p class="flex items-center gap-1.5 text-xs text-rose-600 dark:text-rose-400">
								<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
								<span>{sopsError}</span>
							</p>
						{/if}
						<div class="flex flex-wrap items-center justify-between gap-3">
							<p class="max-w-xl text-[11px] leading-relaxed text-muted-foreground">
								{i18n.t('settings.credentials.sops.hint')}
							</p>
							<div class="flex shrink-0 items-center gap-2">
								{#if sops.configured}
									<Button
										type="button"
										variant="outline"
										size="sm"
										disabled={sopsSaving}
										onclick={cancelSopsEdit}
									>
										{i18n.t('common.cancel')}
									</Button>
								{/if}
								<Button
									type="button"
									size="sm"
									disabled={sopsSaving}
									onclick={() => void saveSopsKey()}
								>
									<CheckIcon class="size-3.5" aria-hidden="true" />
									{sopsSaving
										? i18n.t('settings.saving')
										: i18n.t('settings.credentials.sops.save')}
								</Button>
							</div>
						</div>
					</div>
				{/if}
			</Card.Content>
		</Card.Root>

		<Card.Root class="overflow-hidden">
			<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3 border-b border-border">
				<div class="flex items-start gap-2.5">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
						<GitBranchIcon class="size-4" aria-hidden="true" />
					</span>
					<div>
						<Card.Title class="text-sm">{i18n.t('settings.credentials.providers.title')}</Card.Title>
						<Card.Description class="mt-1 text-xs">
							{i18n.t('settings.credentials.providers.description')}
						</Card.Description>
					</div>
				</div>
				<Button type="button" size="sm" onclick={openProviderCreate}>
					<PlusIcon class="size-3.5" aria-hidden="true" />
					{i18n.t('settings.credentials.providers.add')}
				</Button>
			</Card.Header>
			<Card.Content class="p-0">
				{#if providers.length === 0}
					<div class="flex flex-col items-center gap-2 px-6 py-10 text-center">
						<span
							class="flex size-10 items-center justify-center rounded-full border border-border bg-muted text-muted-foreground"
						>
							<KeyIcon class="size-4" aria-hidden="true" />
						</span>
						<p class="text-sm font-medium">{i18n.t('settings.credentials.providers.emptyTitle')}</p>
						<p class="max-w-md text-xs leading-relaxed text-muted-foreground">
							{i18n.t('settings.credentials.providers.emptyDescription')}
						</p>
					</div>
				{:else}
					<div class="divide-y divide-border">
						{#each providers as provider (provider.id)}
							{@const deletable = canDeleteProvider(provider)}
							<div class="flex flex-wrap items-start justify-between gap-3 px-6 py-4">
								<div class="min-w-0 flex-1 space-y-2">
									<div class="flex flex-wrap items-center gap-2">
										<span class="break-all text-sm font-semibold">{provider.name}</span>
										<Badge variant="outline" class="rounded-full px-2.5 py-0.5 text-[11px] font-medium">
											{i18n.t(providerTypeLabelKey(provider.provider_type))}
										</Badge>
										<span
											class="inline-flex items-center rounded-full border border-border bg-muted px-2.5 py-0.5 font-mono text-[11px] text-muted-foreground"
										>
											{provider.auth_type === 'none'
												? i18n.t('settings.credentials.providers.authNone')
												: i18n.t('settings.credentials.providers.authToken')}
										</span>
									</div>
									<div class="break-all font-mono text-xs text-muted-foreground">
										{provider.base_url}
									</div>
									<div class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
										<span
											class={provider.used_by_count > 0
												? 'font-medium text-emerald-700 dark:text-emerald-400'
												: ''}
										>
											{provider.used_by_count > 0
												? i18n.t('settings.credentials.providers.usedBy', {
														n: provider.used_by_count
													})
												: i18n.t('settings.credentials.providers.notUsed')}
										</span>
										<span>·</span>
										<span class="tabular-nums">
											{i18n.t('settings.credentials.providers.updatedAt', {
												time: preferences.formatTimestamp(provider.updated_at)
											})}
										</span>
									</div>
								</div>
								<div class="flex shrink-0 items-center gap-2">
									<Button
										type="button"
										variant="outline"
										size="sm"
										onclick={() => openProviderEdit(provider)}
									>
										<PencilIcon class="size-3" aria-hidden="true" />
										{i18n.t('settings.credentials.providers.edit')}
									</Button>
									{#if deletable}
										<Button
											type="button"
											variant="outline"
											size="sm"
											class="border-rose-200 text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-400 dark:hover:bg-rose-950/40"
											onclick={() => openProviderDelete(provider)}
										>
											<Trash2Icon class="size-3" aria-hidden="true" />
											{i18n.t('settings.credentials.providers.delete')}
										</Button>
									{:else}
										<Tooltip.Root>
											<Tooltip.Trigger>
												{#snippet child({ props })}
													<Button
														{...props}
														type="button"
														variant="outline"
														size="sm"
														disabled
														class="border-rose-200 text-rose-600 dark:border-rose-900/60 dark:text-rose-400"
													>
														<LockIcon class="size-3" aria-hidden="true" />
														{i18n.t('settings.credentials.providers.delete')}
													</Button>
												{/snippet}
											</Tooltip.Trigger>
											<Tooltip.Content>
												{i18n.t('settings.credentials.providers.deleteDisabledTip', {
													n: provider.used_by_count
												})}
											</Tooltip.Content>
										</Tooltip.Root>
									{/if}
								</div>
							</div>
						{/each}
					</div>
				{/if}
			</Card.Content>
			<div
				class="flex items-start gap-2 border-t border-border px-6 py-3.5 text-[11px] text-muted-foreground"
			>
				<InfoIcon class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
				<span class="leading-relaxed">
					{i18n.t('settings.credentials.providers.distinguishNote')}
				</span>
			</div>
		</Card.Root>
	</div>

	<AlertDialog.Root bind:open={sopsClearOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('settings.credentials.sops.clearTitle')}</AlertDialog.Title>
				<AlertDialog.Description>{sopsClearText()}</AlertDialog.Description>
			</AlertDialog.Header>
			{#if sopsClearError}
				<Alert.Root variant="destructive">
					<Alert.Description>{sopsClearError}</Alert.Description>
				</Alert.Root>
			{/if}
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" disabled={sopsClearing}>
					{i18n.t('common.cancel')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					disabled={sopsClearing}
					onclick={() => void confirmClearSops()}
				>
					{sopsClearing
						? i18n.t('settings.credentials.sops.clearing')
						: i18n.t('settings.credentials.sops.clearConfirm')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>

	<Dialog.Root bind:open={providerDialogOpen}>
		<Dialog.Content class="sm:max-w-lg">
			<Dialog.Header>
				<Dialog.Title>
					{providerMode === 'create'
						? i18n.t('settings.credentials.providers.addTitle')
						: i18n.t('settings.credentials.providers.editTitle')}
				</Dialog.Title>
				<Dialog.Description>
					{i18n.t('settings.credentials.providers.dialogDescription')}
				</Dialog.Description>
			</Dialog.Header>
			<form class="space-y-4" onsubmit={submitProvider} novalidate autocomplete="off">
				<div class="space-y-1.5">
					<Label for="provider-name" class="text-xs font-medium">
						{i18n.t('settings.credentials.providers.name')}
					</Label>
					<Input
						id="provider-name"
						bind:value={providerForm.name}
						placeholder={i18n.t('settings.credentials.providers.namePlaceholder')}
						oninput={() => (providerError = null)}
					/>
				</div>

				<div class="space-y-1.5">
					<Label for="provider-type" class="text-xs font-medium">
						{i18n.t('settings.credentials.providers.type')}
					</Label>
					<Select.Root
						type="single"
						value={providerForm.providerType}
						onValueChange={(value) => changeProviderType(value)}
					>
						<Select.Trigger id="provider-type" class="w-full">
							<span class="truncate text-xs font-medium">
								{i18n.t(providerTypeLabelKey(providerForm.providerType))}
							</span>
						</Select.Trigger>
						<Select.Content>
							{#each providerTypeOptions as option (option.value)}
								<Select.Item value={option.value} label={option.label}>
									{option.label}
								</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>

				<div class="space-y-1.5">
					<Label for="provider-base-url" class="text-xs font-medium">
						{i18n.t('settings.credentials.providers.baseUrl')}
					</Label>
					<Input
						id="provider-base-url"
						bind:value={providerForm.baseUrl}
						placeholder="https://git.example.com"
						spellcheck={false}
						class="font-mono text-xs"
						oninput={() => {
							providerBaseCustomized = true;
							providerError = null;
						}}
					/>
					<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
						{i18n.t('settings.credentials.providers.baseUrlHint')}
					</p>
				</div>

				<div class="space-y-1.5">
					<Label for="provider-token" class="text-xs font-medium">
						{i18n.t('settings.credentials.providers.token')}
					</Label>
					<div class="relative">
						<Input
							id="provider-token"
							type={showProviderSecret ? 'text' : 'password'}
							bind:value={providerForm.authSecret}
							placeholder={providerMode === 'edit' && providerTarget?.has_auth_secret
								? i18n.t('settings.credentials.providers.tokenKeepPlaceholder')
								: i18n.t('settings.credentials.providers.tokenPlaceholder')}
							autocomplete="new-password"
							spellcheck={false}
							class="pr-11 font-mono text-xs"
							oninput={() => (providerError = null)}
						/>
						<Button
							type="button"
							variant="ghost"
							size="icon-sm"
							class="absolute right-1 top-1/2 -translate-y-1/2"
							aria-label={showProviderSecret
								? i18n.t('auth.hidePassword')
								: i18n.t('auth.showPassword')}
							onclick={() => (showProviderSecret = !showProviderSecret)}
						>
							{#if showProviderSecret}
								<EyeOffIcon class="size-4" aria-hidden="true" />
							{:else}
								<EyeIcon class="size-4" aria-hidden="true" />
							{/if}
						</Button>
					</div>
					{#if providerMode === 'edit' && providerTarget?.has_auth_secret}
						<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
							{i18n.t('settings.credentials.providers.tokenKeepHint')}
						</p>
					{:else}
						<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
							{i18n.t('settings.credentials.providers.tokenHint')}
						</p>
					{/if}
				</div>

				{#if providerError}
					<Alert.Root variant="destructive">
						<Alert.Description>{providerError}</Alert.Description>
					</Alert.Root>
				{/if}

				<Dialog.Footer>
					<Button
						type="button"
						variant="outline"
						disabled={providerSaving}
						onclick={() => (providerDialogOpen = false)}
					>
						{i18n.t('common.cancel')}
					</Button>
					<Button type="submit" disabled={providerSaving}>
						{providerSaving
							? i18n.t('settings.saving')
							: providerMode === 'create'
								? i18n.t('settings.credentials.providers.create')
								: i18n.t('settings.credentials.providers.save')}
					</Button>
				</Dialog.Footer>
			</form>
		</Dialog.Content>
	</Dialog.Root>

	<AlertDialog.Root bind:open={providerDeleteOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>
					{i18n.t('settings.credentials.providers.deleteTitle', {
						name: providerDeleteTarget?.name ?? ''
					})}
				</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('settings.credentials.providers.deleteDescription')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			{#if providerDeleteError}
				<Alert.Root variant="destructive">
					<Alert.Description>{providerDeleteError}</Alert.Description>
				</Alert.Root>
			{/if}
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" disabled={providerDeleting}>
					{i18n.t('common.cancel')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					disabled={providerDeleting}
					onclick={() => void confirmProviderDelete()}
				>
					{providerDeleting
						? i18n.t('common.loading')
						: i18n.t('settings.credentials.providers.deleteConfirm')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>
{/if}
