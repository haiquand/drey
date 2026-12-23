<script lang="ts">
	import { untrack } from 'svelte';
	import * as Alert from '$lib/components/ui/alert';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { i18n } from '$lib/i18n/index.svelte';
	import type { SyncDeleteOutcome } from '$lib/syncs/flow';

	interface ManagedSnapshot {
		repositories: string[];
		sources: string[];
		backups: string[];
	}

	interface Props {
		open?: boolean;
		syncName: string;
		managed: ManagedSnapshot;
		busy?: boolean;
		onDelete: () => Promise<SyncDeleteOutcome>;
	}

	let {
		open = $bindable(false),
		syncName,
		managed,
		busy = false,
		onDelete
	}: Props = $props();

	let confirmText = $state('');
	let submitting = $state(false);
	let error = $state<string | null>(null);
	let conflict = $state(false);
	let loadedKey = '';

	const matches = $derived(confirmText === syncName);
	const isBusy = $derived(busy || submitting);

	$effect(() => {
		const isOpen = open;
		const key = isOpen ? syncName : '';
		if (key === untrack(() => loadedKey)) return;
		loadedKey = key;
		untrack(() => {
			confirmText = '';
			error = null;
			conflict = false;
			submitting = false;
		});
	});

	async function submit(): Promise<void> {
		if (!matches || isBusy) return;
		submitting = true;
		error = null;
		conflict = false;
		try {
			const outcome = await onDelete();
			if (outcome.ok) {
				open = false;
			} else {
				error = outcome.error ?? i18n.t('gitops.delete.errorTitle');
				conflict = outcome.conflict;
			}
		} finally {
			submitting = false;
		}
	}
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="rounded-3xl sm:max-w-lg">
		<AlertDialog.Header>
			<AlertDialog.Title class="text-rose-600 dark:text-rose-400">
				{i18n.t('gitops.delete.title', { name: syncName })}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('gitops.delete.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-4">
			{#if error}
				<Alert.Root
					variant="destructive"
					class="rounded-2xl border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200"
				>
					<Alert.Title>
						{conflict ? i18n.t('gitops.delete.conflictTitle') : i18n.t('gitops.delete.errorTitle')}
					</Alert.Title>
					<Alert.Description class="break-words text-inherit">{error}</Alert.Description>
					{#if conflict}
						<p class="mt-1 text-[11px] text-rose-700 dark:text-rose-300">
							{i18n.t('gitops.delete.conflictHint')}
						</p>
					{/if}
				</Alert.Root>
			{/if}

			<div class="rounded-2xl border border-border bg-muted/30 px-4 py-3">
				<p class="text-xs font-semibold">{i18n.t('gitops.delete.affectedTitle')}</p>
				<dl class="mt-2 space-y-1.5 font-mono text-[11px] text-muted-foreground">
					<div class="flex flex-wrap gap-1.5">
						<dt class="font-sans font-medium text-foreground">
							{i18n.t('gitops.delete.repos')}:
						</dt>
						<dd>{managed.repositories.length > 0 ? managed.repositories.join(', ') : i18n.t('gitops.delete.none')}</dd>
					</div>
					<div class="flex flex-wrap gap-1.5">
						<dt class="font-sans font-medium text-foreground">
							{i18n.t('gitops.delete.sources')}:
						</dt>
						<dd>{managed.sources.length > 0 ? managed.sources.join(', ') : i18n.t('gitops.delete.none')}</dd>
					</div>
					<div class="flex flex-wrap gap-1.5">
						<dt class="font-sans font-medium text-foreground">
							{i18n.t('gitops.delete.backups')}:
						</dt>
						<dd>{managed.backups.length > 0 ? managed.backups.join(', ') : i18n.t('gitops.delete.none')}</dd>
					</div>
				</dl>
			</div>

			<div
				class="rounded-2xl border border-amber-200 bg-amber-50/90 px-4 py-3 text-xs font-medium text-amber-800 dark:border-amber-900/60 dark:bg-amber-950/35 dark:text-amber-200"
			>
				{i18n.t('gitops.delete.diskWarning')}
			</div>

			<div class="space-y-1.5">
				<label class="block text-xs text-muted-foreground" for="delete-sync-confirm">
					{i18n.t('gitops.delete.confirmPrefix')}
					<span class="mx-1 select-all rounded-full bg-muted px-2 py-0.5 font-mono text-foreground">
						{syncName}
					</span>
					{i18n.t('gitops.delete.confirmSuffix')}
				</label>
				<Input
					id="delete-sync-confirm"
					bind:value={confirmText}
					aria-label={i18n.t('gitops.delete.inputLabel')}
					autocomplete="off"
					spellcheck={false}
					disabled={isBusy}
					class="font-mono"
				/>
			</div>
		</div>

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" class="rounded-full" disabled={isBusy}>
				{i18n.t('gitops.delete.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
				disabled={!matches || isBusy}
				onclick={() => void submit()}
			>
				{isBusy ? i18n.t('gitops.delete.deleting') : i18n.t('gitops.delete.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
