<script lang="ts">
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { i18n } from '$lib/i18n/index.svelte';
	import { untrack } from 'svelte';

	interface Props {
		open?: boolean;
		name: string;
		busy?: boolean;
		error?: string | null;
		onConfirm: () => Promise<void> | void;
	}

	let { open = $bindable(false), name, busy = false, error = null, onConfirm }: Props = $props();
	let confirmText = $state('');

	const matches = $derived(confirmText === name);

	$effect(() => {
		if (!open) {
			untrack(() => {
				confirmText = '';
			});
		}
	});
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="rounded-3xl sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title class="text-rose-600 dark:text-rose-400">
				{i18n.t('backups.config.delete.title', { name })}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('backups.config.delete.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-2">
			<label class="block text-xs text-muted-foreground" for="delete-confirm-input">
				{i18n.t('backups.config.delete.typePrefix')}
				<span class="mx-1 select-all rounded-full bg-muted px-2 py-0.5 font-mono text-foreground">
					{name}
				</span>
				{i18n.t('backups.config.delete.typeSuffix')}
			</label>
			<Input
				id="delete-confirm-input"
				bind:value={confirmText}
				autocomplete="off"
				spellcheck={false}
				disabled={busy}
				class="font-mono"
			/>
			{#if error}
				<p class="px-2 text-xs text-rose-600 dark:text-rose-400">{error}</p>
			{/if}
		</div>

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" class="rounded-full">
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				class="rounded-full bg-rose-600 text-white hover:bg-rose-700"
				disabled={!matches || busy}
				onclick={() => void onConfirm()}
			>
				{ i18n.t('backups.config.delete.confirm') }
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
