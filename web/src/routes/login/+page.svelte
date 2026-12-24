<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import AuthCanvas from '$lib/components/AuthCanvas.svelte';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import * as Alert from '$lib/components/ui/alert';
	import { auth } from '$lib/auth.svelte';
	import { preferences } from '$lib/preferences.svelte';
	import { createSettingsApi } from '$lib/settings/client';
	import { i18n } from '$lib/i18n/index.svelte';
	import { authErrorText } from '$lib/auth-validation';

	const settingsApi = createSettingsApi();
	let username = $state('');
	let password = $state('');
	let showPassword = $state(false);
	let submitted = $state(false);

	const canSubmit = $derived(
		username.trim().length > 0 && password.length > 0 && !auth.loading
	);
	const errorText = $derived(authErrorText(auth.error, (key) => i18n.t(key)));

	onMount(() => {
		if (!auth.initialized) void goto('/setup', { replaceState: true });
	});

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		submitted = true;
		if (!canSubmit) return;
		const ok = await auth.login(username, password);
		if (ok) await preferences.activate(settingsApi);
	}
</script>

<AuthCanvas maxWidth="max-w-[400px]">
	<div class="flex flex-col gap-5">
		<div class="space-y-3">
			<span
				class="flex size-9 items-center justify-center rounded-full bg-primary text-primary-foreground"
			>
				<ShieldCheckIcon class="size-4" aria-hidden="true" />
			</span>
			<div>
				<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('auth.login.title')}</h1>
				<p class="mt-1.5 text-sm text-muted-foreground">{i18n.t('auth.login.subtitle')}</p>
			</div>
		</div>

		<form class="space-y-4" onsubmit={submit} novalidate>
			<div class="space-y-1.5">
				<Label for="login-username">{i18n.t('auth.login.username')}</Label>
				<Input
					id="login-username"
					name="username"
					bind:value={username}
					autocomplete="username"
					placeholder="owner"
					required
					aria-invalid={submitted && username.trim().length === 0}
				/>
			</div>

			<div class="space-y-1.5">
				<Label for="login-password">{i18n.t('auth.login.password')}</Label>
				<div class="relative">
					<Input
						id="login-password"
						name="password"
						type={showPassword ? 'text' : 'password'}
						bind:value={password}
						autocomplete="current-password"
						placeholder="••••••••"
						class="pr-11"
						required
						aria-invalid={submitted && password.length === 0}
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
				{auth.loading ? i18n.t('auth.login.signingIn') : i18n.t('auth.login.cta')}
			</Button>
		</form>
	</div>
</AuthCanvas>
