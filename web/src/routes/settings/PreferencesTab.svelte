<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { onMount } from 'svelte';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import ChevronsUpDownIcon from '@lucide/svelte/icons/chevrons-up-down';
	import SlidersHorizontalIcon from '@lucide/svelte/icons/sliders-horizontal';
	import * as Card from '$lib/components/ui/card';
	import * as Command from '$lib/components/ui/command';
	import * as Popover from '$lib/components/ui/popover';
	import { i18n } from '$lib/i18n/index.svelte';
	import {
		formatPreferenceTimestamp,
		preferences,
		preferencesLocale,
		type PreferencesRequest
	} from '$lib/preferences.svelte';
	import { formatRelativeTime } from '$lib/backups/v3/format';
	import { listTimezones, timezoneOffsetLabel } from '$lib/backups/v3/cron';
	import type { SettingsApi } from '$lib/settings/client';
	import SegmentedPills from './SegmentedPills.svelte';

	let { api }: { api: SettingsApi } = $props();

	const timezones = listTimezones();
	let tzOpen = $state(false);
	let tzSearch = $state('');
	let saved = $state(false);
	let saveError = $state<string | null>(null);
	const previewDate = new Date(Date.now() + (3 * 60 + 41) * 60_000);

	const serverDefaultTimezone = $derived(preferences.serverTimezone || 'UTC');
	const followingServerDefault = $derived(preferences.prefs.timezone === '');
	const selectedTimezoneLabel = $derived(
		followingServerDefault ? serverDefaultTimezone : preferences.prefs.timezone
	);
	const languageOptions = $derived([
		{ value: 'zh', label: i18n.t('settings.preferences.languageZh') },
		{ value: 'en', label: i18n.t('settings.preferences.languageEn') },
		{ value: 'system', label: i18n.t('settings.preferences.languageSystem') }
	]);
	const themeOptions = $derived([
		{ value: 'light', label: i18n.t('theme.light') },
		{ value: 'dark', label: i18n.t('theme.dark') },
		{ value: 'system', label: i18n.t('settings.preferences.themeSystem') }
	]);
	const timeDisplayOptions = $derived([
		{ value: 'relative', label: i18n.t('settings.preferences.timeRelative') },
		{ value: 'absolute', label: i18n.t('settings.preferences.timeAbsolute') }
	]);
	const timeFormatOptions = $derived([
		{ value: '24h', label: i18n.t('settings.preferences.timeFormat24h') },
		{ value: '12h', label: i18n.t('settings.preferences.timeFormat12h') }
	]);
	const previewRelative = $derived(
		formatRelativeTime(previewDate, new Date(), preferencesLocale(preferences.prefs))
	);
	const previewAbsolute = $derived(
		formatPreferenceTimestamp(
			{ ...preferences.prefs, time_display: 'absolute' },
			previewDate,
			preferences.serverTimezone
		)
	);

	onMount(() => {
		// Settings page loads state; this ensures the tab also works standalone.
		if (!preferences.serverTimezone) void loadServerTimezone();
	});

	async function loadServerTimezone(): Promise<void> {
		try {
			const state = await api.getState();
			if (state.default_timezone) preferences.setServerTimezone(state.default_timezone);
		} catch {
			// Non-fatal: fall back to UTC in the timezone picker.
		}
	}

	async function save(patch: PreferencesRequest): Promise<void> {
		saved = false;
		saveError = null;
		const result = await preferences.update(api, patch);
		if (result.ok) {
			saved = true;
			return;
		}
		saveError = result.error ?? i18n.t('settings.preferences.saveFailed');
		toast.error(saveError);
	}

	function selectTimezone(timezone: string): void {
		tzOpen = false;
		tzSearch = '';
		void save({ timezone });
	}
</script>

<div class="space-y-6">
	<div class="grid grid-cols-1 items-start gap-6 lg:grid-cols-2">
		<Card.Root>
			<Card.Header>
				<div class="flex items-start gap-2.5">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
						<SlidersHorizontalIcon class="size-4" aria-hidden="true" />
					</span>
					<div>
						<Card.Title class="text-sm">{i18n.t('settings.preferences.interfaceTitle')}</Card.Title>
						<Card.Description class="mt-1 text-xs">
							{i18n.t('settings.preferences.interfaceDescription')}
						</Card.Description>
					</div>
				</div>
			</Card.Header>
			<Card.Content class="space-y-5">
				<div class="space-y-2.5">
					<div>
						<p class="text-xs font-medium">{i18n.t('settings.preferences.language')}</p>
						<p class="mt-0.5 text-[11px] text-muted-foreground">
							{i18n.t('settings.preferences.languageDesc')}
						</p>
					</div>
					<SegmentedPills
						options={languageOptions}
						value={preferences.prefs.language}
						ariaLabel={i18n.t('settings.preferences.language')}
						onSelect={(value) => void save({ language: value as 'zh' | 'en' | 'system' })}
					/>
				</div>

				<div class="space-y-2.5">
					<div>
						<p class="text-xs font-medium">{i18n.t('settings.preferences.theme')}</p>
						<p class="mt-0.5 text-[11px] text-muted-foreground">
							{i18n.t('settings.preferences.themeDesc')}
						</p>
					</div>
					<SegmentedPills
						options={themeOptions}
						value={preferences.prefs.theme}
						ariaLabel={i18n.t('settings.preferences.theme')}
						onSelect={(value) => void save({ theme: value as 'light' | 'dark' | 'system' })}
					/>
				</div>
			</Card.Content>
		</Card.Root>

		<Card.Root>
			<Card.Header>
				<div class="flex items-start gap-2.5">
					<span class="flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground">
						<ClockIcon class="size-4" aria-hidden="true" />
					</span>
					<div>
						<Card.Title class="text-sm">{i18n.t('settings.preferences.timeTitle')}</Card.Title>
						<Card.Description class="mt-1 text-xs">
							{i18n.t('settings.preferences.timeDescription')}
						</Card.Description>
					</div>
				</div>
			</Card.Header>
			<Card.Content class="space-y-5">
				<div class="space-y-2.5">
					<div>
						<p class="text-xs font-medium">{i18n.t('settings.preferences.timeDisplay')}</p>
						<p class="mt-0.5 text-[11px] text-muted-foreground">
							{i18n.t('settings.preferences.timeDisplayDesc')}
						</p>
					</div>
					<SegmentedPills
						options={timeDisplayOptions}
						value={preferences.prefs.time_display}
						ariaLabel={i18n.t('settings.preferences.timeDisplay')}
						onSelect={(value) =>
							void save({ time_display: value as 'relative' | 'absolute' })}
					/>
				</div>

				<div class="space-y-2.5">
					<div>
						<p class="text-xs font-medium">{i18n.t('settings.preferences.timeFormat')}</p>
						<p class="mt-0.5 text-[11px] text-muted-foreground">
							{i18n.t('settings.preferences.timeFormatDesc')}
						</p>
					</div>
					<SegmentedPills
						options={timeFormatOptions}
						value={preferences.prefs.time_format}
						ariaLabel={i18n.t('settings.preferences.timeFormat')}
						onSelect={(value) => void save({ time_format: value as '24h' | '12h' })}
					/>
				</div>

				<div class="space-y-2">
					<div>
						<p class="text-xs font-medium">{i18n.t('settings.preferences.timezone')}</p>
						<p class="mt-0.5 text-[11px] text-muted-foreground">
							{i18n.t('settings.preferences.timezoneDesc')}
						</p>
					</div>
					<Popover.Root bind:open={tzOpen}>
						<Popover.Trigger
							type="button"
							class="flex h-10 w-full items-center justify-between gap-2 rounded-full border border-input bg-transparent px-4 text-xs shadow-xs outline-none transition focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50"
							aria-label={i18n.t('settings.preferences.timezone')}
						>
							<span class="flex min-w-0 items-center gap-2 font-mono">
								<span class="truncate">{selectedTimezoneLabel}</span>
								{#if followingServerDefault}
									<span class="shrink-0 rounded-full border border-border bg-muted px-2 py-0.5 font-sans text-[10px] text-muted-foreground">
										({i18n.t('settings.preferences.serverDefault')})
									</span>
								{/if}
							</span>
							<ChevronsUpDownIcon class="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
						</Popover.Trigger>
						<Popover.Content class="w-80 p-0" align="start">
							<Command.Root>
								<Command.Input
									placeholder={i18n.t('settings.preferences.timezoneSearch')}
									bind:value={tzSearch}
								/>
								<Command.List class="max-h-64">
									<Command.Empty>{i18n.t('settings.preferences.timezoneEmpty')}</Command.Empty>
									<Command.Group>
										<Command.Item
											value={`server-default ${serverDefaultTimezone}`}
											onSelect={() => selectTimezone('')}
										>
											<span class="font-mono text-xs">{serverDefaultTimezone}</span>
											<span class="text-[10px] text-muted-foreground">
												({i18n.t('settings.preferences.serverDefault')})
											</span>
											<span class="ml-auto font-mono text-[11px] text-muted-foreground">
												{timezoneOffsetLabel(serverDefaultTimezone)}
											</span>
										</Command.Item>
										{#each timezones as timezone (timezone)}
											<Command.Item value={timezone} onSelect={() => selectTimezone(timezone)}>
												<span class="font-mono text-xs">{timezone}</span>
												<span class="ml-auto font-mono text-[11px] text-muted-foreground">
													{timezoneOffsetLabel(timezone)}
												</span>
											</Command.Item>
										{/each}
									</Command.Group>
								</Command.List>
							</Command.Root>
						</Popover.Content>
					</Popover.Root>
				</div>
			</Card.Content>
		</Card.Root>
	</div>

	<section
		class="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-2xl border border-border bg-card px-5 py-4"
	>
		<span
			class="inline-flex items-center gap-1.5 rounded-full border border-border bg-muted px-2.5 py-0.5 text-[11px] font-medium"
		>
			<ClockIcon class="size-3" aria-hidden="true" />
			{i18n.t('settings.preferences.preview')}
		</span>
		<span class="text-xs font-medium tabular-nums">
			{preferences.prefs.time_display === 'relative'
				? i18n.t('settings.preferences.previewRelAbs', {
						rel: previewRelative,
						abs: previewAbsolute
					})
				: i18n.t('settings.preferences.previewAbs', { abs: previewAbsolute })}
		</span>
		<span
			class="ml-auto inline-flex items-center gap-1.5 rounded-full border border-border bg-muted/40 px-3 py-1 font-mono text-[11px] text-muted-foreground"
		>
			{selectedTimezoneLabel}{#if followingServerDefault}
				{i18n.t('settings.preferences.serverDefaultSuffix')}{/if}
		</span>
	</section>

	<div class="flex min-h-6 flex-wrap items-center justify-between gap-2">
		{#if saveError}
			<p class="text-xs text-rose-600 dark:text-rose-400">{saveError}</p>
		{:else if saved}
			<p class="inline-flex items-center gap-1.5 rounded-full border border-emerald-200 bg-emerald-50 px-3 py-1 text-[11px] font-medium text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300">
				{i18n.t('settings.saved')}
			</p>
		{/if}
		{#if preferences.saving}
			<span class="text-[11px] text-muted-foreground">{i18n.t('settings.saving')}</span>
		{/if}
	</div>
</div>
