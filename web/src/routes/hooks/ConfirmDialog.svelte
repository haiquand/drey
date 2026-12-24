<script lang="ts">
	import * as Alert from '$lib/components/ui/alert';
	import { Button } from '$lib/components/ui/button';
	import * as Dialog from '$lib/components/ui/dialog';
	import { semanticAlertClass } from '$lib/semantic-alert';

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
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title class="text-lg font-semibold">{title}</Dialog.Title>
			{#if description}
				<Dialog.Description>{description}</Dialog.Description>
			{/if}
		</Dialog.Header>
		<div class="space-y-3">
			<Alert.Root class={semanticAlertClass.warning}>
				<Alert.Description>{message}</Alert.Description>
			</Alert.Root>
			{#if error}
				<Alert.Root variant="destructive">
					<Alert.Description>{error}</Alert.Description>
				</Alert.Root>
			{/if}
		</div>
		<Dialog.Footer>
			<Button variant="outline" disabled={busy} onclick={() => (open = false)}>Cancel</Button>
			<Button
				variant="destructive"
				class="bg-rose-600 text-white hover:bg-rose-700"
				disabled={busy}
				onclick={onConfirm}
			>
				{busy ? 'Working…' : confirmLabel}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
