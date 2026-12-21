<script lang="ts">
	import Alert from '$lib/components/Alert.svelte';
	import Button from '$lib/components/Button.svelte';
	import Dialog from '$lib/components/Dialog.svelte';

	interface Props {
		open?: boolean;
		title: string;
		description?: string;
		message: string;
		confirmLabel?: string;
		busy?: boolean;
		error?: string | null;
		onConfirm: () => void | Promise<void>;
	}

	let {
		open = $bindable(false),
		title,
		description = undefined,
		message,
		confirmLabel = 'Confirm',
		busy = false,
		error = null,
		onConfirm
	}: Props = $props();

	async function confirm(): Promise<void> {
		await onConfirm();
	}
</script>

<Dialog bind:open {title} {description}>
	<Alert variant="warning">{message}</Alert>
	{#if error}<Alert variant="error" class="mt-3">{error}</Alert>{/if}
	<div class="mt-5 flex justify-end">
		<Button variant="danger" disabled={busy} onclick={confirm}>
			{busy ? 'Working…' : confirmLabel}
		</Button>
	</div>
</Dialog>
