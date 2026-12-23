<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import AuthCanvas from '$lib/components/AuthCanvas.svelte';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Alert from '$lib/components/ui/alert';
	import { auth } from '$lib/auth.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { createSettingsApi } from '$lib/settings/client';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		authErrorText,
		passwordStrengthKey,
		passwordStrengthScore,
		validateSetupForm
	} from '$lib/auth-validation';

	const settingsApi = createSettingsApi();
	let username = $state('');
	let password = $state('');
	let confirmPassword = $state('');
	let setupToken = $state('');
	let showPassword = $state(false);
	let submitted = $state(false);

	const strength = $derived(passwordStrengthScore(password));
	const formCheck = $derived(
		validateSetupForm({ username, password, confirmPassword })
	);
	const canSubmit = $derived(formCheck.valid && !auth.loading);
	const errorText = $derived(authErrorText(auth.error, (key) => i18n.t(key)));

	onMount(() => {
		if (auth.initialized) void goto('/login', { replaceState: true });
	});

	const strengthColors = [
		'bg-muted',
		'bg-rose-500',
		'bg-amber-500',
		'bg-sky-500',
		'bg-emerald-500'
	];

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		submitted = true;
		if (!canSubmit) return;
		const ok = await auth.setup(
			username,
			password,
			setupToken,
			preferences.detectInitialPreferences()
		);
		if (ok) await preferences.activate(settingsApi);
	}
</script>

<AuthCanvas maxWidth="max-w-[420px]">
	<div class="flex flex-col gap-5">
		<div class="space-y-3">
			<div class="flex items-center gap-2.5">
				<span
					class="flex size-9 items-center justify-center rounded-full bg-primary text-primary-foreground"
				>
					<ShieldCheckIcon class="size-4" aria-hidden="true" />
				</span>
				<Badge variant="outline" class="rounded-full px-2.5 py-0.5 text-[11px] font-medium">
					{i18n.t('auth.setup.badge')}
				</Badge>
			</div>
			<div>
				<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('auth.setup.title')}</h1>
				<p class="mt-1.5 text-sm text-muted-foreground">{i18n.t('auth.setup.subtitle')}</p>
			</div>
		</div>

		<form class="space-y-4" onsubmit={submit} novalidate>
			<div class="space-y-1.5">
				<Label for="setup-username">{i18n.t('auth.setup.username')}</Label>
				<Input
					id="setup-username"
					name="username"
					bind:value={username}
					autocomplete="username"
					placeholder="owner"
					required
					aria-invalid={submitted && formCheck.usernameError}
				/>
				{#if submitted && formCheck.usernameError}
					<p class="px-2 text-xs text-rose-600 dark:text-rose-400">
						{i18n.t('auth.error.usernameRequired')}
					</p>
				{/if}
			</div>

			{#if auth.setupTokenRequired}
				<div class="space-y-1.5">
					<Label for="setup-token">{i18n.t('auth.setup.token')}</Label>
					<Input
						id="setup-token"
						name="setup-token"
						type="password"
						bind:value={setupToken}
						autocomplete="off"
						placeholder="••••••••"
						required
					/>
					<p class="px-2 text-xs text-muted-foreground">{i18n.t('auth.setup.tokenHint')}</p>
				</div>
			{/if}

			<div class="space-y-1.5">
				<Label for="setup-password">{i18n.t('auth.setup.password')}</Label>
				<div class="relative">
					<Input
						id="setup-password"
						name="password"
						type={showPassword ? 'text' : 'password'}
						bind:value={password}
						autocomplete="new-password"
						placeholder="••••••••"
						class="pr-11"
						required
						aria-invalid={submitted && formCheck.passwordError}
					/>
					<Button
						type="button"
						variant="ghost"
						size="icon-sm"
						class="absolute right-1 top-1/2 -translate-y-1/2 rounded-full"
						aria-label={showPassword ? i18n.t('auth.hidePassword') : i18n.t('auth.showPassword')}
						onclick={() => (showPassword = !showPassword)}
					>
						{#if showPassword}
							<EyeOffIcon class="size-4" aria-hidden="true" />
						{:else}
							<EyeIcon class="size-4" aria-hidden="true" />
						{/if}
					</Button>
				</div>
				<div class="flex items-center gap-2 px-1">
					<div class="grid flex-1 grid-cols-4 gap-1.5" aria-hidden="true">
						{#each [1, 2, 3, 4] as segment (segment)}
							<span
								class="h-1.5 rounded-full transition-colors {segment <= strength
									? strengthColors[strength]
									: 'bg-muted'}"
							></span>
						{/each}
					</div>
					{#if password.length > 0}
						<span class="w-12 text-right text-[11px] font-medium text-muted-foreground">
							{i18n.t(passwordStrengthKey(strength))}
						</span>
					{/if}
				</div>
				<p class="px-2 text-xs text-muted-foreground">{i18n.t('auth.setup.passwordRule')}</p>
			</div>

			<div class="space-y-1.5">
				<Label for="setup-confirm">{i18n.t('auth.setup.confirmPassword')}</Label>
				<Input
					id="setup-confirm"
					name="confirm-password"
					type={showPassword ? 'text' : 'password'}
					bind:value={confirmPassword}
					autocomplete="new-password"
					placeholder="••••••••"
					required
					aria-invalid={confirmPassword.length > 0 && confirmPassword !== password}
				/>
				{#if confirmPassword.length > 0 && confirmPassword !== password}
					<p class="px-2 text-xs text-rose-600 dark:text-rose-400">
						{i18n.t('auth.setup.mismatch')}
					</p>
				{/if}
			</div>

			{#if auth.error}
				<Alert.Root
					variant="destructive"
					class="rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
				>
					<Alert.Description>{errorText}</Alert.Description>
				</Alert.Root>
			{/if}

			<Button type="submit" class="w-full rounded-full" disabled={!canSubmit}>
				{auth.loading ? i18n.t('auth.setup.creating') : i18n.t('auth.setup.cta')}
			</Button>
		</form>
	</div>
</AuthCanvas>
