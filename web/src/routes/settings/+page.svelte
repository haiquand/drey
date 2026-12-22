<script lang="ts">
	import { onMount } from 'svelte';
	import * as Card from '$lib/components/ui/card';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import LanguageToggle from '$lib/components/LanguageToggle.svelte';
	import ThemeToggle from '$lib/components/ThemeToggle.svelte';
	import { i18n } from '$lib/i18n/index.svelte';
	import { backupsV3Api as api } from '$lib/backups/v3/client';

	let version = $state('v0.0.1');
	let loading = $state(true);

	onMount(async () => {
		try {
			const state = await api.getState();
			if (state.version?.version) version = state.version.version;
		} catch {
			// Keep the fallback version label when the control plane is unavailable.
		} finally {
			loading = false;
		}
	});
</script>

<div class="space-y-6">
	<div>
		<h1 class="text-2xl font-semibold tracking-tight">{i18n.t('settings.title')}</h1>
		<p class="mt-1 text-sm text-muted-foreground">{i18n.t('settings.subtitle')}</p>
	</div>

	<div class="grid grid-cols-1 gap-6 lg:grid-cols-2">
		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('settings.system.title')}</Card.Title>
			</Card.Header>
			<Card.Content class="space-y-4">
				<div class="flex items-center justify-between gap-3">
					<span class="text-sm text-muted-foreground">
						{i18n.t('settings.system.version')}
					</span>
					<Badge
						variant="outline"
						class="rounded-full border-border bg-muted px-3 py-1 font-mono text-xs"
					>
						{loading ? '…' : version}
					</Badge>
				</div>
				<p class="text-xs text-muted-foreground">{i18n.t('settings.system.about')}</p>
			</Card.Content>
		</Card.Root>

		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('settings.preferences.title')}</Card.Title>
			</Card.Header>
			<Card.Content class="space-y-5">
				<div class="flex flex-wrap items-center justify-between gap-3">
					<div>
						<p class="text-sm font-medium">{i18n.t('settings.preferences.language')}</p>
						<p class="text-xs text-muted-foreground">
							{i18n.t('settings.preferences.languageHint')}
						</p>
					</div>
					<LanguageToggle />
				</div>
				<div class="flex flex-wrap items-center justify-between gap-3">
					<div>
						<p class="text-sm font-medium">{i18n.t('settings.preferences.theme')}</p>
						<p class="text-xs text-muted-foreground">
							{i18n.t('settings.preferences.themeHint')}
						</p>
					</div>
					<ThemeToggle />
				</div>
			</Card.Content>
		</Card.Root>
	</div>

	<div class="flex flex-col items-start gap-3 rounded-2xl border border-border bg-card p-6 sm:flex-row sm:items-center sm:justify-between">
		<p class="text-xs text-muted-foreground">{i18n.t('settings.placeholder.other')}</p>
		<Button href="/backups" variant="outline" size="sm" class="rounded-full">
			{i18n.t('settings.placeholder.backToBackups')}
		</Button>
	</div>
</div>
