<script lang="ts">
	import Alert from './Alert.svelte';
	import Button from './Button.svelte';
	import Dialog from './Dialog.svelte';
	import { gitSyncOwnerName } from '$lib/syncs/flow';

	interface Props {
		open?: boolean;
		entityKind: string;
		entityName: string;
		managedBy: string;
		busy?: boolean;
		error?: string | null;
		onConfirm: () => void | Promise<void>;
	}

	let {
		open = $bindable(false),
		entityKind,
		entityName,
		managedBy,
		busy = false,
		error = null,
		onConfirm
	}: Props = $props();

	const owner = $derived(gitSyncOwnerName(managedBy) || managedBy);

	async function confirm(): Promise<void> {
		await onConfirm();
	}
</script>

<Dialog
	bind:open
	title={`Detach ${entityKind} to UI`}
	description={`Make ${entityName} directly editable in Drey.`}
>
	<Alert variant="warning">
		Detaching resets <code>managed_by</code> from <code>{managedBy}</code> to <code>ui</code>.
		Git sync <strong>{owner}</strong> will no longer update or delete this {entityKind}. Existing
		data and snapshots are not deleted.
	</Alert>
	{#if error}<Alert variant="error" class="mt-3">{error}</Alert>{/if}
	<div class="mt-5 flex justify-end gap-2">
		<Button variant="outline" disabled={busy} onclick={() => (open = false)}>Cancel</Button>
		<Button variant="primary" disabled={busy} onclick={confirm}>
			{busy ? 'Detaching…' : 'Detach to UI'}
		</Button>
	</div>
</Dialog>
