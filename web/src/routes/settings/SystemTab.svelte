<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import LockIcon from '@lucide/svelte/icons/lock';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import InfoIcon from '@lucide/svelte/icons/info';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Badge } from '$lib/components/ui/badge';
	import { Button } from '$lib/components/ui/button';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Switch } from '$lib/components/ui/switch';
	import { i18n } from '$lib/i18n/index.svelte';
	import { cn } from '$lib/utils';
	import {
		SettingsApiError,
		type SettingsApi,
		type StateResponse,
		type SystemSettings
	} from '$lib/settings/client';
	import {
		buildSystemUpdate,
		clampConcurrency,
		describeSettingsError,
		formatUptime,
		isSystemDraftDirty,
		shortCommit,
		systemDraftFromSettings,
		validateSystemDraft,
		type SystemDraft,
		type SystemTabActions
	} from '$lib/settings/flow';
	import SegmentedPills from './SegmentedPills.svelte';

	let {
		api,
		onDirtyChange,
		registerActions
	}: {
		api: SettingsApi;
		onDirtyChange?: (dirty: boolean) => void;
		registerActions?: (actions: SystemTabActions | null) => void;
	} = $props();

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let system = $state<SystemSettings | null>(null);
	let stateInfo = $state<StateResponse | null>(null);
	let draft = $state<SystemDraft>({ maxConcurrentBackups: 4, defaultOverlap: 'skip' });
	let saving = $state(false);
	let saveError = $state<string | null>(null);

	let allowLeave = false;
	let leaveDialogOpen = $state(false);
	let pendingUrl = $state<string | null>(null);
	let reportedDirty = false;

	const dirty = $derived(
		system ? isSystemDraftDirty(draft, system) : false
	);

	$effect(() => {
		const current = dirty;
		if (current !== reportedDirty) {
			reportedDirty = current;
			onDirtyChange?.(current);
		}
	});
	const envLocked = $derived(Boolean(system?.max_concurrent_backups_env_locked));
	const schedulerPaused = $derived(Boolean(stateInfo?.backups_paused));
	const overlapOptions = $derived([
		{ value: 'skip', label: i18n.t('settings.system.overlapSkip') },
		{ value: 'queue', label: i18n.t('settings.system.overlapQueue') }
	]);

	beforeNavigate((navigation) => {
		if (allowLeave || !dirty) return;
		if (!navigation.to) return;
		navigation.cancel();
		pendingUrl = `${navigation.to.url.pathname}${navigation.to.url.search}${navigation.to.url.hash}`;
		leaveDialogOpen = true;
	});

	onMount(() => {
		registerActions?.({ save, discard: discardChanges });
		void load();
	});

	onDestroy(() => {
		onDirtyChange?.(false);
		registerActions?.(null);
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		try {
			const [loadedSystem, loadedState] = await Promise.all([
				api.getSystemSettings(),
				api.getState()
			]);
			system = loadedSystem;
			stateInfo = loadedState;
			draft = systemDraftFromSettings(loadedSystem);
			saveError = null;
		} catch (error) {
			loadError = describeSettingsError(error);
		} finally {
			loading = false;
		}
	}

	function changeConcurrency(delta: number): void {
		if (envLocked) return;
		draft = {
			...draft,
			maxConcurrentBackups: clampConcurrency(draft.maxConcurrentBackups + delta)
		};
	}

	function discardChanges(): void {
		if (!system) return;
		draft = systemDraftFromSettings(system);
		saveError = null;
	}

	async function save(): Promise<boolean> {
		if (!system || saving) return false;
		const validation = validateSystemDraft(draft);
		if (validation) {
			saveError = i18n.t(validation);
			toast.error(saveError);
			return false;
		}
		saving = true;
		saveError = null;
		try {
			const payload = buildSystemUpdate(draft, system, envLocked);
			const updated = await api.updateSystemSettings(payload);
			system = updated;
			draft = systemDraftFromSettings(updated);
			toast.success(i18n.t('settings.system.saved'));
			return true;
		} catch (error) {
			saveError = describeSettingsError(error);
			toast.error(saveError);
			if (error instanceof SettingsApiError && (error.status === 409 || error.status === 400)) {
				try {
					const refreshed = await api.getSystemSettings();
					system = refreshed;
					draft = systemDraftFromSettings(refreshed);
				} catch {
					// Keep the previous snapshot if refresh fails.
				}
			}
			return false;
		} finally {
			saving = false;
		}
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
		if (target) void goto(target);
	}

	async function saveAndLeave(): Promise<void> {
		const target = pendingUrl;
		const saved = await save();
		if (!saved) return;
		leaveDialogOpen = false;
		allowLeave = true;
		pendingUrl = null;
		if (target) void goto(target);
	}
</script>

{#if loading}
	<div class="space-y-4">
		<div class="h-40 animate-pulse rounded-2xl bg-muted"></div>
		<div class="h-64 animate-pulse rounded-2xl bg-muted"></div>
	</div>
{:else if loadError || !system}
	<Alert.Root variant="destructive">
		<Alert.Title>{i18n.t('settings.system.loadErrorTitle')}</Alert.Title>
		<Alert.Description>{loadError ?? i18n.t('settings.system.loadErrorFallback')}</Alert.Description>
	</Alert.Root>
	<Button class="mt-4" variant="outline" onclick={() => void load()}>
		{i18n.t('common.retry')}
	</Button>
{:else}
	<div class="space-y-6">
		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('settings.system.statusTitle')}</Card.Title>
				<Card.Description class="text-xs">
					{i18n.t('settings.system.statusDescription')}
				</Card.Description>
			</Card.Header>
			<Card.Content class="divide-y divide-border">
				<div class="flex flex-wrap items-center justify-between gap-4 py-3.5 first:pt-0">
					<span class="text-[13px] text-muted-foreground">
						{i18n.t('settings.system.dreyVersion')}
					</span>
					<span class="flex flex-wrap items-center justify-end gap-2">
						<span class="font-mono text-[13px] tabular-nums">
							{stateInfo?.version?.version ?? '—'}
						</span>
						<span
							class="font-mono text-[11px] text-muted-foreground"
							title={i18n.t('settings.system.buildCommit')}
						>
							{shortCommit(system.build_commit)}
						</span>
					</span>
				</div>
				<div class="flex flex-wrap items-center justify-between gap-4 py-3.5">
					<span class="text-[13px] text-muted-foreground">
						{i18n.t('settings.system.resticVersion')}
					</span>
					<span class="font-mono text-[13px]">{system.restic_version || '—'}</span>
				</div>
				<div class="flex flex-wrap items-center justify-between gap-4 py-3.5">
					<span class="text-[13px] text-muted-foreground">
						{i18n.t('settings.system.scheduler')}
					</span>
					<Badge
						variant="outline"
						class={cn(
							'h-6 gap-1.5 border-transparent px-2.5 py-1 text-[11px] font-medium',
							schedulerPaused
								? 'bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300'
								: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300'
						)}
					>
						<span
							class={cn(
								'size-1.5 rounded-full',
								schedulerPaused ? 'bg-amber-500' : 'bg-emerald-500'
							)}
						></span>
						{schedulerPaused ? i18n.t('settings.system.schedulerPaused') : i18n.t('settings.system.schedulerActive')}
					</Badge>
				</div>
				<div class="flex flex-wrap items-center justify-between gap-4 py-3.5">
					<span class="text-[13px] text-muted-foreground">
						{i18n.t('settings.system.serverTimezone')}
					</span>
					<span class="font-mono text-[13px]">
						{stateInfo?.default_timezone || 'UTC'}
					</span>
				</div>
				<div class="flex flex-wrap items-center justify-between gap-4 py-3.5 last:pb-0">
					<span class="text-[13px] text-muted-foreground">
						{i18n.t('settings.system.uptime')}
					</span>
					<span class="text-[13px] tabular-nums">{formatUptime(system.uptime_seconds)}</span>
				</div>
			</Card.Content>
		</Card.Root>

		<Card.Root>
			<Card.Header>
				<Card.Title class="text-sm">{i18n.t('settings.system.engineTitle')}</Card.Title>
				<Card.Description class="text-xs">
					{i18n.t('settings.system.engineDescription')}
				</Card.Description>
			</Card.Header>
			<Card.Content>
				<div class="divide-y divide-border">
					<div class="flex flex-wrap items-center justify-between gap-4 pb-5">
						<div class="min-w-0">
							<div class="flex flex-wrap items-center gap-2">
								<span class="text-sm font-medium">{i18n.t('settings.system.maxConcurrent')}</span>
								{#if envLocked}
									<span
										class="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2 py-0.5 text-[10px] font-semibold text-muted-foreground"
									>
										{i18n.t('settings.system.envPill')}
									</span>
								{/if}
							</div>
							<p class="mt-1 text-[11px] leading-relaxed text-muted-foreground">
								{i18n.t('settings.system.maxConcurrentHint')}
							</p>
							{#if envLocked}
								<p class="mt-1 flex items-center gap-1.5 text-[11px] text-muted-foreground">
									<LockIcon class="size-3 shrink-0" aria-hidden="true" />
									{i18n.t('settings.system.envLockedHint', {
										value: system.max_concurrent_backups
									})}
								</p>
							{/if}
						</div>
						<div class="inline-flex shrink-0 items-center gap-2">
							<Button
								type="button"
								variant="outline"
								size="icon-sm"
								disabled={envLocked || draft.maxConcurrentBackups <= 1}
								aria-label={i18n.t('settings.system.decrease')}
								onclick={() => changeConcurrency(-1)}
							>
								<MinusIcon class="size-4" aria-hidden="true" />
							</Button>
							<span class="w-10 text-center font-mono text-base tabular-nums">
								{draft.maxConcurrentBackups}
							</span>
							<Button
								type="button"
								variant="outline"
								size="icon-sm"
								disabled={envLocked || draft.maxConcurrentBackups >= 16}
								aria-label={i18n.t('settings.system.increase')}
								onclick={() => changeConcurrency(1)}
							>
								<PlusIcon class="size-4" aria-hidden="true" />
							</Button>
							{#if envLocked}
								<LockIcon class="size-3.5 text-muted-foreground" aria-hidden="true" />
							{/if}
						</div>
					</div>

					<div class="py-5">
						<div class="flex flex-wrap items-start justify-between gap-4">
							<div class="min-w-0">
								<div class="flex flex-wrap items-center gap-2">
									<span class="text-sm font-medium">{i18n.t('settings.system.checkTitle')}</span>
									<span
										class="inline-flex items-center rounded-full border border-border bg-muted px-2 py-0.5 text-[10px] font-semibold text-muted-foreground"
									>
										{i18n.t('settings.system.comingSoon')}
									</span>
								</div>
								<p class="mt-1 text-[11px] leading-relaxed text-muted-foreground">
									{i18n.t('settings.system.checkDescription')}
								</p>
							</div>
							<div class="flex shrink-0 items-center gap-2.5 opacity-50">
								<span class="text-xs text-muted-foreground">
									{i18n.t('settings.system.checkEnable')}
								</span>
								<Switch checked={false} disabled aria-label={i18n.t('settings.system.checkEnable')} />
							</div>
						</div>
						<div class="mt-4 space-y-3 opacity-50" aria-disabled="true">
							<div class="flex flex-wrap gap-2">
								{#each ['0 4 * * *', '0 4 * * 0', '0 4 1 * *'] as preset (preset)}
									<Button type="button" variant="outline" size="sm" disabled>
										{preset}
									</Button>
								{/each}
							</div>
							<div class="grid grid-cols-1 items-start gap-3 sm:grid-cols-[minmax(0,320px)_minmax(0,1fr)] sm:gap-5">
								<div>
									<label
										for="system-check-cron"
										class="mb-1.5 block text-[11px] font-medium text-muted-foreground"
									>
										{i18n.t('settings.system.checkCron')}
									</label>
									<Input
										id="system-check-cron"
										value="0 4 * * *"
										disabled
										class="font-mono text-xs"
									/>
								</div>
								<p class="text-[11px] leading-relaxed text-muted-foreground sm:pt-6">
									{i18n.t('settings.system.checkNote')}
								</p>
							</div>
						</div>
					</div>

					<div class="flex flex-wrap items-center justify-between gap-4 pt-5">
						<div class="min-w-0">
							<div class="text-sm font-medium">
								{i18n.t('settings.system.defaultOverlap')}
							</div>
							<p class="mt-1 text-[11px] leading-relaxed text-muted-foreground">
								{i18n.t('settings.system.defaultOverlapHint')}
							</p>
						</div>
						<SegmentedPills
							options={overlapOptions}
							value={draft.defaultOverlap}
							ariaLabel={i18n.t('settings.system.defaultOverlap')}
							onSelect={(value) =>
								(draft = { ...draft, defaultOverlap: value as 'skip' | 'queue' })}
						/>
					</div>
				</div>

				<div class="mt-5 flex items-start gap-2 border-t border-border pt-4 text-[11px] text-muted-foreground">
					<InfoIcon class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
					<span>{i18n.t('settings.system.applyNote')}</span>
				</div>
			</Card.Content>
		</Card.Root>

		{#if saveError}
			<Alert.Root variant="destructive">
				<Alert.Title>{i18n.t('settings.system.saveErrorTitle')}</Alert.Title>
				<Alert.Description>{saveError}</Alert.Description>
			</Alert.Root>
		{/if}

		{#if dirty}
			<div class="sticky bottom-6 z-30 mx-auto max-w-[560px] animate-pill-up">
				<div
					class="flex flex-wrap items-center gap-3 rounded-full border border-border bg-card/90 px-4 py-2.5 shadow-lg backdrop-blur-md"
				>
					<span class="size-2 shrink-0 rounded-full bg-amber-500"></span>
					<span class="text-xs font-medium">{i18n.t('settings.system.unsavedChanges')}</span>
					<div class="min-w-[8px] flex-1"></div>
					<Button type="button" variant="outline" size="sm" disabled={saving} onclick={discardChanges}>
						{i18n.t('settings.system.discard')}
					</Button>
					<Button type="button" size="sm" disabled={saving} onclick={() => void save()}>
						{saving ? i18n.t('settings.saving') : i18n.t('settings.system.saveChanges')}
					</Button>
				</div>
			</div>
		{/if}
	</div>

	<AlertDialog.Root bind:open={leaveDialogOpen}>
		<AlertDialog.Content class="sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('settings.system.unsavedTitle')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('settings.system.unsavedDescription')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" disabled={saving} onclick={keepEditing}>
					{i18n.t('settings.system.keepEditing')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="outline"
					disabled={saving}
					onclick={discardAndLeave}
				>
					{i18n.t('settings.system.discardLeave')}
				</Button>
				<Button type="button" disabled={saving} onclick={() => void saveAndLeave()}>
					{saving ? i18n.t('settings.saving') : i18n.t('settings.system.saveChanges')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>
{/if}
