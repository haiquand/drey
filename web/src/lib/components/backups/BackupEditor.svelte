<script lang="ts">
	import { onMount } from 'svelte';
	import { goto, beforeNavigate } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import LockIcon from '@lucide/svelte/icons/lock';
	import ChevronsUpDownIcon from '@lucide/svelte/icons/chevrons-up-down';
	import CheckCircle2Icon from '@lucide/svelte/icons/check-circle-2';
	import AlertCircleIcon from '@lucide/svelte/icons/alert-circle';
	import CalendarClockIcon from '@lucide/svelte/icons/calendar-clock';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import * as Breadcrumb from '$lib/components/ui/breadcrumb';
	import * as Card from '$lib/components/ui/card';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Select from '$lib/components/ui/select';
	import * as Popover from '$lib/components/ui/popover';
	import * as Command from '$lib/components/ui/command';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Switch } from '$lib/components/ui/switch';
	import { Badge } from '$lib/components/ui/badge';
	import { i18n } from '$lib/i18n/index.svelte';
	import { backupsV3Api as api } from '$lib/backups/v3/client';
	import {
		isGitOpsManaged,
		type BackupRecord,
		type RepositoryOption,
		type SourceOption
	} from '$lib/backups/v3/model';
	import {
		cloneDraft,
		defaultOverlapFromSettings,
		draftFromBackup,
		draftToCanonicalYaml,
		draftToWriteInput,
		emptyDraft,
		isDraftDirty,
		nameValidationMessage,
		parseRetention,
		parseTags,
		retentionNaturalSummary,
		validateDraft,
		validateTag,
		type BackupDraft
	} from '$lib/backups/v3/form';
	import {
		listTimezones,
		parseCronPreview,
		timezoneOffsetLabel
	} from '$lib/backups/v3/cron';
	import { resolveDefaultTimezone } from '$lib/schedule';
	import { preferences } from '$lib/preferences.svelte';
	import { createSettingsApi } from '$lib/settings/client';
	import {
		tokenizeYamlLine,
		yamlTokenClass
	} from '$lib/backups/v3/yaml';
	import GitOpsBadge from './GitOpsBadge.svelte';
	import DeleteBackupConfirm from './DeleteBackupConfirm.svelte';
	import { cn } from '$lib/utils';

	interface Props {
		mode: 'new' | 'config';
		backupId?: string;
	}

	let { mode, backupId = '' }: Props = $props();

	let loading = $state(true);
	let loadError = $state<string | null>(null);
	let notFound = $state(false);
	let submitting = $state(false);
	let deleting = $state(false);
	let deleteOpen = $state(false);
	let deleteError = $state<string | null>(null);

	let sources = $state<SourceOption[]>([]);
	let repositories = $state<RepositoryOption[]>([]);
	let backups = $state<BackupRecord[]>([]);
	let defaultTimezone = $state('UTC');
	let loadedBackup = $state<BackupRecord | null>(null);

	let draft = $state<BackupDraft>(emptyDraft());
	let initial = $state<BackupDraft>(emptyDraft());

	let tagInput = $state('');
	let tzOpen = $state(false);
	let tzSearch = $state('');

	let leaveDialogOpen = $state(false);
	let pendingUrl = $state<string | null>(null);
	let allowLeave = $state(false);

	const timezones = listTimezones();
	const overlapOptions = ['skip', 'queue'] as const;

	const gitops = $derived(
		mode === 'config' && loadedBackup ? isGitOpsManaged(loadedBackup.managed_by) : false
	);
	const editable = $derived(!gitops);
	const dirty = $derived(isDraftDirty(draft, initial));

	const selectedSource = $derived(sources.find((item) => item.id === draft.source_id) ?? null);
	const selectedRepository = $derived(
		repositories.find((item) => item.id === draft.repo_id) ?? null
	);

	const validation = $derived(
		validateDraft(draft, {
			backups,
			selfId: loadedBackup?.id ?? null,
			locale: i18n.locale
		})
	);
	const cronPreview = $derived(
		parseCronPreview(draft.schedule.cronExpr, draft.schedule.timezone, i18n.locale)
	);
	const cronInvalid = $derived(
		draft.schedule.enabled && (!cronPreview.valid || cronPreview.nextRun === null)
	);
	const canSubmit = $derived(
		editable && validation.valid && !cronInvalid && !submitting
	);

	const warningKey = $derived(
		validation.nameCode === 'required'
			? 'backups.config.action.fillRequired'
			: validation.nameCode === 'duplicate'
				? 'backups.config.action.nameDuplicate'
				: cronInvalid
					? 'backups.config.action.invalidCron'
					: validation.valid
						? 'backups.config.action.ready'
						: validation.warningKey
	);

	const yamlText = $derived(draftToCanonicalYaml(draft, sources, repositories));
	const yamlLines = $derived(yamlText.replace(/\n$/, '').split('\n'));

	const retentionParsed = $derived(parseRetention(draft.retention));
	const retentionSummary = $derived(
		retentionNaturalSummary(retentionParsed.policy, i18n.locale)
	);

	const resolvedServerTimezone = $derived(resolveDefaultTimezone(defaultTimezone));
	const selectedTimezoneLabel = $derived(draft.schedule.timezone || 'UTC');
	const isServerDefaultTimezone = $derived(
		selectedTimezoneLabel === resolvedServerTimezone
	);

	const breadcrumbName = $derived(loadedBackup?.name ?? draft.name);
	const pageTitle = $derived(
		mode === 'new'
			? i18n.t('backups.config.newTitle')
			: `${i18n.t('backups.config.titlePrefix')} ${loadedBackup?.name ?? ''}`
	);

	// Unsaved-changes guard for breadcrumb / sidebar / browser navigation.
	beforeNavigate((navigation) => {
		if (allowLeave || !dirty) return;
		if (!navigation.to) return;
		navigation.cancel();
		pendingUrl = `${navigation.to.url.pathname}${navigation.to.url.search}${navigation.to.url.hash}`;
		leaveDialogOpen = true;
	});

	onMount(() => {
		void load();
	});

	async function load(): Promise<void> {
		loading = true;
		loadError = null;
		notFound = false;
		try {
			const state = await api.getState();
			sources = state.sources;
			repositories = state.repositories;
			backups = state.backups;
			defaultTimezone = state.default_timezone;

			if (mode === 'config') {
				try {
					const record = await api.getBackup(backupId);
					loadedBackup = record;
					draft = draftFromBackup(record, state.default_timezone);
					initial = cloneDraft(draft);
				} catch {
					notFound = true;
					return;
				}
			} else {
				let overlapPolicy = defaultOverlapFromSettings(null);
				try {
					overlapPolicy = defaultOverlapFromSettings(
						await createSettingsApi().getSystemSettings()
					);
				} catch {
					// Settings are best-effort here; fall back to skip so a new backup can still be created.
				}
				draft = emptyDraft({
					sourceId: state.sources[0]?.id ?? '',
					repoId: state.repositories[0]?.id ?? '',
					timezone: state.default_timezone,
					overlapPolicy
				});
				initial = cloneDraft(draft);
			}
		} catch {
			loadError = i18n.t('backups.list.error.load');
		} finally {
			loading = false;
		}
	}

	function addTags(raw: string): void {
		const parsed = parseTags(raw);
		if (parsed.length === 0) return;
		const next = [...draft.tags];
		for (const tag of parsed) {
			if (validateTag(tag)) continue;
			if (!next.includes(tag)) next.push(tag);
		}
		draft.tags = next;
	}

	function removeTag(tag: string): void {
		if (!editable) return;
		draft.tags = draft.tags.filter((item) => item !== tag);
	}

	function handleTagKeydown(event: KeyboardEvent): void {
		if (!editable) return;
		if (event.key === ',' || event.key === 'Enter') {
			event.preventDefault();
			if (tagInput.trim()) {
				addTags(tagInput);
				tagInput = '';
			}
			return;
		}
		if (event.key === 'Backspace' && tagInput === '' && draft.tags.length > 0) {
			event.preventDefault();
			draft.tags = draft.tags.slice(0, -1);
		}
	}

	function handleTagInput(event: Event): void {
		const value = (event.currentTarget as HTMLInputElement).value;
		if (value.includes(',')) {
			const parts = value.split(',');
			tagInput = parts.pop() ?? '';
			addTags(parts.join(','));
		} else {
			tagInput = value;
		}
	}

	function handleTagPaste(event: ClipboardEvent): void {
		if (!editable) return;
		event.preventDefault();
		const text = event.clipboardData?.getData('text') ?? '';
		addTags(text);
		tagInput = '';
	}

	function setCronPreset(cron: string): void {
		if (!editable) return;
		draft.schedule.cronExpr = cron;
	}

	function selectTimezone(timezone: string): void {
		if (!editable) return;
		draft.schedule.timezone = timezone;
		tzOpen = false;
		tzSearch = '';
	}

	async function copyYaml(): Promise<void> {
		try {
			if (navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(yamlText);
			} else {
				const area = document.createElement('textarea');
				area.value = yamlText;
				area.style.position = 'fixed';
				area.style.opacity = '0';
				document.body.appendChild(area);
				area.select();
				document.execCommand('copy');
				area.remove();
			}
			toast.success(i18n.t('backups.config.yaml.copySuccess'));
		} catch {
			toast.error(i18n.t('backups.config.yaml.copyFailed'));
		}
	}

	function requestLeave(href: string): void {
		if (mode === 'new' && dirty) {
			pendingUrl = href;
			leaveDialogOpen = true;
			return;
		}
		allowLeave = true;
		void goto(href);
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

	function discardChanges(): void {
		draft = cloneDraft(initial);
		tagInput = '';
	}

	async function createBackup(): Promise<void> {
		if (!canSubmit) return;
		submitting = true;
		try {
			const created = await api.createBackup(draftToWriteInput(draft));
			toast.success(i18n.t('backups.config.created', { name: created.name }));
			allowLeave = true;
			await goto(`/backups/${encodeURIComponent(created.id)}`);
		} catch (error) {
			toast.error(error instanceof Error ? error.message : i18n.t('backups.toast.actionFailed'));
		} finally {
			submitting = false;
		}
	}

	async function saveBackup(): Promise<void> {
		if (!canSubmit || !loadedBackup) return;
		submitting = true;
		try {
			const updated = await api.updateBackup(loadedBackup.id, draftToWriteInput(draft));
			loadedBackup = updated;
			draft = draftFromBackup(updated, defaultTimezone);
			initial = cloneDraft(draft);
			backups = backups.map((item) => (item.id === updated.id ? updated : item));
			toast.success(i18n.t('backups.config.saved'));
		} catch (error) {
			toast.error(error instanceof Error ? error.message : i18n.t('backups.toast.actionFailed'));
		} finally {
			submitting = false;
		}
	}

	async function confirmDelete(): Promise<void> {
		if (!loadedBackup) return;
		deleting = true;
		deleteError = null;
		try {
			const name = loadedBackup.name;
			await api.deleteBackup(loadedBackup.id);
			deleteOpen = false;
			toast.success(i18n.t('backups.config.delete.success', { name }));
			allowLeave = true;
			await goto('/backups');
		} catch (error) {
			deleteError = error instanceof Error ? error.message : i18n.t('backups.toast.actionFailed');
		} finally {
			deleting = false;
		}
	}

	const nextRunPreview = $derived(
		draft.schedule.enabled && cronPreview.valid && cronPreview.nextRun
			? preferences.formatTimestamp(cronPreview.nextRun)
			: null
	);
	const nextRunExact = $derived(
		draft.schedule.enabled && cronPreview.valid && cronPreview.nextRun
			? preferences.formatShort(cronPreview.nextRun)
			: null
	);

</script>

{#if loading}
	<div class="rounded-2xl border border-border bg-card p-10 text-center text-sm text-muted-foreground">
		{i18n.t('common.loading')}
	</div>
{:else if notFound}
	<div class="space-y-4">
		<Alert.Root
			variant="destructive"
			class="rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
		>
			<Alert.Title>{i18n.t('backups.detail.notFoundTitle')}</Alert.Title>
			<Alert.Description>{i18n.t('backups.detail.notFoundDescription')}</Alert.Description>
		</Alert.Root>
		<Button href="/backups" variant="outline" class="rounded-full">
			{i18n.t('backups.detail.backToList')}
		</Button>
	</div>
{:else if loadError}
	<Alert.Root
		variant="destructive"
		class="rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
	>
		<Alert.Description>{loadError}</Alert.Description>
	</Alert.Root>
{:else}
	<div class="space-y-6">
		<Breadcrumb.Root>
			<Breadcrumb.List>
				<Breadcrumb.Item>
					<Breadcrumb.Link href="/backups" class="text-xs">
						{i18n.t('backups.detail.breadcrumbBack')}
					</Breadcrumb.Link>
				</Breadcrumb.Item>
				<Breadcrumb.Separator />
				{#if mode === 'new'}
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium text-foreground">
							{i18n.t('backups.config.breadcrumbNew')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{:else}
					<Breadcrumb.Item>
						<Breadcrumb.Link
							href={`/backups/${encodeURIComponent(backupId)}`}
							class="text-xs"
						>
							{breadcrumbName}
						</Breadcrumb.Link>
					</Breadcrumb.Item>
					<Breadcrumb.Separator />
					<Breadcrumb.Item>
						<Breadcrumb.Page class="text-xs font-medium text-foreground">
							{i18n.t('backups.config.breadcrumbConfig')}
						</Breadcrumb.Page>
					</Breadcrumb.Item>
				{/if}
			</Breadcrumb.List>
		</Breadcrumb.Root>

		<div class="flex flex-wrap items-center gap-2.5">
			<h1 class="text-2xl font-semibold tracking-tight">{pageTitle}</h1>
			{#if gitops}
				<GitOpsBadge label={i18n.t('backups.config.gitopsBadge')} />
			{/if}
		</div>

		{#if gitops}
			<div
				class="flex flex-col gap-3 rounded-2xl border border-l-[3px] border-zinc-300 border-l-zinc-400 bg-zinc-100/80 px-5 py-4 dark:border-zinc-700 dark:border-l-zinc-500 dark:bg-zinc-900/60 sm:flex-row sm:items-center sm:justify-between"
			>
				<div class="flex items-start gap-3 text-xs">
					<LockIcon
						class="mt-0.5 size-4 shrink-0 text-zinc-500 dark:text-zinc-400"
						aria-hidden="true"
					/>
					<div>
						<p class="font-semibold text-zinc-800 dark:text-zinc-200">
							{i18n.t('backups.config.gitopsBannerTitle')}
						</p>
						<p class="mt-0.5 leading-relaxed text-zinc-600 dark:text-zinc-400">
							{i18n.t('backups.config.gitopsBannerDescription')}
						</p>
					</div>
				</div>
			</div>
		{/if}

		<div class="grid grid-cols-1 gap-6 items-start xl:grid-cols-[minmax(0,1fr)_390px]">
			<div class="min-w-0 space-y-5 pb-28">
				<!-- Basics -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('backups.config.basics.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-5">
						<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div class="space-y-1.5">
								<Label for="backup-name">
									{i18n.t('backups.config.field.name')}
									<span class="text-rose-500" aria-hidden="true">*</span>
								</Label>
								<Input
									id="backup-name"
									bind:value={draft.name}
									placeholder={i18n.t('backups.config.field.namePlaceholder')}
									autocomplete="off"
									disabled={!editable}
									class={cn(editable && validation.nameCode && 'border-rose-500')}
								/>
								{#if editable}
									<div
										class={cn(
											'flex items-center gap-1 px-2 text-[11px]',
											validation.nameCode
												? 'text-rose-600 dark:text-rose-400'
												: 'text-emerald-600 dark:text-emerald-400'
										)}
									>
										{#if validation.nameCode}
											<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
										{:else}
											<CheckCircle2Icon class="size-3.5 shrink-0" aria-hidden="true" />
										{/if}
										<span>
											{nameValidationMessage(validation.nameCode, draft.name.trim(), i18n.locale)}
										</span>
									</div>
								{/if}
							</div>

							<div class="space-y-1.5">
								<Label for="backup-tags">{i18n.t('backups.config.field.tags')}</Label>
								<label
									for="backup-tags"
									class={cn(
										'flex min-h-10 w-full flex-wrap items-center gap-1.5 rounded-full border border-input bg-transparent px-3 py-1.5 shadow-xs transition focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50',
										!editable && 'cursor-not-allowed opacity-65'
									)}
								>
									{#each draft.tags as tag (tag)}
										<Badge
											variant="secondary"
											class="gap-1 rounded-full border border-border bg-muted px-2.5 py-0.5 font-mono text-[11px]"
										>
											<span>{tag}</span>
											{#if editable}
												<button
													type="button"
													class="text-muted-foreground transition-colors hover:text-foreground"
													aria-label={`Remove ${tag}`}
													onclick={(event) => {
														event.stopPropagation();
														removeTag(tag);
													}}
												>
													<XIcon class="size-3" aria-hidden="true" />
												</button>
											{/if}
										</Badge>
									{/each}
									{#if editable}
										<input
											id="backup-tags"
											type="text"
											value={tagInput}
											oninput={handleTagInput}
											onkeydown={handleTagKeydown}
											onpaste={handleTagPaste}
											placeholder={draft.tags.length
												? ''
												: i18n.t('backups.config.tags.placeholder')}
											autocomplete="off"
											class="min-w-[110px] flex-1 bg-transparent py-0.5 font-mono text-xs outline-none placeholder:text-muted-foreground"
										/>
									{:else if draft.tags.length === 0}
										<span class="px-1 text-xs text-muted-foreground">—</span>
									{/if}
								</label>
								<p class="px-2 text-[11px] text-muted-foreground">
									{i18n.t('backups.config.tags.helper')}
								</p>
							</div>
						</div>

						<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div class="space-y-1.5">
								<Label for="backup-source">{i18n.t('backups.config.field.source')}</Label>
								<Select.Root type="single" bind:value={draft.source_id} disabled={!editable}>
									<Select.Trigger id="backup-source" class="w-full rounded-full" disabled={!editable}>
										<span class="truncate font-mono text-xs">
											{selectedSource?.name ?? i18n.t('backups.config.select.source')}
										</span>
									</Select.Trigger>
									<Select.Content>
										{#each sources as source (source.id)}
											<Select.Item value={source.id} label={source.name}>
												{source.name}
											</Select.Item>
										{/each}
									</Select.Content>
								</Select.Root>
								{#if sources.length === 0}
									<p class="px-2 text-[11px] text-amber-600 dark:text-amber-400">
										{i18n.t('backups.config.noSources')}
									</p>
								{/if}
							</div>
							<div class="space-y-1.5">
								<Label for="backup-repo">{i18n.t('backups.config.field.repository')}</Label>
								<Select.Root type="single" bind:value={draft.repo_id} disabled={!editable}>
									<Select.Trigger id="backup-repo" class="w-full rounded-full" disabled={!editable}>
										<span class="truncate font-mono text-xs">
											{selectedRepository?.name ?? i18n.t('backups.config.select.repository')}
										</span>
									</Select.Trigger>
									<Select.Content>
										{#each repositories as repository (repository.id)}
											<Select.Item value={repository.id} label={repository.name}>
												{repository.name}
											</Select.Item>
										{/each}
									</Select.Content>
								</Select.Root>
								{#if repositories.length === 0}
									<p class="px-2 text-[11px] text-amber-600 dark:text-amber-400">
										{i18n.t('backups.config.noRepositories')}
									</p>
								{/if}
							</div>
						</div>
					</Card.Content>
				</Card.Root>

				<!-- Schedule & Overlap -->
				<Card.Root>
					<Card.Header class="flex flex-row items-center justify-between gap-3">
						<Card.Title class="text-sm">{i18n.t('backups.config.schedule.title')}</Card.Title>
						<div class="flex items-center gap-2">
							<Label for="backup-schedule-enabled" class="text-xs text-muted-foreground">
								{i18n.t('backups.config.schedule.enable')}
							</Label>
							<Switch
								id="backup-schedule-enabled"
								checked={draft.schedule.enabled}
								disabled={!editable}
								onCheckedChange={(checked) => {
									if (editable) draft.schedule.enabled = checked;
								}}
							/>
						</div>
					</Card.Header>
					<Card.Content class="space-y-5">
						{#if !draft.schedule.enabled}
							<div
								class="rounded-2xl border border-border bg-muted/60 px-4 py-3 text-xs text-muted-foreground"
							>
								{i18n.t('backups.config.schedule.manualHint')}
							</div>
						{:else}
							<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
								<div class="space-y-2">
									<Label for="backup-cron">{i18n.t('backups.config.schedule.cron')}</Label>
									<Input
										id="backup-cron"
										bind:value={draft.schedule.cronExpr}
										placeholder={i18n.t('backups.config.schedule.cronPlaceholder')}
										autocomplete="off"
										spellcheck={false}
										disabled={!editable}
										class={cn(
											'font-mono',
											editable && cronInvalid && 'border-rose-500'
										)}
									/>
									{#if editable}
										<div class="flex flex-wrap items-center gap-1.5">
											<Button
												type="button"
												variant="outline"
												size="xs"
												class="rounded-full bg-muted/50"
												onclick={() => setCronPreset('0 * * * *')}
											>
												{i18n.t('backups.config.schedule.presetHourly')}
											</Button>
											<Button
												type="button"
												variant="outline"
												size="xs"
												class="rounded-full bg-muted/50"
												onclick={() => setCronPreset('0 3 * * *')}
											>
												{i18n.t('backups.config.schedule.presetDaily')}
											</Button>
											<Button
												type="button"
												variant="outline"
												size="xs"
												class="rounded-full bg-muted/50"
												onclick={() => setCronPreset('0 2 * * 0')}
											>
												{i18n.t('backups.config.schedule.presetWeekly')}
											</Button>
										</div>
									{/if}
									{#if cronPreview.valid && draft.schedule.cronExpr.trim()}
										<div class="space-y-1 px-2 text-[11px] text-muted-foreground">
											<div class="flex items-start gap-1.5">
												<CalendarClockIcon class="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
												<span>{cronPreview.description}</span>
											</div>
											{#if nextRunPreview}
												<div class="tabular-nums">
													{i18n.t('backups.config.schedule.nextRun', {
														time: `${nextRunPreview} · ${nextRunExact}`
													})}
												</div>
											{:else}
												<div class="text-amber-600 dark:text-amber-400">
													{i18n.t('backups.config.schedule.nextRunUnknown')}
												</div>
											{/if}
										</div>
									{:else if draft.schedule.cronExpr.trim() || cronInvalid}
										<div class="flex items-center gap-1.5 px-2 text-[11px] text-rose-600 dark:text-rose-400">
											<AlertCircleIcon class="size-3.5 shrink-0" aria-hidden="true" />
											<span>{i18n.t('backups.config.schedule.invalid')}</span>
										</div>
									{/if}
								</div>

								<div class="space-y-1.5">
									<Label>{i18n.t('backups.config.schedule.timezone')}</Label>
									<Popover.Root bind:open={tzOpen}>
										<Popover.Trigger
											type="button"
											class={cn(
												'flex h-10 w-full items-center justify-between gap-2 rounded-full border border-input bg-transparent px-4 text-xs shadow-xs transition outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50',
												!editable && 'cursor-not-allowed opacity-65'
											)}
											disabled={!editable}
										>
											<span class="flex min-w-0 items-center gap-2 font-mono">
												<span class="truncate">{selectedTimezoneLabel}</span>
												{#if isServerDefaultTimezone}
													<span
														class="shrink-0 rounded-full border border-border bg-muted px-2 py-0.5 font-sans text-[10px] text-muted-foreground"
													>
														({i18n.t('backups.config.schedule.serverDefault')})
													</span>
												{/if}
											</span>
											<ChevronsUpDownIcon class="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
										</Popover.Trigger>
										<Popover.Content class="w-80 p-0" align="start">
											<Command.Root>
												<Command.Input
													placeholder={i18n.t('backups.config.schedule.timezoneSearch')}
													bind:value={tzSearch}
												/>
												<Command.List class="max-h-64">
													<Command.Empty>{i18n.t('backups.config.schedule.timezoneSearch')}</Command.Empty>
													<Command.Group>
														{#each timezones as timezone (timezone)}
															<Command.Item
																value={timezone}
																onSelect={() => selectTimezone(timezone)}
															>
																<span class="font-mono text-xs">{timezone}</span>
																{#if timezone === resolvedServerTimezone}
																	<span class="text-[10px] text-muted-foreground">
																		({i18n.t('backups.config.schedule.serverDefault')})
																	</span>
																{/if}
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
							</div>

							<div class="space-y-2">
								<Label>{i18n.t('backups.config.schedule.overlap')}</Label>
								<div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
									{#each overlapOptions as option (option)}
										{@const selected = draft.schedule.overlapPolicy === option}
										<button
											type="button"
											disabled={!editable}
											aria-pressed={selected}
											class={cn(
												'rounded-2xl border p-3.5 text-left transition-all',
												selected
													? 'border-primary bg-muted/50 ring-1 ring-primary'
													: 'border-border bg-card hover:bg-muted/30',
												!editable && 'cursor-not-allowed opacity-65'
											)}
											onclick={() => {
												if (editable) draft.schedule.overlapPolicy = option;
											}}
										>
											<div class="flex items-center justify-between">
												<span class="font-mono text-xs font-semibold">{option}</span>
												<span
													class={cn(
														'flex size-4 items-center justify-center rounded-full border',
														selected ? 'border-primary' : 'border-muted-foreground/40'
													)}
												>
													{#if selected}
														<span class="size-2 rounded-full bg-primary"></span>
													{/if}
												</span>
											</div>
											<p class="mt-1 text-[11px] leading-relaxed text-muted-foreground">
												{option === 'skip'
													? i18n.t('backups.config.schedule.overlapSkipDesc')
													: i18n.t('backups.config.schedule.overlapQueueDesc')}
											</p>
										</button>
									{/each}
								</div>
							</div>
						{/if}
					</Card.Content>
				</Card.Root>

				<!-- Retention Policy -->
				<Card.Root>
					<Card.Header>
						<Card.Title class="text-sm">{i18n.t('backups.config.retention.title')}</Card.Title>
					</Card.Header>
					<Card.Content class="space-y-4">
						<div class="grid grid-cols-2 gap-3 sm:grid-cols-5">
							<div class="space-y-1">
								<Label for="retention-keep-last" class="text-[11px] text-muted-foreground">
									{i18n.t('backups.config.retention.keepLast')}
								</Label>
								<Input
									id="retention-keep-last"
									type="text"
									inputmode="numeric"
									bind:value={draft.retention.keepLast}
									placeholder={i18n.t('backups.config.retention.placeholder')}
									disabled={!editable}
									class={cn(
										'px-3 text-center font-mono tabular-nums',
										validation.invalidRetentionFields.includes('keepLast') &&
											'border-rose-500'
									)}
								/>
							</div>
							<div class="space-y-1">
								<Label for="retention-daily" class="text-[11px] text-muted-foreground">
									{i18n.t('backups.config.retention.daily')}
								</Label>
								<Input
									id="retention-daily"
									type="text"
									inputmode="numeric"
									bind:value={draft.retention.keepDaily}
									placeholder={i18n.t('backups.config.retention.placeholder')}
									disabled={!editable}
									class={cn(
										'px-3 text-center font-mono tabular-nums',
										validation.invalidRetentionFields.includes('keepDaily') &&
											'border-rose-500'
									)}
								/>
							</div>
							<div class="space-y-1">
								<Label for="retention-weekly" class="text-[11px] text-muted-foreground">
									{i18n.t('backups.config.retention.weekly')}
								</Label>
								<Input
									id="retention-weekly"
									type="text"
									inputmode="numeric"
									bind:value={draft.retention.keepWeekly}
									placeholder={i18n.t('backups.config.retention.placeholder')}
									disabled={!editable}
									class={cn(
										'px-3 text-center font-mono tabular-nums',
										validation.invalidRetentionFields.includes('keepWeekly') &&
											'border-rose-500'
									)}
								/>
							</div>
							<div class="space-y-1">
								<Label for="retention-monthly" class="text-[11px] text-muted-foreground">
									{i18n.t('backups.config.retention.monthly')}
								</Label>
								<Input
									id="retention-monthly"
									type="text"
									inputmode="numeric"
									bind:value={draft.retention.keepMonthly}
									placeholder={i18n.t('backups.config.retention.placeholder')}
									disabled={!editable}
									class={cn(
										'px-3 text-center font-mono tabular-nums',
										validation.invalidRetentionFields.includes('keepMonthly') &&
											'border-rose-500'
									)}
								/>
							</div>
							<div class="space-y-1">
								<Label for="retention-yearly" class="text-[11px] text-muted-foreground">
									{i18n.t('backups.config.retention.yearly')}
								</Label>
								<Input
									id="retention-yearly"
									type="text"
									inputmode="numeric"
									bind:value={draft.retention.keepYearly}
									placeholder={i18n.t('backups.config.retention.placeholder')}
									disabled={!editable}
									class={cn(
										'px-3 text-center font-mono tabular-nums',
										validation.invalidRetentionFields.includes('keepYearly') &&
											'border-rose-500'
									)}
								/>
							</div>
						</div>
						<div
							class="rounded-full border border-border bg-muted/50 px-4 py-2 text-xs tabular-nums text-muted-foreground"
						>
							{retentionSummary}
						</div>
						{#if validation.invalidRetentionFields.length > 0}
							<p class="px-2 text-[11px] text-rose-600 dark:text-rose-400">
								{i18n.t('backups.config.retention.invalid', {
									label: i18n.t(
										validation.invalidRetentionFields[0] === 'keepLast'
											? 'backups.config.retention.keepLast'
											: validation.invalidRetentionFields[0] === 'keepDaily'
												? 'backups.config.retention.daily'
												: validation.invalidRetentionFields[0] === 'keepWeekly'
													? 'backups.config.retention.weekly'
													: validation.invalidRetentionFields[0] === 'keepMonthly'
														? 'backups.config.retention.monthly'
														: 'backups.config.retention.yearly'
									)
								})}
							</p>
						{/if}
					</Card.Content>
				</Card.Root>

				<!-- Danger Zone -->
				{#if mode === 'config' && loadedBackup && !gitops}
					<div
						class="flex flex-col gap-4 rounded-2xl border border-rose-200 bg-rose-50/50 p-5 dark:border-rose-900/60 dark:bg-rose-950/20 sm:flex-row sm:items-center sm:justify-between"
					>
						<div>
							<h2 class="text-sm font-semibold text-rose-700 dark:text-rose-400">
								{i18n.t('backups.config.danger.title')}
							</h2>
							<p class="mt-0.5 text-xs text-rose-700/80 dark:text-rose-300/80">
								{i18n.t('backups.config.danger.description')}
							</p>
						</div>
						<Button
							type="button"
							variant="destructive"
							class="shrink-0 self-start rounded-full bg-rose-600 text-white hover:bg-rose-700 sm:self-auto"
							onclick={() => {
								deleteError = null;
								deleteOpen = true;
							}}
						>
							<Trash2Icon class="size-3.5" aria-hidden="true" />
							{i18n.t('backups.config.danger.delete')}
						</Button>
					</div>
				{/if}

				{#if !gitops}
					{#if mode === 'new' || dirty}
						<div class="animate-pill-up sticky bottom-6 z-30 mx-auto max-w-[560px]">
							<div
								class="flex flex-wrap items-center justify-between gap-3 rounded-full border border-border bg-white/80 px-4 py-2.5 shadow-lg backdrop-blur-xl dark:bg-zinc-900/80"
							>
								<div class="flex min-w-0 items-center gap-2 text-xs font-medium">
									<span
										class={cn(
											'size-2 shrink-0 rounded-full',
											mode === 'new'
												? canSubmit
													? 'bg-emerald-500'
													: 'bg-muted-foreground/50'
												: 'animate-pulse bg-amber-500'
										)}
									></span>
									<span class="truncate">
										{mode === 'new'
											? i18n.t(warningKey)
											: i18n.t('backups.config.action.unsaved')}
									</span>
								</div>
								<div class="flex shrink-0 items-center gap-1.5">
									{#if mode === 'new'}
										<Button
											type="button"
											variant="outline"
											size="sm"
											class="rounded-full bg-card/60"
											disabled={submitting}
											onclick={() => requestLeave('/backups')}
										>
											{i18n.t('backups.config.action.cancel')}
										</Button>
										<Button
											type="button"
											size="sm"
											class="rounded-full"
											disabled={!canSubmit}
											onclick={() => void createBackup()}
										>
											{submitting
												? i18n.t('backups.config.action.saving')
												: i18n.t('backups.config.action.create')}
										</Button>
									{:else}
										<Button
											type="button"
											variant="outline"
											size="sm"
											class="rounded-full bg-card/60"
											disabled={submitting}
											onclick={discardChanges}
										>
											{i18n.t('backups.config.action.discard')}
										</Button>
										<Button
											type="button"
											size="sm"
											class="rounded-full"
											disabled={!canSubmit}
											onclick={() => void saveBackup()}
										>
											{submitting
												? i18n.t('backups.config.action.saving')
												: i18n.t('backups.config.action.save')}
										</Button>
									{/if}
								</div>
							</div>
						</div>
					{/if}
				{/if}
			</div>

			<!-- Right: Read-only Live YAML Preview -->
			<div class="min-w-0 xl:sticky xl:top-6 xl:w-[390px]">
				<div class="overflow-hidden rounded-2xl border border-border bg-card shadow-xs">
					<div
						class="flex items-center justify-between gap-2 border-b border-border bg-muted/40 px-4 py-3"
					>
						<div class="flex items-center gap-2">
							<span class="text-xs font-semibold">{i18n.t('backups.config.yaml.title')}</span>
							<span
								class={cn(
									'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[10px] font-medium',
									gitops
										? 'border-zinc-300 bg-zinc-100 text-zinc-600 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300'
										: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800/60 dark:bg-emerald-950/40 dark:text-emerald-300'
								)}
							>
								<span
									class={cn(
										'inline-block size-1.5 rounded-full',
										gitops ? 'bg-zinc-500' : 'animate-pulse bg-emerald-500'
									)}
								></span>
								{gitops
									? i18n.t('backups.config.yaml.readOnly')
									: i18n.t('backups.config.yaml.live')}
							</span>
						</div>
						<Button
							type="button"
							size="sm"
							class="h-7 rounded-full px-3 text-[11px]"
							onclick={() => void copyYaml()}
						>
							<CopyIcon class="size-3" aria-hidden="true" />
							{i18n.t('backups.config.yaml.copy')}
						</Button>
					</div>
					<pre
						class="overflow-x-auto bg-muted/20 p-4 font-mono text-xs leading-relaxed"
						aria-readonly="true"
					><code class="block min-w-max">{#each yamlLines as line, lineIndex (lineIndex)}<div>{#each tokenizeYamlLine(line) as token, tokenIndex (tokenIndex)}<span class={yamlTokenClass(token.kind)}>{token.text}</span>{/each}</div>{/each}</code></pre>
				</div>
			</div>
		</div>
	</div>

	<AlertDialog.Root bind:open={leaveDialogOpen}>
		<AlertDialog.Content class="rounded-3xl sm:max-w-md">
			<AlertDialog.Header>
				<AlertDialog.Title>{i18n.t('backups.config.unsaved.title')}</AlertDialog.Title>
				<AlertDialog.Description>
					{i18n.t('backups.config.unsaved.description')}
				</AlertDialog.Description>
			</AlertDialog.Header>
			<AlertDialog.Footer>
				<AlertDialog.Cancel variant="outline" class="rounded-full" onclick={keepEditing}>
					{i18n.t('backups.config.unsaved.keepEditing')}
				</AlertDialog.Cancel>
				<Button
					type="button"
					variant="destructive"
					class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
					onclick={discardAndLeave}
				>
					{i18n.t('backups.config.unsaved.discardLeave')}
				</Button>
			</AlertDialog.Footer>
		</AlertDialog.Content>
	</AlertDialog.Root>

	{#if mode === 'config' && loadedBackup}
		<DeleteBackupConfirm
			bind:open={deleteOpen}
			name={loadedBackup.name}
			busy={deleting}
			error={deleteError}
			onConfirm={confirmDelete}
		/>
	{/if}
{/if}
