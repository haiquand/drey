<script lang="ts">
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import * as Card from '$lib/components/ui/card';
	import { Input } from '$lib/components/ui/input';
	import { Label } from '$lib/components/ui/label';
	import { Switch } from '$lib/components/ui/switch';
	import { Textarea } from '$lib/components/ui/textarea';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { BackupDraft, DraftValidation } from '$lib/backups/v3/form';
	import { cn } from '$lib/utils';

	interface Props {
		draft: BackupDraft;
		validation: DraftValidation;
		editable: boolean;
		open?: boolean;
	}

	let {
		draft = $bindable(),
		validation,
		editable,
		open = $bindable(false)
	}: Props = $props();
</script>

<Card.Root data-testid="backup-exclusions-panel">
	<button
		type="button"
		class="flex w-full items-center justify-between gap-3 px-6 py-4 text-left"
		aria-expanded={open}
		aria-controls="backup-exclusions-body"
		onclick={() => (open = !open)}
	>
		<div>
			<p class="text-sm font-semibold">{i18n.t('backups.config.exclusions.title')}</p>
			<p class="mt-0.5 text-xs text-muted-foreground">
				{i18n.t('backups.config.exclusions.description')}
			</p>
		</div>
		<ChevronDownIcon
			class={cn(
				'size-4 shrink-0 text-muted-foreground transition-transform',
				open && 'rotate-180'
			)}
			aria-hidden="true"
		/>
	</button>
	<div
		id="backup-exclusions-body"
		class={cn('space-y-4 border-t border-border px-6 py-5', !open && 'hidden')}
	>
		<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
			<div class="space-y-1.5">
				<Label for="backup-excludes">{i18n.t('backups.config.exclusions.excludes')}</Label>
				<Textarea
					id="backup-excludes"
					bind:value={draft.excludesText}
					rows={3}
					disabled={!editable}
					placeholder={i18n.t('backups.config.exclusions.excludesPlaceholder')}
					class={cn('font-mono text-xs', validation.excludesInvalid && 'border-rose-500')}
				/>
				{#if validation.excludesInvalid}
					<p class="text-[11px] text-rose-600 dark:text-rose-400">
						{i18n.t('backups.config.exclusions.parentSegmentInvalid')}
					</p>
				{/if}
			</div>
			<div class="space-y-1.5">
				<Label for="backup-iexcludes">{i18n.t('backups.config.exclusions.iexcludes')}</Label>
				<Textarea
					id="backup-iexcludes"
					bind:value={draft.iexcludesText}
					rows={3}
					disabled={!editable}
					placeholder={i18n.t('backups.config.exclusions.iexcludesPlaceholder')}
					class={cn('font-mono text-xs', validation.iexcludesInvalid && 'border-rose-500')}
				/>
				{#if validation.iexcludesInvalid}
					<p class="text-[11px] text-rose-600 dark:text-rose-400">
						{i18n.t('backups.config.exclusions.parentSegmentInvalid')}
					</p>
				{/if}
			</div>
			<div class="space-y-1.5">
				<Label for="backup-exclude-files">{i18n.t('backups.config.exclusions.excludeFiles')}</Label>
				<Textarea
					id="backup-exclude-files"
					bind:value={draft.excludeFilesText}
					rows={3}
					disabled={!editable}
					placeholder={i18n.t('backups.config.exclusions.excludeFilesPlaceholder')}
					class={cn('font-mono text-xs', validation.excludeFilesInvalid && 'border-rose-500')}
				/>
				{#if validation.excludeFilesInvalid}
					<p class="text-[11px] text-rose-600 dark:text-rose-400">
						{i18n.t('backups.config.exclusions.parentSegmentInvalid')}
					</p>
				{/if}
			</div>
			<div class="space-y-1.5">
				<Label for="backup-exclude-if-present">{i18n.t('backups.config.exclusions.excludeIfPresent')}</Label>
				<Textarea
					id="backup-exclude-if-present"
					bind:value={draft.excludeIfPresentText}
					rows={3}
					disabled={!editable}
					placeholder={i18n.t('backups.config.exclusions.excludeIfPresentPlaceholder')}
					class={cn('font-mono text-xs', validation.excludeIfPresentInvalid && 'border-rose-500')}
				/>
				{#if validation.excludeIfPresentInvalid}
					<p class="text-[11px] text-rose-600 dark:text-rose-400">
						{i18n.t('backups.config.exclusions.parentSegmentInvalid')}
					</p>
				{/if}
			</div>
		</div>

		<div class="grid grid-cols-1 gap-4 md:grid-cols-2">
			<div class="flex items-start justify-between gap-3 rounded-2xl border border-border bg-muted/30 px-4 py-3">
				<div>
					<Label for="backup-exclude-caches" class="text-xs font-medium">
						{i18n.t('backups.config.exclusions.excludeCaches')}
					</Label>
					<p class="mt-0.5 text-[11px] text-muted-foreground">
						{i18n.t('backups.config.exclusions.excludeCachesDesc')}
					</p>
				</div>
				<Switch
					id="backup-exclude-caches"
					checked={draft.excludeCaches}
					disabled={!editable}
					onCheckedChange={(checked) => {
						if (editable) draft.excludeCaches = checked;
					}}
				/>
			</div>
			<div class="flex items-start justify-between gap-3 rounded-2xl border border-border bg-muted/30 px-4 py-3">
				<div>
					<Label for="backup-one-file-system" class="text-xs font-medium">
						{i18n.t('backups.config.exclusions.oneFileSystem')}
					</Label>
					<p class="mt-0.5 text-[11px] text-muted-foreground">
						{i18n.t('backups.config.exclusions.oneFileSystemDesc')}
					</p>
				</div>
				<Switch
					id="backup-one-file-system"
					checked={draft.oneFileSystem}
					disabled={!editable}
					onCheckedChange={(checked) => {
						if (editable) draft.oneFileSystem = checked;
					}}
				/>
			</div>
		</div>

		<div class="max-w-xs space-y-1.5">
			<Label for="backup-exclude-larger-than">
				{i18n.t('backups.config.exclusions.excludeLargerThan')}
			</Label>
			<Input
				id="backup-exclude-larger-than"
				type="text"
				bind:value={draft.excludeLargerThan}
				disabled={!editable}
				placeholder={i18n.t('backups.config.exclusions.excludeLargerThanPlaceholder')}
				autocomplete="off"
				class={cn('font-mono text-xs', validation.excludeLargerThanInvalid && 'border-rose-500')}
			/>
			{#if validation.excludeLargerThanInvalid}
				<p class="text-[11px] text-rose-600 dark:text-rose-400">
					{i18n.t('backups.config.exclusions.excludeLargerThanInvalid')}
				</p>
			{/if}
		</div>
	</div>
</Card.Root>
