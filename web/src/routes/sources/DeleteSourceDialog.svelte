<script lang="ts">
	// svelte-guard-ignore: $effect only resets the typed confirmation when the dialog opens.
	import { untrack } from 'svelte';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		open?: boolean;
		sourceName: string;
		busy?: boolean;
		error?: string | null;
		onConfirm: () => void | Promise<void>;
	}

	let { open = $bindable(false), sourceName, busy = false, error = null, onConfirm }: Props = $props();

	let typed = $state('');
	let lastKey = '';

	$effect(() => {
		const key = open ? sourceName : '';
		if (key === lastKey) return;
		lastKey = key;
		if (!open) return;
		untrack(() => {
			typed = '';
		});
	});

	const matches = $derived(typed === sourceName);
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title>
				{i18n.t('sources.delete.title', { name: sourceName })}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('sources.delete.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>

		<div class="space-y-3">
			<label class="block text-xs text-muted-foreground" for="delete-source-confirm">
				{i18n.t('sources.delete.typePrefix')}
				<span class="rounded-full bg-muted px-2 py-0.5 font-mono font-semibold text-foreground">
					{sourceName}
				</span>
				{i18n.t('sources.delete.typeSuffix')}
			</label>
			<Input
				id="delete-source-confirm"
				bind:value={typed}
				autocomplete="off"
				spellcheck={false}
				class="font-mono text-xs"
			/>
			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Title>{i18n.t('sources.delete.errorTitle')}</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}
		</div>

		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={busy}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				variant="destructive"
				disabled={!matches || busy}
				onclick={() => void onConfirm()}
			>
				{busy ? i18n.t('sources.delete.deleting') : i18n.t('sources.delete.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
