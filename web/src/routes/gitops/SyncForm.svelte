<script lang="ts">
	import { onMount } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import CheckCircle2Icon from '@lucide/svelte/icons/check-circle-2';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import ExternalLinkIcon from '@lucide/svelte/icons/arrow-up-right';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import * as Card from '$lib/components/ui/card';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Select from '$lib/components/ui/select';
	import { Switch } from '$lib/components/ui/switch';
	import { Textarea } from '$lib/components/ui/textarea';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { MessageKey } from '$lib/i18n/en';
	import { createSyncsApi } from '$lib/syncs/client';
	import {
		cloneSyncForm,
		createSync,
		createSyncsState,
		describeError,
		emptySyncForm,
		isNotFoundError,
		isSyncFormDirty,
		sanitizeSync,
		syncNameConflict,
		syncToForm,
		updateSync,
		validateSyncForm,
		type GitProviderSummary,
		type GitSync,
		type SopsKeyStatus,
		type SyncAuthType,
		type SyncFormErrorCode,
		type SyncFormValues,
		type SyncsState,
		type WebhookSecretInfo
	} from '$lib/syncs/flow';
	import { cn } from '$lib/utils';
	import WebhookSecretDialog from './WebhookSecretDialog.svelte';

	interface Props {
		mode: 'new' | 'config';
		syncId?: string;
	}

	let { mode, syncId = '' }: Props = $props();

	const api = createSyncsApi();
	const syncState = $state<SyncsState>(createSyncsState());

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let notFound = $state(false);
	let sync = $state<GitSync | null>(null);
	let syncs = $state<GitSync[]>([]);
	let providers = $state<GitProviderSummary[]>([]);
	let providersUnavailable = $state(false);
	let sops = $state<SopsKeyStatus | null>(null);
	let sopsUnavailable = $state(false);

	let form = $state<SyncFormValues>(emptySyncForm());
	let initial = $state<SyncFormValues>(emptySyncForm());
	let saving = $state(false);
	let formError = $state<string | null>(null);
	let showPat = $state(false);

	let leaveDialogOpen = $state(false);
	let pendingUrl = $state<string | null>(null);
	let allowLeave = false;

	let secretOpen = $state(false);
	let createdInfo = $state<WebhookSecretInfo | null>(null);
	let createdSyncId = $state('');

	const FORM_ERROR_KEYS: Record<SyncFormErrorCode, MessageKey> = {
		nameRequired: 'gitops.form.errors.nameRequired',
		nameDuplicate: 'gitops.form.errors.nameDuplicate',
		nameControl: 'gitops.form.errors.nameControl',
		repoUrlRequired: 'gitops.form.errors.repoUrlRequired',
		repoUrlInvalid: 'gitops.form.errors.repoUrlInvalid',
		repoUrlControl: 'gitops.form.errors.repoUrlControl',
		branchInvalid: 'gitops.form.errors.branchInvalid',
		scanPathControl: 'gitops.form.errors.scanPathControl',
		tokenRequired: 'gitops.form.errors.tokenRequired',
		pollInvalid: 'gitops.form.errors.pollInvalid'
	};

	const validation = $derived(
		validateSyncForm(form, mode === 'new' ? 'create' : 'edit', {
			existingSyncs: syncs,
			selfId: sync?.id ?? null,
			hasExistingSecret: sync?.has_auth_secret ?? false
		})
	);
	const dirty = $derived(isSyncFormDirty(form, initial));
	const canSubmit = $derived(validation.ok && !saving && !loading);
	const validationError = $derived(validation.ok ? null : i18n.t(FORM_ERROR_KEYS[validation.code]));
	const errorMessage = $derived(formError ?? syncState.error);
	const nameConflict = $derived(syncNameConflict(form.name, syncs, sync?.id ?? null));
	const tokenProviders = $derived(
		providers.filter((provider) => provider.auth_type === 'token')
	);
	const selectedProvider = $derived(
		providers.find((provider) => provider.id === form.providerId) ?? null
	);
	const providerSelectValue = $derived(form.providerId || '__manual__');
	const needsPat = $derived(form.authType === 'token' && form.providerId.trim() === '');
	const patRequiredMarker = $derived(
		mode === 'new' ||
			(mode === 'config' && !sync?.has_auth_secret && form.providerId.trim() === '')
	);
	const repoFieldError = $derived(
		!validation.ok &&
			['repoUrlRequired', 'repoUrlInvalid', 'repoUrlControl'].includes(validation.code)
			? validationError
			: null
	);
	const nameFieldError = $derived(
		!validation.ok && validation.code === 'nameRequired' ? validationError : null
	);
	const branchFieldError = $derived(
		!validation.ok && validation.code === 'branchInvalid' ? validationError : null
	);
	const scanFieldError = $derived(
		!validation.ok && validation.code === 'scanPathControl' ? validationError : null
	);
	const tokenFieldError = $derived(
		!validation.ok && validation.code === 'tokenRequired' ? validationError : null
	);
	const pollFieldError = $derived(
		!validation.ok && validation.code === 'pollInvalid' ? validationError : null
	);
	const barVisible = $derived(mode === 'new' || dirty);
	const barMessage = $derived.by(() => {
		if (mode === 'new') {
			return validation.ok
				? i18n.t('gitops.form.action.ready')
				: validationError ?? i18n.t('gitops.form.action.fillRequired');
		}
		return validation.ok
			? i18n.t('gitops.form.action.unsaved')
			: validationError ?? i18n.t('gitops.form.action.unsaved');
	});

	beforeNavigate((navigation) => {
		if (allowLeave || !dirty) return;
		if (!navigation.to) return;
		navigation.cancel();
		pendingUrl = `${navigation.to.url.pathname}${navigation.to.url.search}${navigation.to.url.hash}`;
		leaveDialogOpen = true;
	});

	$effect(() => {
		if (secretOpen || !createdInfo) return;
		const info = createdInfo;
		const id = createdSyncId;
		createdInfo = null;
		createdSyncId = '';
		allowLeave = true;
		toast.success(i18n.t('gitops.form.toast.created', { name: info.syncName }));
		if (id) void goto(`/gitops/${encodeURIComponent(id)}`);
	});

	onMount(() => {
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		notFound = false;
		try {
			let loadedSync: GitSync | null = null;
			if (mode === 'config') {
				try {
					loadedSync = sanitizeSync(await api.getSync(syncId));
				} catch (caught) {
					if (isNotFoundError(caught)) {
						notFound = true;
					} else {
						loadError = describeError(caught);
					}
					loading = false;
					return;
				}
			}
			const [syncList, providerList, sopsStatus] = await Promise.all([
				api.listSyncs().catch(() => []),
				api.listGitProviders().catch(() => {
					providersUnavailable = true;
					return [];
				}),
				api.getSopsKeyStatus().catch(() => {
					sopsUnavailable = true;
					return null;
				})
			]);
			syncs = syncList;
			providers = providerList;
			sops = sopsStatus;
			if (mode === 'config' && loadedSync) {
				sync = loadedSync;
				form = syncToForm(loadedSync);
				initial = cloneSyncForm(form);
			} else {
				sync = null;
				form = emptySyncForm();
				initial = cloneSyncForm(form);
			}
		} catch (caught) {
			loadError = describeError(caught);
		} finally {
			loading = false;
		}
	}

	function setAuthType(next: SyncAuthType): void {
		form.authType = next;
		if (next === 'none') {
			form.providerId = '';
			form.authSecret = '';
			showPat = false;
		}
		formError = null;
	}

	function selectProvider(value: string | undefined): void {
		const next = !value || value === '__manual__' ? '' : value;
		form.providerId = next;
		if (next) {
			form.authType = 'token';
			form.authSecret = '';
			showPat = false;
		}
		formError = null;
	}

	function requestCancel(): void {
		if (mode === 'new' && dirty) {
			pendingUrl = '/gitops';
			leaveDialogOpen = true;
			return;
		}
		void goto('/gitops');
	}

	function discardChanges(): void {
		form = cloneSyncForm(initial);
		showPat = false;
		formError = null;
		syncState.error = null;
	}

	function keepEditing(): void {
		leaveDialogOpen = false;
		pendingUrl = null;
	}

	function discardAndLeave(): void {
		leaveDialogOpen = false;
		allowLeave = true;
		const target = pendingUrl;
		pendingUrl = null;
		if (target) {
			void goto(target);
		} else if (typeof history !== 'undefined') {
			history.back();
		}
	}

	async function submit(): Promise<void> {
		if (!canSubmit || saving) return;
		saving = true;
		formError = null;
		syncState.error = null;
		try {
			if (mode === 'new') {
				const created = await createSync(syncState, api, form);
				if (!created) {
					formError = syncState.error ?? i18n.t('gitops.form.toast.saveFailed');
					return;
				}
				form.authSecret = '';
				if (created.webhookSecret) {
					createdSyncId = created.sync.id;
					createdInfo = {
						syncName: created.sync.name,
						webhookUrl: created.sync.webhook_url,
						webhookSecret: created.webhookSecret
					};
					secretOpen = true;
					return;
				}
				allowLeave = true;
				toast.success(i18n.t('gitops.form.toast.created', { name: created.sync.name }));
				await goto(`/gitops/${encodeURIComponent(created.sync.id)}`);
				return;
			}

			const targetId = sync?.id ?? syncId;
			const updated = await updateSync(syncState, api, targetId, form);
			if (!updated) {
				formError = syncState.error ?? i18n.t('gitops.form.toast.saveFailed');
				return;
			}
			sync = updated;
			form = syncToForm(updated);
			initial = cloneSyncForm(form);
			form.authSecret = '';
			allowLeave = true;
			toast.success(i18n.t('gitops.form.toast.updated', { name: updated.name }));
			await goto(`/gitops/${encodeURIComponent(updated.id)}`);
		} catch (caught) {
			formError = describeError(caught);
		} finally {
			saving = false;
		}
	}
</script>

{#if loading}
	<div class="mx-auto w-full max-w-[1040px] space-y-5">
		<div class="h-4 w-40 animate-pulse rounded-full bg-muted"></div>
		<div class="h-8 w-64 animate-pulse rounded-full bg-muted"></div>
		<div class="h-64 animate-pulse rounded-2xl bg-muted"></div>
		<div class="h-56 animate-pulse rounded-2xl bg-muted"></div>
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root variant="destructive" class="rounded-2xl">
			<Alert.Title>{i18n.t('gitops.form.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('gitops.form.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/gitops" class="rounded-full">
			{i18n.t('gitops.form.backToList')}
		</Button>
	</div>
{:else if loadError}
	<div class="space-y-4">
		<Alert.Root variant="destructive" class="rounded-2xl">
			<Alert.Title>{i18n.t('gitops.form.loadErrorTitle')}</Alert.Title>
			<Alert.Description>{loadError}</Alert.Description>
		</Alert.Root>
		<Button variant="outline" href="/gitops" class="rounded-full">
			{i18n.t('gitops.form.backToList')}
		</Button>
	</div>
{:else}
	<div class="mx-auto w-full max-w-[1040px] space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/gitops" class="text-xs">
						{i18n.t('gitops.detail.breadcrumb')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium text-foreground">
							{i18n.t('gitops.form.breadcrumbNew')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/gitops/${encodeURIComponent(sync?.id ?? syncId)}`}
							class="text-xs"
						>
							{sync?.name ?? ''}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium text-foreground">
							{i18n.t('gitops.form.breadcrumbConfig')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div>
			<h1 class="text-2xl font-semibold tracking-tight">
				{mode === 'new'
					? i18n.t('gitops.form.newTitle')
					: i18n.t('gitops.form.configTitle', { name: sync?.name ?? '' })}
			</h1>
		</div>

		{#if errorMessage}
			<Alert.Root variant="destructive" class="rounded-2xl">
				<Alert.Title>{i18n.t('gitops.form.toast.saveFailed')}</Alert.Title>
				<Alert.Description>{errorMessage}</Alert.Description>
			</Alert.Root>
		{/if}

		<form class="space-y-5 pb-28" onsubmit={(event) => { event.preventDefault(); void submit(); }}>
			<Card.Root>
				<Card.Header>
					<Card.Title class="text-sm">{i18n.t('gitops.form.basicsTitle')}</Card.Title>
					<Card.Description class="text-xs">
						{i18n.t('gitops.form.basicsDescription')}
					</Card.Description>
				</Card.Header>
				<Card.Content class="space-y-5">
					<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
						<div class="space-y-1.5">
							<Label for="sync-name">
								{i18n.t('gitops.form.fields.name')}
								<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
							</Label>
							<Input
								id="sync-name"
								name="name"
								bind:value={form.name}
								placeholder={i18n.t('gitops.form.fields.namePlaceholder')}
								autocomplete="off"
								spellcheck={false}
								required
								disabled={mode === 'config'}
								class={cn(
									'font-mono',
									mode === 'config' && 'cursor-not-allowed bg-muted/50 text-muted-foreground',
									mode === 'new' && (nameConflict || nameFieldError) && 'border-rose-500',
									mode === 'new' &&
										!nameConflict &&
										!nameFieldError &&
										form.name.trim() &&
										'border-emerald-500'
								)}
							/>
							{#if mode === 'config'}
								<p class="px-2 text-[11px] text-muted-foreground">
									{i18n.t('gitops.form.fields.nameImmutable')}
								</p>
							{:else if nameConflict}
								<p class="flex items-center gap-1 px-2 text-[11px] text-rose-600 dark:text-rose-400">
									<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
									{i18n.t('gitops.form.fields.nameDuplicate', { name: form.name.trim() })}
								</p>
							{:else if nameFieldError}
								<p class="flex items-center gap-1 px-2 text-[11px] text-rose-600 dark:text-rose-400">
									<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
									{nameFieldError}
								</p>
							{:else if form.name.trim()}
								<p class="flex items-center gap-1 px-2 text-[11px] text-emerald-600 dark:text-emerald-400">
									<CheckCircle2Icon class="size-3.5 shrink-0" aria-hidden="true" />
									{i18n.t('gitops.form.fields.nameAvailable')}
								</p>
							{:else}
								<p class="px-2 text-[11px] text-muted-foreground">
									{i18n.t('gitops.form.fields.nameRequired')}
								</p>
							{/if}
						</div>

						<div class="space-y-1.5">
							<Label for="sync-branch">{i18n.t('gitops.form.fields.branch')}</Label>
							<Input
								id="sync-branch"
								name="branch"
								bind:value={form.branch}
								placeholder={i18n.t('gitops.form.fields.branchPlaceholder')}
								autocomplete="off"
								spellcheck={false}
								class={cn('font-mono', branchFieldError && 'border-rose-500')}
							/>
							{#if branchFieldError}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{branchFieldError}</p>
							{/if}
						</div>
					</div>

					<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
						<div class="space-y-1.5">
							<Label for="sync-repo-url">
								{i18n.t('gitops.form.fields.repoUrl')}
								<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
							</Label>
							<Input
								id="sync-repo-url"
								name="repo_url"
								bind:value={form.repoUrl}
								placeholder={i18n.t('gitops.form.fields.repoUrlPlaceholder')}
								autocomplete="off"
								spellcheck={false}
								required
								class={cn('font-mono', repoFieldError && 'border-rose-500')}
							/>
							{#if repoFieldError}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{repoFieldError}</p>
							{:else}
								<p class="px-2 text-[11px] text-muted-foreground">
									{i18n.t('gitops.form.fields.repoUrlHint')}
								</p>
							{/if}
						</div>

						<div class="space-y-1.5">
							<Label for="sync-scan-paths">{i18n.t('gitops.form.fields.scanPaths')}</Label>
							<Textarea
								id="sync-scan-paths"
								name="scan_paths"
								bind:value={form.scanPaths}
								rows={3}
								placeholder={i18n.t('gitops.form.fields.scanPathsPlaceholder')}
								spellcheck={false}
								class={cn('font-mono text-xs', scanFieldError && 'border-rose-500')}
							/>
							{#if scanFieldError}
								<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{scanFieldError}</p>
							{:else}
								<p class="px-2 text-[11px] text-muted-foreground">
									{i18n.t('gitops.form.fields.scanPathsHint')}
								</p>
							{/if}
						</div>
					</div>

					<div class="space-y-1.5">
						<Label for="sync-description">{i18n.t('gitops.form.fields.description')}</Label>
						<Input
							id="sync-description"
							name="description"
							readonly
							disabled
							value={sync?.description ?? ''}
							placeholder={i18n.t('gitops.form.fields.descriptionEmpty')}
							class="cursor-not-allowed bg-muted/40 text-muted-foreground"
						/>
						<p class="px-2 text-[11px] text-muted-foreground">
							{i18n.t('gitops.form.fields.descriptionHint')}
						</p>
					</div>
				</Card.Content>
			</Card.Root>

			<Card.Root>
				<Card.Header>
					<Card.Title class="text-sm">{i18n.t('gitops.form.authTitle')}</Card.Title>
					<Card.Description class="text-xs">
						{i18n.t('gitops.form.authDescription')}
					</Card.Description>
				</Card.Header>
				<Card.Content class="space-y-4">
					<div>
						<Label class="mb-1.5 block text-xs text-muted-foreground">
							{i18n.t('gitops.form.fields.authType')}
						</Label>
						<div class="inline-flex flex-wrap items-center gap-1 rounded-full border border-border bg-muted/30 p-1">
							<button
								type="button"
								aria-pressed={form.authType === 'none'}
								class={cn(
									'rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors',
									form.authType === 'none'
										? 'bg-primary text-primary-foreground shadow-sm'
										: 'text-muted-foreground hover:bg-muted hover:text-foreground'
								)}
								onclick={() => setAuthType('none')}
							>
								{i18n.t('gitops.form.fields.authNone')}
							</button>
							<button
								type="button"
								aria-pressed={form.authType === 'token'}
								class={cn(
									'rounded-full px-3.5 py-1.5 text-xs font-medium transition-colors',
									form.authType === 'token'
										? 'bg-primary text-primary-foreground shadow-sm'
										: 'text-muted-foreground hover:bg-muted hover:text-foreground'
								)}
								onclick={() => setAuthType('token')}
							>
								{i18n.t('gitops.form.fields.authToken')}
							</button>
						</div>
					</div>

					{#if form.authType === 'token'}
						<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div class="space-y-1.5">
								<Label for="sync-provider">{i18n.t('gitops.form.fields.provider')}</Label>
								<Select.Root
									type="single"
									value={providerSelectValue}
									onValueChange={(value) => selectProvider(value)}
								>
									<Select.Trigger
										id="sync-provider"
										class="w-full"
										aria-label={i18n.t('gitops.form.fields.provider')}
									>
										<span class="truncate font-mono text-xs" data-slot="select-value">
											{selectedProvider?.name ?? i18n.t('gitops.form.fields.providerManual')}
										</span>
									</Select.Trigger>
									<Select.Content>
										<Select.Item value="__manual__" label={i18n.t('gitops.form.fields.providerManual')}>
											{i18n.t('gitops.form.fields.providerManual')}
										</Select.Item>
										{#each tokenProviders as provider (provider.id)}
											<Select.Item value={provider.id} label={provider.name}>
												{provider.name}
											</Select.Item>
										{/each}
									</Select.Content>
								</Select.Root>
								<p class="px-2 text-[11px] text-muted-foreground">
									{i18n.t('gitops.form.fields.providerHint')}
								</p>
								<a
									href="/settings?tab=credentials"
									class="inline-flex items-center gap-1 px-2 text-[11px] font-medium text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
								>
									{i18n.t('gitops.form.fields.providerManage')}
									<ExternalLinkIcon class="size-3" aria-hidden="true" />
								</a>
								{#if providersUnavailable}
									<p class="px-2 text-[11px] text-amber-600 dark:text-amber-400">
										{i18n.t('gitops.form.fields.providerHint')}
									</p>
								{/if}
							</div>

							{#if selectedProvider}
								<div
									class="space-y-1.5 rounded-2xl border border-border bg-muted/30 px-4 py-3 text-xs"
								>
									<p class="font-medium">
										{i18n.t('gitops.form.fields.providerBound', { name: selectedProvider.name })}
									</p>
									<p class="font-mono text-[11px] text-muted-foreground">
										{selectedProvider.base_url}
									</p>
								</div>
							{:else if needsPat}
								<div class="space-y-1.5">
									<Label for="sync-pat">
										{i18n.t('gitops.form.fields.pat')}
										{#if patRequiredMarker}
											<span class="ml-0.5 text-rose-500" aria-hidden="true">*</span>
										{/if}
									</Label>
									<div class="relative">
										<Input
											id="sync-pat"
											name="auth_secret"
											type={showPat ? 'text' : 'password'}
											bind:value={form.authSecret}
											placeholder={mode === 'config'
												? i18n.t('gitops.form.fields.patPlaceholderEdit')
												: i18n.t('gitops.form.fields.patPlaceholderCreate')}
											autocomplete="new-password"
											spellcheck={false}
											class={cn('pr-11 font-mono', tokenFieldError && 'border-rose-500')}
										/>
										<Button
											type="button"
											variant="ghost"
											size="icon-sm"
											class="absolute right-1 top-1/2 -translate-y-1/2 rounded-full"
											aria-label={showPat
												? i18n.t('auth.hidePassword')
												: i18n.t('auth.showPassword')}
											onclick={() => (showPat = !showPat)}
										>
											{#if showPat}
												<EyeOffIcon class="size-3.5" aria-hidden="true" />
											{:else}
												<EyeIcon class="size-3.5" aria-hidden="true" />
											{/if}
										</Button>
									</div>
									{#if tokenFieldError}
										<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{tokenFieldError}</p>
									{:else}
										<p class="px-2 text-[11px] text-muted-foreground">
											{i18n.t('gitops.form.fields.patHint')}
										</p>
										{#if mode === 'config' && sync?.has_auth_secret}
											<p class="px-2 text-[11px] text-muted-foreground">
												{i18n.t('gitops.form.fields.patKeepHint')}
											</p>
										{/if}
									{/if}
								</div>
							{/if}
						</div>
					{/if}
				</Card.Content>
			</Card.Root>

			<Card.Root>
				<Card.Header>
					<Card.Title class="text-sm">{i18n.t('gitops.form.automationTitle')}</Card.Title>
					<Card.Description class="text-xs">
						{i18n.t('gitops.form.automationDescription')}
					</Card.Description>
				</Card.Header>
				<Card.Content class="space-y-5">
					<div class="max-w-sm space-y-1.5">
						<Label for="sync-poll-interval">{i18n.t('gitops.form.fields.pollInterval')}</Label>
						<Input
							id="sync-poll-interval"
							name="poll_interval_sec"
							type="text"
							inputmode="numeric"
							bind:value={form.pollIntervalSec}
							placeholder={i18n.t('gitops.form.fields.pollPlaceholder')}
							autocomplete="off"
							spellcheck={false}
							class={cn('font-mono', pollFieldError && 'border-rose-500')}
						/>
						{#if pollFieldError}
							<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">{pollFieldError}</p>
						{:else}
							<p class="px-2 text-[11px] text-muted-foreground">
								{i18n.t('gitops.form.fields.pollHint')}
							</p>
						{/if}
					</div>

					<div class="divide-y divide-border rounded-2xl border border-border">
						<div class="flex items-start justify-between gap-4 px-4 py-3.5">
							<div>
								<p class="text-xs font-medium">{i18n.t('gitops.form.fields.autoApply')}</p>
								<p class="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('gitops.form.fields.autoApplyHint')}
								</p>
							</div>
							<Switch
								checked={form.autoApply}
								aria-label={i18n.t('gitops.form.fields.autoApply')}
								onCheckedChange={(checked) => (form.autoApply = Boolean(checked))}
							/>
						</div>

						<div class="flex items-start justify-between gap-4 px-4 py-3.5">
							<div>
								<p class="text-xs font-medium">{i18n.t('gitops.form.fields.autoApplyDeletes')}</p>
								<p class="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('gitops.form.fields.autoApplyDeletesHint')}
								</p>
							</div>
							<Switch
								checked={form.autoApplyDeletes}
								aria-label={i18n.t('gitops.form.fields.autoApplyDeletes')}
								onCheckedChange={(checked) => (form.autoApplyDeletes = Boolean(checked))}
							/>
						</div>

						<div class="flex items-start justify-between gap-4 px-4 py-3.5">
							<div>
								<p class="text-xs font-medium">{i18n.t('gitops.form.fields.enabled')}</p>
								<p class="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('gitops.form.fields.enabledHint')}
								</p>
							</div>
							<Switch
								checked={form.enabled}
								aria-label={i18n.t('gitops.form.fields.enabled')}
								onCheckedChange={(checked) => (form.enabled = Boolean(checked))}
							/>
						</div>

						<div class="flex items-start justify-between gap-4 px-4 py-3.5">
							<div class="space-y-1.5">
								<p class="text-xs font-medium">{i18n.t('gitops.form.fields.sopsEnabled')}</p>
								<p class="text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('gitops.form.fields.sopsHint')}
								</p>
								<div class="flex flex-wrap items-center gap-1.5">
									{#if sops?.configured}
										<Badge
											variant="outline"
											class="rounded-full border-emerald-200 bg-emerald-50 text-[10px] font-medium text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300"
										>
											{i18n.t('gitops.form.fields.sopsConfigured')}
										</Badge>
										{#if sops.source === 'env'}
											<Badge variant="outline" class="rounded-full text-[10px] font-medium">
												{i18n.t('gitops.form.fields.sopsEnv')}
											</Badge>
										{/if}
									{:else}
										<Badge
											variant="outline"
											class="rounded-full border-amber-200 bg-amber-50 text-[10px] font-medium text-amber-700 dark:border-amber-800/60 dark:bg-amber-950/40 dark:text-amber-300"
										>
											{i18n.t('gitops.form.fields.sopsMissing')}
										</Badge>
									{/if}
									<a
										href="/settings?tab=credentials"
										class="inline-flex items-center gap-1 text-[11px] font-medium text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
									>
										{i18n.t('gitops.form.fields.sopsManage')}
										<ExternalLinkIcon class="size-3" aria-hidden="true" />
									</a>
								</div>
								{#if sopsUnavailable}
									<p class="text-[11px] text-amber-600 dark:text-amber-400">
										{i18n.t('gitops.form.fields.sopsMissing')}
									</p>
								{/if}
							</div>
							<Switch
								checked={form.sopsEnabled}
								aria-label={i18n.t('gitops.form.fields.sopsEnabled')}
								onCheckedChange={(checked) => (form.sopsEnabled = Boolean(checked))}
							/>
						</div>

						<div class="flex items-start justify-between gap-4 px-4 py-3.5">
							<div>
								<p class="text-xs font-medium">{i18n.t('gitops.form.fields.webhookEnabled')}</p>
								<p class="mt-0.5 text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('gitops.form.fields.webhookEnabledHint')}
								</p>
							</div>
							<Switch
								checked={form.webhookEnabled}
								aria-label={i18n.t('gitops.form.fields.webhookEnabled')}
								onCheckedChange={(checked) => (form.webhookEnabled = Boolean(checked))}
							/>
						</div>
					</div>
				</Card.Content>
			</Card.Root>
		</form>

		{#if barVisible}
			<div class="sticky bottom-6 z-30 mx-auto max-w-[620px]">
				<div
					class="flex flex-wrap items-center justify-between gap-3 rounded-full border border-border bg-white/80 px-4 py-2.5 shadow-lg backdrop-blur-xl dark:bg-zinc-900/80"
				>
					<div class="flex min-w-0 items-center gap-2 text-xs font-medium">
						<span
							class={cn(
								'size-2 shrink-0 rounded-full',
								validation.ok
									? mode === 'new'
										? 'bg-emerald-500'
										: 'bg-amber-500'
									: 'bg-rose-500'
							)}
							aria-hidden="true"
						></span>
						<span class="truncate">{barMessage}</span>
					</div>
					<div class="flex shrink-0 items-center gap-2">
						{#if mode === 'new'}
							<Button
								type="button"
								variant="outline"
								size="sm"
								class="rounded-full bg-card/60"
								disabled={saving}
								onclick={requestCancel}
							>
								{i18n.t('gitops.form.action.cancel')}
							</Button>
							<Button
								type="button"
								size="sm"
								class="rounded-full"
								disabled={!canSubmit}
								onclick={() => void submit()}
							>
								{saving
									? i18n.t('gitops.form.action.saving')
									: i18n.t('gitops.form.action.create')}
							</Button>
						{:else}
							<Button
								type="button"
								variant="outline"
								size="sm"
								class="rounded-full bg-card/60"
								disabled={saving}
								onclick={discardChanges}
							>
								{i18n.t('gitops.form.action.discard')}
							</Button>
							<Button
								type="button"
								size="sm"
								class="rounded-full"
								disabled={!canSubmit}
								onclick={() => void submit()}
							>
								{saving
									? i18n.t('gitops.form.action.saving')
									: i18n.t('gitops.form.action.save')}
							</Button>
						{/if}
					</div>
				</div>
			</div>
		{/if}
	</div>

	<AlertDialog.Root bind:open={leaveDialogOpen}>
		<AlertDialog.Content class="rounded-3xl sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('gitops.form.unsavedTitle')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('gitops.form.unsavedDescription')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" class="rounded-full" onclick={keepEditing}>
					{i18n.t('gitops.form.unsavedKeep')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
					onclick={discardAndLeave}
				>
					{i18n.t('gitops.form.unsavedDiscard')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>

	<WebhookSecretDialog bind:open={secretOpen} mode="created" info={createdInfo} />
{/if}
