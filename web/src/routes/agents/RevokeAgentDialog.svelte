<script lang="ts">
	import BanIcon from '@lucide/svelte/icons/ban';
	import * as AlertDialog from '$lib/components/ui/alert-dialog';
	import { Button } from '$lib/components/ui/button';
	import { i18n } from '$lib/i18n/index.svelte';

	interface Props {
		open?: boolean;
		agentName: string;
		busy?: boolean;
		error?: string | null;
		onConfirm: () => Promise<void> | void;
	}

	let {
		open = $bindable(false),
		agentName,
		busy = false,
		error = null,
		onConfirm
	}: Props = $props();
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content class="sm:max-w-md">
		<AlertDialog.Header>
			<AlertDialog.Title class="text-rose-600 dark:text-rose-400">
				{i18n.t('agents.revoke.title', { name: agentName })}
			</AlertDialog.Title>
			<AlertDialog.Description>
				{i18n.t('agents.revoke.description')}
			</AlertDialog.Description>
		</AlertDialog.Header>
		{#if error}
			<p class="text-xs text-rose-600 dark:text-rose-400">{error}</p>
		{/if}
		<AlertDialog.Footer>
			<AlertDialog.Cancel variant="outline" disabled={busy}>
				{i18n.t('common.cancel')}
			</AlertDialog.Cancel>
			<Button
				type="button"
				variant="destructive"
				class="bg-rose-600 text-white hover:bg-rose-700"
				disabled={busy}
				onclick={() => void onConfirm()}
			>
				<BanIcon class="size-3.5" aria-hidden="true" />
				{busy ? i18n.t('agents.revoke.working') : i18n.t('agents.revoke.confirm')}
			</Button>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
