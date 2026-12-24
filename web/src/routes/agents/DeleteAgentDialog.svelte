<script lang="ts">
	import { untrack } from 'svelte';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		open?: boolean;
		agentName: string;
		busy?: boolean;
		error?: string | null;
		conflict?: boolean;
		onConfirm: () => Promise<void> | void;
	}

	let {
		open = $bindable(false),
		agentName,
		busy = false,
		error = null,
		conflict = false,
		onConfirm
	}: Props = $props();

	let confirmText = $state('');
	const matches = $derived(confirmText === agentName);

	$effect(() => {
		if (!open) {
			untrack(() => {
				confirmText = '';
			});
		}
	});
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title class="text-rose-600 dark:text-rose-400">
				{i18n.t('agents.delete.title', { name: agentName })}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('agents.delete.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-2">
			<label class="block text-xs text-muted-foreground" for="delete-agent-confirm">
				{i18n.t('agents.delete.typePrefix')}
				<span class="mx-1 rounded-full bg-muted px-2 py-0.5 font-mono text-foreground select-all">
					{agentName}
				</span>
				{i18n.t('agents.delete.typeSuffix')}
			</label>
			<Input
				id="delete-agent-confirm"
				bind:value={confirmText}
				autocomplete="off"
				spellcheck={false}
				disabled={busy}
				class="font-mono"
			/>
		</div>

		{#if error}
			<div
				class={[
					'rounded-2xl border px-3 py-2.5 text-xs',
					conflict
						? 'border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200'
						: 'border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-200'
				].join(' ')}
			>
				<p class="font-semibold">
					{conflict
						? i18n.t('agents.delete.conflictTitle')
						: i18n.t('agents.delete.errorTitle')}
				</p>
				<p class="mt-1 break-words">{error}</p>
			</div>
		{/if}

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={busy}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				class="bg-rose-600 text-white hover:bg-rose-700"
				disabled={!matches || busy}
				onclick={() => void onConfirm()}
			>
				<Trash2Icon class="size-3.5" aria-hidden="true" />
				{busy ? i18n.t('agents.delete.working') : i18n.t('agents.delete.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
