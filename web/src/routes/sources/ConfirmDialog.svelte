<script lang="ts">
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';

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
		confirmLabel = 'Delete',
		busy = false,
		error = null,
		onConfirm
	}: Props = $props();
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{title}</Dialog.Title>
			{#if description}<Dialog.Description>{description}</Dialog.Description>{/if}
		</Dialog.Header>
		<div class="space-y-3">
			<Alert.Root>
				<Alert.Title>Please confirm</Alert.Title>
				<Alert.Description>{message}</Alert.Description>
			</Alert.Root>
			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Title>Delete blocked</Alert.Title>
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}
		</div>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (open = false)} disabled={busy}>Cancel</Button>
			<Button variant="destructive" disabled={busy} onclick={() => void onConfirm()}>
				{busy ? 'Working…' : confirmLabel}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
