<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import KeyIcon from '@lucide/svelte/icons/key';
	import LogOutIcon from '@lucide/svelte/icons/log-out';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Dialog from '$lib/components/ui/dialog';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Avatar from '$lib/components/ui/avatar';
	import CodeBlock from '$lib/components/CodeBlock.svelte';
	import LogoutConfirmDialog from '$lib/components/LogoutConfirmDialog.svelte';
	import { auth } from '$lib/auth.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import {
		passwordStrengthKey,
		passwordStrengthScore
	} from '$lib/auth-validation';
	import { preferences } from '$lib/preferences.svelte';
	import {
		SettingsApiError,
		type OwnerAPIToken,
		type SettingsApi
	} from '$lib/settings/client';
	import {
		buildTokenCreateRequest,
		describeSettingsError,
		formatTokenExpiry,
		isTokenExpired,
		TOKEN_EXPIRY_OPTIONS,
		tokenMasked,
		validatePasswordChange
	} from '$lib/settings/flow';
	import SegmentedPills from './SegmentedPills.svelte';

	let { api }: { api: SettingsApi } = $props();

	const username = $derived(auth.username || 'owner');
	const initial = $derived(username.slice(0, 1).toUpperCase() || 'D');

	let pwCurrent = $state('');
	let pwNext = $state('');
	let pwConfirm = $state('');
	let showCurrent = $state(false);
	let showNext = $state(false);
	let showConfirm = $state(false);
	let pwSubmitted = $state(false);
	let pwSaving = $state(false);
	let pwError = $state<string | null>(null);
	let pwSuccessOpen = $state(false);

	let tokens = $state<OwnerAPIToken[]>([]);
	let tokensLoading = $state(true);
	let tokensError = $state<string | null>(null);

	let createOpen = $state(false);
	let tokenName = $state('');
	let tokenExpiry = $state('never');
	let createError = $state<string | null>(null);
	let creating = $state(false);

	let revealOpen = $state(false);
	let revealToken = $state<string | null>(null);
	let revealName = $state('');

	let revokeOpen = $state(false);
	let revokeTarget = $state<OwnerAPIToken | null>(null);
	let revokeError = $state<string | null>(null);
	let revoking = $state(false);

	let logoutOpen = $state(false);

	const passwordValidation = $derived(
		validatePasswordChange({ current: pwCurrent, next: pwNext, confirm: pwConfirm })
	);
	const strength = $derived(passwordStrengthScore(pwNext));
	const strengthLabel = $derived(
		pwNext ? i18n.t(passwordStrengthKey(strength)) : '—'
	);
	const expiryOptions = $derived([
		{ value: 'never', label: i18n.t('settings.account.tokens.expiryNever') },
		{ value: '90', label: i18n.t('settings.account.tokens.expiry90') },
		{ value: '1y', label: i18n.t('settings.account.tokens.expiry1y') }
	]);
	const strengthColors = [
		'bg-muted',
		'bg-rose-500',
		'bg-amber-500',
		'bg-sky-500',
		'bg-emerald-500'
	];

	onMount(() => {
		void loadTokens();
	});

	async function loadTokens(): Promise<void> {
		tokensLoading = true;
		tokensError = null;
		try {
			tokens = await api.listOwnerTokens();
		} catch (error) {
			tokensError = describeSettingsError(error);
		} finally {
			tokensLoading = false;
		}
	}

	async function refreshTokens(): Promise<void> {
		try {
			tokens = await api.listOwnerTokens();
			tokensError = null;
		} catch (error) {
			tokensError = describeSettingsError(error);
		}
	}

	async function submitPassword(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		pwSubmitted = true;
		pwError = null;
		if (!passwordValidation.valid || pwSaving) return;
		pwSaving = true;
		try {
			await api.changePassword({
				current_password: pwCurrent,
				new_password: pwNext
			});
			pwSuccessOpen = true;
		} catch (error) {
			if (error instanceof SettingsApiError && error.status === 401) {
				pwError = i18n.t('settings.account.password.errors.currentIncorrect');
			} else {
				pwError = describeSettingsError(error);
			}
		} finally {
			pwSaving = false;
		}
	}

	function finishPasswordChange(): void {
		pwSuccessOpen = false;
		pwCurrent = '';
		pwNext = '';
		pwConfirm = '';
		pwSubmitted = false;
		auth.clearSession();
		toast.success(i18n.t('settings.account.toastPasswordUpdated'));
		void goto('/login', { replaceState: true });
	}

	function openCreateToken(): void {
		tokenName = '';
		tokenExpiry = 'never';
		createError = null;
		createOpen = true;
	}

	async function submitTokenCreate(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (creating) return;
		const name = tokenName.trim();
		if (!name) {
			createError = i18n.t('settings.account.tokens.nameRequired');
			return;
		}
		if (tokens.some((token) => token.name.trim().toLowerCase() === name.toLowerCase())) {
			createError = i18n.t('settings.account.tokens.nameDuplicate');
			return;
		}
		creating = true;
		createError = null;
		try {
			const payload = buildTokenCreateRequest(name, tokenExpiry);
			const created = await api.createOwnerToken(payload);
			createOpen = false;
			revealName = created.name;
			revealToken = created.token ?? '';
			revealOpen = true;
			toast.success(i18n.t('settings.account.tokens.toastCreated', { name: created.name }));
			await refreshTokens();
		} catch (error) {
			createError = describeSettingsError(error);
		} finally {
			creating = false;
		}
	}

	function closeReveal(open: boolean): void {
		revealOpen = open;
		if (!open) {
			revealToken = null;
			revealName = '';
		}
	}

	function openRevoke(token: OwnerAPIToken): void {
		revokeTarget = token;
		revokeError = null;
		revokeOpen = true;
	}

	async function confirmRevoke(): Promise<void> {
		if (!revokeTarget || revoking) return;
		revoking = true;
		revokeError = null;
		try {
			const name = revokeTarget.name;
			await api.revokeOwnerToken(revokeTarget.id);
			revokeOpen = false;
			revokeTarget = null;
			toast.success(i18n.t('settings.account.tokens.toastRevoked', { name }));
			await refreshTokens();
		} catch (error) {
			revokeError = describeSettingsError(error);
		} finally {
			revoking = false;
		}
	}

	function tokenExpiryText(token: OwnerAPIToken): string {
		if (!token.expires_at) return i18n.t('settings.account.tokens.expiryNeverValue');
		if (isTokenExpired(token)) return i18n.t('settings.account.tokens.expired');
		const remaining = formatTokenExpiry(token);
		const formatted = preferences.formatTimestamp(token.expires_at, { absolute: true });
		return i18n.t('settings.account.tokens.expiresAt', {
			remaining,
			date: formatted
		});
	}
</script>

<div class="space-y-6">
	<section
		class="flex flex-wrap items-center justify-between gap-4 rounded-2xl border border-border bg-card px-5 py-4"
	>
		<div class="flex min-w-0 items-center gap-3">
			<Avatar.Root class="size-9">
				<Avatar.Fallback class="bg-primary text-sm font-semibold text-primary-foreground">
					{initial}
				</Avatar.Fallback>
			</Avatar.Root>
			<div class="min-w-0">
				<div class="text-sm font-semibold">{username}</div>
				<div class="mt-0.5 text-[11px] text-muted-foreground">
					{i18n.t('settings.account.readonlyNote')}
				</div>
			</div>
		</div>
	</section>

	<Card.Root>
		<Card.Header>
			<div class="flex items-start gap-2.5">
				<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
					<LockIcon class="size-4" aria-hidden="true" />
				</span>
				<div>
					<Card.Title class="text-sm">{i18n.t('settings.account.password.title')}</Card.Title>
					<Card.Description class="mt-1 text-xs">
						{i18n.t('settings.account.password.description')}
					</Card.Description>
				</div>
			</div>
		</Card.Header>
		<Card.Content>
			<form class="max-w-[540px] space-y-4" onsubmit={submitPassword} novalidate autocomplete="off">
				<div class="space-y-1.5">
					<Label for="account-current-password" class="text-xs font-medium">
						{i18n.t('settings.account.password.current')}
					</Label>
					<div class="relative">
						<Input
							id="account-current-password"
							type={showCurrent ? 'text' : 'password'}
							bind:value={pwCurrent}
							autocomplete="current-password"
							placeholder="••••••••"
							class={cn(
								'pr-11',
								pwSubmitted &&
									passwordValidation.current &&
									'border-rose-500'
							)}
						/>
						<Button
							type="button"
							variant="ghost"
							size="icon-sm"
							class="absolute right-1 top-1/2 -translate-y-1/2"
							aria-label={showCurrent
								? i18n.t('auth.hidePassword')
								: i18n.t('auth.showPassword')}
							onclick={() => (showCurrent = !showCurrent)}
						>
							{#if showCurrent}
								<EyeOffIcon class="size-4" aria-hidden="true" />
							{:else}
								<EyeIcon class="size-4" aria-hidden="true" />
							{/if}
						</Button>
					</div>
					{#if pwSubmitted && passwordValidation.current}
						<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
							{i18n.t(passwordValidation.current)}
						</p>
					{/if}
				</div>

				<div class="space-y-1.5">
					<Label for="account-new-password" class="text-xs font-medium">
						{i18n.t('settings.account.password.new')}
					</Label>
					<div class="relative">
						<Input
							id="account-new-password"
							type={showNext ? 'text' : 'password'}
							bind:value={pwNext}
							autocomplete="new-password"
							placeholder="••••••••"
							class={cn(
								'pr-11',
								pwSubmitted && passwordValidation.next && 'border-rose-500'
							)}
						/>
						<Button
							type="button"
							variant="ghost"
							size="icon-sm"
							class="absolute right-1 top-1/2 -translate-y-1/2"
							aria-label={showNext
								? i18n.t('auth.hidePassword')
								: i18n.t('auth.showPassword')}
							onclick={() => (showNext = !showNext)}
						>
							{#if showNext}
								<EyeOffIcon class="size-4" aria-hidden="true" />
							{:else}
								<EyeIcon class="size-4" aria-hidden="true" />
							{/if}
						</Button>
					</div>
					<div class="flex items-center gap-3">
						<div class="grid flex-1 grid-cols-4 gap-1" aria-hidden="true">
							{#each [1, 2, 3, 4] as segment (segment)}
								<span
									class={cn(
										'h-1.5 rounded-full transition-colors',
										segment <= strength
											? strengthColors[strength]
											: 'bg-border'
									)}
								></span>
							{/each}
						</div>
						<span
							class={cn(
								'min-w-[44px] text-right text-[11px] font-medium tabular-nums',
								strength === 0
									? 'text-muted-foreground'
									: strength <= 1
										? 'text-rose-600 dark:text-rose-400'
										: strength === 2
											? 'text-amber-600 dark:text-amber-400'
											: 'text-emerald-600 dark:text-emerald-400'
							)}
						>
							{strengthLabel}
						</span>
					</div>
					{#if pwSubmitted && passwordValidation.next}
						<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
							{i18n.t(passwordValidation.next)}
						</p>
					{/if}
					<p class="px-2 text-[11px] leading-relaxed text-muted-foreground">
						{i18n.t('settings.account.password.hint')}
					</p>
				</div>

				<div class="space-y-1.5">
					<Label for="account-confirm-password" class="text-xs font-medium">
						{i18n.t('settings.account.password.confirm')}
					</Label>
					<div class="relative">
						<Input
							id="account-confirm-password"
							type={showConfirm ? 'text' : 'password'}
							bind:value={pwConfirm}
							autocomplete="new-password"
							placeholder="••••••••"
							class={cn(
								'pr-11',
								(pwSubmitted || pwConfirm.length > 0) &&
									passwordValidation.confirm &&
									'border-rose-500'
							)}
						/>
						<Button
							type="button"
							variant="ghost"
							size="icon-sm"
							class="absolute right-1 top-1/2 -translate-y-1/2"
							aria-label={showConfirm
								? i18n.t('auth.hidePassword')
								: i18n.t('auth.showPassword')}
							onclick={() => (showConfirm = !showConfirm)}
						>
							{#if showConfirm}
								<EyeOffIcon class="size-4" aria-hidden="true" />
							{:else}
								<EyeIcon class="size-4" aria-hidden="true" />
							{/if}
						</Button>
					</div>
					{#if pwSubmitted && passwordValidation.confirm}
						<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
							{i18n.t(passwordValidation.confirm)}
						</p>
					{/if}
				</div>

				{#if pwError}
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('settings.account.password.errorTitle')}</Alert.Title>
						<Alert.Description>{pwError}</Alert.Description>
					</Alert.Root>
				{/if}

				<div class="pt-1">
					<Button type="submit" disabled={pwSaving || (pwSubmitted && !passwordValidation.valid)}>
						{pwSaving
							? i18n.t('settings.account.password.submitting')
							: i18n.t('settings.account.password.submit')}
					</Button>
				</div>
			</form>
		</Card.Content>
	</Card.Root>

	<Card.Root class="overflow-hidden">
		<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3 border-b border-border">
			<div class="flex items-start gap-2.5">
				<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
					<KeyIcon class="size-4" aria-hidden="true" />
				</span>
				<div>
					<Card.Title class="text-sm">{i18n.t('settings.account.tokens.title')}</Card.Title>
					<Card.Description class="mt-1 text-xs">
						{i18n.t('settings.account.tokens.description')}
					</Card.Description>
				</div>
			</div>
			<Button type="button" size="sm" onclick={openCreateToken}>
				<PlusIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('settings.account.tokens.create')}
			</Button>
		</Card.Header>
		<Card.Content class="p-0">
			{#if tokensError}
				<div class="p-4">
					<Alert.Root variant="destructive">
						<Alert.Title>{i18n.t('settings.account.tokens.errorTitle')}</Alert.Title>
						<Alert.Description>{tokensError}</Alert.Description>
					</Alert.Root>
				</div>
			{:else if tokensLoading}
				<p class="p-6 text-sm text-muted-foreground">{i18n.t('common.loading')}</p>
			{:else if tokens.length === 0}
				<div class="flex flex-col items-center gap-2 px-6 py-10 text-center">
					<span
						class="flex size-10 items-center justify-center rounded-full border border-border bg-muted text-muted-foreground"
					>
						<KeyIcon class="size-4" aria-hidden="true" />
					</span>
					<p class="text-sm font-medium">{i18n.t('settings.account.tokens.emptyTitle')}</p>
					<p class="max-w-md text-xs leading-relaxed text-muted-foreground">
						{i18n.t('settings.account.tokens.emptyDescription')}
					</p>
				</div>
			{:else}
				<div class="divide-y divide-border">
					{#each tokens as token (token.id)}
						{@const revoked = Boolean(token.revoked_at)}
						{@const expired = isTokenExpired(token)}
						<div class="flex flex-wrap items-center justify-between gap-4 px-6 py-4">
							<div class="min-w-0 flex-1 basis-64">
								<div class="flex flex-wrap items-center gap-2">
									<span class="break-all font-mono text-[13px] font-semibold">
										{token.name}
									</span>
									<span
										class="inline-flex items-center rounded-full border border-border bg-muted px-2.5 py-0.5 font-mono text-[11px] text-muted-foreground"
									>
										{tokenMasked(token)}
									</span>
									{#if revoked}
										<Badge
											variant="secondary"
											class="rounded-full px-2 py-0.5 text-[10px] text-muted-foreground"
											title={token.revoked_at
												? i18n.t('settings.account.tokens.revokedAt', {
														time: preferences.formatTimestamp(token.revoked_at)
													})
												: undefined}
										>
											{i18n.t('settings.account.tokens.revokedBadge')}
										</Badge>
									{:else if expired}
										<Badge
											variant="destructive"
											class="rounded-full px-2 py-0.5 text-[10px]"
										>
											{i18n.t('settings.account.tokens.expiredBadge')}
										</Badge>
									{/if}
								</div>
								<div class="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] tabular-nums text-muted-foreground">
									<span>
										{i18n.t('settings.account.tokens.createdAt', {
											time: preferences.formatTimestamp(token.created_at)
										})}
									</span>
									<span>·</span>
									<span>
										{token.last_used_at
											? i18n.t('settings.account.tokens.lastUsedAt', {
													time: preferences.formatTimestamp(token.last_used_at)
												})
											: i18n.t('settings.account.tokens.neverUsed')}
									</span>
									<span>·</span>
									<span>{tokenExpiryText(token)}</span>
								</div>
							</div>
							{#if !revoked}
								<Button
									type="button"
									variant="outline"
									size="sm"
									class="border-rose-200 text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-400 dark:hover:bg-rose-950/40"
									onclick={() => openRevoke(token)}
								>
									{i18n.t('settings.account.tokens.revoke')}
								</Button>
							{/if}
						</div>
					{/each}
				</div>
			{/if}
		</Card.Content>
	</Card.Root>

	<Card.Root>
		<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
			<div>
				<Card.Title class="text-sm">{i18n.t('settings.account.session.title')}</Card.Title>
				<Card.Description class="mt-1 text-xs">
					{i18n.t('settings.account.session.description')}
				</Card.Description>
			</div>
			<Button
				type="button"
				variant="outline"
				size="sm"
				class="border-rose-200 text-rose-600 hover:bg-rose-50 dark:border-rose-900/60 dark:text-rose-400 dark:hover:bg-rose-950/40"
				onclick={() => (logoutOpen = true)}
			>
				<LogOutIcon class="size-3.5" aria-hidden="true" />
				{i18n.t('settings.account.session.logout')}
			</Button>
		</Card.Header>
	</Card.Root>
</div>

<Dialog.Root bind:open={createOpen}>
	<Dialog.Content class="sm:max-w-md">
		<Dialog.Header>
			<Dialog.Title>{i18n.t('settings.account.tokens.createTitle')}</Dialog.Title>
			<Dialog.Description>
				{i18n.t('settings.account.tokens.createDescription')}
			</Dialog.Description>
		</Dialog.Header>
		<form class="space-y-4" onsubmit={submitTokenCreate} novalidate>
			<div class="space-y-1.5">
				<Label for="token-name">{i18n.t('settings.account.tokens.nameLabel')}</Label>
				<Input
					id="token-name"
					bind:value={tokenName}
					placeholder={i18n.t('settings.account.tokens.namePlaceholder')}
					autocomplete="off"
					oninput={() => (createError = null)}
				/>
			</div>
			<div class="space-y-2">
				<p class="text-xs font-medium">{i18n.t('settings.account.tokens.expiryLabel')}</p>
				<SegmentedPills
					options={expiryOptions}
					value={tokenExpiry}
					ariaLabel={i18n.t('settings.account.tokens.expiryLabel')}
					onSelect={(value) => (tokenExpiry = value)}
				/>
				<p class="text-[11px] leading-relaxed text-muted-foreground">
					{i18n.t('settings.account.tokens.createNote')}
				</p>
			</div>
			{#if createError}
				<Alert.Root variant="destructive">
					<Alert.Description>{createError}</Alert.Description>
				</Alert.Root>
			{/if}
			<Dialog.Footer>
				<Button
					type="button"
					variant="outline"
					disabled={creating}
					onclick={() => (createOpen = false)}
				>
					{i18n.t('common.cancel')}
				</Button>
				<Button type="submit" disabled={creating || !tokenName.trim()}>
					{creating
						? i18n.t('settings.account.tokens.creating')
						: i18n.t('settings.account.tokens.createSubmit')}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root open={revealOpen} onOpenChange={closeReveal}>
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title>{i18n.t('settings.account.tokens.revealTitle')}</Dialog.Title>
			<Dialog.Description>
				{i18n.t('settings.account.tokens.revealWarning')}
			</Dialog.Description>
		</Dialog.Header>
		<div class="space-y-4">
			<p class="text-xs text-muted-foreground">
				{i18n.t('settings.account.tokens.revealName', { name: revealName })}
			</p>
			{#if revealToken}
				<CodeBlock code={revealToken} title={revealName} />
			{/if}
			<Alert.Root
				variant="destructive"
				class="border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200"
			>
				<Alert.Description>
					{i18n.t('settings.account.tokens.revealOneTime')}
				</Alert.Description>
			</Alert.Root>
			<Dialog.Footer>
				<Button type="button" onclick={() => closeReveal(false)}>
					{i18n.t('settings.account.tokens.revealClose')}
				</Button>
			</Dialog.Footer>
		</div>
	</Dialog.Content>
</Dialog.Root>

<AlertDialog.Root bind:open={revokeOpen}>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>
				{i18n.t('settings.account.tokens.revokeTitle', {
					name: revokeTarget?.name ?? ''
				})}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('settings.account.tokens.revokeDescription')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		{#if revokeError}
			<Alert.Root variant="destructive">
				<Alert.Description>{revokeError}</Alert.Description>
			</Alert.Root>
		{/if}
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={revoking}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				disabled={revoking}
				onclick={() => void confirmRevoke()}
			>
				{revoking
					? i18n.t('settings.account.tokens.revoking')
					: i18n.t('settings.account.tokens.revokeConfirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>

<AlertDialog.Root bind:open={pwSuccessOpen}>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>{i18n.t('settings.account.password.successTitle')}</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('settings.account.password.successDescription')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		<AlertDialog.Footer>
			<Button type="button" onclick={finishPasswordChange}>
				{i18n.t('settings.account.password.goToLogin')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>

<LogoutConfirmDialog bind:open={logoutOpen} />
